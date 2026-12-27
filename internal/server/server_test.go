package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"niemandsland/internal/fit"
	"niemandsland/internal/fittest"
	"niemandsland/internal/geo"
	"niemandsland/internal/ride"
	"niemandsland/internal/settings"
	"niemandsland/internal/version"
)

// fakeUpstreams stands in for BRouter and Photon.
type fakeUpstreams struct {
	brouter      *httptest.Server
	photon       *httptest.Server
	brouterCode  int
	brouterBody  string
	photonBody   string
	photonCode   int
	brouterQuery string
	photonQuery  string
	brouterHits  int32
	photonHits   int32
}

// routeJSON is a one kilometre line climbing 40 m, in GeoJSON.
func routeJSON() string {
	var b strings.Builder
	b.WriteString(`{"type":"FeatureCollection","features":[{"type":"Feature","geometry":{"type":"LineString","coordinates":[`)
	for i := 0; i <= 50; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "[%.7f,%.7f,%.1f]", 8.6754+float64(i)*0.0002, 49.4035+float64(i)*0.00002, 110+float64(i)*0.8)
	}
	b.WriteString(`]},"properties":{"track-length":"1000","filtered ascend":"40","total-time":"200"}}]}`)
	return b.String()
}

// loopJSON is a closed loop of lengthM metres climbing ascentM. The line
// runs east for half the distance and back, which keeps the geometry simple
// while BuildProfile sees the full length.
func loopJSON(lengthM, ascentM float64) string {
	const n = 100
	var b strings.Builder
	b.WriteString(`{"type":"FeatureCollection","features":[{"type":"Feature","geometry":{"type":"LineString","coordinates":[`)
	// One degree of longitude at 49.4 degrees latitude is about 73 km.
	dLon := lengthM / 2 / 73000.0 / n
	lon := 8.67
	for i := 0; i <= n*2; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		if i <= n {
			lon += dLon
		} else {
			lon -= dLon
		}
		d := math.Min(float64(i), float64(2*n-i)) / float64(n)
		fmt.Fprintf(&b, "[%.7f,49.4000000,%.2f]", lon, 100+ascentM*d)
	}
	fmt.Fprintf(&b, `]},"properties":{"track-length":"%.0f","filtered ascend":"%.0f","total-time":"3600"}}]}`,
		lengthM, ascentM)
	return b.String()
}

var suggestTokenRe = regexp.MustCompile(`data-token="([^"]+)"`)

func suggestForm() url.Values {
	return url.Values{
		"from_label": {"Hbf"}, "from_lat": {"49.4035"}, "from_lon": {"8.6754"},
		"profile": {"trekking"}, "length": {"20000"}, "intensity": {"moderate"},
	}
}

const photonJSON = `{"features":[
	{"geometry":{"coordinates":[8.6754223,49.4034737]},
	 "properties":{"name":"Heidelberg Hauptbahnhof","city":"Heidelberg","state":"Baden-Württemberg","country":"Deutschland"}}
]}`

func newTestApp(t *testing.T) (*httptest.Server, *fakeUpstreams) {
	t.Helper()
	return newTestAppIn(t, t.TempDir())
}

// newTestAppIn builds the app on a given data directory, so a test can
// start it a second time on the same files. Configure hooks adjust the
// Config before New runs, e.g. to switch on demo mode.
func newTestAppIn(t *testing.T, dir string, configure ...func(*Config)) (*httptest.Server, *fakeUpstreams) {
	t.Helper()
	up := &fakeUpstreams{brouterCode: 200, brouterBody: routeJSON(), photonBody: photonJSON, photonCode: 200}

	up.brouter = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&up.brouterHits, 1)
		up.brouterQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(up.brouterCode)
		_, _ = io.WriteString(w, up.brouterBody)
	}))
	t.Cleanup(up.brouter.Close)

	up.photon = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&up.photonHits, 1)
		up.photonQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(up.photonCode)
		_, _ = io.WriteString(w, up.photonBody)
	}))
	t.Cleanup(up.photon.Close)

	cfg := Config{
		DataDir:             dir,
		PhotonURL:           up.photon.URL + "/api/",
		HTTPClient:          up.brouter.Client(),
		AllowPrivateBRouter: true,
	}
	for _, adjust := range configure {
		adjust(&cfg)
	}
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// The saved setting decides where routes are planned; point it at the fake.
	set := settings.Defaults()
	set.BRouterURL = up.brouter.URL + "/brouter"
	if err := app.settings.Save(set); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	return srv, up
}

// do sends a request with the htmx header set.
func do(t *testing.T, srv *httptest.Server, method, path string, form url.Values) *http.Response {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("HX-Request", "true")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func read(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func planForm() url.Values {
	return url.Values{
		"from_label": {"Hbf"}, "from_lat": {"49.4035"}, "from_lon": {"8.6754"},
		"to_label": {"Königstuhl"}, "to_lat": {"49.4036"}, "to_lon": {"8.7286"},
		"profile": {"trekking"},
	}
}

var routeIDRe = regexp.MustCompile(`data-route-id="([^"]+)"`)

func createRoute(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	resp := do(t, srv, http.MethodPost, "/routes", planForm())
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plan route: HTTP %d\n%s", resp.StatusCode, body)
	}
	m := routeIDRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no route card in response:\n%s", body)
	}
	return m[1]
}

func TestIndex(t *testing.T) {
	srv, _ := newTestApp(t)
	resp := do(t, srv, http.MethodGet, "/", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d", resp.StatusCode)
	}
	body := read(t, resp)
	for _, want := range []string{
		`<html lang="en" data-theme="dark">`,
		`<title>Niemandsland`,
		`id="btn-start"`,
		`id="btn-pause"`,
		`id="btn-finish"`,
		`data-metric="power"`,
		`data-metric="heartRate"`,
		`hx-post="/routes"`,
		`No route loaded`,
		`v` + version.Version,
		`No rides yet`,
		`id="settings-form"`,
		`/static/vendor/htmx.min.js`,
		`/static/js/app.js`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("index lacks %q", want)
		}
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "script-src 'self'") {
		t.Errorf("CSP = %q", csp)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing nosniff header")
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
}

func TestPermissionsPolicyHeader(t *testing.T) {
	srv, _ := newTestApp(t)

	want := "camera=(), microphone=(), payment=(), usb=(), midi=(), " +
		"magnetometer=(), gyroscope=(), accelerometer=(), picture-in-picture=()"

	// A normal page carries the policy, and the features the app uses stay
	// available: geolocation (start point), fullscreen (cockpit), screen wake
	// lock (ride) and the clipboard (copy buttons).
	resp := do(t, srv, http.MethodGet, "/", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d", resp.StatusCode)
	}
	got := resp.Header.Get("Permissions-Policy")
	if got != want {
		t.Errorf("Permissions-Policy = %q, want %q", got, want)
	}
	for _, feature := range []string{"geolocation", "fullscreen", "screen-wake-lock", "clipboard"} {
		if strings.Contains(got, feature+"=") {
			t.Errorf("Permissions-Policy %q denies %s, which the app uses", got, feature)
		}
	}

	// The host guard refuses before the mux runs; the header must still be
	// there because securityHeaders wraps sameOriginOnly.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example"
	refused, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	read(t, refused)
	_ = refused.Body.Close()
	if refused.StatusCode != http.StatusForbidden {
		t.Fatalf("refused status = %d, want 403", refused.StatusCode)
	}
	if got := refused.Header.Get("Permissions-Policy"); got != want {
		t.Errorf("refused Permissions-Policy = %q, want %q", got, want)
	}
}

func TestIndexTheme(t *testing.T) {
	srv, _ := newTestApp(t)
	tests := []struct {
		name   string
		cookie string
		want   string
	}{
		{"default", "", "dark"},
		{"saved light", "light", "light"},
		{"saved dark", "dark", "dark"},
		{"unknown value", "blue", "dark"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/", nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: themeCookie, Value: tc.cookie, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
			}
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body := read(t, resp)
			if !strings.Contains(body, `<html lang="en" data-theme="`+tc.want+`">`) {
				t.Errorf("index lacks data-theme=%q:\n%s", tc.want, body[:200])
			}
			if !strings.Contains(body, `<meta name="color-scheme" content="`+tc.want+`">`) {
				t.Errorf("index lacks color-scheme %q", tc.want)
			}
		})
	}
}

func TestStaticFiles(t *testing.T) {
	srv, _ := newTestApp(t)
	tests := []struct {
		path   string
		status int
		ctype  string
		cache  string
	}{
		{"/static/css/app.css", 200, "text/css", "no-cache"},
		{"/static/js/ftms.js", 200, "javascript", "no-cache"},
		{"/static/vendor/htmx.min.js", 200, "javascript", "public, max-age=86400"},
		{"/static/vendor/bulma.min.css", 200, "text/css", "public, max-age=86400"},
		{"/static/vendor/fonts/fira-sans-latin-400-normal.woff2", 200, "font", "public, max-age=86400"},
		{"/static/favicon.svg", 200, "image/svg+xml", "no-cache"},
		{"/static/manifest.webmanifest", 200, "application/manifest+json", "no-cache"},
		{"/static/icons/icon-180.png", 200, "image/png", "no-cache"},
		{"/static/../templates/layout.gohtml", 404, "", ""},
		{"/static/nope.js", 404, "", ""},
	}
	for _, tc := range tests {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		read(t, resp)
		_ = resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Errorf("%s: HTTP %d, want %d", tc.path, resp.StatusCode, tc.status)
		}
		if tc.ctype != "" && !strings.Contains(resp.Header.Get("Content-Type"), tc.ctype) {
			t.Errorf("%s: content type %q, want %q", tc.path, resp.Header.Get("Content-Type"), tc.ctype)
		}
		if tc.cache != "" && resp.Header.Get("Cache-Control") != tc.cache {
			t.Errorf("%s: Cache-Control %q, want %q", tc.path, resp.Header.Get("Cache-Control"), tc.cache)
		}
	}
}

// manifestJSON mirrors the web app manifest structure for test validation.
type manifestJSON struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	ShortName       string   `json:"short_name"`
	Description     string   `json:"description"`
	Lang            string   `json:"lang"`
	Categories      []string `json:"categories"`
	StartURL        string   `json:"start_url"`
	Scope           string   `json:"scope"`
	Display         string   `json:"display"`
	BackgroundColor string   `json:"background_color"`
	ThemeColor      string   `json:"theme_color"`
	Icons           []struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type"`
		Purpose string `json:"purpose"`
	} `json:"icons"`
	Screenshots []struct {
		Src        string `json:"src"`
		Sizes      string `json:"sizes"`
		Type       string `json:"type"`
		FormFactor string `json:"form_factor"`
	} `json:"screenshots"`
	Shortcuts []struct {
		Name  string `json:"name"`
		URL   string `json:"url"`
		Icons []struct {
			Src string `json:"src"`
		} `json:"icons"`
	} `json:"shortcuts"`
}

// fetchManifest GETs /manifest.webmanifest and unmarshals it.
func fetchManifest(t *testing.T, srv *httptest.Server) manifestJSON {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/manifest.webmanifest", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	var m manifestJSON
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("manifest is not valid JSON: %v\n%s", err, body)
	}
	return m
}

// fetchPNG GETs a path and returns the decoded PNG dimensions.
func fetchPNG(t *testing.T, srv *httptest.Server, path string) (width, height int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("%s: HTTP %d", path, resp.StatusCode)
		return 0, 0
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "image/png") {
		t.Errorf("%s: Content-Type %q", path, ct)
	}
	cfg, err := png.DecodeConfig(strings.NewReader(body))
	if err != nil {
		t.Errorf("%s is not a PNG: %v", path, err)
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func TestManifestFields(t *testing.T) {
	srv, _ := newTestApp(t)
	m := fetchManifest(t, srv)
	if m.ID != "/" {
		t.Errorf("id = %q, want /", m.ID)
	}
	if m.Name == "" || m.ShortName == "" {
		t.Errorf("name = %q, short_name = %q", m.Name, m.ShortName)
	}
	if m.Description == "" {
		t.Error("description is empty")
	}
	if m.Lang != "en" {
		t.Errorf("lang = %q, want en", m.Lang)
	}
	if len(m.Categories) == 0 {
		t.Error("categories is empty")
	}
	if m.StartURL != "/" || m.Scope != "/" {
		t.Errorf("start_url = %q, scope = %q, want / and /", m.StartURL, m.Scope)
	}
	if m.Display != "standalone" {
		t.Errorf("display = %q, want standalone", m.Display)
	}
	if m.BackgroundColor == "" || m.ThemeColor == "" {
		t.Errorf("background_color = %q, theme_color = %q", m.BackgroundColor, m.ThemeColor)
	}
}

func TestManifestIcons(t *testing.T) {
	srv, _ := newTestApp(t)
	m := fetchManifest(t, srv)
	sizes := map[string]bool{}
	for _, icon := range m.Icons {
		if icon.Type != "image/png" || (icon.Purpose != "any" && icon.Purpose != "maskable") {
			t.Errorf("icon %q has type %q and purpose %q", icon.Src, icon.Type, icon.Purpose)
		}
		sizes[icon.Sizes] = true
	}
	if !sizes["192x192"] || !sizes["512x512"] {
		t.Errorf("manifest must have both 192x192 and 512x512 icons: %v", sizes)
	}
	// Every icon the manifest names must be served as a PNG whose pixels match
	// the declared size, and the manifest must offer an installable `any` icon
	// plus a maskable one.
	hasAny, hasMaskable := false, false
	for _, icon := range m.Icons {
		w, h := fetchPNG(t, srv, icon.Src)
		if w == 0 {
			continue
		}
		if want := fmt.Sprintf("%dx%d", w, h); want != icon.Sizes {
			t.Errorf("icon %s is %s, manifest says %q", icon.Src, want, icon.Sizes)
		}
		if icon.Purpose == "any" && (icon.Sizes == "192x192" || icon.Sizes == "512x512") {
			hasAny = true
		}
		if icon.Purpose == "maskable" && icon.Sizes == "512x512" {
			hasMaskable = true
		}
	}
	if !hasAny || !hasMaskable {
		t.Errorf("manifest needs an `any` 192/512 icon and a maskable 512 icon: any=%v maskable=%v", hasAny, hasMaskable)
	}
}

func TestManifestScreenshots(t *testing.T) {
	srv, _ := newTestApp(t)
	m := fetchManifest(t, srv)
	hasWide, hasNarrow := false, false
	for _, shot := range m.Screenshots {
		if shot.Type != "image/png" {
			t.Errorf("screenshot %q has type %q", shot.Src, shot.Type)
		}
		if shot.FormFactor == "wide" {
			hasWide = true
		}
		if shot.FormFactor == "narrow" {
			hasNarrow = true
		}
		w, h := fetchPNG(t, srv, shot.Src)
		if w == 0 {
			continue
		}
		if want := fmt.Sprintf("%dx%d", w, h); want != shot.Sizes {
			t.Errorf("screenshot %s is %s, manifest says %q", shot.Src, want, shot.Sizes)
		}
	}
	if !hasWide || !hasNarrow {
		t.Errorf("manifest needs wide and narrow screenshots: wide=%v narrow=%v", hasWide, hasNarrow)
	}
}

func TestManifestShortcuts(t *testing.T) {
	srv, _ := newTestApp(t)
	m := fetchManifest(t, srv)
	if len(m.Shortcuts) == 0 {
		t.Error("manifest has no shortcuts")
	}
	for _, sc := range m.Shortcuts {
		if sc.Name == "" {
			t.Error("shortcut has empty name")
		}
		if sc.URL == "" || sc.URL[0] != '/' {
			t.Errorf("shortcut %q has invalid URL %q", sc.Name, sc.URL)
		}
		if len(sc.Icons) == 0 {
			t.Errorf("shortcut %q has no icons", sc.Name)
		}
	}
}

func TestIndexLinksManifest(t *testing.T) {
	srv, _ := newTestApp(t)
	resp := do(t, srv, http.MethodGet, "/", nil)
	body := read(t, resp)
	for _, want := range []string{
		`<link rel="manifest" href="/manifest.webmanifest">`,
		`<link rel="apple-touch-icon" href="/static/icons/icon-180.png">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("index lacks %q", want)
		}
	}
}

func TestServiceWorker(t *testing.T) {
	srv, _ := newTestApp(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/sw.js", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("Content-Type = %q, want javascript", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	if sla := resp.Header.Get("Service-Worker-Allowed"); sla != "/" {
		t.Errorf("Service-Worker-Allowed = %q, want /", sla)
	}
	// The service worker must reference the offline fallback and the cache name.
	for _, want := range []string{"offline", "niemandsland-shell", "addEventListener"} {
		if !strings.Contains(body, want) {
			t.Errorf("service worker lacks %q", want)
		}
	}
}

func TestOfflinePage(t *testing.T) {
	srv, _ := newTestApp(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/offline", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	// The offline page must be self-contained and explain the situation.
	for _, want := range []string{"Server unreachable", "Retry", "<!DOCTYPE html>"} {
		if !strings.Contains(body, want) {
			t.Errorf("offline page lacks %q", want)
		}
	}
}

func TestPlanRouteWithCoordinates(t *testing.T) {
	srv, up := newTestApp(t)
	resp := do(t, srv, http.MethodPost, "/routes", planForm())
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d\n%s", resp.StatusCode, body)
	}
	for _, want := range []string{
		`class="route-card"`,
		`data-route="{&#34;id&#34;`,
		`Hbf → Königstuhl`,
		`km · 40 m up`,
		`<svg viewBox="0 0 960 300"`,
		`id="chart-cursor"`,
		`hx-swap-oob="true"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("route card lacks %q", want)
		}
	}
	if strings.Contains(body, "route_error") || strings.Contains(body, `role="alert"`) {
		t.Errorf("unexpected error in route card:\n%s", body)
	}
	// BRouter receives longitude first and the chosen profile.
	if !strings.Contains(up.brouterQuery, "lonlats=8.675400%2C49.403500%7C8.728600%2C49.403600") {
		t.Errorf("BRouter query = %q", up.brouterQuery)
	}
	if !strings.Contains(up.brouterQuery, "profile=trekking") {
		t.Errorf("BRouter query lacks the profile: %q", up.brouterQuery)
	}
	if atomic.LoadInt32(&up.photonHits) != 0 {
		t.Error("picked coordinates must not be geocoded again")
	}

	// The profile JSON is valid and complete.
	m := regexp.MustCompile(`data-route="([^"]*)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no data-route attribute")
	}
	profile := html.UnescapeString(m[1])
	if !strings.HasPrefix(profile, `{"id":`) {
		t.Fatalf("route attribute does not start with a JSON object: %.60q", profile)
	}
	var p struct {
		ID     string    `json:"id"`
		Name   string    `json:"name"`
		Length float64   `json:"length"`
		Step   float64   `json:"step"`
		N      int       `json:"n"`
		Lat    []float64 `json:"lat"`
		Lon    []float64 `json:"lon"`
		Ele    []float64 `json:"ele"`
		Grade  []float64 `json:"grade"`
	}
	if err := json.Unmarshal([]byte(profile), &p); err != nil {
		t.Fatalf("profile JSON: %v", err)
	}
	if p.Name != "Hbf → Königstuhl" || p.N < 10 || len(p.Lat) != p.N || len(p.Lon) != p.N || len(p.Ele) != p.N || len(p.Grade) != p.N {
		t.Errorf("profile = %+v", p)
	}
	// The fake line is about 730 m long.
	if p.Length < 600 || p.Length > 900 || p.Step <= 0 {
		t.Errorf("length/step = %v/%v", p.Length, p.Step)
	}

	// The route is saved and listed.
	list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil))
	if !strings.Contains(list, "Hbf → Königstuhl") || !strings.Contains(list, `id="routes-list"`) {
		t.Errorf("saved routes:\n%s", list)
	}
}

func TestSuggestLoops(t *testing.T) {
	srv, up := newTestApp(t)
	up.brouterBody = loopJSON(20000, 100)

	resp := do(t, srv, http.MethodPost, "/suggestions", suggestForm())
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d\n%s", resp.StatusCode, body)
	}
	for _, want := range []string{
		`class="suggestions"`,
		`class="suggestion-card is-color-0"`,
		`class="suggestion-swatch is-color-0"`,
		`class="level-badge is-easy"`,
		`Easy`,
		`class="mini-chart"`,
		`data-route="{&#34;id&#34;`,
		`data-token="`,
		`Hbf loop`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("suggestions lack %q\n%s", want, body)
		}
	}
	if strings.Contains(body, `class="route-card"`) {
		t.Error("suggestions must not replace the active route")
	}
	// The loop request is the round-trip engine mode around the start.
	for _, want := range []string{"engineMode=4", "roundTripPoints=5", "profile=trekking", "direction="} {
		if !strings.Contains(up.brouterQuery, want) {
			t.Errorf("BRouter query lacks %q: %s", want, up.brouterQuery)
		}
	}
	// 20 km at about 6.1 m of loop per metre of radius.
	if !strings.Contains(up.brouterQuery, "roundTripDistance=3279") {
		t.Errorf("BRouter query radius = %q", up.brouterQuery)
	}

	// Nothing is saved until one loop is picked.
	if list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil)); !strings.Contains(list, "No saved routes yet") {
		t.Errorf("suggestions were saved without a pick:\n%s", list)
	}

	m := suggestTokenRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no suggestion token")
	}
	picked := read(t, do(t, srv, http.MethodPost, "/suggestions/"+m[1]+"/pick/0", nil))
	for _, want := range []string{`class="route-card"`, `Hbf loop`, `hx-swap-oob="true"`, `Estimated time`} {
		if !strings.Contains(picked, want) {
			t.Errorf("picked route lacks %q\n%s", want, picked)
		}
	}
	if list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil)); !strings.Contains(list, "Hbf loop") {
		t.Errorf("picked route not saved:\n%s", list)
	}
}

func TestParseSuggestLength(t *testing.T) {
	cases := []struct {
		in   string
		want float64
	}{
		{"15000", 15000},   // in range, on a step
		{"12000", 10000},   // in range, snapped down
		{"12500", 15000},   // in range, snapped to the nearest step
		{"5000", 5000},     // lower bound
		{"100000", 100000}, // upper bound
	}
	for _, c := range cases {
		if got := parseSuggestLength(c.in); got != c.want {
			t.Errorf("parseSuggestLength(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, in := range []string{"", "2500", "0", "-5000", "110000", "200000", "abc", "NaN", "Inf"} {
		if got := parseSuggestLength(in); got != 20000 {
			t.Errorf("parseSuggestLength(%q) = %v, want the 20 km fallback", in, got)
		}
	}
}

func TestSuggestLengthBounds(t *testing.T) {
	t.Run("in-range value drives the loop radius", func(t *testing.T) {
		srv, up := newTestApp(t)
		up.brouterBody = loopJSON(15000, 100)
		form := suggestForm()
		form.Set("length", "15000")
		body := read(t, do(t, srv, http.MethodPost, "/suggestions", form))
		if !strings.Contains(body, `class="suggestions"`) {
			t.Fatalf("body:\n%s", body)
		}
		// 15 km / 6.1 = 2459 m of radius.
		if !strings.Contains(up.brouterQuery, "roundTripDistance=2459") {
			t.Errorf("BRouter query radius = %q", up.brouterQuery)
		}
	})

	t.Run("out-of-range value falls back to 20 km", func(t *testing.T) {
		srv, up := newTestApp(t)
		up.brouterBody = loopJSON(20000, 100)
		form := suggestForm()
		form.Set("length", "200000")
		body := read(t, do(t, srv, http.MethodPost, "/suggestions", form))
		if !strings.Contains(body, `class="suggestions"`) {
			t.Fatalf("body:\n%s", body)
		}
		if !strings.Contains(up.brouterQuery, "roundTripDistance=3279") {
			t.Errorf("BRouter query radius = %q", up.brouterQuery)
		}
	})
}

func TestSuggestErrors(t *testing.T) {
	t.Run("missing start", func(t *testing.T) {
		srv, _ := newTestApp(t)
		form := suggestForm()
		form.Set("from_label", "")
		body := read(t, do(t, srv, http.MethodPost, "/suggestions", form))
		if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, "Enter a start point") {
			t.Errorf("body:\n%s", body)
		}
	})

	t.Run("router unreachable", func(t *testing.T) {
		srv, up := newTestApp(t)
		up.brouterCode = http.StatusInternalServerError
		up.brouterBody = "boom"
		body := read(t, do(t, srv, http.MethodPost, "/suggestions", suggestForm()))
		if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, "could not be suggested") {
			t.Errorf("body:\n%s", body)
		}
	})

	t.Run("no loop in the length band", func(t *testing.T) {
		srv, up := newTestApp(t)
		up.brouterBody = loopJSON(5000, 20)
		body := read(t, do(t, srv, http.MethodPost, "/suggestions", suggestForm()))
		if !strings.Contains(body, "No loops matched") {
			t.Errorf("body:\n%s", body)
		}
	})

	t.Run("expired token", func(t *testing.T) {
		srv, _ := newTestApp(t)
		resp := do(t, srv, http.MethodPost, "/suggestions/does-not-exist/pick/0", nil)
		body := read(t, resp)
		if !strings.Contains(body, "expired") {
			t.Errorf("body:\n%s", body)
		}
		// The error must not replace the active route card.
		if got := resp.Header.Get("HX-Retarget"); got != "#suggestions" {
			t.Errorf("HX-Retarget = %q, want #suggestions", got)
		}
	})

	t.Run("index out of range", func(t *testing.T) {
		srv, up := newTestApp(t)
		up.brouterBody = loopJSON(20000, 100)
		list := read(t, do(t, srv, http.MethodPost, "/suggestions", suggestForm()))
		m := suggestTokenRe.FindStringSubmatch(list)
		if m == nil {
			t.Fatal("no token")
		}
		body := read(t, do(t, srv, http.MethodPost, "/suggestions/"+m[1]+"/pick/99", nil))
		if !strings.Contains(body, "expired") {
			t.Errorf("body:\n%s", body)
		}
	})
}

func TestSuggestUsesSavedBRouterAddress(t *testing.T) {
	srv, up := newTestApp(t)
	form := url.Values{
		"riderKg": {"75"}, "bikeKg": {"10"}, "maxGrade": {"10"}, "crr": {"0.004"},
		"estPowerW": {"150"}, "brouterUrl": {"http://127.0.0.1:1/brouter"},
	}
	do(t, srv, http.MethodPost, "/settings", form)
	body := read(t, do(t, srv, http.MethodPost, "/suggestions", suggestForm()))
	if !strings.Contains(body, "could not be suggested") || !strings.Contains(body, "127.0.0.1:1") {
		t.Errorf("the suggestion must use the saved address:\n%s", body)
	}
	if atomic.LoadInt32(&up.brouterHits) != 0 {
		t.Error("the fake BRouter must not be called")
	}
}

func TestSuggestFragmentRedirectsPlainRequests(t *testing.T) {
	srv, _ := newTestApp(t)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/suggestions", strings.NewReader(suggestForm().Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	read(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Errorf("HTTP %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestPlanRouteGeocodesTypedText(t *testing.T) {
	srv, up := newTestApp(t)
	form := planForm()
	form.Del("from_lat")
	form.Del("from_lon")
	form.Set("from_label", "Heidelberg Hbf")
	resp := do(t, srv, http.MethodPost, "/routes", form)
	body := read(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "route-card") {
		t.Fatalf("HTTP %d\n%s", resp.StatusCode, body)
	}
	if !strings.Contains(up.photonQuery, "q=Heidelberg+Hbf") {
		t.Errorf("Photon query = %q", up.photonQuery)
	}
	// The name comes from the geocoder result.
	if !strings.Contains(body, "Heidelberg Hauptbahnhof → Königstuhl") {
		t.Errorf("route name:\n%s", body)
	}
}

func TestPlanRouteViaPoint(t *testing.T) {
	srv, up := newTestApp(t)
	form := planForm()
	form.Set("via_label", "Schloss")
	form.Set("via_lat", "49.4106")
	form.Set("via_lon", "8.7153")
	if body := read(t, do(t, srv, http.MethodPost, "/routes", form)); !strings.Contains(body, "route-card") {
		t.Fatalf("route not planned:\n%s", body)
	}
	if !strings.Contains(up.brouterQuery, "8.715300%2C49.410600") {
		t.Errorf("BRouter query lacks the via point: %q", up.brouterQuery)
	}
}

func TestPlanRouteErrors(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(url.Values, *fakeUpstreams)
		want   string
		noSave bool
	}{
		{
			name:   "missing destination",
			mutate: func(f url.Values, _ *fakeUpstreams) { f.Set("to_label", "") },
			want:   "Enter a start and a destination",
		},
		{
			name: "place not found",
			mutate: func(f url.Values, up *fakeUpstreams) {
				f.Del("from_lat")
				f.Del("from_lon")
				up.photonBody = `{"features":[]}`
			},
			want: `Could not find &#34;Hbf&#34;`,
		},
		{
			name: "geocoder down",
			mutate: func(f url.Values, up *fakeUpstreams) {
				f.Del("to_lat")
				f.Del("to_lon")
				up.photonCode = 502
			},
			want: "Could not look up",
		},
		{
			name:   "router refuses",
			mutate: func(_ url.Values, up *fakeUpstreams) { up.brouterCode = 400; up.brouterBody = "no track found" },
			want:   "no track found",
		},
		{
			name: "router returns no elevation",
			mutate: func(_ url.Values, up *fakeUpstreams) {
				up.brouterBody = `{"features":[{"geometry":{"coordinates":[[8.6,49.4],[8.7,49.5]]}}]}`
			},
			want: "no elevation data",
		},
		{
			name:   "router returns garbage",
			mutate: func(_ url.Values, up *fakeUpstreams) { up.brouterBody = "<html>oops</html>" },
			want:   "unreadable response",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, up := newTestApp(t)
			form := planForm()
			tc.mutate(form, up)
			resp := do(t, srv, http.MethodPost, "/routes", form)
			body := read(t, resp)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("HTTP %d, want 200 with an error fragment", resp.StatusCode)
			}
			if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, tc.want) {
				t.Errorf("error fragment lacks %q:\n%s", tc.want, body)
			}
			if strings.Contains(body, "route-card") {
				t.Error("an error must not contain a route card")
			}
			if list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil)); !strings.Contains(list, "No saved routes yet") {
				t.Errorf("failed planning must not save a route:\n%s", list)
			}
		})
	}
}

func TestRouteGetAndDelete(t *testing.T) {
	srv, _ := newTestApp(t)
	id := createRoute(t, srv)

	body := read(t, do(t, srv, http.MethodGet, "/routes/"+id, nil))
	if !strings.Contains(body, "route-card") || !strings.Contains(body, "Hbf → Königstuhl") {
		t.Errorf("load route:\n%s", body)
	}
	if strings.Contains(body, "hx-swap-oob") {
		t.Error("loading a route must not trigger an out-of-band swap")
	}

	resp := do(t, srv, http.MethodGet, "/routes/20200101-000000-abcd", nil)
	read(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown route: HTTP %d", resp.StatusCode)
	}
	for _, bad := range []string{"..%2F..%2Fetc%2Fpasswd", "not-an-id"} {
		resp = do(t, srv, http.MethodGet, "/routes/"+bad, nil)
		read(t, resp)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("route id %q: HTTP %d", bad, resp.StatusCode)
		}
	}

	body = read(t, do(t, srv, http.MethodDelete, "/routes/"+id, nil))
	if strings.Contains(body, "Hbf → Königstuhl") || !strings.Contains(body, "No saved routes yet") {
		t.Errorf("delete route:\n%s", body)
	}
	resp = do(t, srv, http.MethodDelete, "/routes/"+id, nil)
	read(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("second delete: HTTP %d", resp.StatusCode)
	}
}

func TestGeocode(t *testing.T) {
	srv, up := newTestApp(t)

	body := read(t, do(t, srv, http.MethodGet, "/geocode?field=from&from_label=Heidel", nil))
	for _, want := range []string{`data-pick`, `data-field="from"`, `data-label="Heidelberg Hauptbahnhof, Heidelberg, Baden-Württemberg, Deutschland"`, `data-lat="49.4034737"`, `data-lon="8.6754223"`, `<small>Heidelberg, Baden-Württemberg, Deutschland</small>`} {
		if !strings.Contains(body, want) {
			t.Errorf("suggestions lack %q:\n%s", want, body)
		}
	}
	if !strings.Contains(up.photonQuery, "q=Heidel") || !strings.Contains(up.photonQuery, "limit=5") {
		t.Errorf("Photon query = %q", up.photonQuery)
	}

	// The browser language picks the language of the results.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/geocode?field=to&to_label=Heidel", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("HX-Request", "true")
	req.Header.Set("Accept-Language", "de-DE,de;q=0.9")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	read(t, resp)
	_ = resp.Body.Close()
	if !strings.Contains(up.photonQuery, "lang=de") {
		t.Errorf("Photon query lacks lang=de: %q", up.photonQuery)
	}

	if body = read(t, do(t, srv, http.MethodGet, "/geocode?field=via&via_label=a", nil)); strings.TrimSpace(body) != "" {
		t.Errorf("short query must yield nothing, got %q", body)
	}
	up.photonBody = `{"features":[]}`
	if body = read(t, do(t, srv, http.MethodGet, "/geocode?field=from&from_label=Atlantis", nil)); !strings.Contains(body, "No matches") {
		t.Errorf("empty result:\n%s", body)
	}
	up.photonCode = 500
	if body = read(t, do(t, srv, http.MethodGet, "/geocode?field=from&from_label=Heidelberg", nil)); !strings.Contains(body, "could not be looked up") {
		t.Errorf("geocoder failure:\n%s", body)
	}
	resp = do(t, srv, http.MethodGet, "/geocode?field=evil&evil_label=x", nil)
	read(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown field: HTTP %d", resp.StatusCode)
	}
}

var favouriteIDRe = regexp.MustCompile(`hx-delete="/favourites/([^"?]+)\?field=from`)

func TestFavourites(t *testing.T) {
	dir := t.TempDir()
	srv, up := newTestAppIn(t, dir)

	// An empty list still offers the row that saves the current place.
	body := read(t, do(t, srv, http.MethodGet, "/favourites?field=from", nil))
	for _, want := range []string{"No favourites yet.", `id="fav-name-from"`, `hx-post="/favourites"`, `hx-include="#from-label, #from-lat, #from-lon, #fav-name-from"`} {
		if !strings.Contains(body, want) {
			t.Errorf("empty list lacks %q:\n%s", want, body)
		}
	}

	// Picked coordinates are stored as they are; the geocoder is not asked.
	resp := do(t, srv, http.MethodPost, "/favourites", url.Values{
		"field": {"from"}, "from_label": {"Hauptstraße 1, Heidelberg"},
		"from_lat": {"49.41"}, "from_lon": {"8.67"}, "fav_name": {"  Home "},
	})
	body = read(t, resp)
	for _, want := range []string{"Saved as Home.", `data-pick`, `data-field="from"`, `data-label="Hauptstraße 1, Heidelberg"`, `data-lat="49.41"`, `data-lon="8.67"`, `aria-label="Delete favourite Home"`} {
		if !strings.Contains(body, want) {
			t.Errorf("saved favourite lacks %q:\n%s", want, body)
		}
	}
	if trigger := resp.Header.Get("HX-Trigger"); !strings.Contains(trigger, `"fav-saved":{"field":"from","name":"Home","existed":false}`) {
		t.Errorf("HX-Trigger = %q", trigger)
	}
	if n := atomic.LoadInt32(&up.photonHits); n != 0 {
		t.Errorf("Photon hits = %d, want 0 for picked coordinates", n)
	}
	m := favouriteIDRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no delete button in response:\n%s", body)
	}
	homeID := m[1]

	// The same place under another name is not stored twice.
	resp = do(t, srv, http.MethodPost, "/favourites", url.Values{
		"field": {"to"}, "to_label": {"Hauptstraße 1, Heidelberg"},
		"to_lat": {"49.410001"}, "to_lon": {"8.670001"}, "fav_name": {"Home again"},
	})
	body = read(t, resp)
	if !strings.Contains(body, "Already saved as Home.") || strings.Count(body, "data-pick") != 1 {
		t.Errorf("duplicate save:\n%s", body)
	}
	if trigger := resp.Header.Get("HX-Trigger"); !strings.Contains(trigger, `"existed":true`) {
		t.Errorf("HX-Trigger = %q", trigger)
	}

	// Typed text is geocoded, and the name falls back to the place name.
	resp = do(t, srv, http.MethodPost, "/favourites", url.Values{
		"field": {"to"}, "to_label": {"Heidelberg Hbf"},
	})
	body = read(t, resp)
	for _, want := range []string{"Saved as Heidelberg Hauptbahnhof.", `data-field="to"`, `data-label="Heidelberg Hauptbahnhof, Heidelberg, Baden-Württemberg, Deutschland"`, `data-lat="49.4034737"`, `data-lon="8.6754223"`} {
		if !strings.Contains(body, want) {
			t.Errorf("geocoded favourite lacks %q:\n%s", want, body)
		}
	}
	if n := atomic.LoadInt32(&up.photonHits); n != 1 {
		t.Errorf("Photon hits = %d, want 1", n)
	}
	if !strings.Contains(up.photonQuery, "q=Heidelberg+Hbf") || !strings.Contains(up.photonQuery, "limit=1") {
		t.Errorf("Photon query = %q", up.photonQuery)
	}

	// A rejected save keeps the list and says what is wrong.
	for _, c := range []struct {
		what string
		form url.Values
		want string
	}{
		{"empty field", url.Values{"field": {"via"}, "via_label": {"  "}}, "Enter a place first."},
		{"name too long", url.Values{"field": {"via"}, "via_label": {"Hbf"}, "via_lat": {"49.4"}, "via_lon": {"8.67"}, "fav_name": {strings.Repeat("ä", 61)}}, "A name is limited to 60 characters."},
		{"nothing found", url.Values{"field": {"via"}, "via_label": {"Atlantis"}}, "Could not find"},
	} {
		if c.what == "nothing found" {
			up.photonBody = `{"features":[]}`
		}
		body = read(t, do(t, srv, http.MethodPost, "/favourites", c.form))
		if !strings.Contains(body, c.want) || strings.Count(body, "data-pick") != 2 {
			t.Errorf("%s: want %q and both favourites:\n%s", c.what, c.want, body)
		}
	}
	up.photonCode = 500
	// A new query: the geocoder keeps the answer for "Atlantis" in its cache.
	if body = read(t, do(t, srv, http.MethodPost, "/favourites", url.Values{"field": {"via"}, "via_label": {"Lemuria"}})); !strings.Contains(body, "Could not look up") {
		t.Errorf("geocoder failure:\n%s", body)
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/favourites?field=evil"},
		{http.MethodPost, "/favourites"},
		{http.MethodDelete, "/favourites/" + homeID + "?field=evil"},
	} {
		var form url.Values
		if c.method == http.MethodPost {
			form = url.Values{"field": {"evil"}, "evil_label": {"x"}}
		}
		resp = do(t, srv, c.method, c.path, form)
		read(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s %s: HTTP %d, want 400", c.method, c.path, resp.StatusCode)
		}
	}

	// Deleting takes the entry out and leaves the other one.
	body = read(t, do(t, srv, http.MethodDelete, "/favourites/"+homeID+"?field=from", nil))
	if strings.Contains(body, "data-pick") && strings.Contains(body, "Home<small>") {
		t.Errorf("deleted favourite is still listed:\n%s", body)
	}
	if !strings.Contains(body, "Heidelberg Hauptbahnhof") || strings.Count(body, "data-pick") != 1 {
		t.Errorf("delete lost the other favourite:\n%s", body)
	}
	for _, path := range []string{"/favourites/" + homeID + "?field=from", "/favourites/20251212-100000-abcd?field=from"} {
		if body = read(t, do(t, srv, http.MethodDelete, path, nil)); !strings.Contains(body, "That favourite no longer exists.") {
			t.Errorf("delete %s:\n%s", path, body)
		}
	}

	// The list is on disk: a new app on the same directory reads it.
	restarted, _ := newTestAppIn(t, dir)
	body = read(t, do(t, restarted, http.MethodGet, "/favourites?field=via", nil))
	if !strings.Contains(body, `data-field="via"`) || !strings.Contains(body, "Heidelberg Hauptbahnhof") {
		t.Errorf("list after restart:\n%s", body)
	}
}

func ridePayload() map[string]any {
	var samples []map[string]any
	for i := 0; i < 10; i++ {
		power, hr := 200, 140
		samples = append(samples, map[string]any{
			"ts": 1765560000000 + i*1000, "lat": 49.41461 + float64(i)*0.0001, "lon": 8.681495,
			"ele": 100 + float64(i)*0.5, "dist": i * 8.0, "speed": 8.0, "power": power,
			"cadence": 90, "hr": hr, "grade": 2.0,
		})
	}
	return map[string]any{
		"name": "Evening ride", "routeId": "20251212-160000-abcd", "routeName": "Hbf → Königstuhl",
		"timerMs": 9000, "timeZone": "Europe/Berlin", "samples": samples,
		"events": []map[string]any{{"ts": 1765560000000, "type": "start"}, {"ts": 1765560009000, "type": "stop"}},
	}
}

func postRide(t *testing.T, srv *httptest.Server, payload any) (*http.Response, string) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/api/rides", strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp, read(t, resp)
}

func TestRideSavesLoadFromSettingsFTP(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	set := settings.Defaults()
	set.FTPW = 200
	if body := read(t, do(t, srv, http.MethodPost, "/settings", url.Values{
		"riderKg": {"75"}, "bikeKg": {"10"}, "maxGrade": {"10"},
		"crr": {"0.004"}, "estPowerW": {"150"}, "ftpW": {"200"},
		"brouterUrl": {set.BRouterURL},
	})); !strings.Contains(body, "Settings saved.") {
		t.Fatalf("settings save failed: %s", body)
	}

	// A ride long enough to clear the 30 s power minimum, all at 200 W.
	payload := ridePayload()
	var samples []map[string]any
	for i := 0; i < 40; i++ {
		samples = append(samples, map[string]any{
			"ts": 1765560000000 + i*1000, "dist": i * 8.0, "power": 200,
		})
	}
	payload["samples"] = samples
	payload["events"] = []map[string]any{
		{"ts": 1765560000000, "type": "start"},
		{"ts": 1765560039000, "type": "stop"},
	}
	payload["timerMs"] = 39_000
	payload["id"] = "20251212-172000-10ad"

	resp, body := postRide(t, srv, payload)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save: HTTP %d\n%s", resp.StatusCode, body)
	}
	got := read(t, do(t, srv, http.MethodGet, "/rides/20251212-172000-10ad", nil))
	if !strings.Contains(got, "Training load") || !strings.Contains(got, "Normalised power") || !strings.Contains(got, "Zone") {
		t.Errorf("ride page lacks load section:\n%s", got)
	}
	// Read the persisted summary from the store directly.
	st, err := ride.NewStore(filepath.Join(dir, "rides"))
	if err != nil {
		t.Fatal(err)
	}
	sum, err := st.GetSummary("20251212-172000-10ad")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Load == nil {
		t.Fatal("stored summary has no load")
	}
	if sum.Load.FTPW != 200 {
		t.Errorf("FTP = %v, want 200 from settings", sum.Load.FTPW)
	}
	if !strings.Contains(got, `<p class="history-total-value">1.00</p>`) {
		t.Errorf("ride page lacks a two-decimal intensity factor:\n%s", got)
	}
	if math.Abs(sum.Load.NP-200) > 0.01 || math.Abs(sum.Load.IF-1) > 0.001 {
		t.Errorf("NP = %v IF = %v, want 200 and 1", sum.Load.NP, sum.Load.IF)
	}
	hist := read(t, do(t, srv, http.MethodGet, "/history", nil))
	if !strings.Contains(hist, "Training stress") || !strings.Contains(hist, `>TSS<`) {
		t.Errorf("history page lacks TSS total or weekly column:\n%s", hist)
	}
}

func TestRideLifecycle(t *testing.T) {
	srv, _ := newTestApp(t)
	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("HTTP %d\n%s", resp.StatusCode, body)
	}
	var created struct {
		ID      string `json:"id"`
		FITURL  string `json:"fitUrl"`
		CardURL string `json:"cardUrl"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.FITURL != "/rides/"+created.ID+"/fit" || created.CardURL != "/rides/"+created.ID+"/card" {
		t.Fatalf("created = %+v", created)
	}

	// The FIT file downloads with the right headers and a FIT header.
	fitReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+created.FITURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	fitResp, err := srv.Client().Do(fitReq)
	if err != nil {
		t.Fatal(err)
	}
	fit, _ := io.ReadAll(fitResp.Body)
	_ = fitResp.Body.Close()
	if fitResp.StatusCode != http.StatusOK {
		t.Fatalf("fit: HTTP %d", fitResp.StatusCode)
	}
	if got := fitResp.Header.Get("Content-Disposition"); got != `attachment; filename="niemandsland-`+created.ID+`.fit"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if len(fit) < 100 || string(fit[8:12]) != ".FIT" {
		t.Fatalf("not a FIT file: %d bytes", len(fit))
	}

	card := read(t, do(t, srv, http.MethodGet, created.CardURL, nil))
	if !strings.Contains(card, "Ride saved.") || !strings.Contains(card, created.FITURL) || !strings.Contains(card, "0.1 km") ||
		!strings.Contains(card, `data-action="strava-upload"`) || !strings.Contains(card, "Upload to Strava") {
		t.Errorf("ride card:\n%s", card)
	}

	list := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil))
	for _, want := range []string{"Evening ride", "0.1 km", "0:09", "200 W", "140 bpm", created.FITURL, `data-action="strava-upload"`} {
		if !strings.Contains(list, want) {
			t.Errorf("rides list lacks %q:\n%s", want, list)
		}
	}
	index := read(t, do(t, srv, http.MethodGet, "/", nil))
	if !strings.Contains(index, "Evening ride") {
		t.Error("index must list the ride")
	}

	after := read(t, do(t, srv, http.MethodDelete, "/rides/"+created.ID, nil))
	if strings.Contains(after, "Evening ride") || !strings.Contains(after, "No rides yet") {
		t.Errorf("delete ride:\n%s", after)
	}
	fitReq, err = http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+created.FITURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	fitResp, err = srv.Client().Do(fitReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, fitResp.Body)
	_ = fitResp.Body.Close()
	if fitResp.StatusCode != http.StatusNotFound {
		t.Errorf("fit after delete: HTTP %d", fitResp.StatusCode)
	}
}

// The file the server hands out is what reaches Strava: decode it with the
// independent reader and check the numbers the rider expects to see.
func TestRideFITContents(t *testing.T) {
	srv, _ := newTestApp(t)
	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save: HTTP %d\n%s", resp.StatusCode, body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}

	fitReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/rides/"+created.ID+"/fit", nil)
	if err != nil {
		t.Fatal(err)
	}
	fitResp, err := srv.Client().Do(fitReq)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(fitResp.Body)
	_ = fitResp.Body.Close()
	msgs := fittest.Parse(t, data)

	// Every sample is a record with its position, power and distance.
	records := fittest.Data(msgs, 20)
	if len(records) != 10 {
		t.Fatalf("%d records, want 10", len(records))
	}
	for i, rec := range records {
		if got, want := rec.U16(t, 7), uint16(200); got != want {
			t.Errorf("record %d power = %d, want %d", i, got, want)
		}
		if got, want := rec.U32(t, 5), uint32(i*8*100); got != want {
			t.Errorf("record %d distance = %d cm, want %d", i, got, want)
		}
		wantLat := int32(math.Round((49.41461 + float64(i)*0.0001) * (1 << 31) / 180))
		if got := rec.I32(t, 0); got != wantLat {
			t.Errorf("record %d lat = %d, want %d", i, got, wantLat)
		}
	}

	// The session carries the totals Strava shows.
	sessions := fittest.Data(msgs, 18)
	if len(sessions) != 1 {
		t.Fatalf("%d sessions, want 1", len(sessions))
	}
	session := sessions[0]
	if got, want := session.U32(t, 9), uint32(72*100); got != want {
		t.Errorf("total_distance = %d, want %d", got, want)
	}
	if got, want := session.U32(t, 8), uint32(9000); got != want {
		t.Errorf("total_timer_time = %d, want %d", got, want)
	}
	if got, want := session.U16(t, 20), uint16(200); got != want {
		t.Errorf("avg_power = %d, want %d", got, want)
	}
	// A ride with a track is virtual: Strava draws the map and keeps it out
	// of the indoor activities.
	if got, want := session.U8(t, 6), uint8(fit.SubSportVirtualActivity); got != want {
		t.Errorf("sub_sport = %d, want %d", got, want)
	}

	// The activity's local timestamp is the last sample in the rider's zone.
	activities := fittest.Data(msgs, 34)
	if len(activities) != 1 {
		t.Fatalf("%d activities, want 1", len(activities))
	}
	utc := fit.Timestamp((1765560000000 + 9000) / 1000)
	if got, want := activities[0].U32(t, 5), utc+3600; got != want {
		t.Errorf("local_timestamp = %d, want %d (Berlin summer time)", got, want)
	}
}

func TestRidesExportZip(t *testing.T) {
	srv, _ := newTestApp(t)
	for i := 0; i < 2; i++ {
		payload := ridePayload()
		payload["name"] = fmt.Sprintf("Ride %d", i)
		payload["id"] = fmt.Sprintf("20251212-17200%d-abc1", i)
		samples := payload["samples"].([]map[string]any)
		start := int64(1765560000000 + i*3600000)
		for j := range samples {
			samples[j]["ts"] = start + int64(j)*1000
		}
		payload["events"] = []map[string]any{{"ts": start, "type": "start"}, {"ts": start + 9000, "type": "stop"}}
		if resp, body := postRide(t, srv, payload); resp.StatusCode != http.StatusCreated {
			t.Fatalf("save %d: HTTP %d\n%s", i, resp.StatusCode, body)
		}
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/rides/export.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("HTTP %d, %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="niemandsland-backup.zip"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		if err := rc.Close(); err != nil {
			t.Error(err)
		}
		files[f.Name] = b
	}
	if len(files) != 8 {
		t.Fatalf("zip holds %d entries, want 8 (manifest, 2 rides x FIT/summary/trace, settings)", len(files))
	}
	var manifest struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(files["manifest.json"], &manifest); err != nil || manifest.Format != "niemandsland-backup" || manifest.Version != 1 {
		t.Errorf("manifest.json = %s, %v", files["manifest.json"], err)
	}
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("20251212-17200%d-abc1", i)
		fit, ok := files[id+".fit"]
		if !ok || len(fit) < 12 || string(fit[8:12]) != ".FIT" {
			t.Errorf("%s.fit is missing or not a FIT file", id)
		}
		meta, ok := files[id+".json"]
		if !ok {
			t.Errorf("%s.json is missing", id)
		}
		var sum map[string]any
		if err := json.Unmarshal(meta, &sum); err != nil || sum["id"] != id {
			t.Errorf("%s.json = %s, %v", id, meta, err)
		}
	}
}

func TestRideListIsNotCapped(t *testing.T) {
	srv, _ := newTestApp(t)
	for i := 0; i < 11; i++ {
		payload := ridePayload()
		payload["id"] = fmt.Sprintf("20251212-%06d-abcd", 120000+i)
		start := int64(1765560000000 + i*3600000)
		for j, s := range payload["samples"].([]map[string]any) {
			s["ts"] = start + int64(j)*1000
		}
		payload["events"] = []map[string]any{{"ts": start, "type": "start"}, {"ts": start + 9000, "type": "stop"}}
		if resp, body := postRide(t, srv, payload); resp.StatusCode != http.StatusCreated {
			t.Fatalf("save %d: HTTP %d\n%s", i, resp.StatusCode, body)
		}
	}
	list := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil))
	if got := strings.Count(list, `class="ride-item"`); got != 11 {
		t.Errorf("rides list shows %d rides, want all 11", got)
	}
}

func TestSettingsSaveFailureIsFormWide(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	// Replace the settings file with a directory: the app still runs, but
	// the next save cannot rename over it.
	path := filepath.Join(dir, "settings.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"riderKg": {"75"}, "bikeKg": {"10"}, "maxGrade": {"10"},
		"crr": {"0.004"}, "estPowerW": {"150"}, "brouterUrl": {"https://example.com/brouter"},
	}
	body := read(t, do(t, srv, http.MethodPost, "/settings", form))
	if !strings.Contains(body, "could not be saved") {
		t.Errorf("save failure is not shown:\n%s", body)
	}
	if strings.Contains(body, `id="set-brouter-error"`) {
		t.Errorf("save failure is blamed on the BRouter field:\n%s", body)
	}
}

func TestRideSaveRetryIsIdempotent(t *testing.T) {
	srv, _ := newTestApp(t)
	payload := ridePayload()
	payload["id"] = "20251212-172000-abc1"

	resp, body := postRide(t, srv, payload)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first save: HTTP %d\n%s", resp.StatusCode, body)
	}
	var first struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &first); err != nil {
		t.Fatal(err)
	}
	if first.ID != payload["id"] {
		t.Fatalf("stored ID = %q, want the chosen one", first.ID)
	}

	// The response was lost; the browser retries the same ride.
	resp, body = postRide(t, srv, payload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry: HTTP %d\n%s", resp.StatusCode, body)
	}
	var retried struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &retried); err != nil || retried.ID != first.ID {
		t.Fatalf("retry id = %q, %v", retried.ID, err)
	}
	if list := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil)); strings.Count(list, `class="ride-item"`) != 1 {
		t.Errorf("retry stored a second ride:\n%s", list)
	}

	// The same ID from a different ride is not that ride: it gets a new ID
	// rather than overwriting the stored one.
	other := ridePayload()
	other["id"] = payload["id"]
	other["name"] = "Morning ride"
	firstSample := other["samples"].([]map[string]any)[0]
	firstSample["ts"] = 1765563600000
	other["events"] = []map[string]any{{"ts": 1765563600000, "type": "start"}, {"ts": 1765563609000, "type": "stop"}}
	for i, s := range other["samples"].([]map[string]any) {
		s["ts"] = 1765563600000 + i*1000
	}
	resp, body = postRide(t, srv, other)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("collision: HTTP %d\n%s", resp.StatusCode, body)
	}
	var collided struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &collided); err != nil || collided.ID == first.ID {
		t.Fatalf("collision reused the stored ID: %q, %v", collided.ID, err)
	}

	// A malformed ID is rejected like any other bad payload.
	bad := ridePayload()
	bad["id"] = "../../etc/passwd"
	resp, body = postRide(t, srv, bad)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad id: HTTP %d\n%s", resp.StatusCode, body)
	}
}

func TestRideCreateInvalid(t *testing.T) {
	srv, _ := newTestApp(t)
	noSamples := ridePayload()
	noSamples["samples"] = []any{}
	backwards := ridePayload()
	backwards["samples"] = []map[string]any{
		{"ts": 1765560000000, "dist": 10.0}, {"ts": 1765560001000, "dist": 5.0},
	}
	for name, payload := range map[string]any{"no samples": noSamples, "distance backwards": backwards} {
		resp, body := postRide(t, srv, payload)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: HTTP %d\n%s", name, resp.StatusCode, body)
		}
		var e struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal([]byte(body), &e); err != nil || e.Error == "" {
			t.Errorf("%s: error body = %q", name, body)
		}
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/api/rides", strings.NewReader("{not json"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	read(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("malformed JSON: HTTP %d", resp.StatusCode)
	}
	if list := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil)); !strings.Contains(list, "No rides yet") {
		t.Error("rejected rides must not be stored")
	}
}

func TestSettings(t *testing.T) {
	srv, up := newTestApp(t)

	body := read(t, do(t, srv, http.MethodGet, "/settings", nil))
	for _, want := range []string{`id="settings-form"`, `name="riderKg"`, `value="75"`, `name="brouterUrl"`, `value="` + up.brouter.URL + `/brouter"`, `0.37 kg/m`, `name="units"`, `<option value="metric" selected>`} {
		if !strings.Contains(body, want) {
			t.Errorf("settings form lacks %q:\n%s", want, body)
		}
	}

	saved := read(t, do(t, srv, http.MethodPost, "/settings", url.Values{
		"riderKg": {"80"}, "bikeKg": {"9"}, "maxGrade": {"8"}, "crr": {"0.0045"},
		"estPowerW": {"200"}, "brouterUrl": {"http://localhost:17777/brouter"},
	}))
	for _, want := range []string{"Settings saved.", `hx-swap-oob="true"`, `value="80"`, `&#34;cw&#34;:0.3916`, `&#34;estPowerW&#34;:200`} {
		if !strings.Contains(saved, want) {
			t.Errorf("saved form lacks %q:\n%s", want, saved)
		}
	}
	body = read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(body, `value="80"`) || !strings.Contains(body, "localhost:17777") {
		t.Errorf("settings were not persisted:\n%s", body)
	}
	if strings.Contains(body, `name="mapTileUrl"`) || strings.Contains(body, `name="mapApiKey"`) || strings.Contains(body, `name="mapAttribution"`) {
		t.Errorf("the settings form must not offer map tiles:\n%s", body)
	}
	index := read(t, do(t, srv, http.MethodGet, "/", nil))
	if !strings.Contains(index, `data-boot="{&#34;riderKg&#34;:80,`) {
		t.Error("index must carry the saved settings")
	}
	if strings.Contains(index, "&#34;mapTileUrl&#34;") || strings.Contains(index, "&#34;mapApiKey&#34;") || strings.Contains(index, "&#34;mapAttribution&#34;") {
		t.Error("the page must not carry map provider settings")
	}

	bad := read(t, do(t, srv, http.MethodPost, "/settings", url.Values{
		"riderKg": {"5"}, "bikeKg": {"9"}, "maxGrade": {"8"}, "crr": {"0.004"},
		"estPowerW": {"150"}, "brouterUrl": {"file:///etc/passwd"},
	}))
	for _, want := range []string{"between 20 and 250", `aria-invalid="true"`, "http:// or https://", `value="5"`} {
		if !strings.Contains(bad, want) {
			t.Errorf("invalid form lacks %q:\n%s", want, bad)
		}
	}
	if strings.Contains(bad, "Settings saved.") {
		t.Error("invalid settings must not be reported as saved")
	}
	body = read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(body, `value="80"`) {
		t.Error("invalid settings must not overwrite the stored ones")
	}

	nan := read(t, do(t, srv, http.MethodPost, "/settings", url.Values{
		"riderKg": {"NaN"}, "bikeKg": {"9"}, "maxGrade": {"8"}, "crr": {"0.004"},
		"estPowerW": {"150"}, "brouterUrl": {"https://brouter.de/brouter"},
	}))
	if !strings.Contains(nan, "Enter a number.") {
		t.Errorf("NaN weight:\n%s", nan)
	}
}

func TestImperialUnits(t *testing.T) {
	dir := t.TempDir()
	srv, up := newTestAppIn(t, dir)

	// Saving the unit setting persists it and reaches the boot JSON and the
	// markup labels.
	saved := read(t, do(t, srv, http.MethodPost, "/settings", url.Values{
		"riderKg": {"75"}, "bikeKg": {"10"}, "maxGrade": {"10"}, "crr": {"0.004"},
		"estPowerW": {"150"}, "brouterUrl": {up.brouter.URL + "/brouter"}, "units": {"imperial"},
	}))
	for _, want := range []string{"Settings saved.", `<option value="imperial" selected>`, `&#34;units&#34;:&#34;imperial&#34;`} {
		if !strings.Contains(saved, want) {
			t.Errorf("saved imperial form lacks %q:\n%s", want, saved)
		}
	}
	form := read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(form, `<option value="imperial" selected>`) {
		t.Errorf("the stored unit choice is not selected:\n%s", form)
	}

	// Route card, its chart labels and the saved-route row are converted; the
	// stored route itself stays metric.
	card := read(t, do(t, srv, http.MethodPost, "/routes", planForm()))
	for _, want := range []string{
		`0.5 mi · 131 ft up`,
		`0.5 mi with 131 ft of climbing`,
		`class="route-item-meta">0.5 mi · 131 ft up`,
		`data-route="`,
	} {
		if !strings.Contains(card, want) {
			t.Errorf("imperial route card lacks %q:\n%s", want, card)
		}
	}
	// The stored route stays metric: the embedded JSON and the GPX file are
	// in metres regardless of the display choice.
	m := routeIDRe.FindStringSubmatch(card)
	if m == nil {
		t.Fatal("no route ID in the card")
	}
	gpxResp := do(t, srv, http.MethodGet, "/routes/"+m[1]+"/gpx", nil)
	gpx := read(t, gpxResp)
	if !strings.Contains(gpx, "<gpx") || !strings.Contains(gpx, "<ele>110</ele>") {
		t.Errorf("the GPX must stay metric (metres): %.300s", gpx)
	}

	// A saved ride list and history page use the same units.
	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}
	list := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil))
	if !strings.Contains(list, "0.0 mi") || strings.Contains(list, "0.1 km") {
		t.Errorf("imperial ride row:\n%s", list)
	}
	history := read(t, do(t, srv, http.MethodGet, "/history", nil))
	if !strings.Contains(history, "Weekly distance (mi)") || !strings.Contains(history, "Weekly ascent (ft)") {
		t.Errorf("history headings are not imperial:\n%s", history)
	}
	if !strings.Contains(history, `<body data-history="on" data-units="imperial">`) {
		t.Errorf("history page does not carry the unit mode")
	}

	// An invalid unit choice is rejected without touching the stored ones.
	bad := read(t, do(t, srv, http.MethodPost, "/settings", url.Values{
		"riderKg": {"75"}, "bikeKg": {"10"}, "maxGrade": {"10"}, "crr": {"0.004"},
		"estPowerW": {"150"}, "brouterUrl": {up.brouter.URL + "/brouter"}, "units": {"yards"},
	}))
	if !strings.Contains(bad, "Units must be metric or imperial") || strings.Contains(bad, "Settings saved.") {
		t.Errorf("invalid units save:\n%s", bad)
	}
}

func TestPlanRouteUsesSavedBRouterAddress(t *testing.T) {
	srv, up := newTestApp(t)
	form := url.Values{
		"riderKg": {"75"}, "bikeKg": {"10"}, "maxGrade": {"10"}, "crr": {"0.004"},
		"estPowerW": {"150"}, "brouterUrl": {"http://127.0.0.1:1/brouter"},
	}
	// An address nothing listens on makes planning fail without a round trip.
	do(t, srv, http.MethodPost, "/settings", form)
	body := read(t, do(t, srv, http.MethodPost, "/routes", planForm()))
	if !strings.Contains(body, "could not be planned") || !strings.Contains(body, "Could not reach 127.0.0.1:1.") || strings.Contains(body, "lonlats=") {
		t.Errorf("the message must name the host without the whole URL")
		t.Errorf("planning must use the saved address:\n%s", body)
	}
	if atomic.LoadInt32(&up.brouterHits) != 0 {
		t.Error("the fake BRouter must not be called")
	}

	form.Set("brouterUrl", up.brouter.URL+"/brouter")
	do(t, srv, http.MethodPost, "/settings", form)
	if body = read(t, do(t, srv, http.MethodPost, "/routes", planForm())); !strings.Contains(body, "route-card") {
		t.Fatalf("route not planned:\n%s", body)
	}
	if atomic.LoadInt32(&up.brouterHits) != 1 {
		t.Errorf("BRouter hits = %d, want 1", up.brouterHits)
	}
}

func TestCrossSiteRequestsAreRefused(t *testing.T) {
	srv, _ := newTestApp(t)
	for _, headers := range []map[string]string{
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "same-site"},
		{"Origin": "http://evil.example"},
		{"Origin": "null"},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/routes", strings.NewReader(planForm().Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		read(t, resp)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%v: HTTP %d, want 403", headers, resp.StatusCode)
		}
	}

	// Same-origin requests pass.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/routes", strings.NewReader(planForm().Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", srv.URL)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body := read(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "route-card") {
		t.Errorf("same-origin request: HTTP %d\n%s", resp.StatusCode, body)
	}

	// A read-only cross-site request is harmless and allowed.
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	read(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("cross-site GET: HTTP %d", resp.StatusCode)
	}
}

func TestFragmentsRedirectPlainRequests(t *testing.T) {
	srv, _ := newTestApp(t)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, path := range []string{"/settings", "/partials/rides", "/partials/routes", "/partials/route-empty", "/geocode?field=from&from_label=Heidelberg", "/favourites?field=from"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		read(t, resp)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
			t.Errorf("%s: HTTP %d, Location %q", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}

	// Saving and deleting are fragments too.
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/favourites"},
		{http.MethodDelete, "/favourites/20251212-100000-abcd"},
	} {
		method, path := c.method, c.path
		req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader("field=from&from_label=Hbf"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		read(t, resp)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
			t.Errorf("%s %s: HTTP %d, Location %q", method, path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
}

func TestSentence(t *testing.T) {
	tests := map[string]string{
		"ride has no samples": "Ride has no samples.",
		"already done.":       "Already done.",
		"":                    "Something went wrong.",
		"   spaced out  ":     "Spaced out.",
		"über":                "Über.",
		"what?":               "What?",
		"no route found!":     "No route found!",
	}
	for in, want := range tests {
		if got := sentence(in); got != want {
			t.Errorf("sentence(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShortLabel(t *testing.T) {
	tests := map[string]string{
		"Hbf, Heidelberg":               "Hbf",
		"Königstuhl":                    "Königstuhl",
		"  Spaced , City":               "Spaced",
		"":                              "Unnamed place",
		", leading comma":               "Unnamed place",
		strings.Repeat("x", 70) + ", y": strings.Repeat("x", 60) + "…",
	}
	for in, want := range tests {
		if got := shortLabel(geo.Place{Label: in}); got != want {
			t.Errorf("shortLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
