package chart

import (
	"math"
	"strconv"
	"strings"
)

// Geometry for the small history charts, in SVG user units.
const (
	HistWidth  = 720.0
	HistHeight = 200.0
	histX0     = 48.0
	histX1     = 708.0
	histY0     = 16.0
	histY1     = 160.0
)

// HistoryGrid is one labelled horizontal line.
type HistoryGrid struct {
	Y     float64
	Label string
}

// HistoryTick is one x-axis label.
type HistoryTick struct {
	X     float64
	Label string
}

// HistoryBar is one bar; H is zero for a week without rides.
type HistoryBar struct {
	X, Y, W, H float64
	Title      string
}

// HistoryBars is a zero-based bar chart.
type HistoryBars struct {
	Width, Height  float64
	X0, X1, Y0, Y1 float64
	Bars           []HistoryBar
	Grid           []HistoryGrid
	Ticks          []HistoryTick
	HasData        bool
}

// Bars builds a zero-based bar chart. values and labels have the same length.
func Bars(values []float64, labels []string, format func(float64) string) HistoryBars {
	if format == nil {
		format = func(v float64) string { return formatFloat(v, 0) }
	}
	out := HistoryBars{Width: HistWidth, Height: HistHeight, X0: histX0, X1: histX1, Y0: histY0, Y1: histY1}
	if len(values) == 0 {
		return out
	}
	max := 0.0
	for _, v := range values {
		if v > max {
			max = v
		}
	}
	out.HasData = max > 0
	if max <= 0 {
		max = 1
	}
	step := niceStep(max / 3)
	top := math.Ceil(max/step) * step
	if top <= 0 {
		top = step
	}
	for _, f := range []float64{0, 0.5, 1} {
		v := top * f
		out.Grid = append(out.Grid, HistoryGrid{Y: histY(v, top), Label: format(v)})
	}
	slot := (histX1 - histX0) / float64(len(values))
	barW := math.Min(slot*0.68, 32)
	for i, v := range values {
		cx := histX0 + slot*(float64(i)+0.5)
		h := 0.0
		if v > 0 {
			h = v / top * (histY1 - histY0)
		}
		label := labels[i]
		out.Bars = append(out.Bars, HistoryBar{
			X: cx - barW/2, Y: histY1 - h, W: barW, H: h,
			Title: label + ": " + format(v),
		})
	}
	out.Ticks = historyTicks(labels)
	return out
}

// HistoryDot is one plotted point; Has is false for a week with no reading.
type HistoryDot struct {
	X, Y  float64
	Has   bool
	Title string
}

// HistoryLine is a line chart with one point per bucket and gaps for
// missing readings.
type HistoryLine struct {
	Width, Height  float64
	X0, X1, Y0, Y1 float64
	Paths          []string
	Dots           []HistoryDot
	Grid           []HistoryGrid
	Ticks          []HistoryTick
	HasData        bool
}

// Lines builds a line chart over values; nil entries are gaps.
func Lines(values []*float64, labels []string, format func(float64) string) HistoryLine {
	if format == nil {
		format = func(v float64) string { return formatFloat(v, 0) }
	}
	out := HistoryLine{Width: HistWidth, Height: HistHeight, X0: histX0, X1: histX1, Y0: histY0, Y1: histY1}
	if len(values) == 0 {
		return out
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, p := range values {
		if p == nil {
			continue
		}
		if *p < lo {
			lo = *p
		}
		if *p > hi {
			hi = *p
		}
	}
	if math.IsInf(lo, 0) {
		return out
	}
	out.HasData = true
	rawMin := lo
	if hi == lo {
		pad := math.Max(1, hi*0.05)
		lo -= pad
		hi += pad
	} else {
		pad := (hi - lo) * 0.12
		lo -= pad
		hi += pad
	}
	if rawMin >= 0 && lo < 0 {
		lo = 0
	}
	yOf := func(v float64) float64 {
		if hi <= lo {
			return (histY0 + histY1) / 2
		}
		return histY1 - (v-lo)/(hi-lo)*(histY1-histY0)
	}
	for _, f := range []float64{0, 0.5, 1} {
		v := lo + (hi-lo)*f
		out.Grid = append(out.Grid, HistoryGrid{Y: yOf(v), Label: format(v)})
	}
	slot := (histX1 - histX0) / float64(len(values))
	var path strings.Builder
	run := false
	for i, p := range values {
		x := histX0 + slot*(float64(i)+0.5)
		if p == nil {
			if run {
				out.Paths = append(out.Paths, path.String())
				path.Reset()
				run = false
			}
			out.Dots = append(out.Dots, HistoryDot{X: x, Y: histY1, Has: false})
			continue
		}
		y := yOf(*p)
		if run {
			path.WriteByte('L')
		} else {
			path.WriteByte('M')
			run = true
		}
		path.WriteString(num(x))
		path.WriteByte(' ')
		path.WriteString(num(y))
		out.Dots = append(out.Dots, HistoryDot{
			X: x, Y: y, Has: true,
			Title: labels[i] + ": " + format(*p),
		})
	}
	if run && path.Len() > 0 {
		out.Paths = append(out.Paths, path.String())
	}
	out.Ticks = historyTicks(labels)
	return out
}

func histY(v, top float64) float64 {
	if top <= 0 {
		return histY1
	}
	return histY1 - v/top*(histY1-histY0)
}

func historyTicks(labels []string) []HistoryTick {
	n := len(labels)
	if n == 0 {
		return nil
	}
	step := 1
	if n > 12 {
		step = int(math.Ceil(float64(n) / 10.0))
	}
	slot := (histX1 - histX0) / float64(n)
	out := make([]HistoryTick, 0, n/step+1)
	for i := 0; i < n; i++ {
		if i%step != 0 && i != n-1 {
			continue
		}
		out = append(out, HistoryTick{X: histX0 + slot*(float64(i)+0.5), Label: labels[i]})
	}
	return out
}

func formatFloat(v float64, decimals int) string {
	s := strconv.FormatFloat(v, 'f', decimals, 64)
	if decimals > 0 && strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	if s == "-0" {
		s = "0"
	}
	return s
}
