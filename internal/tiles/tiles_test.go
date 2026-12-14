package tiles

import (
	"bytes"
	"errors"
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
	srv         *httptest.Server
	hits        int32
	lastPath    string
	lastReferer string
	lastAgent   string
	content     string
	body        []byte
	status      int
}

func newUpstream(t *testing.T) *upstream {
	t.Helper()
	u := &upstream{content: "image/png", body: png, status: http.StatusOK}
	u.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&u.hits, 1)
		u.lastPath = r.URL.Path
		u.lastReferer = r.Header.Get("Referer")
		u.lastAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", u.content)
		w.WriteHeader(u.status)
		_, _ = w.Write(u.body)
	}))
	t.Cleanup(u.srv.Close)
	return u
}

// newHandler points the handler at the test server.
func newHandler(t *testing.T, u *upstream) *Handler {
	t.Helper()
	h := NewHandler(t.TempDir(), u.srv.Client(), log.New(io.Discard, "", 0))
	h.upstream = u.srv.URL + "/{z}/{x}/{y}.png"
	return h
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return rec
}

// tilePath builds the URL the browser uses for a tile.
func tilePath(z, x, y int) string {
	return "/tiles/" + SetOSM + "/" + strconv.Itoa(z) + "/" + strconv.Itoa(x) + "/" + strconv.Itoa(y) + ".png"
}

type failingTransport struct{ calls int32 }

func (f *failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	atomic.AddInt32(&f.calls, 1)
	return nil, errors.New("no network")
}

func TestUnreachableProviderIsNotAskedForEveryTile(t *testing.T) {
	ft := &failingTransport{}
	h := NewHandler(t.TempDir(), &http.Client{Transport: ft}, log.New(io.Discard, "", 0))
	if rec := get(t, h, tilePath(1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Fatalf("first tile: status = %d, want 502", rec.Code)
	}
	// A map view asks for dozens at once; the second tile must not wait out
	// its own timeout against a provider that just failed.
	if rec := get(t, h, tilePath(1, 1, 0)); rec.Code != http.StatusBadGateway {
		t.Fatalf("second tile: status = %d, want 502", rec.Code)
	}
	if n := atomic.LoadInt32(&ft.calls); n != 1 {
		t.Errorf("provider was called %d times, want 1 during the backoff window", n)
	}
}

func TestTileIsFetchedOnceAndCached(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)

	rec := get(t, h, tilePath(1, 0, 1))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), png) {
		t.Error("body is not the provider's tile")
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Errorf("content type = %q", got)
	}
	// The tile policy asks for at least seven days; the browser caches it.
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=604800" {
		t.Errorf("cache control = %q", got)
	}
	if u.lastPath != "/1/0/1.png" {
		t.Errorf("provider saw %q", u.lastPath)
	}

	if rec = get(t, h, tilePath(1, 0, 1)); rec.Code != http.StatusOK {
		t.Fatalf("second request: status = %d", rec.Code)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 1 {
		t.Errorf("provider hits = %d, want 1", hits)
	}
}

func TestTheTileSetIsPartOfThePath(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)

	// The old Stadia sets are gone: no page may be served from them and
	// their tiles must never answer as OpenStreetMap tiles.
	for _, old := range []string{"/tiles/dark/1/0/1.png", "/tiles/light/1/0/1.png"} {
		if rec := get(t, h, old); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", old, rec.Code)
		}
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 0 {
		t.Errorf("provider hits = %d, want 0", hits)
	}

	if rec := get(t, h, tilePath(1, 0, 1)); rec.Code != http.StatusOK {
		t.Fatalf("osm tile: status = %d", rec.Code)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 1 {
		t.Errorf("provider hits = %d, want 1", hits)
	}
}

func TestCachedTileSurvivesAnOfflineProvider(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)
	if rec := get(t, h, tilePath(0, 0, 0)); rec.Code != http.StatusOK {
		t.Fatalf("first request: status = %d", rec.Code)
	}

	u.srv.Close()
	if rec := get(t, h, tilePath(0, 0, 0)); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), png) {
		t.Errorf("cached tile: status = %d", rec.Code)
	}
	if rec := get(t, h, tilePath(1, 1, 1)); rec.Code != http.StatusBadGateway {
		t.Errorf("uncached tile while offline: status = %d, want 502", rec.Code)
	}
}

func TestProviderProblemsAreNotCached(t *testing.T) {
	u := newUpstream(t)
	u.status = http.StatusForbidden
	h := newHandler(t, u)
	if rec := get(t, h, tilePath(1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}

	u.status = http.StatusOK
	u.content = "text/html"
	if rec := get(t, h, tilePath(1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Errorf("HTML answer: status = %d, want 502", rec.Code)
	}

	u.content = "image/png"
	if rec := get(t, h, tilePath(1, 0, 0)); rec.Code != http.StatusOK {
		t.Errorf("good tile after failures: status = %d, want 200", rec.Code)
	}
	if hits := atomic.LoadInt32(&u.hits); hits != 3 {
		t.Errorf("provider hits = %d, want 3 (failures are not cached)", hits)
	}
}

// A provider can answer 200 with an image content type but something else
// in the body, for example a notice or an error page. That is no tile.
func TestProviderAnswersThatAreNotImagesAreNotCached(t *testing.T) {
	u := newUpstream(t)
	u.body = []byte("<html>API key required</html>")
	h := newHandler(t, u)
	if rec := get(t, h, tilePath(1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Fatalf("non-image body: status = %d, want 502", rec.Code)
	}

	u.body = png
	if rec := get(t, h, tilePath(1, 0, 0)); rec.Code != http.StatusOK {
		t.Errorf("real tile after a notice: status = %d, want 200", rec.Code)
	}
}

// The tile policy asks the proxy to identify the app and pass the address
// the tile is used at on, instead of blanking it.
func TestTheProviderSeesWhoAsks(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tilePath(1, 0, 0), nil)
	req.Host = "bike.example:8443"
	req.TLS = nil
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if u.lastReferer != "http://bike.example:8443/" {
		t.Errorf("referer = %q", u.lastReferer)
	}
	if !strings.Contains(u.lastAgent, "niemandsland") || !strings.Contains(u.lastAgent, "github.com/isotop7/niemandsland") {
		t.Errorf("user agent = %q", u.lastAgent)
	}

	// A request without a host sends no referer rather than a broken one.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, tilePath(1, 0, 1), nil)
	req.Host = ""
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("second request: status = %d", rec.Code)
	}
	if u.lastReferer != "" {
		t.Errorf("referer without a host = %q", u.lastReferer)
	}
}

func TestOnlyHTTPSProviders(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)
	h.upstream = "http://tiles.example/{z}/{x}/{y}.png"
	if rec := get(t, h, tilePath(1, 0, 0)); rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}

func TestRefusedPaths(t *testing.T) {
	u := newUpstream(t)
	h := newHandler(t, u)
	paths := []string{
		"/tiles/osm/1/2/0.png",  // x is out of range at zoom 1
		"/tiles/osm/1/0/2.png",  // y is out of range
		"/tiles/osm/20/0/0.png", // past the supported zoom
		"/tiles/osm/-1/0/0.png", // negative
		"/tiles/osm/a/0/0.png",  // not a number
		"/tiles/osm/1/0/0.jpeg", // not a PNG request
		"/tiles/osm/1/0.png",    // missing a part
		"/tiles/osm/1/0/../../x.png",
		"/tiles/osm/1/0/0.png/", // trailing part
		"/tiles/1/0/0.png",      // no set: an old page
		"/tiles/dark/1/0/0.png", // the old Stadia sets
		"/tiles/light/1/0/0.png",
		"/tiles/sepia/1/0/0.png", // not a set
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
