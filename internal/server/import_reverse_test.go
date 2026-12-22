package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"niemandsland/internal/routes"
)

var routeJSONAttrRe = regexp.MustCompile(`data-route="([^"]*)"`)

// uploadRequest posts a multipart GPX file with the htmx header on.
func uploadRequest(t *testing.T, srv *httptest.Server, content string) *http.Response {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("gpx", "track.gpx")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/routes/import", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("HX-Request", "true")
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// gpxTrack builds a simple one-segment GPX track climbing eastwards.
func gpxTrack(name string, n int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<gpx version="1.1" creator="test" xmlns="http://www.topografix.com/GPX/1/1">` + "\n")
	fmt.Fprintf(&b, "<trk><name>%s</name><trkseg>\n", html.EscapeString(name))
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, `<trkpt lat="%.6f" lon="%.6f"><ele>%.1f</ele></trkpt>`+"\n",
			49.4, 8.6+float64(i)*0.0002, 100+float64(i)*0.5)
	}
	b.WriteString("</trkseg></trk></gpx>\n")
	return b.String()
}

func TestRouteImportGPX(t *testing.T) {
	srv, up := newTestApp(t)
	resp := uploadRequest(t, srv, gpxTrack("Imported loop", 60))
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import: HTTP %d\n%s", resp.StatusCode, body)
	}
	for _, want := range []string{
		`class="route-card"`,
		"Imported loop",
		`data-route-id="`,
		`hx-swap-oob="true"`,
		`id="route-import" hx-swap-oob="innerHTML"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("import response lacks %q:\n%s", want, body)
		}
	}
	if up.brouterHits != 0 || up.photonHits != 0 {
		t.Errorf("import contacted upstreams: brouter=%d photon=%d", up.brouterHits, up.photonHits)
	}
	list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil))
	if !strings.Contains(list, "Imported loop") {
		t.Errorf("imported route is not in the saved list:\n%s", list)
	}
	index := read(t, do(t, srv, http.MethodGet, "/", nil))
	if !strings.Contains(index, `hx-post="/routes/import"`) || !strings.Contains(index, `hx-encoding="multipart/form-data"`) {
		t.Errorf("index has no GPX import form:\n%s", index)
	}
}

func TestRouteImportRejectsBadFilesAndKeepsForm(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"malformed", `<gpx><trk><trkseg><trkpt lat="1" lon="2"`, "could not be used"},
		{"not gpx", `<!DOCTYPE x><gpx></gpx>`, "not a GPX track"},
		{"too few points", `<gpx><trk><trkseg><trkpt lat="49.4" lon="8.6"/></trkseg></trk></gpx>`, "at least two points"},
		{"lat out of range", `<gpx><trk><trkseg>
  <trkpt lat="95" lon="8.6"/><trkpt lat="49.4" lon="8.61"/>
</trkseg></trk></gpx>`, "out of range"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestApp(t)
			resp := uploadRequest(t, srv, tc.content)
			body := read(t, resp)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("rejected import HTTP %d", resp.StatusCode)
			}
			if !strings.Contains(body, `hx-post="/routes/import"`) || !strings.Contains(body, `type="file"`) {
				t.Errorf("form is gone after rejection:\n%s", body)
			}
			if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, tc.want) {
				t.Errorf("response lacks error %q:\n%s", tc.want, body)
			}
			if got := resp.Header.Get("HX-Retarget"); got != "#route-import" {
				t.Errorf("HX-Retarget = %q, want #route-import", got)
			}
			list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil))
			if strings.Contains(list, `data-kind="route"`) {
				t.Errorf("rejected upload saved a route:\n%s", list)
			}
		})
	}
}

func TestRouteImportRejectsOversize(t *testing.T) {
	srv, _ := newTestApp(t)
	pad := strings.Repeat(" ", routes.MaxGPXBytes)
	body := `<gpx>` + pad + `</gpx>`
	resp := uploadRequest(t, srv, body)
	got := read(t, resp)
	if !strings.Contains(got, "too large") {
		t.Errorf("oversize upload was not rejected:\n%.200s", got)
	}
	if !strings.Contains(got, `hx-post="/routes/import"`) {
		t.Error("import form is not usable after oversize upload")
	}
}

func TestRouteImportNeedsHTMX(t *testing.T) {
	srv, _ := newTestApp(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/routes/import", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	client := srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("plain POST status = %d, want 303", resp.StatusCode)
	}
}

type cardRoute struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Ascent  float64   `json:"ascent"`
	Descent float64   `json:"descent"`
	Lat     []float64 `json:"lat"`
	Lon     []float64 `json:"lon"`
}

func cardRouteAttr(t *testing.T, body string) cardRoute {
	t.Helper()
	m := routeJSONAttrRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no data-route attribute in:\n%s", body)
	}
	var r cardRoute
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &r); err != nil {
		t.Fatalf("data-route JSON: %v", err)
	}
	return r
}

func TestRouteReverseCreatesNewRoute(t *testing.T) {
	srv, _ := newTestApp(t)
	id := createRoute(t, srv)
	orig := cardRouteAttr(t, read(t, do(t, srv, http.MethodGet, "/routes/"+id, nil)))

	resp := do(t, srv, http.MethodPost, "/routes/"+id+"/reverse", nil)
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reverse: HTTP %d\n%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, " (reverse)") {
		t.Errorf("reversed card lacks the suffix:\n%s", body)
	}
	rev := cardRouteAttr(t, body)
	if rev.ID == orig.ID {
		t.Error("reversed route reused the original ID")
	}
	if rev.Name != orig.Name+" (reverse)" {
		t.Errorf("reversed name = %q, want %q", rev.Name, orig.Name+" (reverse)")
	}
	if fmt.Sprintf("%.0f/%.0f", rev.Ascent, rev.Descent) != fmt.Sprintf("%.0f/%.0f", orig.Descent, orig.Ascent) {
		t.Errorf("reversed ascent/descent = %.1f/%.1f, want %.1f/%.1f",
			rev.Ascent, rev.Descent, orig.Descent, orig.Ascent)
	}
	last := len(orig.Lat) - 1
	if rev.Lat[0] != orig.Lat[last] || rev.Lon[0] != orig.Lon[last] {
		t.Errorf("reversed start = %v,%v, want %v,%v", rev.Lat[0], rev.Lon[0], orig.Lat[last], orig.Lon[last])
	}

	// Both routes are saved; the original is unchanged.
	list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil))
	if strings.Count(list, `data-kind="route"`) != 2 {
		t.Errorf("saved routes list does not hold both routes:\n%s", list)
	}
	origAgain := cardRouteAttr(t, read(t, do(t, srv, http.MethodGet, "/routes/"+id, nil)))
	if origAgain.Name != orig.Name || origAgain.Ascent != orig.Ascent || origAgain.Lat[0] != orig.Lat[0] {
		t.Errorf("original route changed: %+v, want %+v", origAgain, orig)
	}
}

func TestRouteReverseMissing(t *testing.T) {
	srv, _ := newTestApp(t)
	resp := do(t, srv, http.MethodPost, "/routes/20251212-160000-zzzz/reverse", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing reverse status = %d, want 404", resp.StatusCode)
	}
	body := read(t, resp)
	if got := resp.Header.Get("HX-Retarget"); got != "#routes-list" {
		t.Errorf("HX-Retarget = %q, want #routes-list", got)
	}
	if got := resp.Header.Get("HX-Reswap"); got != "outerHTML" {
		t.Errorf("HX-Reswap = %q, want outerHTML (innerHTML would nest duplicate #routes-list)", got)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/html; charset=utf-8", got)
	}
	if !strings.Contains(body, "no longer exists") {
		t.Errorf("response lacks error message:\n%s", body)
	}
	if !strings.Contains(body, `id="routes-list"`) {
		t.Errorf("response does not re-render the routes list:\n%s", body)
	}
}
