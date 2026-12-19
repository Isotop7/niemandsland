package routes

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestParseGPXReadsTrack(t *testing.T) {
	const doc = `<?xml version="1.0" encoding="UTF-8"?>
<gpx version="1.1" creator="test" xmlns="http://www.topografix.com/GPX/1/1">
  <metadata><name>Metadata name</name></metadata>
  <trk>
    <name>Morning &amp; evening</name>
    <trkseg>
      <trkpt lat="49.4000" lon="8.6000"><ele>100</ele></trkpt>
      <trkpt lat="49.4001" lon="8.6010"><ele>110</ele></trkpt>
      <trkpt lat="49.4002" lon="8.6020"><ele>105</ele></trkpt>
    </trkseg>
  </trk>
</gpx>`
	got, err := ParseGPX(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Morning & evening" {
		t.Errorf("name = %q", got.Name)
	}
	if len(got.Coords) != 3 {
		t.Fatalf("coords = %d, want 3", len(got.Coords))
	}
	if got.Coords[0].Lat != 49.4 || got.Coords[0].Lon != 8.6 || got.Coords[0].Ele != 100 {
		t.Errorf("first coord = %+v", got.Coords[0])
	}
	if got.Coords[2].Ele != 105 {
		t.Errorf("last coord = %+v", got.Coords[2])
	}
}

func TestParseGPXMetadataNameFallbackAndSanitise(t *testing.T) {
	const doc = `<gpx version="1.1" xmlns="http://www.topografix.com/GPX/1/1">
  <metadata><name>  Meta` + "\n" + ` name  </name></metadata>
  <trk><trkseg>
    <trkpt lat="49.4" lon="8.6"><ele>100</ele></trkpt>
    <trkpt lat="49.41" lon="8.61"><ele>120</ele></trkpt>
  </trkseg></trk>
</gpx>`
	got, err := ParseGPX(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Meta name" {
		t.Errorf("name = %q, want %q", got.Name, "Meta name")
	}

	// A missing name falls back to a plain default.
	noname := `<gpx><trk><trkseg>
  <trkpt lat="49.4" lon="8.6"/><trkpt lat="49.41" lon="8.61"/>
</trkseg></trk></gpx>`
	got, err = ParseGPX(strings.NewReader(noname))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Imported GPX" {
		t.Errorf("name = %q, want Imported GPX", got.Name)
	}

	// An overlong name is bounded.
	long := strings.Repeat("x", 300)
	longDoc := fmt.Sprintf(`<gpx><trk><name>%s</name><trkseg>
  <trkpt lat="49.4" lon="8.6"/><trkpt lat="49.41" lon="8.61"/>
</trkseg></trk></gpx>`, long)
	got, err = ParseGPX(strings.NewReader(longDoc))
	if err != nil {
		t.Fatal(err)
	}
	if len([]rune(got.Name)) != 100 {
		t.Errorf("long name length = %d, want 100", len([]rune(got.Name)))
	}
}

func TestParseGPXRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		body string
		want error
	}{
		{"not xml", "hello", nil},
		{"wrong root", `<html></html>`, ErrNotGPX},
		{"doctype", `<!DOCTYPE gpx SYSTEM "x"><gpx></gpx>`, ErrNotGPX},
		{"empty", ``, ErrNotGPX},
		{"one point", `<gpx><trk><trkseg><trkpt lat="1" lon="2"/></trkseg></trk></gpx>`, nil},
		{"no segment", `<gpx><trk></trk></gpx>`, nil},
		{"lat out of range", `<gpx><trk><trkseg>
  <trkpt lat="91" lon="2"/><trkpt lat="1" lon="2"/>
</trkseg></trk></gpx>`, nil},
		{"lon out of range", `<gpx><trk><trkseg>
  <trkpt lat="1" lon="-181"/><trkpt lat="1" lon="2"/>
</trkseg></trk></gpx>`, nil},
		{"bad lat", `<gpx><trk><trkseg><trkpt lat="x" lon="2"/></trkseg></trk></gpx>`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseGPX(strings.NewReader(tc.body))
			if err == nil {
				t.Fatal("expected an error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestParseGPXPointLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<gpx><trk><trkseg>`)
	for i := 0; i <= MaxGPXPoints; i++ {
		fmt.Fprintf(&b, `<trkpt lat="49.4" lon="8.6"/>`)
	}
	b.WriteString(`</trkseg></trk></gpx>`)
	_, err := ParseGPX(strings.NewReader(b.String()))
	if err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("err = %v, want point-count rejection", err)
	}
}

func TestGPXRoundTripImport(t *testing.T) {
	r := testRoute(t, "Round trip", time.Now())
	data, err := r.GPX()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseGPX(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("own GPX did not parse: %v", err)
	}
	if got.Name != "Round trip" {
		t.Errorf("name = %q", got.Name)
	}
	if len(got.Coords) != len(r.Points) {
		t.Fatalf("coords = %d, want %d", len(got.Coords), len(r.Points))
	}
	if math.Abs(got.Coords[0].Lat-r.Points[0].Lat) > 1e-6 {
		t.Errorf("first lat = %v, want %v", got.Coords[0].Lat, r.Points[0].Lat)
	}
}
