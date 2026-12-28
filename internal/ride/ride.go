// Package ride turns recorded ride samples into summaries and FIT files
// and stores them on disk.
package ride

import (
	"fmt"
	"math"
	"sort"
	"time"
	"unicode"
	"unicode/utf8"

	"niemandsland/internal/fsutil"
)

// Limits applied to an uploaded ride.
const (
	MaxSamples = 200_000
	MaxSpanMS  = 7 * 24 * 3600 * 1000
	// RR intervals are inter-beat times: 200 ms to 3000 ms admits every
	// plausible heart rate, and a sample carries at most this many.
	MinRRMS     = 200
	MaxRRMS     = 3000
	MaxRRSample = 16
	// minStartMS is 2020-01-01T00:00:00Z; anything older is a broken clock.
	minStartMS = 1577836800000
	// maxStartMS keeps a ride inside the 32-bit FIT timestamp range: a later
	// start would wrap around to a date near the FIT epoch in every record.
	maxStartMS = 4102444800000 // 2100-01-01T00:00:00Z
	// MaxLaps bounds the lap marks of one ride. A lap needs at least one
	// sample between marks, and the FIT session counts laps in a uint16.
	MaxLaps = 1000
)

// Sample is one recorded second of a ride. Pointer fields are nil when
// the sensor did not provide a value.
type Sample struct {
	TS      int64    `json:"ts"`                // Unix milliseconds
	Lat     *float64 `json:"lat,omitempty"`     // degrees
	Lon     *float64 `json:"lon,omitempty"`     // degrees
	Ele     *float64 `json:"ele,omitempty"`     // metres
	Dist    float64  `json:"dist"`              // metres from the start
	Speed   *float64 `json:"speed,omitempty"`   // metres per second
	Power   *int     `json:"power,omitempty"`   // watts
	Cadence *int     `json:"cadence,omitempty"` // revolutions per minute
	HR      *int     `json:"hr,omitempty"`      // beats per minute
	RR      []int    `json:"rr,omitempty"`      // RR intervals in milliseconds
	Grade   *float64 `json:"grade,omitempty"`   // percent
	Energy  *int     `json:"energy,omitempty"`  // kilocalories, cumulative
	// TargetW is the prescribed watt target of a workout step at this
	// sample; absent outside structured workouts.
	TargetW *int `json:"targetW,omitempty"`
}

// Event marks the timer starting or stopping, or the rider starting a lap.
type Event struct {
	TS   int64  `json:"ts"`
	Type string `json:"type"` // "start", "stop" or "lap"
}

// Ride is the payload the browser sends when a ride ends.
type Ride struct {
	// ID is chosen by the browser once per ride, so retrying a save after a
	// lost response stores the ride once. Empty lets the server pick one.
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	RouteID   string `json:"routeId"`
	RouteName string `json:"routeName"`
	// Source says what drove the ride: "trainer" or "reference". It is
	// omitted for rides saved before the field existed.
	Source   string   `json:"source,omitempty"`
	TimerMS  int64    `json:"timerMs"` // moving time
	TimeZone string   `json:"timeZone"`
	Samples  []Sample `json:"samples"`
	Events   []Event  `json:"events"`
}

// Missing readings inside a Trace series. Validate bounds every reading to
// a much smaller range, so these sentinels cannot collide with real data.
const (
	MissingInt   int16   = -32768
	MissingFloat float32 = -1e9
)

// Trace is the compact per-sample series stored beside a ride summary. Every
// array is parallel to TS; a missing sensor reading is MissingInt or
// MissingFloat. A series that has no readings at all is omitted.
type Trace struct {
	TS      []int64   `json:"ts"`
	Power   []int16   `json:"power,omitempty"`
	HR      []int16   `json:"hr,omitempty"`
	Cadence []int16   `json:"cadence,omitempty"`
	Speed   []float32 `json:"speed,omitempty"`
	Grade   []float32 `json:"grade,omitempty"`
	TargetW []int16   `json:"targetW,omitempty"`
	// Laps holds the lap marks as Unix milliseconds, sorted, so the saved
	// trace chart can draw the same rules the live chart showed.
	Laps []int64 `json:"laps,omitempty"`
}

// Summary is the stored description of a ride.
type Summary struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	StartedAt  time.Time `json:"startedAt"`
	TimeZone   string    `json:"timeZone,omitempty"`
	ElapsedMS  int64     `json:"elapsedMs"`
	TimerMS    int64     `json:"timerMs"`
	Distance   float64   `json:"distance"`
	Ascent     float64   `json:"ascent"`
	Descent    float64   `json:"descent"`
	AvgSpeed   float64   `json:"avgSpeed"`
	MaxSpeed   float64   `json:"maxSpeed"`
	AvgPower   *int      `json:"avgPower,omitempty"`
	MaxPower   *int      `json:"maxPower,omitempty"`
	AvgHR      *int      `json:"avgHr,omitempty"`
	MaxHR      *int      `json:"maxHr,omitempty"`
	AvgCadence *int      `json:"avgCadence,omitempty"`
	MaxCadence *int      `json:"maxCadence,omitempty"`
	Calories   int       `json:"calories"`
	RouteID    string    `json:"routeId,omitempty"`
	RouteName  string    `json:"routeName,omitempty"`
	// Source says what drove the ride: "trainer" or "reference". Empty
	// for summaries saved before the field existed.
	Source  string `json:"source,omitempty"`
	Samples int    `json:"samples"`
	FITFile string `json:"fitFile"`
	// Load is the training load of the ride. It is nil when the ride
	// recorded too little power data to say anything.
	Load *Load `json:"load,omitempty"`
	// Trace is loaded by Get and Summarize; listings leave it nil so they
	// never decode sample arrays for rides they only show as rows.
	Trace *Trace `json:"-"`
}

// validSource reports whether s is a source a ride may carry: empty for
// rides saved before the field existed, or the trainer and the reference
// simulation that cannot hold a route record.
func validSource(s string) bool {
	return s == "" || s == "trainer" || s == "reference"
}

// Validate checks a ride for anything that would produce a corrupt file.
func Validate(r *Ride) error {
	n := len(r.Samples)
	if n == 0 {
		return fmt.Errorf("ride has no samples")
	}
	if r.ID != "" && !fsutil.ValidID(r.ID) {
		return fmt.Errorf("ride has an invalid id")
	}
	for _, name := range []string{r.Name, r.RouteName} {
		if err := checkName(name); err != nil {
			return err
		}
	}
	if !validSource(r.Source) {
		return fmt.Errorf("ride source %q must be trainer or reference", r.Source)
	}
	if n > MaxSamples {
		return fmt.Errorf("ride has %d samples, the limit is %d", n, MaxSamples)
	}
	first := r.Samples[0]
	last := r.Samples[n-1]
	if first.TS < minStartMS {
		return fmt.Errorf("sample timestamp %d is before 2020", first.TS)
	}
	if last.TS > maxStartMS {
		return fmt.Errorf("sample timestamp %d is after 2100", last.TS)
	}
	span := last.TS - first.TS
	if span < 0 {
		return fmt.Errorf("sample timestamps go backwards")
	}
	if span > MaxSpanMS {
		return fmt.Errorf("ride spans %d hours, the limit is %d", span/3600000, MaxSpanMS/3600000)
	}
	if r.TimerMS < 0 || r.TimerMS > span+1000 {
		return fmt.Errorf("moving time %d ms does not fit the recorded span of %d ms", r.TimerMS, span)
	}
	if r.TimerMS == 0 {
		return fmt.Errorf("ride has no moving time")
	}

	for i, s := range r.Samples {
		where := fmt.Sprintf("sample %d", i)
		if s.TS < minStartMS {
			return fmt.Errorf("%s: timestamp %d is before 2020", where, s.TS)
		}
		if i > 0 {
			prev := r.Samples[i-1]
			if s.TS < prev.TS {
				return fmt.Errorf("%s: timestamp goes backwards", where)
			}
			if s.Dist < prev.Dist {
				return fmt.Errorf("%s: distance goes backwards", where)
			}
		}
		if math.IsNaN(s.Dist) || math.IsInf(s.Dist, 0) || s.Dist < 0 || s.Dist > 1e7 {
			return fmt.Errorf("%s: distance out of range", where)
		}
		if (s.Lat == nil) != (s.Lon == nil) {
			return fmt.Errorf("%s: latitude without longitude", where)
		}
		if s.Lat != nil {
			if !inRange(*s.Lat, -90, 90) || !inRange(*s.Lon, -180, 180) {
				return fmt.Errorf("%s: position out of range", where)
			}
		}
		if s.Ele != nil && !inRange(*s.Ele, -500, 9500) {
			return fmt.Errorf("%s: elevation out of range", where)
		}
		if s.Speed != nil && !inRange(*s.Speed, 0, 150) {
			return fmt.Errorf("%s: speed out of range", where)
		}
		if s.Grade != nil && !inRange(*s.Grade, -100, 100) {
			return fmt.Errorf("%s: grade out of range", where)
		}
		if s.Power != nil && (*s.Power < -1000 || *s.Power > 5000) {
			return fmt.Errorf("%s: power out of range", where)
		}
		if s.Cadence != nil && (*s.Cadence < 0 || *s.Cadence > 300) {
			return fmt.Errorf("%s: cadence out of range", where)
		}
		if s.HR != nil && (*s.HR < 0 || *s.HR > 300) {
			return fmt.Errorf("%s: heart rate out of range", where)
		}
		if len(s.RR) > MaxRRSample {
			return fmt.Errorf("%s: %d RR intervals, the limit is %d", where, len(s.RR), MaxRRSample)
		}
		for _, rr := range s.RR {
			if rr < MinRRMS || rr > MaxRRMS {
				return fmt.Errorf("%s: RR interval out of range", where)
			}
		}
		if s.Energy != nil && (*s.Energy < 0 || *s.Energy > 100000) {
			return fmt.Errorf("%s: energy out of range", where)
		}
		if s.TargetW != nil && (*s.TargetW < 0 || *s.TargetW > 5000) {
			return fmt.Errorf("%s: target power out of range", where)
		}
	}
	laps := 0
	for i, ev := range r.Events {
		switch ev.Type {
		case "start", "stop":
		case "lap":
			laps++
			if laps > MaxLaps {
				return fmt.Errorf("ride has more than %d lap marks", MaxLaps)
			}
		default:
			return fmt.Errorf("event %d: unknown type %q", i, ev.Type)
		}
		if ev.TS < first.TS || ev.TS > last.TS {
			return fmt.Errorf("event %d: timestamp outside the ride", i)
		}
	}
	return nil
}

// checkName applies the same limits a rename uses: plain single-line text
// of at most fsutil.MaxNameRunes runes. An empty name is allowed here because
// Summarize fills in a default.
func checkName(name string) error {
	for _, r := range name {
		if unicode.IsControl(r) {
			return fmt.Errorf("a name must be plain single-line text")
		}
	}
	if utf8.RuneCountInString(name) > fsutil.MaxNameRunes {
		return fmt.Errorf("a name is limited to %d characters", fsutil.MaxNameRunes)
	}
	return nil
}

func inRange(v, lo, hi float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi
}

// Summarize validates the ride and derives its statistics.
func Summarize(r *Ride, id string) (Summary, error) {
	return SummarizeWithFTP(r, id, 0)
}

// SummarizeWithFTP is Summarize with the rider's FTP, which adds the
// training load. An FTP of zero leaves the load nil.
func SummarizeWithFTP(r *Ride, id string, ftpW float64) (Summary, error) {
	if err := Validate(r); err != nil {
		return Summary{}, err
	}
	samples := r.Samples
	first, last := samples[0], samples[len(samples)-1]
	elapsed := last.TS - first.TS
	timer := r.TimerMS

	s := Summary{
		ID:        id,
		Name:      r.Name,
		StartedAt: time.UnixMilli(first.TS).UTC(),
		TimeZone:  r.TimeZone,
		ElapsedMS: elapsed,
		TimerMS:   timer,
		Distance:  last.Dist,
		RouteID:   r.RouteID,
		RouteName: r.RouteName,
		Source:    r.Source,
		Samples:   len(samples),
	}
	if s.Name == "" {
		s.Name = defaultName(r)
	}

	var pw, hr, cad stat
	for i, smp := range samples {
		pw.add(smp.Power)
		hr.add(smp.HR)
		cad.add(smp.Cadence)
		if smp.Speed != nil && *smp.Speed > s.MaxSpeed {
			s.MaxSpeed = *smp.Speed
		}
		if smp.Energy != nil {
			s.Calories = *smp.Energy
		}
		if i > 0 && smp.Ele != nil && samples[i-1].Ele != nil && smp.TS-samples[i-1].TS <= 10_000 {
			d := *smp.Ele - *samples[i-1].Ele
			if d > 0 {
				s.Ascent += d
			} else {
				s.Descent -= d
			}
		}
	}
	s.AvgPower, s.MaxPower = pw.result()
	s.AvgHR, s.MaxHR = hr.result()
	s.AvgCadence, s.MaxCadence = cad.result()
	// A timer of a few hundred milliseconds with any distance would give an
	// absurd average speed; a real ride never has less than a second.
	if timer >= 1000 {
		s.AvgSpeed = s.Distance / (float64(timer) / 1000)
	}
	if s.Calories == 0 && s.AvgPower != nil {
		// Mechanical work divided by a human efficiency of about 24 %:
		// roughly one kilocalorie per watt-hour.
		s.Calories = int(math.Round(float64(*s.AvgPower) * float64(timer) / 3600000))
	}
	s.Trace = buildTrace(samples, r.Events)
	s.Load = computeLoad(samples, ftpW)
	return s, nil
}

// buildTrace packs the sample series into value arrays. Series the rider did
// not record are left nil, so a ride without a heart rate strap does not
// spend space on an array of sentinels. The value slices keep one contiguous
// allocation per series instead of one heap object per reading.
func buildTrace(samples []Sample, events []Event) *Trace {
	if len(samples) == 0 {
		return nil
	}
	tr := &Trace{TS: make([]int64, len(samples)), Laps: lapMarks(events)}
	for i, smp := range samples {
		tr.TS[i] = smp.TS
		if smp.Power != nil {
			if tr.Power == nil {
				tr.Power = missingInts(len(samples))
			}
			tr.Power[i] = int16(*smp.Power) //nolint:gosec // ride.Validate bounds power to -1000..5000.
		}
		if smp.HR != nil {
			if tr.HR == nil {
				tr.HR = missingInts(len(samples))
			}
			tr.HR[i] = int16(*smp.HR) //nolint:gosec // ride.Validate bounds heart rate to 0..300.
		}
		if smp.Cadence != nil {
			if tr.Cadence == nil {
				tr.Cadence = missingInts(len(samples))
			}
			tr.Cadence[i] = int16(*smp.Cadence) //nolint:gosec // ride.Validate bounds cadence to 0..300.
		}
		if smp.Speed != nil {
			if tr.Speed == nil {
				tr.Speed = missingFloats(len(samples))
			}
			tr.Speed[i] = float32(*smp.Speed)
		}
		if smp.Grade != nil {
			if tr.Grade == nil {
				tr.Grade = missingFloats(len(samples))
			}
			tr.Grade[i] = float32(*smp.Grade)
		}
		if smp.TargetW != nil {
			if tr.TargetW == nil {
				tr.TargetW = missingInts(len(samples))
			}
			tr.TargetW[i] = int16(*smp.TargetW) //nolint:gosec // ride.Validate bounds target power to 0..5000.
		}
	}
	return tr
}

// lapMarks returns the lap event timestamps in order. The event list is
// bounded by Validate; sorting keeps the trace independent of event order.
func lapMarks(events []Event) []int64 {
	var out []int64
	for _, ev := range events {
		if ev.Type == "lap" {
			out = append(out, ev.TS)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func missingInts(n int) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = MissingInt
	}
	return out
}

func missingFloats(n int) []float32 {
	out := make([]float32, n)
	for i := range out {
		out[i] = MissingFloat
	}
	return out
}

func defaultName(r *Ride) string {
	if r.RouteName != "" {
		return r.RouteName
	}
	return "Indoor ride"
}

type stat struct {
	sum, max, n int
}

func (s *stat) add(v *int) {
	if v == nil {
		return
	}
	if s.n == 0 || *v > s.max {
		s.max = *v
	}
	s.sum += *v
	s.n++
}

func (s *stat) result() (avg, max *int) {
	if s.n == 0 {
		return nil, nil
	}
	a := int(math.Round(float64(s.sum) / float64(s.n)))
	m := s.max
	return &a, &m
}
