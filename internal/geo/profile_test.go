package geo

import (
	"errors"
	"math"
	"testing"
)

// metresPerDegreeLon is the length of one degree of longitude at the given
// latitude.
func metresPerDegreeLon(lat float64) float64 {
	return 2 * math.Pi * earthRadius / 360 * math.Cos(lat*math.Pi/180)
}

// lineEast builds a route heading due east from (lat, 0) with the given
// distance and elevation at each point.
func lineEast(lat, length float64, n int, ele func(dist float64) float64) []Coord {
	out := make([]Coord, n+1)
	mPerDeg := metresPerDegreeLon(lat)
	for i := 0; i <= n; i++ {
		d := length * float64(i) / float64(n)
		out[i] = Coord{Lat: lat, Lon: d / mPerDeg, Ele: ele(d)}
	}
	return out
}

func TestHaversine(t *testing.T) {
	// One degree of latitude is about 111.2 km.
	if got := Haversine(0, 0, 1, 0); math.Abs(got-111195) > 50 {
		t.Errorf("1 degree latitude = %.1f m, want about 111195", got)
	}
	if got := Haversine(49.41461, 8.681495, 49.41461, 8.681495); got != 0 {
		t.Errorf("identical points = %v, want 0", got)
	}
	// Quarter of the circumference.
	if got := Haversine(0, 0, 0, 90); math.Abs(got-math.Pi*earthRadius/2) > 1 {
		t.Errorf("quarter meridian = %.1f", got)
	}
}

func TestBuildProfileConstantSlope(t *testing.T) {
	const length, slope = 1000.0, 5.0
	coords := lineEast(49.0, length, 100, func(d float64) float64 { return 100 + d*slope/100 })
	p, err := BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(p.Length-length) > 0.5 {
		t.Errorf("length = %.2f, want %.0f", p.Length, length)
	}
	if got, want := len(p.Points), 51; got != want {
		t.Errorf("points = %d, want %d (20 m step)", got, want)
	}
	if math.Abs(p.Step-20) > 0.01 {
		t.Errorf("step = %.4f, want 20", p.Step)
	}
	if math.Abs(p.Ascent-50) > 0.3 {
		t.Errorf("ascent = %.2f, want 50", p.Ascent)
	}
	if p.Descent > 0.01 {
		t.Errorf("descent = %.2f, want 0", p.Descent)
	}
	for i, pt := range p.Points {
		if math.Abs(pt.Grade-slope) > 0.2 {
			t.Fatalf("grade[%d] = %.3f, want %.1f", i, pt.Grade, slope)
		}
		wantEle := 100 + pt.Dist*slope/100
		if math.Abs(pt.Ele-wantEle) > 0.1 {
			t.Fatalf("ele[%d] = %.3f, want %.3f", i, pt.Ele, wantEle)
		}
	}
	if math.Abs(p.MinEle-100) > 0.1 || math.Abs(p.MaxEle-150) > 0.1 {
		t.Errorf("elevation range = %.2f..%.2f, want 100..150", p.MinEle, p.MaxEle)
	}
	if math.Abs(p.MaxGrade-slope) > 0.2 || math.Abs(p.MinGrade-slope) > 0.2 {
		t.Errorf("grade range = %.2f..%.2f", p.MinGrade, p.MaxGrade)
	}
	first, last := p.Points[0], p.Points[len(p.Points)-1]
	if first.Dist != 0 || math.Abs(last.Dist-p.Length) > 1e-9 {
		t.Errorf("distances must run from 0 to the route length, got %.3f..%.3f", first.Dist, last.Dist)
	}
	if math.Abs(last.Lon-coords[len(coords)-1].Lon) > 1e-9 {
		t.Errorf("last longitude = %.9f, want %.9f", last.Lon, coords[len(coords)-1].Lon)
	}
}

func TestBuildProfileSmoothsNoise(t *testing.T) {
	// Flat road with one metre of alternating elevation noise.
	coords := lineEast(0, 2000, 400, func(d float64) float64 {
		if int(math.Round(d/5))%2 == 0 {
			return 50
		}
		return 51
	})
	p, err := BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(p.MaxGrade) > 0.5 || math.Abs(p.MinGrade) > 0.5 {
		t.Errorf("grade after smoothing = %.2f..%.2f, want near 0", p.MinGrade, p.MaxGrade)
	}
	if p.Ascent > 2 {
		t.Errorf("ascent = %.2f, want the noise to be smoothed away", p.Ascent)
	}
}

func TestBuildProfileLimitsSteps(t *testing.T) {
	// A 15 m wall between two samples 5 m apart is a 300 % grade raw.
	mPerDeg := metresPerDegreeLon(0)
	coords := []Coord{
		{Lat: 0, Lon: 0, Ele: 0},
		{Lat: 0, Lon: 200 / mPerDeg, Ele: 0},
		{Lat: 0, Lon: 205 / mPerDeg, Ele: 15},
		{Lat: 0, Lon: 400 / mPerDeg, Ele: 15},
	}
	p, err := BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxGrade > 16 || p.MinGrade < -1 {
		t.Errorf("grade = %.2f..%.2f, want the wall spread over about 120 m", p.MinGrade, p.MaxGrade)
	}
	if math.Abs(p.Ascent-15) > 0.5 || p.Descent > 0.01 {
		t.Errorf("ascent/descent = %.2f/%.2f, want 15/0 (no overshoot)", p.Ascent, p.Descent)
	}
}

func TestBuildProfileClampsGrade(t *testing.T) {
	// A single 100 m spike must not produce a grade beyond MaxGrade.
	coords := lineEast(0, 1000, 200, func(d float64) float64 {
		if math.Abs(d-500) < 0.01 {
			return 100
		}
		return 0
	})
	p, err := BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxGrade > MaxGrade || p.MinGrade < -MaxGrade {
		t.Errorf("grade = %.2f..%.2f, must stay within ±%.0f", p.MinGrade, p.MaxGrade, MaxGrade)
	}
}

func TestBuildProfileUniformSteps(t *testing.T) {
	coords := lineEast(48.0, 1234.5, 37, func(d float64) float64 { return math.Sin(d/200) * 20 })
	p, err := BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	n := len(p.Points)
	for i := 1; i < n; i++ {
		gap := p.Points[i].Dist - p.Points[i-1].Dist
		if math.Abs(gap-p.Step) > 1e-6 {
			t.Fatalf("gap %d = %.6f, want step %.6f", i, gap, p.Step)
		}
	}
	if math.Abs(p.Points[n-1].Dist-p.Length) > 1e-6 {
		t.Errorf("last point at %.6f, route length %.6f", p.Points[n-1].Dist, p.Length)
	}
}

func TestBuildProfileLongRouteGrowsStep(t *testing.T) {
	const length = 300_000.0
	coords := lineEast(0, length, 3000, func(d float64) float64 { return d / 1000 })
	p, err := BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Points) > MaxPoints+1 {
		t.Errorf("points = %d, want at most %d", len(p.Points), MaxPoints+1)
	}
	if p.Step <= DefaultStep {
		t.Errorf("step = %.2f, want larger than %.0f for a %.0f km route", p.Step, DefaultStep, length/1000)
	}
	if math.Abs(p.Length-length) > 5 {
		t.Errorf("length = %.1f, want %.0f", p.Length, length)
	}
}

func TestBuildProfileRejectsBadInput(t *testing.T) {
	if _, err := BuildProfile(nil); !errors.Is(err, ErrTooFewPoints) {
		t.Errorf("nil input: %v", err)
	}
	if _, err := BuildProfile([]Coord{{Lat: 1, Lon: 1, Ele: 1}}); !errors.Is(err, ErrTooFewPoints) {
		t.Errorf("single point: %v", err)
	}
	dup := []Coord{{Lat: 1, Lon: 1, Ele: 1}, {Lat: 1, Lon: 1, Ele: 2}, {Lat: 1, Lon: 1, Ele: 3}}
	if _, err := BuildProfile(dup); !errors.Is(err, ErrTooFewPoints) {
		t.Errorf("duplicate points: %v", err)
	}
	nan := []Coord{{Lat: 0, Lon: 0, Ele: math.NaN()}, {Lat: 0, Lon: 0.001, Ele: 1}}
	if _, err := BuildProfile(nan); err == nil {
		t.Error("NaN elevation must be rejected")
	}
}

func TestProfileAt(t *testing.T) {
	coords := lineEast(0, 1000, 50, func(d float64) float64 { return d / 10 })
	p, err := BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	mid := p.At(505)
	if math.Abs(mid.Dist-505) > 1e-9 {
		t.Errorf("dist = %.3f", mid.Dist)
	}
	if math.Abs(mid.Ele-50.5) > 0.1 {
		t.Errorf("ele = %.3f, want 50.5", mid.Ele)
	}
	if math.Abs(mid.Grade-10) > 0.2 {
		t.Errorf("grade = %.3f, want 10", mid.Grade)
	}
	if got := p.At(-5); got.Dist != 0 {
		t.Errorf("negative distance must clamp to the start, got %.2f", got.Dist)
	}
	if got := p.At(5000); math.Abs(got.Dist-p.Length) > 1e-9 {
		t.Errorf("distance past the end must clamp to the finish, got %.2f", got.Dist)
	}
	var empty Profile
	if got := empty.At(10); got.Dist != 0 {
		t.Errorf("empty profile must return the zero point")
	}
}

func TestValidateCoord(t *testing.T) {
	if err := ValidateCoord(49.4, 8.6); err != nil {
		t.Errorf("valid coordinate rejected: %v", err)
	}
	for _, c := range [][2]float64{{91, 0}, {-91, 0}, {0, 181}, {0, -181}, {math.NaN(), 0}} {
		if err := ValidateCoord(c[0], c[1]); err == nil {
			t.Errorf("%v accepted", c)
		}
	}
}
