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

func TestParseGPXConcatenatesTracksAndSegments(t *testing.T) {
	// GPX 1.0: the root carries the name, two tracks, two segments in the
	// first track. File order is kept.
	const doc = `<?xml version="1.0" encoding="UTF-8"?>
<gpx version="1.0" creator="test" xmlns="http://www.topografix.com/GPX/1/0">
  <name>Legacy tour</name>
  <trk>
    <name>First</name>
    <trkseg>
      <trkpt lat="49.4000" lon="8.6000"><ele>100</ele></trkpt>
      <trkpt lat="49.4005" lon="8.6005"><ele>101</ele></trkpt>
    </trkseg>
    <trkseg>
      <trkpt lat="49.4010" lon="8.6010"><ele>102</ele></trkpt>
    </trkseg>
  </trk>
  <trk>
    <name>Second</name>
    <trkseg>
      <trkpt lat="49.4020" lon="8.6020"><ele>103</ele></trkpt>
      <trkpt lat="49.4030" lon="8.6030"><ele>104</ele></trkpt>
    </trkseg>
  </trk>
</gpx>`
	got, err := ParseGPX(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "First" {
		t.Errorf("name = %q, want the first track name", got.Name)
	}
	if len(got.Coords) != 5 {
		t.Fatalf("coords = %d, want 5 across both segments and tracks", len(got.Coords))
	}
	wantLat := []float64{49.4, 49.4005, 49.401, 49.402, 49.403}
	wantEle := []float64{100, 101, 102, 103, 104}
	for i := range wantLat {
		if got.Coords[i].Lat != wantLat[i] || got.Coords[i].Ele != wantEle[i] {
			t.Errorf("coord %d = %+v, want lat %v ele %v", i, got.Coords[i], wantLat[i], wantEle[i])
		}
	}

	// A GPX 1.0 root name is the metadata-name fallback when tracks are unnamed.
	const rootName = `<gpx version="1.0"><name>Root title</name><trk><trkseg>
  <trkpt lat="49.4" lon="8.6"/><trkpt lat="49.41" lon="8.61"/>
</trkseg></trk></gpx>`
	got, err = ParseGPX(strings.NewReader(rootName))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Root title" {
		t.Errorf("root name fallback = %q, want Root title", got.Name)
	}
}

func TestParseGPXNameFallbacksAndSanitise(t *testing.T) {
	// An empty or whitespace-only track name must not shadow the metadata name.
	const doc = `<gpx version="1.1" xmlns="http://www.topografix.com/GPX/1/1">
  <metadata><name>  Meta` + "\n" + ` name  </name></metadata>
  <trk><name>   </name><trkseg>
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

	// Whitespace-only track and metadata names still fall back to the default.
	spaces := `<gpx><metadata><name> </name></metadata><trk><name>` + "\t\n" + `</name><trkseg>
  <trkpt lat="49.4" lon="8.6"/><trkpt lat="49.41" lon="8.61"/>
</trkseg></trk></gpx>`
	got, err = ParseGPX(strings.NewReader(spaces))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Imported GPX" {
		t.Errorf("whitespace name = %q, want Imported GPX", got.Name)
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

func TestParseGPXElevationFallback(t *testing.T) {
	// Blank, non-numeric, NaN and huge elevations become 0 instead of
	// rejecting the whole track.
	const doc = `<gpx><trk><trkseg>
  <trkpt lat="49.4" lon="8.6"><ele> </ele></trkpt>
  <trkpt lat="49.4005" lon="8.6005"><ele>N/A</ele></trkpt>
  <trkpt lat="49.401" lon="8.601"><ele>NaN</ele></trkpt>
  <trkpt lat="49.4015" lon="8.6015"><ele>250.5</ele></trkpt>
</trkseg></trk></gpx>`
	got, err := ParseGPX(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("elevation fallback failed: %v", err)
	}
	if len(got.Coords) != 4 {
		t.Fatalf("coords = %d, want 4", len(got.Coords))
	}
	if got.Coords[0].Ele != 0 || got.Coords[1].Ele != 0 || got.Coords[2].Ele != 0 || got.Coords[3].Ele != 250.5 {
		t.Errorf("elevations = %v", []float64{got.Coords[0].Ele, got.Coords[1].Ele, got.Coords[2].Ele, got.Coords[3].Ele})
	}
}

func TestParseGPXEncodingAndBOM(t *testing.T) {
	// UTF-8 BOM before the XML declaration must not break the root check.
	bom := "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\"?><gpx><trk><trkseg>" +
		`<trkpt lat="49.4" lon="8.6"/><trkpt lat="49.41" lon="8.61"/>` +
		`</trkseg></trk></gpx>`
	got, err := ParseGPX(strings.NewReader(bom))
	if err != nil {
		t.Fatalf("BOM GPX: %v", err)
	}
	if len(got.Coords) != 2 {
		t.Errorf("BOM coords = %d, want 2", len(got.Coords))
	}

	// A Latin-1 declared file decodes its name character instead of failing.
	latin1 := []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><gpx><trk><name>K\xf6nigstuhl</name><trkseg>" +
		`<trkpt lat="49.4" lon="8.6"/><trkpt lat="49.41" lon="8.61"/></trkseg></trk></gpx>`)
	got, err = ParseGPX(strings.NewReader(string(latin1)))
	if err != nil {
		t.Fatalf("Latin-1 GPX: %v", err)
	}
	if got.Name != "Königstuhl" {
		t.Errorf("Latin-1 name = %q, want Königstuhl", got.Name)
	}

	// An unknown declared charset is a readable error, not a decoder internal.
	weird := `<?xml version="1.0" encoding="x-weird"?><gpx></gpx>`
	_, err = ParseGPX(strings.NewReader(weird))
	if err == nil || !strings.Contains(err.Error(), "unsupported text encoding") {
		t.Fatalf("unknown charset err = %v, want unsupported text encoding", err)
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
		{"entity", `<!ENTITY x "y"><gpx></gpx>`, ErrNotGPX},
		{"doctype lowercase", `<!doctype gpx><gpx></gpx>`, ErrNotGPX},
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
		{"missing lon", `<gpx><trk><trkseg><trkpt lat="1"/></trkseg></trk></gpx>`, nil},
		{"truncated", `<gpx><trk><trkseg><trkpt lat="1" lon="2"`, nil},
		{"second root", `<gpx></gpx><other/>`, nil},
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

func TestParseGPXSizeLimit(t *testing.T) {
	body := `<gpx>` + strings.Repeat(" ", MaxGPXBytes) + `</gpx>`
	_, err := ParseGPX(strings.NewReader(body))
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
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
