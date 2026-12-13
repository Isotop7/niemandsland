// Package chart turns an elevation profile into the geometry of an SVG
// chart. The markup itself lives in the templates.
package chart

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"niemandsland/internal/geo"
)

// Layout of the chart in SVG user units.
const (
	Width  = 960
	Height = 300

	PlotX0 = 56.0
	PlotX1 = 944.0
	PlotY0 = 18.0
	PlotY1 = 226.0

	// The grade strip sits below the elevation plot, centred on StripMid.
	StripMid  = 252.0
	StripHalf = 11.0

	// maxLinePoints bounds the number of vertices in the elevation line.
	maxLinePoints = 1200
	// maxBars bounds the number of bars in the grade strip.
	maxBars = 480

	// Grade thresholds in percent for the strip classes.
	climbGrade = 2.5
	flatGrade  = 0.12 // minimum bar height as a fraction of StripHalf
	fullGrade  = 15.0 // grade that reaches the full strip height
)

// Tick is a label on the distance axis.
type Tick struct {
	X     float64
	Label string
	First bool // anchor the label to its left edge
	Last  bool // anchor the label to its right edge
}

// GridLine is a horizontal elevation grid line with its label.
type GridLine struct {
	Y     float64
	Label string
}

// StripBar is one bar of the grade strip. Height is positive for climbs
// and negative for descents.
type StripBar struct {
	Class string // "up", "down" or "flat"
	D     string // path data of the bar
}

// Chart is everything the template needs to draw a profile.
type Chart struct {
	Line  string // path data of the elevation line
	Area  string // path data of the closed area under the line
	Grid  []GridLine
	Ticks []Tick
	Strip []StripBar

	// Scale information for the cursor, in SVG user units.
	EleLo, EleHi float64
	Length       float64
}

// New builds the chart for a profile.
func New(p geo.Profile) Chart {
	c := Chart{Length: p.Length}
	if len(p.Points) < 2 || p.Length <= 0 {
		return c
	}

	span := p.MaxEle - p.MinEle
	pad := math.Max(4, span*0.08)
	c.EleLo, c.EleHi = p.MinEle-pad, p.MaxEle+pad

	// Elevation grid.
	step := niceStep((c.EleHi - c.EleLo) / 5)
	first := math.Ceil(c.EleLo/step) * step
	for v := first; v <= c.EleHi+step*1e-9; v += step {
		c.Grid = append(c.Grid, GridLine{Y: c.eleY(v), Label: formatTick(v)})
	}

	// Distance ticks.
	km := p.Length / 1000
	step = niceStep(km / 8)
	if step < 0.1 {
		step = 0.1
	}
	for v := 0.0; v <= km+step*1e-9; v += step {
		label := formatTick(v)
		if v+step > km {
			label += " km"
		}
		c.Ticks = append(c.Ticks, Tick{X: c.distX(v * 1000), Label: label})
	}
	// The outermost labels are anchored inward so they stay inside the chart.
	c.Ticks[0].First = true
	c.Ticks[len(c.Ticks)-1].Last = true

	// Elevation line and area, decimated while keeping every extreme.
	idx := decimate(p.Points, maxLinePoints)
	var line strings.Builder
	line.Grow(len(idx) * 14)
	for i, k := range idx {
		if i > 0 {
			line.WriteByte('L')
		}
		fmt.Fprintf(&line, "%s %s", num(c.distX(p.Points[k].Dist)), num(c.eleY(p.Points[k].Ele)))
	}
	c.Line = "M" + line.String()
	x0 := num(c.distX(p.Points[idx[0]].Dist))
	x1 := num(c.distX(p.Points[idx[len(idx)-1]].Dist))
	c.Area = c.Line + "L" + x1 + " " + num(PlotY1) + "L" + x0 + " " + num(PlotY1) + "Z"

	// Grade strip.
	n := len(p.Points)
	bins := n - 1
	if bins > maxBars {
		bins = maxBars
	}
	for b := 0; b < bins; b++ {
		i0 := b * (n - 1) / bins
		i1 := (b + 1) * (n - 1) / bins
		if i1 <= i0 {
			i1 = i0 + 1
		}
		sum := 0.0
		for i := i0; i < i1; i++ {
			sum += p.Points[i].Grade
		}
		g := sum / float64(i1-i0)
		x := c.distX(p.Points[i0].Dist)
		w := c.distX(p.Points[i1].Dist) - x
		h := math.Min(math.Abs(g)/fullGrade, 1) * StripHalf
		if h < flatGrade*StripHalf {
			h = flatGrade * StripHalf
		}
		cls := "flat"
		if g >= climbGrade {
			cls = "up"
		} else if g <= -climbGrade {
			cls = "down"
			h = -h
		}
		// Bars grow up from the baseline for climbs and down for descents.
		// Edges are rounded before the width is taken so neighbouring bars
		// meet exactly.
		x0, x1 := num(x), num(x+w)
		width, _ := strconv.ParseFloat(x1, 64)
		x0f, _ := strconv.ParseFloat(x0, 64)
		c.Strip = append(c.Strip, StripBar{
			Class: cls,
			D:     "M" + x0 + " " + num(StripMid) + "V" + num(StripMid-h) + "h" + num(width-x0f) + "V" + num(StripMid) + "z",
		})
	}
	return c
}

func (c Chart) distX(dist float64) float64 {
	if c.Length <= 0 {
		return PlotX0
	}
	return PlotX0 + dist/c.Length*(PlotX1-PlotX0)
}

func (c Chart) eleY(ele float64) float64 {
	if c.EleHi <= c.EleLo {
		return (PlotY0 + PlotY1) / 2
	}
	return PlotY0 + (c.EleHi-ele)/(c.EleHi-c.EleLo)*(PlotY1-PlotY0)
}

// decimate returns the indices of at most max points, keeping the first
// point of every bin plus the lowest and highest point of the bin so the
// outline of the profile never changes.
func decimate(pts []geo.Point, max int) []int {
	n := len(pts)
	if n <= max {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	bins := max / 3
	if bins < 1 {
		bins = 1
	}
	out := make([]int, 0, max+3)
	for b := 0; b < bins; b++ {
		i0 := b * n / bins
		i1 := (b + 1) * n / bins
		if i1 <= i0 {
			continue
		}
		lo, hi := i0, i0
		for i := i0 + 1; i < i1; i++ {
			if pts[i].Ele < pts[lo].Ele {
				lo = i
			}
			if pts[i].Ele > pts[hi].Ele {
				hi = i
			}
		}
		// Keep the first, lowest and highest in index order without repeats.
		trio := [3]int{i0, lo, hi}
		sort.Ints(trio[:])
		prev := -1
		for _, i := range trio {
			if i != prev {
				out = append(out, i)
				prev = i
			}
		}
	}
	if out[len(out)-1] != n-1 {
		out = append(out, n-1)
	}
	return out
}

// niceStep rounds raw up to the next of 1, 2, 2.5 or 5 times a power of ten.
func niceStep(raw float64) float64 {
	if raw <= 0 {
		return 1
	}
	exp := math.Floor(math.Log10(raw))
	base := math.Pow(10, exp)
	frac := raw / base
	var nice float64
	switch {
	case frac <= 1:
		nice = 1
	case frac <= 2:
		nice = 2
	case frac <= 2.5:
		nice = 2.5
	case frac <= 5:
		nice = 5
	default:
		nice = 10
	}
	return nice * base
}

func formatTick(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0")
}

func num(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	if strings.HasSuffix(s, ".0") {
		s = s[:len(s)-2]
	}
	if s == "-0" {
		s = "0"
	}
	return s
}
