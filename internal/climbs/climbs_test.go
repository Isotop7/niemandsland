package climbs

import (
	"math"
	"testing"

	"niemandsland/internal/geo"
)

// profile builds a profile at a fixed 100 m step. Each entry is the grade of
// one 100 m interval; the last point carries the last interval's grade.
func profile(grades []float64) geo.Profile {
	p := geo.Profile{Step: 100, Points: make([]geo.Point, len(grades)+1)}
	ele := 100.0
	p.Points[0] = geo.Point{Dist: 0, Ele: ele, Grade: grades[0]}
	for i, g := range grades {
		ele += g / 100 * 100
		p.Points[i+1] = geo.Point{Dist: float64(i+1) * 100, Ele: ele, Grade: g}
	}
	p.Length = p.Points[len(p.Points)-1].Dist
	return p
}

func TestDetectSimpleRamp(t *testing.T) {
	// 500 m flat, then 1 km at 5 %.
	grades := []float64{0, 0, 0, 0, 0, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5}
	cs := Detect(profile(grades))
	if len(cs) != 1 {
		t.Fatalf("climbs = %d, want 1: %+v", len(cs), cs)
	}
	c := cs[0]
	if math.Abs(c.Start-500) > 0.01 {
		t.Errorf("start = %.1f, want 500", c.Start)
	}
	if math.Abs(c.Length-1000) > 0.01 {
		t.Errorf("length = %.1f, want 1000", c.Length)
	}
	if math.Abs(c.Ascent-50) > 0.01 {
		t.Errorf("ascent = %.1f, want 50", c.Ascent)
	}
	if math.Abs(c.AvgGrade-5) > 0.01 || math.Abs(c.MaxGrade-5) > 0.01 {
		t.Errorf("grades = avg %.1f max %.1f, want 5", c.AvgGrade, c.MaxGrade)
	}
}

func TestDetectMergesShortDip(t *testing.T) {
	// Climb 5 %, a 100 m flat dip, climb 5 % again: one climb.
	grades := []float64{5, 5, 5, 5, 5, 0, 5, 5, 5, 5, 5}
	cs := Detect(profile(grades))
	if len(cs) != 1 {
		t.Fatalf("climbs = %d, want 1: %+v", len(cs), cs)
	}
	if math.Abs(cs[0].Length-1100) > 0.01 {
		t.Errorf("length = %.1f, want 1100", cs[0].Length)
	}
}

func TestDetectSplitsAtDescent(t *testing.T) {
	// Two climbs separated by a long descent do not merge.
	grades := []float64{5, 5, 5, 5, 5, 5, -5, -5, -5, 5, 5, 5, 5, 5, 5}
	cs := Detect(profile(grades))
	if len(cs) != 2 {
		t.Fatalf("climbs = %d, want 2: %+v", len(cs), cs)
	}
}

func TestDetectIgnoresFlatNoise(t *testing.T) {
	// Rolling 1-1.5 % is below the entry grade; a 300 m steep bump is too short.
	grades := []float64{1, 1.5, 1, 1.5, 1, 1.5, 1, 1.5, 1, 1.5}
	if cs := Detect(profile(grades)); len(cs) != 0 {
		t.Fatalf("flat noise gave climbs: %+v", cs)
	}
	bump := []float64{0, 8, 8, 8, 0, 0}
	if cs := Detect(profile(bump)); len(cs) != 0 {
		t.Fatalf("short bump gave climbs: %+v", cs)
	}
}

func TestDetectSteppedClimb(t *testing.T) {
	// Stepped grades: average comes from ascent over length, max from the steepest point.
	grades := []float64{3, 3, 3, 3, 3, 9, 9, 9, 9, 9}
	cs := Detect(profile(grades))
	if len(cs) != 1 {
		t.Fatalf("climbs = %d, want 1: %+v", len(cs), cs)
	}
	if math.Abs(cs[0].MaxGrade-9) > 0.01 {
		t.Errorf("max grade = %.1f, want 9", cs[0].MaxGrade)
	}
	wantAvg := (5*3 + 5*9) / 10.0
	if math.Abs(cs[0].AvgGrade-wantAvg) > 0.01 {
		t.Errorf("avg grade = %.1f, want %.1f", cs[0].AvgGrade, wantAvg)
	}
}
