package routes

import (
	"math"
	"testing"
	"time"
)

func TestReversedSwapsGeometryAscentAndDescent(t *testing.T) {
	// testRoute climbs 5 % eastwards: ascent 50 m, descent 0.
	r := testRoute(t, "Climb", time.Now())
	rev, err := r.Reversed()
	if err != nil {
		t.Fatal(err)
	}
	if rev.ID == r.ID {
		t.Error("reversed route reused the original ID")
	}
	if rev.Name != "Climb (reverse)" {
		t.Errorf("name = %q", rev.Name)
	}
	if rev.Length < r.Length-1 || rev.Length > r.Length+1 {
		t.Errorf("length = %v, want about %v", rev.Length, r.Length)
	}
	if len(rev.Points) != len(r.Points) {
		t.Fatalf("points = %d, want %d", len(rev.Points), len(r.Points))
	}
	last := len(r.Points) - 1
	if math.Abs(rev.Points[0].Lat-r.Points[last].Lat) > 1e-9 || math.Abs(rev.Points[0].Lon-r.Points[last].Lon) > 1e-9 {
		t.Errorf("first reversed point = %+v, want %+v", rev.Points[0], r.Points[last])
	}
	if math.Abs(rev.Points[last].Lat-r.Points[0].Lat) > 1e-9 || math.Abs(rev.Points[last].Lon-r.Points[0].Lon) > 1e-9 {
		t.Errorf("last reversed point = %+v, want %+v", rev.Points[last], r.Points[0])
	}
	// Ascent and descent swap: the reverse descends where the original climbed.
	if math.Abs(rev.Ascent-r.Descent) > 0.5 || math.Abs(rev.Descent-r.Ascent) > 0.5 {
		t.Errorf("ascent/descent = %.2f/%.2f, want %.2f/%.2f", rev.Ascent, rev.Descent, r.Descent, r.Ascent)
	}
	if rev.Ascent > 0.5 {
		t.Errorf("reversed ascent = %.2f, want about 0", rev.Ascent)
	}
	if rev.Descent < 45 {
		t.Errorf("reversed descent = %.2f, want about 50", rev.Descent)
	}
	// Endpoints swap places.
	if rev.From.Lat != r.To.Lat || rev.To.Lat != r.From.Lat {
		t.Errorf("places = %+v -> %+v, want swapped", rev.From, rev.To)
	}
	// The original is untouched.
	if r.Name != "Climb" || r.Descent != 0 || len(r.Points) != last+1 {
		t.Errorf("original was mutated: %+v", r)
	}
}

func TestReversedNameBounded(t *testing.T) {
	long := ""
	for len(long) < 120 {
		long += "a"
	}
	got := reverseName(long)
	if len([]rune(got)) > 100 {
		t.Errorf("name length = %d, want <= 100", len([]rune(got)))
	}
	if got[len(got)-len(ReverseSuffix):] != ReverseSuffix {
		t.Errorf("name = %q, want reverse suffix", got)
	}
}

func TestReversedRejectsShortRoute(t *testing.T) {
	if _, err := (&Route{Name: "x"}).Reversed(); err == nil {
		t.Error("empty route was reversed")
	}
}
