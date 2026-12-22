// Package chart turns an elevation profile into the geometry of an SVG
// chart. The markup itself lives in the templates.
package chart

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"niemandsland/internal/climbs"
	"niemandsland/internal/geo"
	"niemandsland/internal/units"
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

// Segment is one stretch of the elevation line with a single class, so
// climbs and descents can be coloured. A descent fills downwards to the
// baseline like the strip below it.
type Segment struct {
	Class string // "up", "down" or "flat"
	Line  string // path data of the stretch of line
	Area  string // path data of its closed area under the line
}

// ClimbBand marks one detected climb on the chart.
type ClimbBand struct {
	Index int
	X, W  float64
}

// Chart is everything the template needs to draw a profile.
type Chart struct {
	Segments []Segment // the elevation line, split by class
	Grid     []GridLine
	Ticks    []Tick
	Strip    []StripBar
	Bands    []ClimbBand // climb shading, drawn behind the line

	// Scale information for the cursor, in SVG user units.
	EleLo, EleHi float64
	Length       float64
}

// SetClimbs adds climb bands using the chart's own distance scale.
func (c *Chart) SetClimbs(list []climbs.Climb) {
	c.Bands = nil
	if c.Length <= 0 {
		return
	}
	for i, cl := range list {
		x0 := c.distX(cl.Start)
		x1 := c.distX(cl.Start + cl.Length)
		if x0 < PlotX0 {
			x0 = PlotX0
		}
		if x1 > PlotX1 {
			x1 = PlotX1
		}
		if x1 > x0 {
			c.Bands = append(c.Bands, ClimbBand{Index: i + 1, X: x0, W: x1 - x0})
		}
	}
}

// New builds the metric chart for a profile.
func New(p geo.Profile) Chart {
	return NewWithUnits(p, units.Metric)
}

// NewWithUnits builds the chart for a profile with the grid and distance
// ticks labelled in the rider's display units. The profile itself stays
// metric, so the geometry is identical for both unit systems.
func NewWithUnits(p geo.Profile, mode string) Chart {
	c := Chart{Length: p.Length}
	if len(p.Points) < 2 || p.Length <= 0 {
		return c
	}
	mode = displayMode(mode)

	span := p.MaxEle - p.MinEle
	pad := math.Max(4, span*0.08)
	c.EleLo, c.EleHi = p.MinEle-pad, p.MaxEle+pad

	// Elevation grid: steps are chosen in the display unit so the lines sit
	// on round numbers (250 m or 500 ft), then mapped back to metres for Y.
	eleLo, eleHi := units.Elevation(c.EleLo, mode), units.Elevation(c.EleHi, mode)
	step := niceStep((eleHi - eleLo) / 5)
	first := math.Ceil(eleLo/step) * step
	for v := first; v <= eleHi+step*1e-9; v += step {
		c.Grid = append(c.Grid, GridLine{Y: c.eleY(fromDisplayElevation(v, mode)), Label: formatTick(v)})
	}

	// Distance ticks, likewise chosen in kilometres or miles.
	dist := units.Distance(p.Length, mode)
	step = niceStep(dist / 8)
	if step < 0.1 {
		step = 0.1
	}
	for v := 0.0; v <= dist+step*1e-9; v += step {
		label := formatTick(v)
		if v+step > dist {
			label += " " + units.DistanceUnit(mode)
		}
		c.Ticks = append(c.Ticks, Tick{X: c.distX(v * distanceMetres(mode)), Label: label})
	}
	// The outermost labels are anchored inward so they stay inside the chart.
	c.Ticks[0].First = true
	c.Ticks[len(c.Ticks)-1].Last = true

	// Elevation line and area, decimated while keeping every extreme, and
	// split where the grade crosses between climb, flat and descent.
	idx := decimate(p.Points, maxLinePoints)
	c.Segments = c.segments(p.Points, idx)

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

// minRunPx is the narrowest class run worth its own line colour. A run
// thinner than this would draw a hairline stripe through the chart.
const minRunPx = 3.0

// segments groups the decimated line into runs of the same class. Every run
// starts where the one before it ended, so the line stays continuous.
func (c Chart) segments(pts []geo.Point, idx []int) []Segment {
	if len(idx) < 2 {
		return nil
	}
	minRunDist := 0.0
	if c.Length > 0 {
		minRunDist = minRunPx / (PlotX1 - PlotX0) * c.Length
	}
	var out []Segment
	start := 0
	class := ""
	for q := 0; q < len(idx)-1; q++ {
		a, b := idx[q], idx[q+1]
		g := (pts[a].Grade + pts[b].Grade) / 2
		next := "flat"
		switch {
		case g >= climbGrade:
			next = "up"
		case g <= -climbGrade:
			next = "down"
		}
		if q == 0 {
			class = next
			continue
		}
		if next != class {
			// A class that lasts less than a few pixels is folded into the
			// run it sits in, rather than drawn as a stripe.
			if pts[idx[q+1]].Dist-pts[idx[start]].Dist < minRunDist {
				continue
			}
			out = append(out, c.segment(pts, idx[start:q+1], class))
			start, class = q, next
		}
	}
	return append(out, c.segment(pts, idx[start:], class))
}

// segment draws the line and area over the decimated points from idx[0] to
// the last one.
func (c Chart) segment(pts []geo.Point, idx []int, class string) Segment {
	var line strings.Builder
	line.Grow(len(idx) * 14)
	for i, k := range idx {
		if i > 0 {
			line.WriteByte('L')
		}
		line.WriteString(num(c.distX(pts[k].Dist)))
		line.WriteByte(' ')
		line.WriteString(num(c.eleY(pts[k].Ele)))
	}
	d := "M" + line.String()
	x0 := num(c.distX(pts[idx[0]].Dist))
	x1 := num(c.distX(pts[idx[len(idx)-1]].Dist))
	area := d + "L" + x1 + " " + num(PlotY1) + "L" + x0 + " " + num(PlotY1) + "Z"
	return Segment{Class: class, Line: d, Area: area}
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

func displayMode(mode string) string {
	if mode == units.Imperial {
		return units.Imperial
	}
	return units.Metric
}

// distanceMetres is the length of one display distance unit: a kilometre or
// a mile.
func distanceMetres(mode string) float64 {
	if displayMode(mode) == units.Imperial {
		return units.MetresPerMile
	}
	return 1000
}

// fromDisplayElevation converts a display elevation (m or ft) back to metres.
func fromDisplayElevation(v float64, mode string) float64 {
	if displayMode(mode) == units.Imperial {
		return v * units.MetresPerFoot
	}
	return v
}

func num(v float64) string {
	s := strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
	if s == "-0" {
		s = "0"
	}
	return s
}
