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
)

var png = []byte("\x89PNG\r\n\x1a\nnot really a png, but the proxy does not care")

type upstream struct {
	srv      *httptest.Server
	hits     int32
	lastPath string
	content  string
	status   int
}

func newUpstream(t *testing.T) *upstream {
	t.Helper()
	u := &upstream{content: "image/png", status: http.StatusOK}
	u.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&u.hits, 1)
		u.lastPath = r.URL.Path
		w.Header().Set("Content-Type", u.content)
		w.WriteHeader(u.status)
		w.Write(png)
	}))
	t.Cleanup(u.srv.Close)
	return u
}

// newHandler points both themes at the test server, one path each.
func newHandler(t *testing.T, u *upstream) *Handler {
	t.Helper()
	h := NewHandler(t.TempDir(), u.srv.Client(), log.New(io.Discard, "", 0))
	h.upstream[ThemeDark] = u.srv.URL + "/" + ThemeDark + "/{z}/{x}/{y}.png"
	h.upstream[ThemeLight] = u.srv.URL + "/" + ThemeLight + "/{z}/{x}/{y}.png"
	return h
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// tilePath builds the URL the browser uses for a tile.
func tilePath(theme string, z, x, y int) string {
	return "/tiles/" + theme + "/" + strconv.Itoa(z) + "/" + strconv.Itoa(x) + "/" + strconv.Itoa(y) + ".png"
}

func TestTileIsFetchedOnceAndCached(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)

	rec := get(t, h, tilePath(ThemeDark, 1, 0, 1))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), png) {
		t.Error("body is not the provider's tile")
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Errorf("content type = %q", got)
	}
	if u.lastPath != "/dark/1/0/1.png" {
		t.Errorf("provider saw %q", u.lastPath)
	}

	if rec = get(t, h, tilePath(ThemeDark, 1, 0, 1)); rec.Code != http.StatusOK {
		t.Fatalf("second request: status = %d", rec.Code)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 1 {
		t.Errorf("provider hits = %d, want 1", hits)
	}
}

func TestThemesHaveTheirOwnTiles(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)

	if rec := get(t, h, tilePath(ThemeDark, 2, 1, 1)); rec.Code != http.StatusOK {
		t.Fatalf("dark tile: status = %d", rec.Code)
	}
	if rec := get(t, h, tilePath(ThemeLight, 2, 1, 1)); rec.Code != http.StatusOK {
		t.Fatalf("light tile: status = %d", rec.Code)
	}
	if u.lastPath != "/light/2/1/1.png" {
		t.Errorf("provider saw %q", u.lastPath)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 2 {
		t.Errorf("provider hits = %d, want 2: the sets must not share a cache", hits)
	}
}

func TestCachedTileSurvivesAnOfflineProvider(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)
	if rec := get(t, h, tilePath(ThemeLight, 0, 0, 0)); rec.Code != http.StatusOK {
		t.Fatalf("first request: status = %d", rec.Code)
	}

	u.srv.Close()
	if rec := get(t, h, tilePath(ThemeLight, 0, 0, 0)); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), png) {
		t.Errorf("cached tile: status = %d", rec.Code)
	}
	if rec := get(t, h, tilePath(ThemeLight, 1, 1, 1)); rec.Code != http.StatusBadGateway {
		t.Errorf("uncached tile while offline: status = %d, want 502", rec.Code)
	}
}

func TestProviderProblemsAreNotCached(t *testing.T) {
	u := newUpstream(t)
	u.status = http.StatusForbidden
	h := newHandler(t, u)
	if rec := get(t, h, tilePath(ThemeDark, 1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}

	u.status = http.StatusOK
	u.content = "text/html"
	if rec := get(t, h, tilePath(ThemeDark, 1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Errorf("HTML answer: status = %d, want 502", rec.Code)
	}

	u.content = "image/png"
	if rec := get(t, h, tilePath(ThemeDark, 1, 0, 0)); rec.Code != http.StatusOK {
		t.Errorf("good tile after failures: status = %d, want 200", rec.Code)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 3 {
		t.Errorf("provider hits = %d, want 3 (failures are not cached)", hits)
	}
}

func TestOnlyHTTPSProviders(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)
	h.upstream[ThemeDark] = "http://tiles.example/{z}/{x}/{y}.png"
	if rec := get(t, h, tilePath(ThemeDark, 1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}

func TestRefusedPaths(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)
	paths := []string{
		"/tiles/dark/1/2/0.png",  // x is out of range at zoom 1
		"/tiles/dark/1/0/2.png",  // y is out of range
		"/tiles/dark/20/0/0.png", // past the supported zoom
		"/tiles/dark/-1/0/0.png", // negative
		"/tiles/dark/a/0/0.png",  // not a number
		"/tiles/dark/1/0/0.jpeg", // not a PNG request
		"/tiles/dark/1/0.png",    // missing a part
		"/tiles/dark/1/0/../../x.png",
		"/tiles/1/0/0.png",       // no theme: an old page
		"/tiles/sepia/1/0/0.png", // not a theme
		"/tiles/dark/1/0/0.png/", // trailing part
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

func TestTileURL(t *testing.T) {
	got, err := tileURL("https://{s}.example/{z}/{x}/{y}{r}.png", 12, 3, 4)
	if err != nil {
		t.Fatal(err)
	}
	// (x+y)%3 picks the subdomain letter; {r} is dropped.
	want := "https://b.example/12/3/4.png"
	if got != want {
		t.Errorf("URL = %q, want %q", got, want)
	}

	if _, err := tileURL("http://example/{z}/{x}/{y}.png", 1, 0, 0); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Errorf("plain HTTP: %v", err)
	}
}
