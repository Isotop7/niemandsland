package chart

import (
	"fmt"
	"math"
	"strings"

	"niemandsland/internal/ride"
	"niemandsland/internal/units"
)

// Geometry of the saved-ride trace chart, in SVG user units. The layout
// mirrors the live chart: one lane per recorded metric on a shared moving
// time axis, with breaks where the sensor had no reading.
const (
	RideChartWidth = 960.0
	ridePlotX0     = 48.0
	ridePlotX1     = 944.0
	ridePadTop     = 8.0
	rideAxisHeight = 22.0
	rideHeaderH    = 16.0
	rideLaneGap    = 8.0
	rideMinPlot    = 52.0
	rideMinSpan    = 10.0
	ridePauseGap   = 1.5
)

var rideTimeSteps = []float64{
	1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900,
	1800, 3600, 7200, 10800, 14400, 21600, 43200, 86400,
}

// RideTick is one label on the shared time axis.
type RideTick struct {
	X     float64
	Label string
	First bool
	Last  bool
}

// RideLane is one metric lane of the trace chart.
type RideLane struct {
	Key        string
	Label      string
	Unit       string
	Class      string
	Lo, Hi     float64
	HiLabel    string
	LoLabel    string
	Digits     int
	ShowTicks  bool
	HeaderY    float64
	PlotTop    float64
	PlotBottom float64
	HiY, LoY   float64
	Path       string
	HasPath    bool
	// TargetPath is the prescribed workout power drawn as a dashed
	// companion line inside the power lane. Empty when the ride had no
	// workout targets.
	TargetPath string
	HasTarget  bool
	LastText   string
	DotX, DotY float64
	HasDot     bool
	// DotIsTarget is true when the dot shows a target value rather than
	// an actual sensor reading (target-only ride).
	DotIsTarget bool
}

// RideChart is the server-rendered geometry of a saved ride's trace.
type RideChart struct {
	Width, Height  float64
	PlotX0, PlotX1 float64
	PlotTop        float64
	PlotBottom     float64
	AxisY          float64
	TickX          float64
	AxisTickY      float64
	AxisLabelY     float64
	Lanes          []RideLane
	Laps           []RideLap
	Ticks          []RideTick
	Empty          bool
}

// RideLap is one lap boundary rule on the trace chart.
type RideLap struct {
	X     float64
	Label string
}

type rideSeries struct {
	key         string
	label       string
	unit        string
	class       string
	digits      int
	weight      float64
	minSpan     float64
	signed      bool
	includeZero bool
	values      []float64
}

// NewRideChart builds the metric small-multiple trace chart for a stored ride.
func NewRideChart(tr ride.Trace) RideChart {
	return NewRideChartWithUnits(tr, units.Metric)
}

// NewRideChartWithUnits builds the trace chart with the speed lane in the
// rider's display units. The stored trace stays in metres per second.
func NewRideChartWithUnits(tr ride.Trace, mode string) RideChart {
	mode = displayMode(mode)
	c := RideChart{Width: RideChartWidth, PlotX0: ridePlotX0, PlotX1: ridePlotX1}
	n := len(tr.TS)
	if n == 0 {
		c.Empty = true
		c.Height = 120
		return c
	}
	times := rideTimeline(tr.TS)

	// Workout target power shares the power lane. It is drawn as a dashed
	// companion line when the ride recorded targets, and keeps the power
	// lane alive when no actual power sensor was present.
	targetValues := intValues(tr.TargetW, n)
	hasTarget := hasReading(targetValues)

	all := []rideSeries{
		{
			key: "power", label: "Power", unit: "W", class: "is-power", digits: 0,
			weight: 1.5, minSpan: 100, values: intValues(tr.Power, n),
		},
		{
			key: "hr", label: "Heart rate", unit: "bpm", class: "is-hr", digits: 0,
			weight: 1, minSpan: 40, values: intValues(tr.HR, n),
		},
		{
			key: "cadence", label: "Cadence", unit: "rpm", class: "is-cadence", digits: 0,
			weight: 1, minSpan: 40, values: intValues(tr.Cadence, n),
		},
		{
			key: "speed", label: "Speed", unit: units.SpeedUnit(mode), class: "is-speed", digits: 1,
			weight: 1, minSpan: rideMinSpan, values: speedValues(tr.Speed, n, mode),
		},
		{
			key: "grade", label: "Grade", unit: "%", class: "is-grade", digits: 1,
			weight: 1, minSpan: 4, signed: true, includeZero: true, values: floatValues(tr.Grade, n),
		},
	}
	present := make([]rideSeries, 0, len(all))
	weightSum := 0.0
	for _, s := range all {
		readings := hasReading(s.values)
		if s.key == "power" && hasTarget {
			readings = true
		}
		if !readings {
			continue
		}
		present = append(present, s)
		weightSum += s.weight
	}
	if len(present) == 0 {
		c.Empty = true
		c.Height = 120
		return c
	}

	xMax := rideNiceTimeMax(times[n-1])
	lanesN := len(present)
	overhead := ridePadTop + 2 + rideAxisHeight + float64(lanesN)*rideHeaderH + float64(lanesN-1)*rideLaneGap
	plotAvail := math.Max(float64(lanesN)*rideMinPlot, 260)
	c.Height = overhead + plotAvail
	c.AxisY = c.Height - rideAxisHeight
	c.TickX = c.PlotX0 - 5
	c.AxisTickY = c.AxisY + 3
	c.AxisLabelY = c.Height - 4

	top := ridePadTop
	used := 0.0
	bins := int(math.Round(c.PlotX1 - c.PlotX0))
	if bins < 1 {
		bins = 1
	}
	for i, s := range present {
		plotH := math.Round(plotAvail * s.weight / weightSum)
		if i == lanesN-1 {
			plotH = plotAvail - used
		}
		if plotH < 4 {
			plotH = 4
		}
		used += plotH
		plotTop := top + rideHeaderH
		plotBottom := plotTop + plotH
		// The power lane's Y domain must encompass both actual and
		// target power so both lines are visible.
		var lo, hi float64
		if s.key == "power" && hasTarget {
			lo, hi, _ = rideYDomain(s, s.values, targetValues)
		} else {
			lo, hi, _ = rideYDomain(s, s.values)
		}
		lane := RideLane{
			Key: s.key, Label: s.label, Unit: s.unit, Class: s.class,
			Lo: lo, Hi: hi, Digits: s.digits,
			HiLabel:    rideFormatValue(hi, s.digits, false),
			LoLabel:    rideFormatValue(lo, s.digits, false),
			ShowTicks:  plotH >= 26,
			HeaderY:    top + 11,
			PlotTop:    plotTop,
			PlotBottom: plotBottom,
			HiY:        plotTop + 11,
			LoY:        plotBottom,
		}
		lane.Path = rideLanePath(s.values, times, lo, hi, plotTop, plotBottom, xMax, c.PlotX0, c.PlotX1, bins)
		lane.HasPath = lane.Path != ""
		if s.key == "power" && hasTarget {
			lane.TargetPath = rideLanePath(targetValues, times, lo, hi, plotTop, plotBottom, xMax, c.PlotX0, c.PlotX1, bins)
			lane.HasTarget = lane.TargetPath != ""
		}
		// The last-value dot and text come from actual readings first,
		// falling back to targets when no actual sensor data exists.
		lastValues := s.values
		dotIsTarget := false
		if s.key == "power" && !hasReading(s.values) && hasTarget {
			lastValues = targetValues
			dotIsTarget = true
		}
		for q := len(lastValues) - 1; q >= 0; q-- {
			v := lastValues[q]
			if math.IsNaN(v) {
				continue
			}
			lane.LastText = rideFormatValue(v, s.digits, s.signed) + " " + s.unit
			lane.DotX = rideXAt(times[q], xMax, c.PlotX0, c.PlotX1)
			lane.DotY = rideYAt(lo, hi, plotTop, plotBottom, v)
			lane.HasDot = true
			lane.DotIsTarget = dotIsTarget
			break
		}
		c.Lanes = append(c.Lanes, lane)
		top = plotBottom + rideLaneGap
	}
	c.PlotTop = c.Lanes[0].PlotTop
	c.PlotBottom = c.Lanes[len(c.Lanes)-1].PlotBottom
	for i, mark := range tr.Laps {
		idx := rideSampleIndex(tr.TS, mark)
		if idx < 0 {
			continue
		}
		c.Laps = append(c.Laps, RideLap{
			X:     rideXAt(times[idx], xMax, c.PlotX0, c.PlotX1),
			Label: fmt.Sprintf("Lap %d", i+1),
		})
	}
	c.Ticks = rideTimeTicks(xMax, c.PlotX0, c.PlotX1)
	return c
}

// rideSampleIndex returns the index of the sample nearest to a lap mark,
// so a mark between two records (a FIT file stores whole seconds) still
// lands on the timeline.
func rideSampleIndex(ts []int64, mark int64) int {
	if len(ts) == 0 {
		return -1
	}
	lo, hi := 0, len(ts)-1
	for lo < hi {
		mid := (lo + hi) / 2
		if ts[mid] < mark {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo > 0 && mark-ts[lo-1] < ts[lo]-mark {
		return lo - 1
	}
	return lo
}

func intValues(vals []int16, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = math.NaN()
		if i < len(vals) && vals[i] != ride.MissingInt {
			out[i] = float64(vals[i])
		}
	}
	return out
}

func floatValues(vals []float32, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = math.NaN()
		if i < len(vals) && vals[i] != ride.MissingFloat {
			out[i] = float64(vals[i])
		}
	}
	return out
}

func speedValues(vals []float32, n int, mode string) []float64 {
	out := floatValues(vals, n)
	for i := range out {
		if !math.IsNaN(out[i]) {
			out[i] = units.Speed(out[i], mode)
		}
	}
	return out
}

func hasReading(values []float64) bool {
	for _, v := range values {
		if !math.IsNaN(v) {
			return true
		}
	}
	return false
}

func rideTimeline(ts []int64) []float64 {
	out := make([]float64, len(ts))
	t := 0.0
	for i := 1; i < len(ts); i++ {
		dt := float64(ts[i]-ts[i-1]) / 1000
		if dt > ridePauseGap {
			t++
		} else {
			if dt < 0 {
				dt = 0
			}
			t += math.Min(dt, ridePauseGap)
		}
		out[i] = t
	}
	return out
}

func rideNiceTimeMax(total float64) float64 {
	if total <= 0 {
		return 10
	}
	step := rideTimeStep(total)
	return math.Ceil(total/step) * step
}

func rideTimeStep(span float64) float64 {
	raw := math.Max(span, 1) / 3
	for _, candidate := range rideTimeSteps {
		if candidate >= raw {
			return candidate
		}
	}
	return rideTimeSteps[len(rideTimeSteps)-1]
}

func rideTimeTicks(xMax, x0, x1 float64) []RideTick {
	step := rideTimeStep(xMax)
	out := make([]RideTick, 0, 8)
	for t := 0.0; t <= xMax+1e-9; t += step {
		out = append(out, RideTick{X: rideXAt(t, xMax, x0, x1), Label: rideTimeLabel(t)})
	}
	if len(out) == 0 {
		out = append(out, RideTick{X: x0, Label: rideTimeLabel(0)})
	}
	if out[len(out)-1].X < x1-1e-9 {
		out = append(out, RideTick{X: x1, Label: rideTimeLabel(xMax)})
	}
	out[0].First = true
	out[len(out)-1].Last = true
	return out
}

func rideTimeLabel(seconds float64) string {
	total := int(math.Round(math.Max(0, seconds)))
	h := total / 3600
	m := (total % 3600) / 60
	sec := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%d:%02d", m, sec)
}

func rideYDomain(s rideSeries, allValues ...[]float64) (lo, hi, step float64) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, values := range allValues {
		for _, v := range values {
			if math.IsNaN(v) {
				continue
			}
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	if math.IsInf(lo, 0) {
		return 0, 1, 1
	}
	if s.includeZero {
		lo = math.Min(lo, 0)
		hi = math.Max(hi, 0)
	}
	if hi == lo {
		span := s.minSpan
		if span <= 0 {
			span = 1
		}
		lo -= span / 2
		hi += span / 2
	} else {
		pad := (hi - lo) * 0.08
		lo -= pad
		hi += pad
	}
	if s.includeZero {
		lo = math.Min(lo, 0)
		hi = math.Max(hi, 0)
	}
	step = niceStep((hi - lo) / 3)
	lo = math.Floor(lo/step) * step
	hi = math.Ceil(hi/step) * step
	if hi <= lo {
		hi = lo + step
	}
	return lo, hi, step
}

type ridePoint struct {
	t, v float64
}

func rideLanePath(values, times []float64, lo, hi, plotTop, plotBottom, xMax, x0, x1 float64, bins int) string {
	var path strings.Builder
	for i := 0; i < len(values); {
		if math.IsNaN(values[i]) {
			i++
			continue
		}
		start := i
		for i < len(values) && !math.IsNaN(values[i]) {
			i++
		}
		points := make([]ridePoint, i-start)
		for k := range points {
			points[k] = ridePoint{t: times[start+k], v: values[start+k]}
		}
		for k, p := range rideDecimate(points, bins, xMax) {
			if k == 0 {
				path.WriteByte('M')
			} else {
				path.WriteByte('L')
			}
			path.WriteString(num(rideXAt(p.t, xMax, x0, x1)))
			path.WriteByte(' ')
			path.WriteString(num(rideYAt(lo, hi, plotTop, plotBottom, p.v)))
		}
	}
	return path.String()
}

// rideDecimate keeps the first, lowest, highest and last point of every
// horizontal pixel bucket, so spikes and endpoints survive a long ride.
func rideDecimate(points []ridePoint, bins int, xMax float64) []ridePoint {
	if len(points) == 0 {
		return nil
	}
	if bins < 1 {
		bins = 1
	}
	bucket := func(t float64) int {
		if xMax <= 0 {
			return 0
		}
		b := int(math.Floor(t / xMax * float64(bins)))
		if b < 0 {
			return 0
		}
		if b >= bins {
			return bins - 1
		}
		return b
	}
	out := make([]ridePoint, 0, len(points))
	for i := 0; i < len(points); {
		b := bucket(points[i].t)
		j := i
		for j+1 < len(points) && bucket(points[j+1].t) == b {
			j++
		}
		if j == i {
			out = append(out, points[i])
		} else {
			minI, maxI := i, i
			for k := i + 1; k <= j; k++ {
				if points[k].v < points[minI].v {
					minI = k
				}
				if points[k].v > points[maxI].v {
					maxI = k
				}
			}
			picks := []int{i, minI, maxI, j}
			// Four indices are cheap to order; sort without pulling in sort.
			for a := 1; a < len(picks); a++ {
				for c := a; c > 0 && picks[c] < picks[c-1]; c-- {
					picks[c], picks[c-1] = picks[c-1], picks[c]
				}
			}
			prev := -1
			for _, k := range picks {
				if k != prev {
					out = append(out, points[k])
					prev = k
				}
			}
		}
		i = j + 1
	}
	return out
}

func rideXAt(t, xMax, x0, x1 float64) float64 {
	if xMax <= 0 {
		return x0
	}
	frac := t / xMax
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}
	return x0 + frac*(x1-x0)
}

func rideYAt(lo, hi, plotTop, plotBottom, v float64) float64 {
	if hi <= lo {
		return (plotTop + plotBottom) / 2
	}
	return plotBottom - (v-lo)/(hi-lo)*(plotBottom-plotTop)
}

func rideFormatValue(v float64, digits int, signed bool) string {
	text := formatFloat(v, digits)
	if signed && v > 0 {
		text = "+" + text
	}
	return text
}
