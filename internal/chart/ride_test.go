package chart

import (
	"math"
	"strings"
	"testing"

	"niemandsland/internal/ride"
)

func ip(v int) *int         { return &v }
func fp(v float64) *float64 { return &v }
func rideTS(n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = 1765560000000 + int64(i)*1000
	}
	return out
}

func TestRideChartBuildsLanesAndBreaksMissingReadings(t *testing.T) {
	tr := ride.Trace{
		TS:      rideTS(3),
		Power:   []*int{ip(200), nil, ip(220)},
		HR:      []*int{ip(140), ip(142), ip(145)},
		Cadence: []*int{ip(90), ip(90), ip(90)},
		Speed:   []*float64{fp(10), fp(10), fp(10)},
		Grade:   []*float64{fp(-3), fp(0), fp(5)},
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
}

func TestRideChartOmitsAbsentMetrics(t *testing.T) {
	c := NewRideChart(ride.Trace{TS: rideTS(2), Power: []*int{ip(180), ip(190)}})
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
		Power: []*int{ip(210)},
		HR:    []*int{ip(150)},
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
