package ride

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"niemandsland/internal/fit"
	"niemandsland/internal/fittest"
	"niemandsland/internal/fsutil"
)

func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }

const baseMS = 1765560000000 // 2025-12-12T17:20:00Z

// sampleRide builds a ten second ride: 8 m/s, 200 W with one 300 W
// sample, 140 bpm with one 160 bpm sample, climbing 0.5 m per second.
func sampleRide() *Ride {
	r := &Ride{
		Name:      "Test ride",
		RouteID:   "20251212-160000-abcd",
		RouteName: "Hbf → Königstuhl",
		TimerMS:   9000,
		TimeZone:  "UTC",
		Events: []Event{
			{TS: baseMS, Type: "start"},
			{TS: baseMS + 4000, Type: "stop"},
			{TS: baseMS + 6000, Type: "start"},
			{TS: baseMS + 9000, Type: "stop"},
		},
	}
	for i := 0; i < 10; i++ {
		power, hr := 200, 140
		if i == 5 {
			power, hr = 300, 160
		}
		r.Samples = append(r.Samples, Sample{
			TS:      baseMS + int64(i)*1000,
			Lat:     fptr(49.41461 + float64(i)*0.0001),
			Lon:     fptr(8.681495 + float64(i)*0.0001),
			Ele:     fptr(100 + float64(i)*0.5),
			Dist:    float64(i) * 8,
			Speed:   fptr(8),
			Power:   iptr(power),
			Cadence: iptr(90),
			HR:      iptr(hr),
			Grade:   fptr(2),
		})
	}
	return r
}

func TestSummarize(t *testing.T) {
	s, err := Summarize(sampleRide(), "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Test ride" || s.RouteName != "Hbf → Königstuhl" || s.RouteID != "20251212-160000-abcd" {
		t.Errorf("names = %q / %q / %q", s.Name, s.RouteName, s.RouteID)
	}
	if !s.StartedAt.Equal(time.UnixMilli(baseMS).UTC()) {
		t.Errorf("started at %v", s.StartedAt)
	}
	if s.ElapsedMS != 9000 || s.TimerMS != 9000 {
		t.Errorf("elapsed/timer = %d/%d", s.ElapsedMS, s.TimerMS)
	}
	if s.Distance != 72 {
		t.Errorf("distance = %v", s.Distance)
	}
	if math.Abs(s.Ascent-4.5) > 1e-9 || s.Descent != 0 {
		t.Errorf("ascent/descent = %v/%v", s.Ascent, s.Descent)
	}
	if s.AvgSpeed != 8 || s.MaxSpeed != 8 {
		t.Errorf("speed avg/max = %v/%v", s.AvgSpeed, s.MaxSpeed)
	}
	if s.AvgPower == nil || *s.AvgPower != 210 || s.MaxPower == nil || *s.MaxPower != 300 {
		t.Errorf("power avg/max = %v/%v", s.AvgPower, s.MaxPower)
	}
	if s.AvgHR == nil || *s.AvgHR != 142 || s.MaxHR == nil || *s.MaxHR != 160 {
		t.Errorf("heart rate avg/max = %v/%v", s.AvgHR, s.MaxHR)
	}
	if s.AvgCadence == nil || *s.AvgCadence != 90 || s.MaxCadence == nil || *s.MaxCadence != 90 {
		t.Errorf("cadence avg/max = %v/%v", s.AvgCadence, s.MaxCadence)
	}
	// 210 W for 9 s is about 0.5 kcal.
	if s.Calories != 1 {
		t.Errorf("calories = %d, want 1", s.Calories)
	}
	if s.Samples != 10 {
		t.Errorf("samples = %d", s.Samples)
	}
}

func TestSummarizeKeepsSource(t *testing.T) {
	r := sampleRide()
	r.Source = "reference"
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	if s.Source != "reference" {
		t.Errorf("source = %q, want reference", s.Source)
	}
}

func TestValidateSource(t *testing.T) {
	for _, src := range []string{"", "trainer", "reference"} {
		r := sampleRide()
		r.Source = src
		if err := Validate(r); err != nil {
			t.Errorf("source %q rejected: %v", src, err)
		}
	}
	bad := sampleRide()
	bad.Source = "simulator"
	err := Validate(bad)
	if err == nil || !strings.Contains(err.Error(), `source "simulator" must be trainer or reference`) {
		t.Fatalf("source simulator error = %v, want source error", err)
	}
}

func TestSummarizeStoresCompactTrace(t *testing.T) {
	r := sampleRide()
	r.Samples[5].Power = nil
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	if s.Trace == nil {
		t.Fatal("summary has no trace")
	}
	if len(s.Trace.TS) != 10 || len(s.Trace.Power) != 10 || len(s.Trace.HR) != 10 ||
		len(s.Trace.Cadence) != 10 || len(s.Trace.Speed) != 10 || len(s.Trace.Grade) != 10 {
		t.Fatalf("trace lengths = ts %d power %d hr %d cadence %d speed %d grade %d",
			len(s.Trace.TS), len(s.Trace.Power), len(s.Trace.HR), len(s.Trace.Cadence),
			len(s.Trace.Speed), len(s.Trace.Grade))
	}
	if s.Trace.TS[0] != baseMS || s.Trace.TS[9] != baseMS+9000 {
		t.Errorf("timestamps = %d … %d", s.Trace.TS[0], s.Trace.TS[9])
	}
	if s.Trace.Power[4] != 200 {
		t.Errorf("power before gap = %d", s.Trace.Power[4])
	}
	if s.Trace.Power[5] != MissingInt {
		t.Errorf("missing power = %d, want MissingInt", s.Trace.Power[5])
	}
	if s.Trace.Power[6] != 200 {
		t.Errorf("power after gap = %d", s.Trace.Power[6])
	}
	if s.Trace.HR[5] != 160 {
		t.Errorf("heart rate at peak = %d", s.Trace.HR[5])
	}
}

func TestSummarizeOmitsAbsentTraceSeries(t *testing.T) {
	r := sampleRide()
	for i := range r.Samples {
		r.Samples[i].Power = nil
		r.Samples[i].HR = nil
		r.Samples[i].Speed = nil
		r.Samples[i].Grade = nil
	}
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	if s.Trace == nil {
		t.Fatal("summary has no trace")
	}
	if s.Trace.Power != nil || s.Trace.HR != nil || s.Trace.Speed != nil || s.Trace.Grade != nil {
		t.Errorf("absent sensors kept arrays: %+v", s.Trace)
	}
	if len(s.Trace.TS) != 10 || len(s.Trace.Cadence) != 10 {
		t.Errorf("present series missing: ts %d cadence %d", len(s.Trace.TS), len(s.Trace.Cadence))
	}
}

func TestSummarizeStoresLapMarksInTrace(t *testing.T) {
	r := sampleRide()
	r.Events = append(r.Events,
		Event{TS: baseMS + 3000, Type: "lap"},
		Event{TS: baseMS + 6000, Type: "lap"},
	)
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	if s.Trace == nil {
		t.Fatal("summary has no trace")
	}
	if len(s.Trace.Laps) != 2 || s.Trace.Laps[0] != baseMS+3000 || s.Trace.Laps[1] != baseMS+6000 {
		t.Errorf("trace laps = %v, want [%d %d]", s.Trace.Laps, baseMS+3000, baseMS+6000)
	}
}

func TestTraceFromFITRecoversLapMarks(t *testing.T) {
	r := sampleRide()
	r.Events = append(r.Events,
		Event{TS: baseMS + 3000, Type: "lap"},
		Event{TS: baseMS + 6000, Type: "lap"},
	)
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	data, err := EncodeFIT(r, s)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := TraceFromFIT(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Laps) != 2 || tr.Laps[0] != baseMS+3000 || tr.Laps[1] != baseMS+6000 {
		t.Errorf("FIT laps = %v, want [%d %d]", tr.Laps, baseMS+3000, baseMS+6000)
	}
	// A ride without lap marks keeps its single lap and reports no marks.
	plain := sampleRide()
	ps, err := Summarize(plain, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	pdata, err := EncodeFIT(plain, ps)
	if err != nil {
		t.Fatal(err)
	}
	ptr, err := TraceFromFIT(pdata)
	if err != nil {
		t.Fatal(err)
	}
	if len(ptr.Laps) != 0 {
		t.Errorf("laps without lap marks = %v", ptr.Laps)
	}
}

func TestCheckTraceSeriesValidatesLapMarks(t *testing.T) {
	ts := []int64{baseMS, baseMS + 3000}
	cases := []struct {
		name string
		laps []int64
		ok   bool
	}{
		{"inside", []int64{baseMS + 1000, baseMS + 2000}, true},
		{"at the ends", []int64{baseMS, baseMS + 3000}, true},
		{"before the ride", []int64{baseMS - 1000}, false},
		{"after the ride", []int64{baseMS + 4000}, false},
		{"backwards", []int64{baseMS + 2000, baseMS + 1000}, false},
	}
	for _, tc := range cases {
		err := checkTraceSeries("trace", &Trace{TS: ts, Laps: tc.laps})
		if tc.ok && err != nil {
			t.Errorf("%s: unexpected error: %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s: accepted %v", tc.name, tc.laps)
		}
	}
	many := make([]int64, MaxLaps+1)
	for i := range many {
		many[i] = baseMS
	}
	if err := checkTraceSeries("trace", &Trace{TS: ts, Laps: many}); err == nil {
		t.Error("accepted more lap marks than MaxLaps")
	}
	if err := checkTraceSeries("trace", &Trace{TS: []int64{}, Laps: []int64{baseMS}}); err == nil {
		t.Error("accepted lap marks on an empty trace")
	}
}

func TestTraceFromFIT(t *testing.T) {
	r := sampleRide()
	r.Samples[5].Power = nil
	r.Samples[5].HR = nil
	r.Samples[5].Speed = nil
	r.Samples[5].Grade = nil
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	data, err := EncodeFIT(r, s)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := TraceFromFIT(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.TS) != 10 || tr.TS[0] != baseMS || tr.TS[9] != baseMS+9000 {
		t.Fatalf("timestamps = %v", tr.TS)
	}
	if len(tr.Power) != 10 || tr.Power[0] != 200 || tr.Power[5] != MissingInt || tr.Power[9] != 200 {
		t.Errorf("power = %v", tr.Power)
	}
	if len(tr.HR) != 10 || tr.HR[0] != 140 || tr.HR[5] != MissingInt || tr.HR[9] != 140 {
		t.Errorf("heart rate = %v", tr.HR)
	}
	if len(tr.Cadence) != 10 || tr.Cadence[0] != 90 {
		t.Errorf("cadence = %v", tr.Cadence)
	}
	if len(tr.Speed) != 10 || tr.Speed[0] != 8 || tr.Speed[5] != MissingFloat {
		t.Errorf("speed = %v", tr.Speed)
	}
	if len(tr.Grade) != 10 || tr.Grade[0] != 2 || tr.Grade[5] != MissingFloat {
		t.Errorf("grade = %v", tr.Grade)
	}
}

func TestTraceFromFITRejectsCorruptFiles(t *testing.T) {
	r := sampleRide()
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	data, err := EncodeFIT(r, s)
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte(nil), data...)
	bad[len(bad)-1] ^= 0xFF
	if _, err := TraceFromFIT(bad); err == nil {
		t.Error("corrupt FIT CRC accepted")
	}
	if _, err := TraceFromFIT(data[:len(data)-1]); err == nil {
		t.Error("truncated FIT accepted")
	}
	if _, err := TraceFromFIT(append(append([]byte(nil), data...), 0)); err == nil {
		t.Error("FIT with trailing data accepted")
	}
}

func TestSummarizeClampsTinyMovingTime(t *testing.T) {
	// A timer under a second with 72 m recorded would otherwise report an
	// average speed of 72 m/s or more in the stored summary.
	r := sampleRide()
	r.TimerMS = 1
	s, err := Summarize(r, "id")
	if err != nil {
		t.Fatal(err)
	}
	if s.AvgSpeed != 0 {
		t.Errorf("average speed = %v m/s, want 0 for a sub-second timer", s.AvgSpeed)
	}
}

func TestSummarizeUsesTrainerEnergy(t *testing.T) {
	r := sampleRide()
	for i := range r.Samples {
		r.Samples[i].Energy = iptr(40 + i)
	}
	s, err := Summarize(r, "id")
	if err != nil {
		t.Fatal(err)
	}
	if s.Calories != 49 {
		t.Errorf("calories = %d, want the trainer's last value 49", s.Calories)
	}
}

func TestSummarizeWithoutSensors(t *testing.T) {
	r := sampleRide()
	for i := range r.Samples {
		r.Samples[i].Power = nil
		r.Samples[i].HR = nil
		r.Samples[i].Cadence = nil
		r.Samples[i].Ele = nil
		r.Samples[i].Lat, r.Samples[i].Lon = nil, nil
	}
	r.RouteName = ""
	r.Name = ""
	s, err := Summarize(r, "id")
	if err != nil {
		t.Fatal(err)
	}
	if s.AvgPower != nil || s.MaxPower != nil || s.AvgHR != nil || s.AvgCadence != nil {
		t.Errorf("missing sensors must stay nil: %+v", s)
	}
	if s.Ascent != 0 || s.Descent != 0 {
		t.Errorf("ascent/descent without elevation = %v/%v", s.Ascent, s.Descent)
	}
	if s.Calories != 0 {
		t.Errorf("calories without power = %d", s.Calories)
	}
	if s.Name != "Indoor ride" {
		t.Errorf("default name = %q", s.Name)
	}
}

func TestSummarizeSkipsElevationAcrossPauses(t *testing.T) {
	r := sampleRide()
	// Jump of 50 m between two samples more than ten seconds apart.
	r.Samples[5].TS = baseMS + 17_000
	r.Samples[5].Ele = fptr(500)
	for i := 6; i < 10; i++ {
		r.Samples[i].TS += 12_000
		r.Samples[i].Ele = fptr(500)
	}
	r.TimerMS = 20_000
	r.Events = nil
	s, err := Summarize(r, "id")
	if err != nil {
		t.Fatal(err)
	}
	if s.Ascent != 2 {
		t.Errorf("ascent = %v, want only the 2 m before the pause", s.Ascent)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Ride)
		want   string
	}{
		{"no samples", func(r *Ride) { r.Samples = nil }, "no samples"},
		{"clock before 2020", func(r *Ride) { r.Samples[0].TS = 1000 }, "before 2020"},
		{"clock after 2100", func(r *Ride) { r.Samples[9].TS = maxStartMS + 1 }, "after 2100"},
		{"timestamps backwards", func(r *Ride) { r.Samples[3].TS = r.Samples[2].TS - 1 }, "backwards"},
		{"distance backwards", func(r *Ride) { r.Samples[3].Dist = 0 }, "backwards"},
		{"negative distance", func(r *Ride) { r.Samples[0].Dist = -1 }, "out of range"},
		{"NaN distance", func(r *Ride) { r.Samples[0].Dist = math.NaN() }, "out of range"},
		{"latitude alone", func(r *Ride) { r.Samples[0].Lon = nil }, "without longitude"},
		{"latitude out of range", func(r *Ride) { r.Samples[0].Lat = fptr(91) }, "position out of range"},
		{"longitude out of range", func(r *Ride) { r.Samples[0].Lon = fptr(-181) }, "position out of range"},
		{"elevation out of range", func(r *Ride) { r.Samples[0].Ele = fptr(10000) }, "elevation out of range"},
		{"speed out of range", func(r *Ride) { r.Samples[0].Speed = fptr(200) }, "speed out of range"},
		{"grade out of range", func(r *Ride) { r.Samples[0].Grade = fptr(200) }, "grade out of range"},
		{"power out of range", func(r *Ride) { r.Samples[0].Power = iptr(9000) }, "power out of range"},
		{"cadence out of range", func(r *Ride) { r.Samples[0].Cadence = iptr(400) }, "cadence out of range"},
		{"heart rate out of range", func(r *Ride) { r.Samples[0].HR = iptr(400) }, "heart rate out of range"},
		{"rr below range", func(r *Ride) { r.Samples[0].RR = []int{100} }, "RR interval out of range"},
		{"rr above range", func(r *Ride) { r.Samples[0].RR = []int{3500} }, "RR interval out of range"},
		{"rr negative", func(r *Ride) { r.Samples[0].RR = []int{-800} }, "RR interval out of range"},
		{"rr zero", func(r *Ride) { r.Samples[0].RR = []int{0} }, "RR interval out of range"},
		{"too many rr", func(r *Ride) {
			r.Samples[0].RR = make([]int, MaxRRSample+1)
			for i := range r.Samples[0].RR {
				r.Samples[0].RR[i] = 800
			}
		}, "the limit is"},
		{"energy out of range", func(r *Ride) { r.Samples[0].Energy = iptr(-1) }, "energy out of range"},
		{"span too long", func(r *Ride) { r.Samples[9].TS = baseMS + MaxSpanMS + 1 }, "the limit is"},
		{"timer longer than span", func(r *Ride) { r.TimerMS = 20_000 }, "moving time"},
		{"zero timer", func(r *Ride) { r.TimerMS = 0 }, "no moving time"},
		{"negative timer", func(r *Ride) { r.TimerMS = -1 }, "moving time"},
		{"name too long", func(r *Ride) { r.Name = strings.Repeat("x", fsutil.MaxNameRunes+1) }, "limited to"},
		{"route name too long", func(r *Ride) { r.RouteName = strings.Repeat("x", fsutil.MaxNameRunes+1) }, "limited to"},
		{"name with control character", func(r *Ride) { r.Name = "bad\nname" }, "single-line"},
		{"route name with control character", func(r *Ride) { r.RouteName = "bad\x00name" }, "single-line"},
		{"unknown event", func(r *Ride) { r.Events[0].Type = "pause" }, "unknown type"},
		{"event before ride", func(r *Ride) { r.Events[0].TS = baseMS - 1 }, "outside the ride"},
		{"event after ride", func(r *Ride) { r.Events[3].TS = baseMS + 10_000 }, "outside the ride"},
		{"lap before ride", func(r *Ride) { r.Events = append(r.Events, Event{TS: baseMS - 1, Type: "lap"}) }, "outside the ride"},
		{"lap after ride", func(r *Ride) { r.Events = append(r.Events, Event{TS: baseMS + 10_000, Type: "lap"}) }, "outside the ride"},
		{"lap with empty type", func(r *Ride) { r.Events[0].Type = "" }, "unknown type"},
		{"too many laps", func(r *Ride) {
			r.Events = make([]Event, MaxLaps+1)
			for i := range r.Events {
				r.Events[i] = Event{TS: baseMS, Type: "lap"}
			}
		}, "lap marks"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := sampleRide()
			tc.mutate(r)
			_, err := Summarize(r, "id")
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestValidateAcceptsSingleSample(t *testing.T) {
	r := &Ride{TimerMS: 1000, Samples: []Sample{{TS: baseMS, Dist: 0}}}
	if err := Validate(r); err != nil {
		t.Errorf("single sample ride rejected: %v", err)
	}
}

func TestValidateRRIntervals(t *testing.T) {
	// The plausibility bounds and the per-sample count limit are inclusive.
	r := sampleRide()
	r.Samples[0].RR = []int{MinRRMS, MaxRRMS}
	r.Samples[1].RR = make([]int, MaxRRSample)
	for i := range r.Samples[1].RR {
		r.Samples[1].RR[i] = 800
	}
	if err := Validate(r); err != nil {
		t.Errorf("valid RR intervals rejected: %v", err)
	}
	// A ride saved without RR intervals still validates and serialises
	// without the field.
	for i := range r.Samples {
		r.Samples[i].RR = nil
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"rr"`) {
		t.Error("a ride without RR intervals must not carry an rr field")
	}
}

func TestSampleRideWithRROundTrips(t *testing.T) {
	r := sampleRide()
	r.Samples[2].RR = []int{810, 795, 820}
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	// RR intervals are recorded, not analysed: the summary is unchanged.
	if s.Samples != 10 || s.AvgHR == nil || *s.AvgHR != 142 {
		t.Errorf("summary changed by RR: %+v", s)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var back Ride
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Samples[2].RR) != 3 || back.Samples[2].RR[0] != 810 || back.Samples[2].RR[2] != 820 {
		t.Errorf("rr round trip = %v", back.Samples[2].RR)
	}
}

func TestEncodeFIT(t *testing.T) {
	r := sampleRide()
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	data, err := EncodeFIT(r, s)
	if err != nil {
		t.Fatal(err)
	}
	msgs := fittest.Parse(t, data)

	fid := fittest.Data(msgs, 0)
	if len(fid) != 1 {
		t.Fatalf("file_id messages = %d", len(fid))
	}
	if got := fid[0].U8(t, 0); got != fit.FileActivity {
		t.Errorf("file type = %d, want activity", got)
	}
	if got, want := fid[0].U32(t, 4), fit.Timestamp(baseMS/1000); got != want {
		t.Errorf("time_created = %d, want %d", got, want)
	}

	recs := fittest.Data(msgs, 20)
	if len(recs) != 10 {
		t.Fatalf("records = %d, want 10", len(recs))
	}
	for i, rec := range recs {
		if got, want := rec.U32(t, 253), fit.Timestamp(baseMS/1000+int64(i)); got != want {
			t.Errorf("record %d timestamp = %d, want %d", i, got, want)
		}
		if got, want := rec.U32(t, 5), uint32(i*800); got != want {
			t.Errorf("record %d distance = %d cm, want %d", i, got, want)
		}
		if got := rec.U16(t, 7); got != uint16(r.Samples[i].PowerValue()) { //nolint:gosec // Power is bounded by ride.Validate.
			t.Errorf("record %d power = %d", i, got)
		}
	}
	// Position and altitude of the first record.
	if got, want := recs[0].I32(t, 0), int32(math.Round(49.41461*(1<<31)/180)); got != want {
		t.Errorf("position_lat = %d, want %d", got, want)
	}
	if got, want := recs[0].U16(t, 2), uint16(100*5+2500); got != want {
		t.Errorf("altitude = %d, want %d", got, want)
	}
	if got, want := recs[0].I16(t, 9), int16(200); got != want {
		t.Errorf("grade = %d, want %d", got, want)
	}

	events := fittest.Data(msgs, 21)
	if len(events) != 4 {
		t.Fatalf("events = %d, want 4", len(events))
	}
	for i, want := range []struct {
		ts  uint32
		typ uint8
	}{{fit.Timestamp(baseMS / 1000), 0}, {fit.Timestamp(baseMS/1000 + 4), 1}, {fit.Timestamp(baseMS/1000 + 6), 0}, {fit.Timestamp(baseMS/1000 + 9), 1}} {
		if got := events[i].U32(t, 253); got != want.ts {
			t.Errorf("event %d timestamp = %d, want %d", i, got, want.ts)
		}
		if got := events[i].U8(t, 1); got != want.typ {
			t.Errorf("event %d type = %d, want %d", i, got, want.typ)
		}
		if got := events[i].U8(t, 0); got != fit.EventTimer {
			t.Errorf("event %d is not a timer event", i)
		}
	}

	// The file must open with a start event and close with a stop event.
	var order []string
	for _, m := range msgs {
		if m.IsDef {
			continue
		}
		switch m.Global {
		case 21:
			if m.U8(t, 1) == 0 {
				order = append(order, "start")
			} else {
				order = append(order, "stop")
			}
		case 20:
			order = append(order, "record")
		}
	}
	if order[0] != "start" || order[len(order)-1] != "stop" {
		t.Errorf("message order starts with %q and ends with %q", order[0], order[len(order)-1])
	}

	laps := fittest.Data(msgs, 19)
	sessions := fittest.Data(msgs, 18)
	activities := fittest.Data(msgs, 34)
	if len(laps) != 1 || len(sessions) != 1 || len(activities) != 1 {
		t.Fatalf("lap/session/activity = %d/%d/%d", len(laps), len(sessions), len(activities))
	}
	for name, m := range map[string]fittest.Msg{"lap": laps[0], "session": sessions[0]} {
		if got := m.U32(t, 2); got != fit.Timestamp(baseMS/1000) {
			t.Errorf("%s start_time = %d", name, got)
		}
		if got := m.U32(t, 7); got != 9000 {
			t.Errorf("%s total_elapsed_time = %d", name, got)
		}
		if got := m.U32(t, 8); got != 9000 {
			t.Errorf("%s total_timer_time = %d", name, got)
		}
		if got := m.U32(t, 9); got != 7200 {
			t.Errorf("%s total_distance = %d cm", name, got)
		}
		if got := m.U16(t, 11); got != 1 {
			t.Errorf("%s total_calories = %d", name, got)
		}
	}
	// The lap message numbers the statistics one lower than the session.
	for name, tc := range map[string]struct {
		m                        fittest.Msg
		speed, power, hr, ascent uint8
	}{
		"lap":     {laps[0], 13, 19, 15, 21},
		"session": {sessions[0], 14, 20, 16, 22},
	} {
		if got := tc.m.U16(t, tc.speed); got != 8000 {
			t.Errorf("%s avg_speed = %d mm/s", name, got)
		}
		if got := tc.m.U16(t, tc.power); got != 210 {
			t.Errorf("%s avg_power = %d", name, got)
		}
		if got := tc.m.U16(t, tc.power+1); got != 300 {
			t.Errorf("%s max_power = %d", name, got)
		}
		if got := tc.m.U8(t, tc.hr); got != 142 {
			t.Errorf("%s avg_heart_rate = %d", name, got)
		}
		if got := tc.m.U16(t, tc.ascent); got != 5 {
			t.Errorf("%s total_ascent = %d, want 5 (4.5 rounded)", name, got)
		}
	}
	if got := laps[0].U8(t, 25); got != fit.SportCycling {
		t.Errorf("lap sport = %d", got)
	}
	if got := sessions[0].U16(t, 26); got != 1 {
		t.Errorf("num_laps = %d", got)
	}
	// Positions make the file a virtual ride.
	if got := sessions[0].U8(t, 5); got != fit.SportCycling {
		t.Errorf("session sport = %d", got)
	}
	if got := sessions[0].U8(t, 6); got != fit.SubSportVirtualActivity {
		t.Errorf("session sub_sport = %d", got)
	}
	if got := activities[0].U32(t, 0); got != 9000 {
		t.Errorf("activity total_timer_time = %d", got)
	}
	if got, want := activities[0].U32(t, 5), fit.Timestamp(baseMS/1000+9); got != want {
		t.Errorf("local_timestamp = %d, want %d for UTC", got, want)
	}
}

func encodeSampleRide(t *testing.T, r *Ride) []fittest.Msg {
	t.Helper()
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	data, err := EncodeFIT(r, s)
	if err != nil {
		t.Fatal(err)
	}
	return fittest.Parse(t, data)
}

func TestEncodeFITWithoutPositionStaysIndoor(t *testing.T) {
	r := sampleRide()
	for i := range r.Samples {
		r.Samples[i].Lat = nil
		r.Samples[i].Lon = nil
		r.Samples[i].Ele = nil
	}
	msgs := encodeSampleRide(t, r)
	sessions := fittest.Data(msgs, 18)
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d", len(sessions))
	}
	if got := sessions[0].U8(t, 6); got != fit.SubSportIndoorCycling {
		t.Errorf("session sub_sport = %d, want indoor cycling", got)
	}
	recs := fittest.Data(msgs, 20)
	if got := recs[0].I32(t, 0); got != math.MaxInt32 {
		t.Errorf("position_lat = %d, want the invalid marker", got)
	}
}

func TestEncodeFITMixedPositionIsVirtual(t *testing.T) {
	r := sampleRide()
	for i := 2; i < len(r.Samples); i++ {
		r.Samples[i].Lat = nil
		r.Samples[i].Lon = nil
		r.Samples[i].Ele = nil
	}
	msgs := encodeSampleRide(t, r)
	sessions := fittest.Data(msgs, 18)
	if got := sessions[0].U8(t, 6); got != fit.SubSportVirtualActivity {
		t.Errorf("session sub_sport = %d, want virtual activity", got)
	}
	recs := fittest.Data(msgs, 20)
	if got := recs[0].I32(t, 0); got == math.MaxInt32 {
		t.Errorf("first record lost its position")
	}
	if got := recs[2].I32(t, 0); got != math.MaxInt32 {
		t.Errorf("third record position_lat = %d, want the invalid marker", got)
	}
}

func TestEncodeFITLocalTimestamp(t *testing.T) {
	// East and west of UTC: a negative offset must be applied, not dropped.
	for _, zone := range []string{"Europe/Berlin", "America/New_York"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Skip("time zone database not available")
		}
		r := sampleRide()
		r.TimeZone = zone
		s, _ := Summarize(r, "id")
		data, err := EncodeFIT(r, s)
		if err != nil {
			t.Fatal(err)
		}
		act := fittest.Data(fittest.Parse(t, data), 34)[0]
		_, offset := time.UnixMilli(baseMS + 9000).In(loc).Zone()
		if got, want := act.U32(t, 5), fit.Timestamp(baseMS/1000+9)+uint32(offset); got != want { //nolint:gosec // The test time zones have small offsets.
			t.Errorf("%s: local_timestamp = %d, want %d (offset %d s)", zone, got, want, offset)
		}
	}

	r := sampleRide()
	// An unknown zone must not break the file.
	r.TimeZone = "Mars/Olympus"
	s, _ := Summarize(r, "id")
	data, err := EncodeFIT(r, s)
	if err != nil {
		t.Fatal(err)
	}
	act := fittest.Data(fittest.Parse(t, data), 34)[0]
	if got, want := act.U32(t, 5), fit.Timestamp(baseMS/1000+9); got != want {
		t.Errorf("local_timestamp with unknown zone = %d, want %d", got, want)
	}
}

func TestEncodeFITAddsMissingTimerEvents(t *testing.T) {
	r := sampleRide()
	r.Events = nil
	s, _ := Summarize(r, "id")
	data, _ := EncodeFIT(r, s)
	events := fittest.Data(fittest.Parse(t, data), 21)
	if len(events) != 2 {
		t.Fatalf("events = %d, want a start and a stop", len(events))
	}
	if events[0].U8(t, 1) != 0 || events[1].U8(t, 1) != 1 {
		t.Errorf("events are not start then stop")
	}
	if got, want := events[0].U32(t, 253), fit.Timestamp(baseMS/1000); got != want {
		t.Errorf("start event at %d, want the first sample at %d", got, want)
	}
	if got, want := events[1].U32(t, 253), fit.Timestamp(baseMS/1000+9); got != want {
		t.Errorf("stop event at %d, want the last sample at %d", got, want)
	}
}

// sampleRide with two lap marks: the first lap closes with the sample at
// the mark (samples 0..5, one at 300 W) and the second is samples 6..9.
func lapRide() *Ride {
	r := sampleRide()
	r.Events = []Event{
		{TS: baseMS, Type: "start"},
		{TS: baseMS + 5000, Type: "lap"},
	}
	return r
}

func TestEncodeFITWritesOneLapPerLapMark(t *testing.T) {
	r := lapRide()
	s, err := Summarize(r, "20251212-160000-abcd")
	if err != nil {
		t.Fatal(err)
	}
	data, err := EncodeFIT(r, s)
	if err != nil {
		t.Fatal(err)
	}
	msgs := fittest.Parse(t, data)
	laps := fittest.Data(msgs, 19)
	if len(laps) != 2 {
		t.Fatalf("laps = %d, want 2", len(laps))
	}
	// The lap is the first message index and starts at the first sample.
	if got := laps[0].U16(t, 254); got != 0 {
		t.Errorf("lap 0 message_index = %d", got)
	}
	if got := laps[1].U16(t, 254); got != 1 {
		t.Errorf("lap 1 message_index = %d", got)
	}
	if got, want := laps[0].U32(t, 2), fit.Timestamp(baseMS/1000); got != want {
		t.Errorf("lap 0 start_time = %d, want %d", got, want)
	}
	if got, want := laps[0].U32(t, 253), fit.Timestamp(baseMS/1000+5); got != want {
		t.Errorf("lap 0 timestamp = %d, want %d", got, want)
	}
	if got, want := laps[0].U32(t, 7), uint32(5000); got != want {
		t.Errorf("lap 0 elapsed = %d ms, want %d", got, want)
	}
	if got, want := laps[0].U32(t, 8), uint32(5000); got != want {
		t.Errorf("lap 0 timer = %d ms, want %d", got, want)
	}
	if got := laps[0].U32(t, 9); got != 4000 {
		t.Errorf("lap 0 distance = %d cm, want 4000", got)
	}
	if got := laps[0].U16(t, 19); got != 217 {
		t.Errorf("lap 0 avg_power = %d, want 217", got)
	}
	if got, want := laps[1].U32(t, 2), fit.Timestamp(baseMS/1000+5); got != want {
		t.Errorf("lap 1 start_time = %d, want %d", got, want)
	}
	if got, want := laps[1].U32(t, 253), fit.Timestamp(baseMS/1000+9); got != want {
		t.Errorf("lap 1 timestamp = %d, want %d", got, want)
	}
	if got, want := laps[1].U32(t, 7), uint32(4000); got != want {
		t.Errorf("lap 1 elapsed = %d ms, want %d", got, want)
	}
	if got := laps[1].U32(t, 9); got != 3200 {
		t.Errorf("lap 1 distance = %d cm, want 3200", got)
	}
	if got := laps[1].U16(t, 19); got != 200 {
		t.Errorf("lap 1 avg_power = %d, want 200", got)
	}
	if got := laps[1].U16(t, 20); got != 200 {
		t.Errorf("lap 1 max_power = %d, want 200", got)
	}
	// The lap messages come in order and before the session.
	var order []int
	for _, m := range msgs {
		if !m.IsDef && (m.Global == 19 || m.Global == 18) {
			order = append(order, int(m.Global))
		}
	}
	if len(order) != 3 || order[0] != 19 || order[1] != 19 || order[2] != 18 {
		t.Fatalf("lap/session order = %v, want 19 19 18", order)
	}
	sessions := fittest.Data(msgs, 18)
	if got := sessions[0].U16(t, 26); got != 2 {
		t.Errorf("session num_laps = %d, want 2", got)
	}
	if got := sessions[0].U16(t, 25); got != 0 {
		t.Errorf("session first_lap_index = %d, want 0", got)
	}
	if got := sessions[0].U32(t, 7); got != 9000 {
		t.Errorf("session elapsed = %d, want the whole ride", got)
	}
}

func TestEncodeFITLapMarksShareLapTimerTime(t *testing.T) {
	r := lapRide()
	// Stop for a pause in the middle of the first lap; its moving time is
	// only the two running pieces.
	r.Events = []Event{
		{TS: baseMS, Type: "start"},
		{TS: baseMS + 2000, Type: "stop"},
		{TS: baseMS + 3000, Type: "start"},
		{TS: baseMS + 5000, Type: "lap"},
		{TS: baseMS + 9000, Type: "stop"},
	}
	r.TimerMS = 8000
	s, err := Summarize(r, "id")
	if err != nil {
		t.Fatal(err)
	}
	data, err := EncodeFIT(r, s)
	if err != nil {
		t.Fatal(err)
	}
	laps := fittest.Data(fittest.Parse(t, data), 19)
	if len(laps) != 2 {
		t.Fatalf("laps = %d, want 2", len(laps))
	}
	// Lap 0 spans 0..5 s with a 1 s pause inside it: 4 s moving time.
	if got := laps[0].U32(t, 7); got != 5000 {
		t.Errorf("lap 0 elapsed = %d, want 5000", got)
	}
	if got := laps[0].U32(t, 8); got != 4000 {
		t.Errorf("lap 0 timer = %d, want 4000", got)
	}
	if got := laps[1].U32(t, 8); got != 4000 {
		t.Errorf("lap 1 timer = %d, want 4000", got)
	}
}

func TestEncodeFITIgnoresLapMarksAtTheRideEnds(t *testing.T) {
	for _, events := range [][]Event{
		{{TS: baseMS, Type: "start"}, {TS: baseMS, Type: "lap"}, {TS: baseMS + 9000, Type: "stop"}},
		{{TS: baseMS, Type: "start"}, {TS: baseMS + 9000, Type: "lap"}, {TS: baseMS + 9000, Type: "stop"}},
	} {
		r := sampleRide()
		r.Events = events
		msgs := encodeSampleRide(t, r)
		laps := fittest.Data(msgs, 19)
		if len(laps) != 1 {
			t.Errorf("laps = %d, want 1", len(laps))
		}
		if got := fittest.Data(msgs, 18)[0].U16(t, 26); got != 1 {
			t.Errorf("session num_laps = %d, want 1", got)
		}
	}
}

func TestEncodeFITClampsOutOfRangeStats(t *testing.T) {
	r := sampleRide()
	s, _ := Summarize(r, "id")
	s.Calories = 100000
	s.Ascent = 70000
	s.MaxSpeed = 500
	data, err := EncodeFIT(r, s)
	if err != nil {
		t.Fatal(err)
	}
	sess := fittest.Data(fittest.Parse(t, data), 18)[0]
	if got := sess.U16(t, 11); got != 65534 {
		t.Errorf("calories = %d, want clamp", got)
	}
	if got := sess.U16(t, 22); got != 65534 {
		t.Errorf("ascent = %d, want clamp", got)
	}
	if got := sess.U16(t, 15); got != 65534 {
		t.Errorf("max_speed = %d, want clamp", got)
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	if rides, err := st.List(); err != nil || len(rides) != 0 {
		t.Fatalf("empty store: %v, %v", rides, err)
	}

	first, err := st.Save(sampleRide())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first.ID, "20251212-172000-") || !ValidID(first.ID) {
		t.Errorf("ID = %q, want a UTC start-time prefix", first.ID)
	}
	if first.FITFile != first.ID+".fit" {
		t.Errorf("FIT file = %q", first.FITFile)
	}

	fitPath, err := st.FITPath(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(fitPath) //nolint:gosec // Path is under the test's ride directory.
	if err != nil {
		t.Fatal(err)
	}
	if got := len(fittest.Data(fittest.Parse(t, data), 20)); got != 10 {
		t.Errorf("stored FIT has %d records, want 10", got)
	}

	// A second, earlier ride.
	second := sampleRide()
	second.Samples = second.Samples[:5]
	second.TimerMS = 4000
	second.Events = nil
	for i := range second.Samples {
		second.Samples[i].TS = baseMS - 3600_000 + int64(i)*1000
	}
	secondSum, err := st.Save(second)
	if err != nil {
		t.Fatal(err)
	}

	list, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("list = %d rides, want 2", len(list))
	}
	if list[0].ID != first.ID || list[1].ID != secondSum.ID {
		t.Errorf("list must be newest first, got %s then %s", list[0].ID, list[1].ID)
	}

	got, err := st.Get(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Distance != first.Distance || got.AvgPower == nil || *got.AvgPower != 210 {
		t.Errorf("round trip = %+v", got)
	}

	// Unreadable files are skipped, not fatal.
	if err := os.WriteFile(filepath.Join(dir, "20251212-160000-ffff.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if list, err = st.List(); err != nil || len(list) != 2 {
		t.Errorf("list with junk files = %d, %v", len(list), err)
	}

	if err := st.Delete(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after delete: %v", err)
	}
	if _, err := st.FITPath(first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("FITPath after delete: %v", err)
	}
	if err := st.Delete(first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, first.ID+".trace.json")); !os.IsNotExist(err) {
		t.Errorf("trace sidecar left behind after delete: %v", err)
	}
	// The second ride (summary + FIT + trace) plus the two junk files.
	if entries, _ := os.ReadDir(dir); len(entries) != 5 {
		t.Errorf("directory holds %d entries after delete, want 5", len(entries))
	}
}

func TestStoreHonoursChosenID(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := sampleRide()
	r.ID = "20251212-172000-abc1"
	sum, err := st.Save(r)
	if err != nil {
		t.Fatal(err)
	}
	if sum.ID != r.ID {
		t.Fatalf("stored ID = %q, want the chosen %q", sum.ID, r.ID)
	}

	// A retry of the same save does not overwrite the stored ride; the
	// handler reads it back instead.
	retry := sampleRide()
	retry.ID = r.ID
	retry.Name = "Different name"
	if _, err := st.Save(retry); !errors.Is(err, ErrExists) {
		t.Fatalf("retry = %v, want ErrExists", err)
	}
	got, err := st.Get(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != sum.Name {
		t.Errorf("stored ride was overwritten: name %q, want %q", got.Name, sum.Name)
	}
}

func TestStoreRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	st, _ := NewStore(dir)

	if _, err := st.Save(&Ride{}); err == nil {
		t.Error("empty ride accepted")
	}
	bad := sampleRide()
	bad.Samples[2].Dist = -5
	if _, err := st.Save(bad); err == nil {
		t.Error("invalid ride accepted")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("rejected rides must leave no files, found %d", len(entries))
	}

	for _, id := range []string{"", "../../etc/passwd", "20251212-160000", "20251212-160000-ABCD", "20251212-160000-abcd.json"} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true", id)
		}
		if _, err := st.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) = %v", id, err)
		}
		if _, err := st.FITPath(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("FITPath(%q) = %v", id, err)
		}
		if err := st.Delete(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Delete(%q) = %v", id, err)
		}
	}
}

func TestRideJSONShape(t *testing.T) {
	// The browser sends exactly these field names.
	data, err := json.Marshal(sampleRide())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"name", "routeId", "routeName", "timerMs", "timeZone", "samples", "events"} {
		if _, ok := m[key]; !ok {
			t.Errorf("payload lacks %q", key)
		}
	}
	sample := m["samples"].([]any)[0].(map[string]any)
	for _, key := range []string{"ts", "lat", "lon", "ele", "dist", "speed", "power", "cadence", "hr", "grade"} {
		if _, ok := sample[key]; !ok {
			t.Errorf("sample lacks %q", key)
		}
	}
}

// PowerValue is a tiny helper for the test table above.
func (s Sample) PowerValue() int {
	if s.Power == nil {
		return 0
	}
	return *s.Power
}
