// Package climbs detects the sustained climbs of a route profile. The
// thresholds live here so the list and the chart bands agree.
package climbs

import "niemandsland/internal/geo"

// Detection thresholds. A climb is a run of intervals at or above
// EntryGrade, with short gaps folded in, long enough and high enough to
// matter.
const (
	// EntryGrade is the point grade in percent that starts a climb run.
	EntryGrade = 2.0
	// MinLength drops short bumps, in metres.
	MinLength = 400.0
	// MinAscent drops flat stretches, in metres of climbing.
	MinAscent = 10.0
	// MinAvgGrade keeps rolling terrain out, in percent of the whole climb.
	MinAvgGrade = 2.0
	// MaxGap merges two runs separated by a short dip or flat, in metres.
	MaxGap = 200.0
	// MinGapGrade requires the gap itself not to descend, in percent.
	MinGapGrade = 0.0
)

// Climb is one detected climb.
type Climb struct {
	Start    float64 // metres from the route start
	Length   float64 // metres
	Ascent   float64 // metres climbed
	AvgGrade float64 // percent, ascent over length
	MaxGrade float64 // percent, steepest point in the climb
}

type run struct {
	first int // interval index i (points[i-1] -> points[i])
	last  int
}

// Detect returns the climbs of p in route order.
func Detect(p geo.Profile) []Climb {
	pts := p.Points
	if len(pts) < 2 {
		return nil
	}
	var runs []run
	for i := 1; i < len(pts); i++ {
		if pts[i].Grade >= EntryGrade {
			if n := len(runs); n > 0 && runs[n-1].last == i-1 {
				runs[n-1].last = i
			} else {
				runs = append(runs, run{first: i, last: i})
			}
		}
	}
	if len(runs) == 0 {
		return nil
	}
	// Fold short dips and flats between two runs into one climb.
	merged := []run{runs[0]}
	for _, next := range runs[1:] {
		cur := &merged[len(merged)-1]
		gapStart := cur.last
		gapEnd := next.first - 1
		gapLen := pts[gapEnd].Dist - pts[gapStart].Dist
		gapEle := pts[gapEnd].Ele - pts[gapStart].Ele
		gapGrade := 0.0
		if gapLen > 0 {
			gapGrade = gapEle / gapLen * 100
		}
		if gapLen <= MaxGap && gapGrade >= MinGapGrade {
			cur.last = next.last
		} else {
			merged = append(merged, next)
		}
	}
	out := make([]Climb, 0, len(merged))
	for _, r := range merged {
		start := r.first - 1
		end := r.last
		length := pts[end].Dist - pts[start].Dist
		if length <= 0 {
			continue
		}
		ascent := 0.0
		maxGrade := pts[r.first].Grade
		for i := r.first; i <= r.last; i++ {
			if d := pts[i].Ele - pts[i-1].Ele; d > 0 {
				ascent += d
			}
			if pts[i].Grade > maxGrade {
				maxGrade = pts[i].Grade
			}
		}
		avg := ascent / length * 100
		if length < MinLength || ascent < MinAscent || avg < MinAvgGrade {
			continue
		}
		out = append(out, Climb{
			Start:    pts[start].Dist,
			Length:   length,
			Ascent:   ascent,
			AvgGrade: avg,
			MaxGrade: maxGrade,
		})
	}
	return out
}
