package routes

import (
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRenameUpdatesRouteAndSidecar(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := testRoute(t, "Old name", time.Now())
	if err := st.Save(r); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, r.ID+".json")) //nolint:gosec // Path is under the test's route directory.
	if err != nil {
		t.Fatal(err)
	}
	sum, err := st.Rename(r.ID, "  New name  ")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Name != "New name" {
		t.Errorf("summary name = %q", sum.Name)
	}
	got, err := st.Get(r.ID)
	if err != nil || got.Name != "New name" {
		t.Errorf("stored name = %q, %v", got.Name, err)
	}
	list, err := st.List()
	if err != nil || len(list) != 1 || list[0].Name != "New name" {
		t.Errorf("listing = %+v, %v", list, err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, r.ID+".json")) //nolint:gosec // Path is under the test's route directory.
	if string(before) == string(after) {
		t.Error("route file did not change")
	}
	// An invalid name leaves everything alone.
	if _, err := st.Rename(r.ID, "  "); err == nil {
		t.Error("empty name accepted")
	}
	if got, _ := st.Get(r.ID); got.Name != "New name" {
		t.Errorf("invalid rename changed the route to %q", got.Name)
	}
	if _, err := st.Rename("20251212-160000-zzzz", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing rename = %v", err)
	}
}

func TestGPXRoundTripEscapesName(t *testing.T) {
	r := testRoute(t, `A & <B> "C"`, time.Now())
	data, err := r.GPX()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "<?xml") {
		t.Errorf("missing XML header: %.30s", data)
	}
	var doc struct {
		XMLName  xml.Name `xml:"gpx"`
		Version  string   `xml:"version,attr"`
		Metadata struct {
			Name string `xml:"name"`
		} `xml:"metadata"`
		Track struct {
			Name    string `xml:"name"`
			Segment struct {
				Points []struct {
					Lat string  `xml:"lat,attr"`
					Lon string  `xml:"lon,attr"`
					Ele float64 `xml:"ele"`
				} `xml:"trkpt"`
			} `xml:"trkseg"`
		} `xml:"trk"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("GPX did not parse: %v\n%s", err, data)
	}
	if doc.Version != "1.1" || doc.Metadata.Name != r.Name || doc.Track.Name != r.Name {
		t.Errorf("header/name = %q / %q / %q", doc.Version, doc.Metadata.Name, doc.Track.Name)
	}
	if len(doc.Track.Segment.Points) != len(r.Points) {
		t.Fatalf("points = %d, want %d", len(doc.Track.Segment.Points), len(r.Points))
	}
	p0 := doc.Track.Segment.Points[0]
	if p0.Lat == "" || p0.Lon == "" || p0.Ele != r.Points[0].Ele {
		t.Errorf("first point = %+v, want %+v", p0, r.Points[0])
	}
	if strings.Contains(string(data), "<B>") {
		t.Error("route name was not XML-escaped")
	}
}

func TestListReportsSkippedFiles(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := testRoute(t, "Good", time.Now())
	if err := st.Save(r); err != nil {
		t.Fatal(err)
	}
	// A corrupt sidecar with a readable route falls back and is not reported.
	if err := os.WriteFile(filepath.Join(dir, r.ID+".summary.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	listing, err := st.ListDetailed()
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Routes) != 1 || len(listing.Skipped) != 0 {
		t.Fatalf("fallback listing = %+v", listing)
	}
	// Both files corrupt: report it once.
	if err := os.WriteFile(filepath.Join(dir, r.ID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	listing, err = st.ListDetailed()
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Routes) != 0 || len(listing.Skipped) != 1 {
		t.Fatalf("corrupt listing = %+v, want one skipped entry", listing)
	}
	if listing.Skipped[0].ID != r.ID {
		t.Errorf("skipped = %+v", listing.Skipped[0])
	}
}
