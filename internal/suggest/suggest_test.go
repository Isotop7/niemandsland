package suggest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"niemandsland/internal/geo"
	"niemandsland/internal/routes"
)

// profileWith builds a profile whose points carry the given grades. The
// climb is derived from the grades so the level rules can be exercised
// without a route builder.
func profileWith(lengthM float64, grades []float64) geo.Profile {
	n := len(grades)
	step := lengthM / float64(n-1)
	p := geo.Profile{Length: lengthM, Step: step, Points: make([]geo.Point, n)}
	for i, g := range grades {
		p.Points[i] = geo.Point{Dist: float64(i) * step, Grade: g}
		if i > 0 {
			d := g / 100 * step
			if d > 0 {
				p.Ascent += d
			} else {
				p.Descent -= d
			}
		}
	}
	return p
}

// flatGrades returns n grades of g.
func flatGrades(n int, g float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = g
	}
	return out
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		p    geo.Profile
		want Level
	}{
		{"flat", profileWith(10000, flatGrades(101, 0.2)), Easy},
		{"rolling", profileWith(10000, flatGrades(101, 0.5)), Easy},
		{"moderate climb", profileWith(10000, flatGrades(101, 1.5)), Moderate},
		{"hard climb", profileWith(10000, flatGrades(101, 3.0)), Hard},
		{"hard by steep share", profileWith(10000, append(flatGrades(81, 0.5), flatGrades(20, 8)...)), Hard},
		{"steep share keeps easy out", profileWith(10000, append(flatGrades(91, 0.5), flatGrades(10, 8)...)), Moderate},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classify(tc.p)
			if got != tc.want {
				perKM := 0.0
				if tc.p.Length > 0 {
					perKM = tc.p.Ascent / (tc.p.Length / 1000)
				}
				t.Errorf("classify = %d, want %d (ascent %.0f m/km, steep share %.2f)",
					got, tc.want, perKM, steepShare(tc.p))
			}
		})
	}
}

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]Level{"easy": Easy, "moderate": Moderate, "hard": Hard, "": Moderate, "bogus": Moderate} {
		if got := ParseLevel(in); got != want {
			t.Errorf("ParseLevel(%q) = %d, want %d", in, got, want)
		}
	}
}

// routeAt builds a route whose points follow a line east from lat/lon.
func routeAt(lat, lon, lengthM float64, p geo.Profile) *routes.Route {
	n := 101
	p.Length = lengthM
	p.Step = lengthM / float64(n-1)
	p.Points = make([]geo.Point, n)
	for i := 0; i < n; i++ {
		p.Points[i] = geo.Point{
			Lat:   lat,
			Lon:   lon + float64(i)*0.001,
			Ele:   100,
			Dist:  float64(i) * p.Step,
			Grade: 1,
		}
	}
	return routes.New("Start loop", "trekking", geo.Place{Label: "Start", Lat: lat, Lon: lon},
		geo.Place{Label: "Start", Lat: lat, Lon: lon}, nil, p)
}

func candidateAt(lat, lon, lengthM, ascentPerKM float64, level Level) Candidate {
	p := geo.Profile{Length: lengthM, Ascent: ascentPerKM * lengthM / 1000}
	return Candidate{Route: routeAt(lat, lon, lengthM, p), Level: level, AscentPerKM: ascentPerKM}
}

func TestRankPrefersRequestedLevelThenDeduplicates(t *testing.T) {
	candidates := []Candidate{
		candidateAt(49.0, 8.0, 20000, 40, Hard),
		candidateAt(49.5, 8.5, 20000, 9, Easy),
		candidateAt(49.6, 8.6, 20000, 15, Moderate),
		// A second loop on the same roads as the moderate one.
		candidateAt(49.6, 8.6, 20000, 16, Moderate),
		candidateAt(49.7, 8.7, 20000, 14, Moderate),
	}
	got := rank(candidates, Moderate, 20000, 49.6)
	if len(got) != 3 {
		t.Fatalf("kept %d candidates, want 3", len(got))
	}
	if got[0].AscentPerKM != 15 {
		t.Errorf("first candidate = %.1f m/km, want the moderate 15", got[0].AscentPerKM)
	}
	if got[1].AscentPerKM != 14 {
		t.Errorf("second candidate = %.1f m/km, want the other moderate 14", got[1].AscentPerKM)
	}
	if got[2].AscentPerKM != 9 {
		t.Errorf("third candidate = %.1f m/km, want the easy 9", got[2].AscentPerKM)
	}
	for i := 1; i < len(got); i++ {
		for j := 0; j < i; j++ {
			if overlapShare(got[i].Route, got[j].Route, 49.6) > OverlapLimit {
				t.Errorf("candidates %d and %d share roads", j, i)
			}
		}
	}
}

func TestOverlapShare(t *testing.T) {
	a := routeAt(49.0, 8.0, 10000, geo.Profile{})
	b := routeAt(49.0, 8.0, 10000, geo.Profile{})
	c := routeAt(49.0, 8.5, 10000, geo.Profile{})
	if got := overlapShare(a, b, 49.0); got < 0.99 {
		t.Errorf("identical routes share %.2f", got)
	}
	if got := overlapShare(a, c, 49.0); got > 0.01 {
		t.Errorf("separate routes share %.2f", got)
	}
}

// loopJSON builds a GeoJSON loop of lengthM metres with an even climb.
func loopJSON(lengthM, ascentM float64) string {
	const n = 100
	var b strings.Builder
	b.WriteString(`{"type":"FeatureCollection","features":[{"type":"Feature","geometry":{"type":"LineString","coordinates":[`)
	// One degree of longitude at 49 degrees latitude is about 73 km. The
	// line runs out for half the length and back, so the loop is lengthM.
	perDegLon := 73000.0
	dLon := lengthM / 2 / perDegLon / n
	lat := 49.40
	lon := 8.67
	for i := 0; i <= n*2; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		d := math.Min(float64(i), float64(2*n-i)) / float64(n)
		ele := 100 + ascentM*d
		step := dLon
		if i > n {
			step = -dLon
		}
		lon += step
		fmt.Fprintf(&b, "[%.7f,%.7f,%.2f]", lon, lat, ele)
	}
	fmt.Fprintf(&b, `]},"properties":{"track-length":"%.0f","filtered ascend":"%.0f","total-time":"3600"}}]}`,
		lengthM, ascentM)
	return b.String()
}

func TestGenerateBuildsAndRanks(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if !strings.Contains(r.URL.RawQuery, "engineMode=4") {
			t.Errorf("loop request lacks engineMode: %s", r.URL.RawQuery)
		}
		if !strings.Contains(r.URL.RawQuery, "roundTripPoints=5") {
			t.Errorf("loop request lacks the point count: %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(loopJSON(10000, 150)))
	}))
	defer srv.Close()

	br := &geo.BRouter{BaseURL: srv.URL, AllowPrivate: true}
	got, err := Generate(context.Background(), br, Options{
		Start:        geo.Place{Label: "Start", Lat: 49.4, Lon: 8.67},
		Profile:      "trekking",
		LengthM:      10000,
		Level:        Moderate,
		Name:         "Start loop",
		StartBearing: 0,
		Calls:        4,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Every fake loop is the same roads, so dedupe leaves one candidate.
	if len(got) != 1 {
		t.Fatalf("candidates = %d, want 1 after dedupe", len(got))
	}
	c := got[0]
	if c.Route == nil || c.Route.Name != "Start loop" {
		t.Fatalf("candidate route = %+v", c.Route)
	}
	if c.Route.Length < 9000 || c.Route.Length > 11000 {
		t.Errorf("loop length = %.0f", c.Route.Length)
	}
	if c.Level != Moderate {
		t.Errorf("level = %d, want Moderate (%.0f m/km)", c.Level, c.AscentPerKM)
	}
	if hits == 0 {
		t.Error("BRouter was not called")
	}
}

func TestGenerateSkipsFailedCalls(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits == 1 {
			http.Error(w, "no track found", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(loopJSON(10000, 100)))
	}))
	defer srv.Close()

	br := &geo.BRouter{BaseURL: srv.URL, AllowPrivate: true}
	got, err := Generate(context.Background(), br, Options{
		Start:   geo.Place{Label: "Start", Lat: 49.4, Lon: 8.67},
		Profile: "trekking", LengthM: 10000, Level: Easy, Name: "Start loop", Calls: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("candidates = %d, want 1", len(got))
	}
}

func TestGenerateReportsAnUnreachableRouter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	br := &geo.BRouter{BaseURL: url, AllowPrivate: true}
	if _, err := Generate(context.Background(), br, Options{
		Start:   geo.Place{Lat: 49.4, Lon: 8.67},
		Profile: "trekking", LengthM: 10000, Calls: 1,
	}); err == nil {
		t.Fatal("want an error when no call succeeds")
	}
}

func TestGenerateRejectsLengthsOutsideTheBand(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// A 5 km loop for a 20 km request is outside the 0.5–2 band.
		_, _ = w.Write([]byte(loopJSON(5000, 50)))
	}))
	defer srv.Close()
	br := &geo.BRouter{BaseURL: srv.URL, AllowPrivate: true}
	got, err := Generate(context.Background(), br, Options{
		Start:   geo.Place{Lat: 49.4, Lon: 8.67},
		Profile: "trekking", LengthM: 20000, Calls: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("candidates = %d, want none", len(got))
	}
}

func TestGenerateNeedsARouter(t *testing.T) {
	if _, err := Generate(context.Background(), nil, Options{}); !errors.Is(err, ErrNoRouter) {
		t.Fatalf("err = %v, want ErrNoRouter", err)
	}
}

func TestStoreExpiresAndCaps(t *testing.T) {
	now := time.Unix(1000, 0)
	s := NewStore(2, time.Minute)
	s.now = func() time.Time { return now }

	t1 := s.Put(&Set{})
	t2 := s.Put(&Set{})
	if t1 == t2 || t1 == "" {
		t.Fatalf("tokens %q and %q", t1, t2)
	}
	if _, ok := s.Get(t1); !ok {
		t.Error("first set missing")
	}
	// A third set drops the oldest.
	t3 := s.Put(&Set{})
	if _, ok := s.Get(t1); ok {
		t.Error("oldest set was not dropped")
	}
	if _, ok := s.Get(t2); !ok {
		t.Error("second set missing")
	}
	if _, ok := s.Get(t3); !ok {
		t.Error("third set missing")
	}
	// Expiry is measured from the insert time.
	now = now.Add(2 * time.Minute)
	if _, ok := s.Get(t3); ok {
		t.Error("expired set was returned")
	}
	if _, ok := s.Get("nope"); ok {
		t.Error("unknown token was returned")
	}
}
