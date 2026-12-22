package routes

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
)

func testRoute(t *testing.T, name string, created time.Time) *Route {
	t.Helper()
	// One kilometre due east at 49.4° N, climbing 5 %.
	const lat = 49.4
	mPerDegLon := 2 * math.Pi * 6371008.8 / 360 * math.Cos(lat*math.Pi/180)
	coords := make([]geo.Coord, 0, 51)
	for i := 0; i <= 50; i++ {
		d := float64(i) * 20
		coords = append(coords, geo.Coord{Lat: lat, Lon: 8.6 + d/mPerDegLon, Ele: 100 + d*0.05})
	}
	p, err := geo.BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	r := New(name, "trekking", geo.Place{Label: "Hbf, Heidelberg", Lat: 49.4, Lon: 8.6},
		geo.Place{Label: "Königstuhl, Heidelberg", Lat: 49.41, Lon: 8.7}, nil, p)
	r.CreatedAt = created
	return r
}

func TestNewAndGeoProfile(t *testing.T) {
	r := testRoute(t, "Hbf → Königstuhl", time.Now())
	if !ValidID(r.ID) {
		t.Errorf("ID = %q", r.ID)
	}
	if len(r.Points) != 51 {
		t.Fatalf("points = %d", len(r.Points))
	}
	p := r.GeoProfile()
	if math.Abs(p.Length-r.Length) > 1e-9 || math.Abs(p.Step-r.Step) > 1e-12 {
		t.Errorf("length/step = %v/%v, want %v/%v", p.Length, p.Step, r.Length, r.Step)
	}
	for i, pt := range p.Points {
		want := float64(i) * r.Step
		if i == len(p.Points)-1 {
			want = r.Length
		}
		if math.Abs(pt.Dist-want) > 1e-6 {
			t.Fatalf("point %d dist = %v, want %v", i, pt.Dist, want)
		}
	}
	if math.Abs(p.Ascent-50) > 0.5 {
		t.Errorf("ascent = %.2f, want about 50", p.Ascent)
	}
}

func TestClientJSON(t *testing.T) {
	r := testRoute(t, `He said "hi" <b>`, time.Now())
	var m struct {
		ID      string    `json:"id"`
		Name    string    `json:"name"`
		Length  float64   `json:"length"`
		Step    float64   `json:"step"`
		Ascent  float64   `json:"ascent"`
		Descent float64   `json:"descent"`
		N       int       `json:"n"`
		Lat     []float64 `json:"lat"`
		Lon     []float64 `json:"lon"`
		Ele     []float64 `json:"ele"`
		Grade   []float64 `json:"grade"`
	}
	if err := json.Unmarshal([]byte(r.ClientJSON()), &m); err != nil {
		t.Fatalf("ClientJSON is not valid JSON: %v", err)
	}
	if m.ID != r.ID || m.Name != r.Name {
		t.Errorf("id/name = %q/%q", m.ID, m.Name)
	}
	if m.N != len(r.Points) || len(m.Lat) != m.N || len(m.Lon) != m.N || len(m.Ele) != m.N || len(m.Grade) != m.N {
		t.Errorf("n = %d, arrays = %d/%d/%d/%d", m.N, len(m.Lat), len(m.Lon), len(m.Ele), len(m.Grade))
	}
	if math.Abs(m.Length-r.Length) > 0.01 || math.Abs(m.Step-r.Step) > 1e-6 {
		t.Errorf("length/step = %v/%v", m.Length, m.Step)
	}
	if math.Abs(m.Lat[3]-r.Points[3].Lat) > 1e-6 || math.Abs(m.Ele[3]-r.Points[3].Ele) > 0.01 {
		t.Errorf("point 3 = %v/%v, want %v/%v", m.Lat[3], m.Ele[3], r.Points[3].Lat, r.Points[3].Ele)
	}
	if strings.ContainsAny(r.ClientJSON(), "\n\t") {
		t.Error("ClientJSON should be compact")
	}
	// The distance of every point must be recoverable from index and step.
	if math.Abs(float64(m.N-1)*m.Step-m.Length) > 1e-3 {
		t.Errorf("(n-1)*step = %v, length = %v", float64(m.N-1)*m.Step, m.Length)
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := st.List(); err != nil || len(list) != 0 {
		t.Fatalf("empty store: %v, %v", list, err)
	}

	t0 := time.Date(2025, 12, 12, 10, 0, 0, 0, time.UTC)
	older := testRoute(t, "Older", t0)
	newer := testRoute(t, "Newer", t0.Add(time.Hour))
	for _, r := range []*Route{older, newer} {
		if err := st.Save(r); err != nil {
			t.Fatal(err)
		}
	}

	list, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "Newer" || list[1].Name != "Older" {
		t.Fatalf("list must be newest first, got %+v", list)
	}
	if list[0].Length != newer.Length || list[0].Ascent != newer.Ascent {
		t.Errorf("summary = %+v", list[0])
	}

	got, err := st.Get(newer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != newer.Name || len(got.Points) != len(newer.Points) || got.Points[7] != newer.Points[7] {
		t.Errorf("round trip mismatch: %+v", got)
	}
	if _, err := st.Get(older.ID); err != nil {
		t.Fatal(err)
	}

	// Junk files are ignored.
	for name, body := range map[string]string{
		"20251212-100000-bad1.json": "{",
		"20251212-100000-bad2.json": `{"id":"other"}`,
		"readme.txt":                "x",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if list, err = st.List(); err != nil || len(list) != 2 {
		t.Errorf("list with junk = %d, %v", len(list), err)
	}

	if err := st.Delete(older.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(older.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after delete: %v", err)
	}
	if err := st.Delete(older.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}

	for _, id := range []string{"", "../x", "20251212-100000", "20251212-100000-BAD1"} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true", id)
		}
		if _, err := st.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) = %v", id, err)
		}
		if err := st.Delete(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Delete(%q) = %v", id, err)
		}
	}
	if err := st.Save(&Route{ID: "../escape"}); err == nil {
		t.Error("Save accepted an invalid ID")
	}
}

func TestListUsesSummarySidecar(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := testRoute(t, "Loop", time.Now())
	if err := st.Save(r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(st.dir, r.ID+".summary.json")); err != nil {
		t.Fatalf("summary sidecar missing: %v", err)
	}

	// The listing no longer needs the points: a broken main file must not
	// hide a route whose sidecar is intact.
	if err := os.WriteFile(filepath.Join(st.dir, r.ID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := st.List()
	if err != nil || len(list) != 1 || list[0].ID != r.ID || list[0].Name != "Loop" {
		t.Fatalf("list from sidecar = %+v, %v", list, err)
	}

	// A route saved before the sidecar existed still lists.
	_ = os.Remove(filepath.Join(st.dir, r.ID+".summary.json"))
	full, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.dir, r.ID+".json"), full, 0o600); err != nil {
		t.Fatal(err)
	}
	if list, err = st.List(); err != nil || len(list) != 1 || list[0].ID != r.ID {
		t.Fatalf("list fallback = %+v, %v", list, err)
	}

	if err := st.Delete(r.ID); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(st.dir); len(entries) != 0 {
		t.Errorf("delete left %d files behind", len(entries))
	}
}

func TestNewIDIsUnique(t *testing.T) {
	// Same-second IDs differ only in the 2-byte random suffix (65536
	// values); keep the count low so the birthday paradox stays negligible.
	seen := map[string]bool{}
	for i := 0; i < 10; i++ {
		id := NewID()
		if !ValidID(id) {
			t.Fatalf("NewID returned %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate ID %q", id)
		}
		seen[id] = true
	}
	// Across seconds the timestamp prefix guarantees uniqueness.
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 0; i < 100; i++ {
		id := fsutil.NewID(base.Add(time.Duration(i) * time.Second))
		if seen[id] {
			t.Fatalf("duplicate ID %q across seconds", id)
		}
		seen[id] = true
	}
}
