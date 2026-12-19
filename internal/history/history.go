// Package history aggregates stored ride summaries into totals and weekly
// buckets for the history page. It reads summaries only; per-ride samples
// stay in the FIT files for a later extension.
package history

import (
	"sort"
	"time"

	"niemandsland/internal/ride"
)

// Totals covers every stored ride.
type Totals struct {
	Rides    int
	TimeMS   int64
	Distance float64  // metres
	Ascent   float64  // metres
	TSS      *float64 // sum of ride training stress scores, nil when no ride has a load
}

// Week is one Monday-to-Sunday bucket. A week with no rides is still present
// with zero totals and nil averages, so gaps are visible.
type Week struct {
	Key      string // Monday date, YYYY-MM-DD
	Label    string // "12 Jan"
	Rides    int
	TimeMS   int64
	Distance float64
	Ascent   float64
	AvgPower *float64 // mean of ride averages, nil when no ride reported power
	AvgHR    *float64 // mean of ride averages, nil when no ride reported heart rate
	TSS      *float64 // sum of ride training stress scores, nil when no ride in the week has a load
}

// Report is the aggregated history.
type Report struct {
	Totals Totals
	Weeks  []Week // earliest ride week through the current week, gaps included
	Recent []Week // the last 12 weeks of Weeks, for the trend lines
}

type accum struct {
	rides    int
	timeMS   int64
	distance float64
	ascent   float64
	powerSum float64
	powerN   int
	hrSum    float64
	hrN      int
	tss      float64
	tssN     int
}

// Build aggregates summaries. A ride's week follows its own IANA time zone
// when stored; older summaries fall back to fallback (server local time).
func Build(summaries []ride.Summary, now time.Time, fallback *time.Location) Report {
	if fallback == nil {
		fallback = time.Local
	}
	var rep Report
	if len(summaries) == 0 {
		return rep
	}
	acc := make(map[string]*accum)
	keys := make([]string, 0, len(summaries))
	for _, sum := range summaries {
		rep.Totals.Rides++
		rep.Totals.TimeMS += sum.TimerMS
		rep.Totals.Distance += sum.Distance
		rep.Totals.Ascent += sum.Ascent

		loc := fallback
		if sum.TimeZone != "" {
			if l, err := time.LoadLocation(sum.TimeZone); err == nil {
				loc = l
			}
		}
		start := weekStart(sum.StartedAt.In(loc))
		key := start.Format("2006-01-02")
		a := acc[key]
		if a == nil {
			a = &accum{}
			acc[key] = a
			keys = append(keys, key)
		}
		a.rides++
		a.timeMS += sum.TimerMS
		a.distance += sum.Distance
		a.ascent += sum.Ascent
		if sum.AvgPower != nil {
			a.powerSum += float64(*sum.AvgPower)
			a.powerN++
		}
		if sum.AvgHR != nil {
			a.hrSum += float64(*sum.AvgHR)
			a.hrN++
		}
		if sum.Load != nil {
			a.tss += sum.Load.TSS
			a.tssN++
		}
	}
	sort.Strings(keys)
	earliest := keys[0]
	current := weekStart(now.In(fallback)).Format("2006-01-02")
	if current < earliest {
		current = earliest
	}
	first, err := time.Parse("2006-01-02", earliest)
	if err != nil {
		return rep
	}
	last, err := time.Parse("2006-01-02", current)
	if err != nil {
		return rep
	}
	for t := first; !t.After(last); t = t.AddDate(0, 0, 7) {
		key := t.Format("2006-01-02")
		w := Week{Key: key, Label: t.Format("2 Jan")}
		if a := acc[key]; a != nil {
			w.Rides = a.rides
			w.TimeMS = a.timeMS
			w.Distance = a.distance
			w.Ascent = a.ascent
			if a.powerN > 0 {
				v := a.powerSum / float64(a.powerN)
				w.AvgPower = &v
			}
			if a.hrN > 0 {
				v := a.hrSum / float64(a.hrN)
				w.AvgHR = &v
			}
			if a.tssN > 0 {
				v := a.tss
				w.TSS = &v
			}
		}
		rep.Weeks = append(rep.Weeks, w)
	}
	var totalTSS float64
	var totalTSSRides int
	for _, a := range acc {
		totalTSS += a.tss
		totalTSSRides += a.tssN
	}
	if totalTSSRides > 0 {
		rep.Totals.TSS = &totalTSS
	}
	if len(rep.Weeks) > 12 {
		rep.Recent = rep.Weeks[len(rep.Weeks)-12:]
	} else {
		rep.Recent = rep.Weeks
	}
	return rep
}

// weekStart is local Monday midnight of t's week.
func weekStart(t time.Time) time.Time {
	offset := (int(t.Weekday()) + 6) % 7 // Monday = 0
	day := t.AddDate(0, 0, -offset)
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, t.Location())
}
