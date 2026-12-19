package routes

import (
	"math"
	"testing"
	"time"

	"niemandsland/internal/geo"
)

func TestReversedSwapsGeometryAscentAndDescent(t *testing.T) {
	// testRoute climbs 5 % eastwards: ascent 50 m, descent 0.
	r := testRoute(t, "Climb", time.Now())
	r.Via = []geo.Place{{Label: "Middle", Lat: 49.405, Lon: 8.65}}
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
	if rev.Length != r.Length || rev.Step != r.Step {
		t.Errorf("length/step = %v/%v, want %v/%v", rev.Length, rev.Step, r.Length, r.Step)
	}
	if len(rev.Points) != len(r.Points) {
		t.Fatalf("points = %d, want %d", len(rev.Points), len(r.Points))
	}
	last := len(r.Points) - 1
	if rev.Points[0].Lat != r.Points[last].Lat || rev.Points[0].Lon != r.Points[last].Lon {
		t.Errorf("first reversed point = %+v, want %+v", rev.Points[0], r.Points[last])
	}
	if rev.Points[last].Lat != r.Points[0].Lat || rev.Points[last].Lon != r.Points[0].Lon {
		t.Errorf("last reversed point = %+v, want %+v", rev.Points[last], r.Points[0])
	}
	// The elevation profile is flipped exactly, not rebuilt: the reversed
	// point i matches the original point last-i, and the grades are negated.
	for i := 0; i <= last; i++ {
		if math.Abs(rev.Points[i].Ele-r.Points[last-i].Ele) > 1e-9 {
			t.Fatalf("point %d ele = %v, want %v", i, rev.Points[i].Ele, r.Points[last-i].Ele)
		}
		if math.Abs(rev.Points[i].Grade+r.Points[last-i].Grade) > 1e-9 {
			t.Fatalf("point %d grade = %v, want %v", i, rev.Points[i].Grade, -r.Points[last-i].Grade)
		}
	}
	// Ascent and descent swap exactly.
	if rev.Ascent != r.Descent || rev.Descent != r.Ascent {
		t.Errorf("ascent/descent = %.4f/%.4f, want %.4f/%.4f", rev.Ascent, rev.Descent, r.Descent, r.Ascent)
	}
	if rev.MaxGrade != -r.MinGrade || rev.MinGrade != -r.MaxGrade {
		t.Errorf("grade range = %.4f..%.4f, want %.4f..%.4f", rev.MinGrade, rev.MaxGrade, -r.MaxGrade, -r.MinGrade)
	}
	// Endpoints and via swap places.
	if rev.From != r.To || rev.To != r.From {
		t.Errorf("places = %+v -> %+v, want swapped", rev.From, rev.To)
	}
	if len(rev.Via) != 1 || rev.Via[0].Label != "Middle" {
		t.Errorf("via = %+v, want the single waypoint", rev.Via)
	}
	// The original is untouched.
	if r.Name != "Climb" || r.Descent != 0 || len(r.Points) != last+1 || len(r.Via) != 1 {
		t.Errorf("original was mutated: %+v", r)
	}
}

func TestReversedKeepsSmoothedFigures(t *testing.T) {
	// A noisy profile: rebuilding it from the smoothed points would flatten
	// the climbs, so the reverse must keep the original figures swapped.
	lat := 49.4
	mPerDegLon := 2 * math.Pi * 6371008.8 / 360 * math.Cos(lat*math.Pi/180)
	coords := make([]geo.Coord, 0, 301)
	ele := 100.0
	for i := 0; i <= 300; i++ {
		ele += 0.4
		if i%3 == 0 {
			ele -= 0.6
		}
		d := float64(i) * 20
		coords = append(coords, geo.Coord{Lat: lat, Lon: 8.6 + d/mPerDegLon, Ele: ele})
	}
	p, err := geo.BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	r := New("Noisy", "trekking", geo.Place{Label: "Start", Lat: 49.4, Lon: 8.6},
		geo.Place{Label: "Finish", Lat: 49.4, Lon: 8.7}, nil, p)
	rev, err := r.Reversed()
	if err != nil {
		t.Fatal(err)
	}
	if rev.Ascent != r.Descent || rev.Descent != r.Ascent {
		t.Errorf("ascent/descent = %.2f/%.2f, want %.2f/%.2f", rev.Ascent, rev.Descent, r.Descent, r.Ascent)
	}
	if rev.MinEle != r.MinEle || rev.MaxEle != r.MaxEle {
		t.Errorf("elevation range = %.2f..%.2f, want %.2f..%.2f", rev.MinEle, rev.MaxEle, r.MinEle, r.MaxEle)
	}
	// Reversing twice returns to the original shape.
	back, err := rev.Reversed()
	if err != nil {
		t.Fatal(err)
	}
	if back.Name != "Noisy (reverse) (reverse)" {
		t.Errorf("double reverse name = %q", back.Name)
	}
	if math.Abs(back.Ascent-r.Ascent) > 1e-9 || math.Abs(back.Descent-r.Descent) > 1e-9 {
		t.Errorf("double reverse ascent/descent = %.2f/%.2f, want %.2f/%.2f", back.Ascent, back.Descent, r.Ascent, r.Descent)
	}
	for i := range r.Points {
		if math.Abs(back.Points[i].Lat-r.Points[i].Lat) > 1e-9 || math.Abs(back.Points[i].Ele-r.Points[i].Ele) > 1e-9 {
			t.Fatalf("point %d = %+v, want %+v", i, back.Points[i], r.Points[i])
		}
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
	if _, err := (*Route)(nil).Reversed(); err == nil {
		t.Error("nil route was reversed")
	}
}
