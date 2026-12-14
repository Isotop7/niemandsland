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
// events, one record per sample, then lap, session and activity messages.
func EncodeFIT(r *Ride, s Summary) ([]byte, error) {
	samples := r.Samples
	firstTS := fit.Timestamp(samples[0].TS / 1000)
	lastTS := fit.Timestamp(samples[len(samples)-1].TS / 1000)

	enc := fit.New()
	enc.WriteFileID(fit.FileID{
		Type:         fit.FileActivity,
		Manufacturer: fit.ManufacturerDevelopment,
		Product:      1,
		Serial:       serial(),
		TimeCreated:  firstTS,
	})

	events := normalizeEvents(r.Events, samples[0].TS, samples[len(samples)-1].TS)
	ei := 0
	// A timer start at or before the first sample precedes every record.
	for ei < len(events) && events[ei].TS <= samples[0].TS && events[ei].Type == "start" {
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

	stats := lapStats(s, lastTS, firstTS)
	enc.WriteLap(stats)
	// A ride with a track is a virtual ride: Strava draws its map and
	// keeps it off the indoor activities. Without a position it is a
	// plain indoor ride.
	subSport := fit.SubSportIndoorCycling
	if hasTrack(samples) {
		subSport = fit.SubSportVirtualActivity
	}
	enc.WriteSession(fit.Session{LapStats: stats, NumLaps: 1, FirstLapIndex: 0, SubSport: subSport})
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
// with a start and closes with a stop.
func normalizeEvents(events []Event, firstMS, lastMS int64) []Event {
	out := make([]Event, 0, len(events)+2)
	out = append(out, events...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	if len(out) == 0 || out[0].Type != "start" {
		out = append([]Event{{TS: firstMS, Type: "start"}}, out...)
	}
	if out[len(out)-1].Type != "stop" {
		out = append(out, Event{TS: lastMS, Type: "stop"})
	}
	return out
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
