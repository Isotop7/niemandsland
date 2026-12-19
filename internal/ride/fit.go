package ride

import (
	"crypto/rand"
	"encoding/binary"
	"math"
	"sort"
	"time"

	"niemandsland/internal/fit"
)

// EncodeFIT writes the ride as a FIT activity file: file header, timer
// events, one record per sample, then one lap message per lap, the session
// and the activity message.
func EncodeFIT(r *Ride, s Summary) ([]byte, error) {
	samples := r.Samples
	firstMS, lastMS := samples[0].TS, samples[len(samples)-1].TS
	firstTS := fit.Timestamp(firstMS / 1000)
	lastTS := fit.Timestamp(lastMS / 1000)

	enc := fit.New()
	enc.WriteFileID(fit.FileID{
		Type:         fit.FileActivity,
		Manufacturer: fit.ManufacturerDevelopment,
		Product:      1,
		Serial:       serial(),
		TimeCreated:  firstTS,
	})

	events := normalizeEvents(r.Events, firstMS, lastMS)
	ei := 0
	// A timer start at or before the first sample precedes every record.
	for ei < len(events) && events[ei].TS <= firstMS && events[ei].Type == "start" {
		writeEvent(enc, events[ei])
		ei++
	}
	for _, smp := range samples {
		enc.WriteRecord(record(smp))
		ts := fit.Timestamp(smp.TS / 1000)
		for ei < len(events) && fit.Timestamp(events[ei].TS/1000) <= ts {
			writeEvent(enc, events[ei])
			ei++
		}
	}
	for ; ei < len(events); ei++ {
		writeEvent(enc, events[ei])
	}

	laps := buildLaps(r, s)
	for _, lap := range laps {
		enc.WriteLap(lap)
	}
	// A ride with a track is a virtual ride: Strava draws its map and
	// keeps it off the indoor activities. Without a position it is a
	// plain indoor ride.
	subSport := fit.SubSportIndoorCycling
	if hasTrack(samples) {
		subSport = fit.SubSportVirtualActivity
	}
	enc.WriteSession(fit.Session{
		LapStats:      lapStats(s, lastTS, firstTS),
		NumLaps:       uint16(len(laps)), //nolint:gosec // Validate bounds the lap count to MaxLaps.
		FirstLapIndex: 0,
		SubSport:      subSport,
	})
	enc.WriteActivity(fit.Activity{
		Timestamp:   lastTS,
		TimerMS:     clampU32(s.TimerMS),
		NumSessions: 1,
		Type:        fit.ActivityTypeManual,
		// A negative offset is a normal value west of UTC; the FIT epoch is
		// far enough from zero that the sum never wraps.
		LocalTimestamp: clampU32(int64(lastTS) + localOffsetSeconds(r.TimeZone, samples[len(samples)-1].TS)),
	})
	return enc.Bytes(), nil
}

// hasTrack reports whether any sample carries a position, that is,
// whether the ride followed a route. Validate keeps lat and lon
// together, so testing lat is enough.
func hasTrack(samples []Sample) bool {
	for _, s := range samples {
		if s.Lat != nil {
			return true
		}
	}
	return false
}

func record(s Sample) fit.Record {
	rec := fit.Record{
		Timestamp: fit.Timestamp(s.TS / 1000),
		Lat:       s.Lat,
		Lon:       s.Lon,
		Altitude:  s.Ele,
		Distance:  &s.Dist,
		Speed:     s.Speed,
		Grade:     s.Grade,
	}
	if s.HR != nil {
		rec.HeartRate = u8(*s.HR)
	}
	if s.Cadence != nil {
		rec.Cadence = u8(*s.Cadence)
	}
	if s.Power != nil {
		rec.Power = u16(*s.Power)
	}
	return rec
}

func lapStats(s Summary, lastTS, firstTS uint32) fit.LapStats {
	stats := fit.LapStats{
		MessageIndex: 0,
		Timestamp:    lastTS,
		StartTime:    firstTS,
		ElapsedMS:    clampU32(s.ElapsedMS),
		TimerMS:      clampU32(s.TimerMS),
		Calories:     u16(s.Calories),
		AvgSpeed:     &s.AvgSpeed,
		MaxSpeed:     &s.MaxSpeed,
		AvgHR:        u8p(s.AvgHR),
		MaxHR:        u8p(s.MaxHR),
		AvgCadence:   u8p(s.AvgCadence),
		MaxCadence:   u8p(s.MaxCadence),
		AvgPower:     u16p(s.AvgPower),
		MaxPower:     u16p(s.MaxPower),
		Ascent:       u16(int(math.Round(s.Ascent))),
		Descent:      u16(int(math.Round(s.Descent))),
	}
	if s.Distance > 0 {
		d := s.Distance
		stats.Distance = &d
	}
	return stats
}

func writeEvent(enc *fit.Encoder, ev Event) {
	t := fit.EventTypeStop
	if ev.Type == "start" {
		t = fit.EventTypeStart
	}
	enc.WriteEvent(fit.Event{Timestamp: fit.Timestamp(ev.TS / 1000), Event: fit.EventTimer, EventType: t})
}

// normalizeEvents sorts the timer events and makes sure the file opens
// with a start and closes with a stop. Lap marks are not timer events and
// are left for buildLaps.
func normalizeEvents(events []Event, firstMS, lastMS int64) []Event {
	out := make([]Event, 0, len(events)+2)
	for _, ev := range events {
		if ev.Type == "start" || ev.Type == "stop" {
			out = append(out, ev)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	if len(out) == 0 || out[0].Type != "start" {
		out = append([]Event{{TS: firstMS, Type: "start"}}, out...)
	}
	if out[len(out)-1].Type != "stop" {
		out = append(out, Event{TS: lastMS, Type: "stop"})
	}
	return out
}

// lapSpan is the time range of one lap between two lap boundaries.
type lapSpan struct {
	startMS int64
	endMS   int64
}

// lapSpans splits the ride at its lap marks. A mark at the first or last
// sample cannot open a lap of its own and is ignored, so a ride without lap
// marks, or with marks only at its ends, has exactly one span.
func lapSpans(events []Event, firstMS, lastMS int64) []lapSpan {
	marks := make([]int64, 0, len(events))
	for _, ev := range events {
		if ev.Type == "lap" && ev.TS > firstMS && ev.TS < lastMS {
			marks = append(marks, ev.TS)
		}
	}
	sort.Slice(marks, func(i, j int) bool { return marks[i] < marks[j] })
	spans := make([]lapSpan, 0, len(marks)+1)
	start := firstMS
	for _, ts := range marks {
		if ts <= start {
			continue
		}
		spans = append(spans, lapSpan{startMS: start, endMS: ts})
		start = ts
	}
	return append(spans, lapSpan{startMS: start, endMS: lastMS})
}

// runSpan is one interval the ride timer was running.
type runSpan struct {
	startMS int64
	endMS   int64
}

// runSpans pairs the normalized timer events into running intervals.
func runSpans(timer []Event) []runSpan {
	var out []runSpan
	var open int64
	running := false
	for _, ev := range timer {
		switch ev.Type {
		case "start":
			if !running {
				open = ev.TS
				running = true
			}
		case "stop":
			if running {
				if ev.TS > open {
					out = append(out, runSpan{startMS: open, endMS: ev.TS})
				}
				running = false
			}
		}
	}
	if running && timer[len(timer)-1].TS > open {
		out = append(out, runSpan{startMS: open, endMS: timer[len(timer)-1].TS})
	}
	return out
}

// overlapMS is the moving time of [startMS, endMS]: the part of it the
// timer was running.
func overlapMS(runs []runSpan, startMS, endMS int64) int64 {
	var total int64
	for _, r := range runs {
		lo := max(r.startMS, startMS)
		hi := min(r.endMS, endMS)
		if hi > lo {
			total += hi - lo
		}
	}
	if total < 0 {
		return 0
	}
	return total
}

// buildLaps turns the ride into its FIT lap messages. A ride without lap
// marks keeps the single lap of the whole ride; with lap marks each span
// gets its own statistics from the samples inside it.
func buildLaps(r *Ride, s Summary) []fit.LapStats {
	samples := r.Samples
	firstMS, lastMS := samples[0].TS, samples[len(samples)-1].TS
	spans := lapSpans(r.Events, firstMS, lastMS)
	if len(spans) == 1 {
		return []fit.LapStats{lapStats(s, fit.Timestamp(lastMS/1000), fit.Timestamp(firstMS/1000))}
	}
	runs := runSpans(normalizeEvents(r.Events, firstMS, lastMS))
	out := make([]fit.LapStats, 0, len(spans))
	pos := 0
	var prevDist float64
	var prevEnergy *int
	for i, sp := range spans {
		start := pos
		for pos < len(samples) && samples[pos].TS <= sp.endMS {
			pos++
		}
		seg := samples[start:pos]
		out = append(out, lapSegment(i, sp, seg, prevDist, prevEnergy, runs))
		if len(seg) > 0 {
			lastSmp := seg[len(seg)-1]
			prevDist = lastSmp.Dist
			if lastSmp.Energy != nil {
				prevEnergy = lastSmp.Energy
			}
		}
	}
	return out
}

// lapSegment builds one lap message from the samples that fall inside the
// span. prevDist and prevEnergy are the running totals at the span's start,
// so each lap reports its own distance and calories.
func lapSegment(index int, sp lapSpan, seg []Sample, prevDist float64, prevEnergy *int, runs []runSpan) fit.LapStats {
	var pw, hr, cad stat
	var ascent, descent, maxSpeed, dist float64
	energy := prevEnergy
	dist = prevDist
	for i, smp := range seg {
		pw.add(smp.Power)
		hr.add(smp.HR)
		cad.add(smp.Cadence)
		if smp.Speed != nil && *smp.Speed > maxSpeed {
			maxSpeed = *smp.Speed
		}
		if smp.Energy != nil {
			energy = smp.Energy
		}
		if i > 0 && smp.Ele != nil && seg[i-1].Ele != nil && smp.TS-seg[i-1].TS <= 10_000 {
			d := *smp.Ele - *seg[i-1].Ele
			if d > 0 {
				ascent += d
			} else {
				descent -= d
			}
		}
		dist = smp.Dist
	}
	avgPower, maxPower := pw.result()
	avgHR, maxHR := hr.result()
	avgCadence, maxCadence := cad.result()
	elapsed := sp.endMS - sp.startMS
	timer := overlapMS(runs, sp.startMS, sp.endMS)
	var avgSpeed float64
	distance := dist - prevDist
	if timer >= 1000 && distance > 0 {
		avgSpeed = distance / (float64(timer) / 1000)
	}
	calories := 0
	if energy != nil {
		calories = *energy
		if prevEnergy != nil {
			calories -= *prevEnergy
		}
	} else if avgPower != nil && timer > 0 {
		calories = int(math.Round(float64(*avgPower) * float64(timer) / 3600000))
	}
	stats := fit.LapStats{
		MessageIndex: uint16(index), //nolint:gosec // Validate bounds the lap count to MaxLaps.
		Timestamp:    fit.Timestamp(sp.endMS / 1000),
		StartTime:    fit.Timestamp(sp.startMS / 1000),
		ElapsedMS:    clampU32(elapsed),
		TimerMS:      clampU32(timer),
		Calories:     u16(calories),
		AvgSpeed:     &avgSpeed,
		MaxSpeed:     &maxSpeed,
		AvgHR:        u8p(avgHR),
		MaxHR:        u8p(maxHR),
		AvgCadence:   u8p(avgCadence),
		MaxCadence:   u8p(maxCadence),
		AvgPower:     u16p(avgPower),
		MaxPower:     u16p(maxPower),
		Ascent:       u16(int(math.Round(ascent))),
		Descent:      u16(int(math.Round(descent))),
	}
	if distance > 0 {
		stats.Distance = &distance
	}
	return stats
}

// localOffsetSeconds returns the UTC offset of the rider's time zone at
// the end of the ride, for the activity's local timestamp. The offset can be
// negative west of UTC.
func localOffsetSeconds(zone string, unixMS int64) int64 {
	loc := time.UTC
	if zone != "" {
		if l, err := time.LoadLocation(zone); err == nil {
			loc = l
		}
	}
	_, offset := time.UnixMilli(unixMS).In(loc).Zone()
	return int64(offset)
}

func serial() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 1
	}
	return binary.LittleEndian.Uint32(b[:])
}

func clampU32(v int64) uint32 {
	if v < 0 {
		return 0
	}
	if v > math.MaxUint32-1 {
		return math.MaxUint32 - 1
	}
	return uint32(v)
}

func u8(v int) *uint8 {
	if v < 0 {
		v = 0
	} else if v > 254 {
		v = 254
	}
	x := uint8(v)
	return &x
}

func u8p(v *int) *uint8 {
	if v == nil {
		return nil
	}
	return u8(*v)
}

func u16(v int) *uint16 {
	if v < 0 {
		v = 0
	} else if v > 65534 {
		v = 65534
	}
	x := uint16(v)
	return &x
}

func u16p(v *int) *uint16 {
	if v == nil {
		return nil
	}
	return u16(*v)
}
