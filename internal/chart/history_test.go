package chart

import "testing"

func TestHistoryBars(t *testing.T) {
	b := Bars([]float64{0, 30, 60}, []string{"a", "b", "c"}, nil)
	if !b.HasData || len(b.Bars) != 3 {
		t.Fatalf("bars = %+v", b)
	}
	if b.Bars[0].H != 0 {
		t.Errorf("empty week bar height = %v, want 0", b.Bars[0].H)
	}
	if !(b.Bars[2].H > b.Bars[1].H) {
		t.Errorf("bar heights not ordered: %v, %v", b.Bars[1].H, b.Bars[2].H)
	}
	if b.Bars[2].Y+b.Bars[2].H > b.Y1+0.001 {
		t.Errorf("bar extends below the baseline: %+v", b.Bars[2])
	}
	if len(b.Grid) != 3 || len(b.Ticks) != 3 {
		t.Errorf("grid=%d ticks=%d", len(b.Grid), len(b.Ticks))
	}
	if empty := Bars([]float64{0, 0}, []string{"a", "b"}, nil); empty.HasData {
		t.Errorf("all-zero chart claims data")
	}
}

func TestHistoryLinesGaps(t *testing.T) {
	a, b := 200.0, 220.0
	l := Lines([]*float64{&a, nil, &b}, []string{"a", "b", "c"}, nil)
	if !l.HasData || len(l.Paths) != 2 {
		t.Fatalf("paths = %d, want 2 with a gap: %+v", len(l.Paths), l)
	}
	has := 0
	for _, d := range l.Dots {
		if d.Has {
			has++
		}
	}
	if has != 2 {
		t.Errorf("dots = %d, want 2", has)
	}
	if none := Lines([]*float64{nil, nil}, []string{"a", "b"}, nil); none.HasData {
		t.Errorf("all-gap chart claims data")
	}
}
