package tiles

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"niemandsland/internal/settings"
)

var png = []byte("\x89PNG\r\n\x1a\nnot really a png, but the proxy does not care")

type upstream struct {
	srv      *httptest.Server
	hits     int32
	lastPath string
	lastKey  string
	content  string
	status   int
}

func newUpstream(t *testing.T) *upstream {
	t.Helper()
	u := &upstream{content: "image/png", status: http.StatusOK}
	u.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&u.hits, 1)
		u.lastPath = r.URL.Path
		u.lastKey = r.URL.Query().Get("key")
		w.Header().Set("Content-Type", u.content)
		w.WriteHeader(u.status)
		w.Write(png)
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func newHandler(t *testing.T, u *upstream, set settings.Settings) *Handler {
	t.Helper()
	return NewHandler(t.TempDir(), u.srv.Client(), func() (settings.Settings, error) { return set, nil }, log.New(io.Discard, "", 0))
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// tilePath builds the URL the browser uses for a tile of set.
func tilePath(set settings.Settings, z, x, y int) string {
	return "/tiles/" + Version(set.MapTileURL, set.MapAPIKey) + "/" + strconv.Itoa(z) + "/" +
		strconv.Itoa(x) + "/" + strconv.Itoa(y) + ".png"
}

func keyedSettings(url string) settings.Settings {
	set := settings.Defaults()
	set.MapTileURL = url + "/{z}/{x}/{y}.png?key={key}"
	set.MapAPIKey = "k 1"
	return set
}

func TestTileIsFetchedOnceAndCached(t *testing.T) {
	u := newUpstream(t)
	set := keyedSettings(u.srv.URL)
	h := newHandler(t, u, set)

	rec := get(t, h, tilePath(set, 1, 0, 1))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), png) {
		t.Error("body is not the provider's tile")
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Errorf("content type = %q", got)
	}
	if u.lastPath != "/1/0/1.png" || u.lastKey != "k 1" {
		t.Errorf("provider saw %q key %q", u.lastPath, u.lastKey)
	}

	if rec = get(t, h, tilePath(set, 1, 0, 1)); rec.Code != http.StatusOK {
		t.Fatalf("second request: status = %d", rec.Code)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 1 {
		t.Errorf("provider hits = %d, want 1", hits)
	}
}

func TestCachedTileSurvivesAnOfflineProvider(t *testing.T) {
	u := newUpstream(t)
	set := keyedSettings(u.srv.URL)
	h := newHandler(t, u, set)
	if rec := get(t, h, tilePath(set, 0, 0, 0)); rec.Code != http.StatusOK {
		t.Fatalf("first request: status = %d", rec.Code)
	}

	u.srv.Close()
	if rec := get(t, h, tilePath(set, 0, 0, 0)); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), png) {
		t.Errorf("cached tile: status = %d", rec.Code)
	}
	if rec := get(t, h, tilePath(set, 1, 1, 1)); rec.Code != http.StatusBadGateway {
		t.Errorf("uncached tile while offline: status = %d, want 502", rec.Code)
	}
}

func TestProviderProblemsAreNotCached(t *testing.T) {
	u := newUpstream(t)
	u.status = http.StatusForbidden
	set := keyedSettings(u.srv.URL)
	h := newHandler(t, u, set)
	if rec := get(t, h, tilePath(set, 1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}

	u.status = http.StatusOK
	u.content = "text/html"
	if rec := get(t, h, tilePath(set, 1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Errorf("HTML answer: status = %d, want 502", rec.Code)
	}

	u.content = "image/png"
	if rec := get(t, h, tilePath(set, 1, 0, 0)); rec.Code != http.StatusOK {
		t.Errorf("good tile after failures: status = %d, want 200", rec.Code)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 3 {
		t.Errorf("provider hits = %d, want 3 (failures are not cached)", hits)
	}
}

func TestKeyIsRequiredWhenTheURLAsksForOne(t *testing.T) {
	u := newUpstream(t)
	set := keyedSettings(u.srv.URL)
	set.MapAPIKey = ""
	h := newHandler(t, u, set)
	if rec := get(t, h, tilePath(set, 1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 0 {
		t.Errorf("provider hits = %d, want 0", hits)
	}
}

func TestOnlyHTTPSProviders(t *testing.T) {
	u := newUpstream(t)
	set := settings.Defaults()
	set.MapTileURL = "http://tiles.example/{z}/{x}/{y}.png"
	h := newHandler(t, u, set)
	if rec := get(t, h, tilePath(set, 1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}

func TestRefusedPaths(t *testing.T) {
	u := newUpstream(t)
	set := keyedSettings(u.srv.URL)
	h := newHandler(t, u, set)
	v := Version(set.MapTileURL, set.MapAPIKey)
	paths := []string{
		"/tiles/" + v + "/1/2/0.png",  // x is out of range at zoom 1
		"/tiles/" + v + "/1/0/2.png",  // y is out of range
		"/tiles/" + v + "/20/0/0.png", // past the supported zoom
		"/tiles/" + v + "/-1/0/0.png", // negative
		"/tiles/" + v + "/a/0/0.png",  // not a number
		"/tiles/" + v + "/1/0/0.jpeg", // not a PNG request
		"/tiles/" + v + "/1/0.png",    // missing a part
		"/tiles/" + v + "/1/0/../../x.png",
		"/tiles/1/0/0.png",                    // no version: an old page
		"/tiles/ZZZ/1/0/0.png",                // not a version
		"/tiles/000000000000000000/1/0/0.png", // too long
	}
	for _, path := range paths {
		if rec := get(t, h, path); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
		}
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 0 {
		t.Errorf("provider hits = %d, want 0", hits)
	}
}

func TestStaleVersionIsRefused(t *testing.T) {
	u := newUpstream(t)
	set := keyedSettings(u.srv.URL)
	h := newHandler(t, u, set)
	other := set
	other.MapAPIKey = "another key"
	if rec := get(t, h, tilePath(other, 1, 0, 0)); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 0 {
		t.Errorf("provider hits = %d, want 0", hits)
	}
}

func TestVersionChangesWithProviderAndKey(t *testing.T) {
	a := Version("https://a/{z}/{x}/{y}.png", "")
	b := Version("https://b/{z}/{x}/{y}.png", "")
	c := Version("https://a/{z}/{x}/{y}.png", "key")
	if a == b || a == c || len(a) != 12 {
		t.Errorf("versions: %q %q %q", a, b, c)
	}
}

func TestTileURL(t *testing.T) {
	got, err := tileURL("https://{s}.example/{z}/{x}/{y}{r}.png?key={key}", "a b", 12, 3, 4)
	if err != nil {
		t.Fatal(err)
	}
	// (x+y)%3 picks the subdomain letter; the key is escaped for path and query.
	want := "https://b.example/12/3/4.png?key=a%20b"
	if got != want {
		t.Errorf("URL = %q, want %q", got, want)
	}

	if _, err := tileURL("http://example/{z}/{x}/{y}.png", "", 1, 0, 0); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Errorf("plain HTTP: %v", err)
	}
	if _, err := tileURL("https://example/{z}/{x}/{y}.png?key={key}", "", 1, 0, 0); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Errorf("missing key: %v", err)
	}
}
