package chart

import (
	"math"
	"strings"
	"testing"

	"niemandsland/internal/ride"
)

func rideTS(n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = 1765560000000 + int64(i)*1000
	}
	return out
}

func TestRideChartImperialSpeedLane(t *testing.T) {
	tr := ride.Trace{
		TS:    rideTS(2),
		Speed: []float32{10, 10},
	}
	c := NewRideChartWithUnits(tr, "imperial")
	if c.Empty {
		t.Fatal("chart is empty")
	}
	speed := c.Lanes[0]
	if speed.Unit != "mph" {
		t.Errorf("unit = %q, want mph", speed.Unit)
	}
	if speed.LastText != "22.4 mph" {
		t.Errorf("speed last text = %q, want 22.4 mph", speed.LastText)
	}
	metric := NewRideChart(tr)
	if metric.Lanes[0].LastText != "36 km/h" {
		t.Errorf("metric speed last text = %q", metric.Lanes[0].LastText)
	}
}

func TestRideChartBuildsLanesAndBreaksMissingReadings(t *testing.T) {
	tr := ride.Trace{
		TS:      rideTS(3),
		Power:   []int16{200, ride.MissingInt, 220},
		HR:      []int16{140, 142, 145},
		Cadence: []int16{90, 90, 90},
		Speed:   []float32{10, 10, 10},
		Grade:   []float32{-3, 0, 5},
	}
	c := NewRideChart(tr)
	if c.Empty {
		t.Fatal("chart is empty")
	}
	keys := make([]string, len(c.Lanes))
	for i, lane := range c.Lanes {
		keys[i] = lane.Key
	}
	if got := strings.Join(keys, ","); got != "power,hr,cadence,speed,grade" {
		t.Errorf("lanes = %s", got)
	}
	power := c.Lanes[0]
	if strings.Count(power.Path, "M") != 2 {
		t.Errorf("missing reading must split the power path: %q", power.Path)
	}
	if power.LastText != "220 W" {
		t.Errorf("power last text = %q", power.LastText)
	}
	speed := c.Lanes[3]
	if speed.LastText != "36 km/h" {
		t.Errorf("speed last text = %q, want km/h conversion", speed.LastText)
	}
	grade := c.Lanes[4]
	if !(grade.Lo <= 0 && grade.Hi >= 5) {
		t.Errorf("grade domain = %v..%v, want zero included", grade.Lo, grade.Hi)
	}
	if c.Lanes[0].PlotTop <= 0 || c.Lanes[4].PlotBottom >= c.AxisY {
		t.Errorf("lanes leave the chart box: %+v", c.Lanes)
	}
	if len(c.Ticks) < 2 {
		t.Errorf("ticks = %+v", c.Ticks)
	}
	if last := c.Ticks[len(c.Ticks)-1]; math.Abs(last.X-c.PlotX1) > 1e-9 {
		t.Errorf("last tick X = %v, want the axis end %v: %+v", last.X, c.PlotX1, c.Ticks)
	}
}

func TestRideChartDrawsLapRules(t *testing.T) {
	ts := rideTS(10)
	tr := ride.Trace{
		TS:    ts,
		Power: []int16{200, 210, 220, 230, 240, 250, 260, 270, 280, 290},
		Laps:  []int64{ts[3], ts[7]},
	}
	c := NewRideChart(tr)
	if c.Empty {
		t.Fatal("chart is empty")
	}
	if len(c.Laps) != 2 {
		t.Fatalf("laps = %+v, want 2 rules", c.Laps)
	}
	if c.Laps[0].Label != "Lap 1" || c.Laps[1].Label != "Lap 2" {
		t.Errorf("lap labels = %q, %q", c.Laps[0].Label, c.Laps[1].Label)
	}
	if !(c.Laps[0].X > c.PlotX0 && c.Laps[0].X < c.Laps[1].X && c.Laps[1].X < c.PlotX1) {
		t.Errorf("lap positions = %v, %v on plot %v..%v", c.Laps[0].X, c.Laps[1].X, c.PlotX0, c.PlotX1)
	}
	if c.PlotTop != c.Lanes[0].PlotTop || c.PlotBottom != c.Lanes[len(c.Lanes)-1].PlotBottom {
		t.Errorf("lap span = %v..%v, lanes = %v..%v", c.PlotTop, c.PlotBottom,
			c.Lanes[0].PlotTop, c.Lanes[len(c.Lanes)-1].PlotBottom)
	}
	// A mark between two samples lands on the nearest record; no marks draw none.
	between := NewRideChart(ride.Trace{
		TS:    ts,
		Power: tr.Power,
		Laps:  []int64{ts[3] + 400},
	})
	if len(between.Laps) != 1 || between.Laps[0].X != c.Laps[0].X {
		t.Errorf("interpolated lap = %+v, want %v", between.Laps, c.Laps[0].X)
	}
	if none := NewRideChart(ride.Trace{TS: ts, Power: tr.Power}); len(none.Laps) != 0 {
		t.Errorf("laps without marks = %+v", none.Laps)
	}
}

func TestRideChartTimeAxisEndsAtLastTick(t *testing.T) {
	for _, total := range []float64{1, 2, 5, 45 * 60, 3600, 7 * 24 * 3600} {
		xMax := rideNiceTimeMax(total)
		ticks := rideTimeTicks(xMax, 48, 944)
		if len(ticks) < 2 {
			t.Fatalf("total %v: ticks = %+v", total, ticks)
		}
		if math.Abs(ticks[len(ticks)-1].X-944) > 1e-9 {
			t.Errorf("total %v: last tick X = %v, want 944 (xMax %v): %+v", total, ticks[len(ticks)-1].X, xMax, ticks)
		}
	}
}

func TestRideChartOmitsAbsentMetrics(t *testing.T) {
	c := NewRideChart(ride.Trace{TS: rideTS(2), Power: []int16{180, 190}})
	if len(c.Lanes) != 1 || c.Lanes[0].Key != "power" {
		t.Fatalf("lanes = %+v", c.Lanes)
	}
	if c.Lanes[0].LastText != "190 W" {
		t.Errorf("last text = %q", c.Lanes[0].LastText)
	}
}

func TestRideChartHandlesEmptyAndSingleSampleTrace(t *testing.T) {
	empty := NewRideChart(ride.Trace{})
	if !empty.Empty || empty.Height <= 0 {
		t.Errorf("empty chart = %+v", empty)
	}
	one := NewRideChart(ride.Trace{
		TS:    []int64{1765560000000},
		Power: []int16{210},
		HR:    []int16{150},
	})
	if one.Empty {
		t.Fatal("single-sample chart is empty")
	}
	for _, lane := range one.Lanes {
		if !strings.HasPrefix(lane.Path, "M") || math.IsNaN(lane.DotX) || math.IsNaN(lane.DotY) {
			t.Errorf("lane %s has no geometry: %+v", lane.Key, lane)
		}
		if lane.PlotTop >= lane.PlotBottom {
			t.Errorf("lane %s has no height", lane.Key)
		}
	}
}

func TestRideChartDrawsTargetPowerAlongsideActual(t *testing.T) {
	tr := ride.Trace{
		TS:      rideTS(4),
		Power:   []int16{180, 200, 220, 190},
		TargetW: []int16{200, 200, 250, 250},
	}
	c := NewRideChart(tr)
	if c.Empty {
		t.Fatal("chart is empty")
	}
	if len(c.Lanes) != 1 {
		t.Fatalf("lanes = %d, want 1 (power only)", len(c.Lanes))
	}
	power := c.Lanes[0]
	if power.Key != "power" {
		t.Fatalf("lane key = %q, want power", power.Key)
	}
	if !power.HasPath {
		t.Error("power lane has no actual path")
	}
	if !power.HasTarget {
		t.Error("power lane has no target path")
	}
	if power.TargetPath == "" {
		t.Error("target path is empty")
	}
	// Both paths share the same lane geometry.
	if !strings.HasPrefix(power.TargetPath, "M") {
		t.Errorf("target path does not start with M: %q", power.TargetPath)
	}
	// Dot shows actual power, not target.
	if power.DotIsTarget {
		t.Error("dot marked as target when actual power exists")
	}
}

func TestRideChartBreaksTargetPathAtMissingReadings(t *testing.T) {
	tr := ride.Trace{
		TS:      rideTS(5),
		Power:   []int16{180, 200, 220, 190, 210},
		TargetW: []int16{200, ride.MissingInt, 250, ride.MissingInt, 250},
	}
	c := NewRideChart(tr)
	if c.Empty {
		t.Fatal("chart is empty")
	}
	power := c.Lanes[0]
	if !power.HasTarget {
		t.Fatal("power lane has no target path")
	}
	// Two gaps means three separate M segments.
	if got := strings.Count(power.TargetPath, "M"); got != 3 {
		t.Errorf("target path has %d M segments, want 3: %q", got, power.TargetPath)
	}
}

func TestRideChartOmitsTargetWhenNoWorkout(t *testing.T) {
	tr := ride.Trace{
		TS:    rideTS(3),
		Power: []int16{180, 200, 220},
	}
	c := NewRideChart(tr)
	if c.Empty {
		t.Fatal("chart is empty")
	}
	power := c.Lanes[0]
	if power.HasTarget {
		t.Error("ride without targets has a target path")
	}
	if power.TargetPath != "" {
		t.Errorf("target path = %q, want empty", power.TargetPath)
	}
}

func TestRideChartOmitsTargetWhenAllMissing(t *testing.T) {
	tr := ride.Trace{
		TS:      rideTS(3),
		Power:   []int16{180, 200, 220},
		TargetW: []int16{ride.MissingInt, ride.MissingInt, ride.MissingInt},
	}
	c := NewRideChart(tr)
	if c.Empty {
		t.Fatal("chart is empty")
	}
	power := c.Lanes[0]
	if power.HasTarget {
		t.Error("ride with all-missing targets has a target path")
	}
}

func TestRideChartTargetOnlyRide(t *testing.T) {
	// A ride where only targets were recorded (no actual power sensor).
	// The power lane should still appear because targets are present.
	tr := ride.Trace{
		TS:      rideTS(3),
		TargetW: []int16{200, 220, 250},
	}
	c := NewRideChart(tr)
	if c.Empty {
		t.Fatal("chart is empty")
	}
	if len(c.Lanes) != 1 {
		t.Fatalf("lanes = %d, want 1", len(c.Lanes))
	}
	power := c.Lanes[0]
	if power.Key != "power" {
		t.Fatalf("lane key = %q, want power", power.Key)
	}
	if power.HasPath {
		t.Error("target-only ride has an actual power path")
	}
	if !power.HasTarget {
		t.Error("target-only ride has no target path")
	}
	if power.TargetPath == "" {
		t.Error("target-only ride target path is empty")
	}
	if !strings.HasPrefix(power.TargetPath, "M") {
		t.Errorf("target path does not start with M: %q", power.TargetPath)
	}
	// The last-value dot falls back to the target reading.
	if !power.HasDot {
		t.Error("target-only ride has no dot")
	}
	if !power.DotIsTarget {
		t.Error("target-only ride dot is not marked as target")
	}
	if power.LastText != "250 W" {
		t.Errorf("last text = %q, want 250 W (from target)", power.LastText)
	}
}
