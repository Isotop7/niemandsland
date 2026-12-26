package geo

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBRouterRoute(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"FeatureCollection","features":[{
			"type":"Feature",
			"geometry":{"type":"LineString","coordinates":[[8.681495,49.41461,114.0],[8.683,49.416,118.5],[8.687872,49.420318,116.0]]},
			"properties":{"track-length":"1472","filtered ascend":"4","plain-ascend":"2","total-time":"264"}
		}]}`))
	}))
	defer srv.Close()

	b := &BRouter{BaseURL: srv.URL + "/brouter", Client: srv.Client()}
	res, err := b.Route(context.Background(), []Place{
		{Label: "A", Lat: 49.41461, Lon: 8.681495},
		{Label: "B", Lat: 49.420318, Lon: 8.687872},
	}, "trekking")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/brouter" {
		t.Errorf("path = %q", gotPath)
	}
	for _, want := range []string{"lonlats=8.681495%2C49.414610%7C8.687872%2C49.420318", "profile=trekking", "format=geojson", "alternativeidx=0"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q lacks %q", gotQuery, want)
		}
	}
	if len(res.Coords) != 3 {
		t.Fatalf("coords = %d", len(res.Coords))
	}
	if res.Coords[1] != (Coord{Lat: 49.416, Lon: 8.683, Ele: 118.5}) {
		t.Errorf("coord[1] = %+v", res.Coords[1])
	}
	if res.Length != 1472 || res.Ascent != 4 || res.Duration != 264 {
		t.Errorf("properties = %.0f m, %.0f m, %.0f s", res.Length, res.Ascent, res.Duration)
	}
}

func TestBRouterLoop(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"FeatureCollection","features":[{
			"type":"Feature",
			"geometry":{"type":"LineString","coordinates":[[8.69,49.41,111.0],[8.68,49.42,120.0],[8.69,49.41,111.0]]},
			"properties":{"track-length":"9642","filtered ascend":"10","total-time":"1654"}
		}]}`))
	}))
	defer srv.Close()

	b := &BRouter{BaseURL: srv.URL + "/brouter", Client: srv.Client()}
	res, err := b.Loop(context.Background(), Place{Label: "A", Lat: 49.41, Lon: 8.69}, "trekking", 1600, 270)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"lonlats=8.690000%2C49.410000",
		"profile=trekking",
		"engineMode=4",
		"roundTripDistance=1600",
		"roundTripPoints=5",
		"direction=270",
		"format=geojson",
	} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q lacks %q", gotQuery, want)
		}
	}
	if res.Length != 9642 || res.Ascent != 10 {
		t.Errorf("properties = %.0f m, %.0f m", res.Length, res.Ascent)
	}
}

func TestBRouterLoopBearingWraps(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"features":[{"geometry":{"coordinates":[[8.69,49.41,100],[8.69,49.41,100]]}}]}`))
	}))
	defer srv.Close()
	b := &BRouter{BaseURL: srv.URL, Client: srv.Client()}
	if _, err := b.Loop(context.Background(), Place{Lat: 49.41, Lon: 8.69}, "trekking", 100, -10); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "direction=350") {
		t.Errorf("query %q lacks a wrapped bearing", gotQuery)
	}
	if _, err := b.Loop(context.Background(), Place{Lat: 49.41, Lon: 8.69}, "trekking", 0, 0); err == nil {
		t.Error("a loop without a radius must fail")
	}
	if _, err := b.Loop(context.Background(), Place{Lat: 49.41, Lon: 8.69}, "nope", 100, 0); err == nil {
		t.Error("an unknown profile must fail")
	}
}

func TestBRouterErrors(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		places  []Place
		profile string
		want    string
	}{
		{
			name: "no elevation", status: 200,
			body:   `{"features":[{"geometry":{"coordinates":[[8.6,49.4],[8.7,49.5]]}}]}`,
			places: twoPlaces(), profile: "trekking", want: "no elevation",
		},
		{
			name: "empty result", status: 200,
			body:   `{"features":[]}`,
			places: twoPlaces(), profile: "trekking", want: "no route",
		},
		{
			name: "plain text error", status: 400,
			body:   "no track found",
			places: twoPlaces(), profile: "trekking", want: "no track found",
		},
		{
			name: "html error page", status: 500,
			body:   "<html><body>Internal Server Error</body></html>",
			places: twoPlaces(), profile: "trekking", want: "HTTP 500",
		},
		{
			name: "garbage", status: 200,
			body:   "not json",
			places: twoPlaces(), profile: "trekking", want: "unreadable",
		},
		{
			name: "unknown profile", status: 200, body: "{}",
			places: twoPlaces(), profile: "car", want: "unknown routing profile",
		},
		{
			name: "single place", status: 200, body: "{}",
			places: []Place{{Lat: 1, Lon: 1}}, profile: "trekking", want: "start and a destination",
		},
		{
			name: "bad coordinate", status: 200, body: "{}",
			places: []Place{{Lat: 99, Lon: 1}, {Lat: 1, Lon: 1}}, profile: "trekking", want: "out of range",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			b := &BRouter{BaseURL: srv.URL, Client: srv.Client()}
			_, err := b.Route(context.Background(), tc.places, tc.profile)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

// BRouter kills a request when its worker pool is full; the retry succeeds.
func TestBRouterRetriesWatchdogKill(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("operation killed by thread-priority-watchdog after 0 seconds.\n"))
			return
		}
		_, _ = w.Write([]byte(`{"features":[{"geometry":{"coordinates":[[8.68,49.41,114.0],[8.69,49.42,118.0]]},"properties":{"track-length":"1300"}}]}`))
	}))
	defer srv.Close()

	b := &BRouter{BaseURL: srv.URL, Client: srv.Client()}
	res, err := b.Route(context.Background(), twoPlaces(), "trekking")
	if err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("calls = %d, want 2", got)
	}
	if res.Length != 1300 {
		t.Errorf("length = %.0f, want 1300", res.Length)
	}
}

// A busy instance must say so instead of leaking the watchdog text, and the
// attempts stay bounded.
func TestBRouterBusyAfterWatchdogKills(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("operation killed by thread-priority-watchdog after 0 seconds.\n"))
	}))
	defer srv.Close()

	b := &BRouter{BaseURL: srv.URL, Client: srv.Client()}
	_, err := b.Route(context.Background(), twoPlaces(), "trekking")
	if err == nil {
		t.Fatal("expected an error")
	}
	var busy *BusyError
	if !errors.As(err, &busy) {
		t.Fatalf("error = %q, want a *BusyError", err)
	}
	if !strings.Contains(err.Error(), "busy") || strings.Contains(err.Error(), "watchdog") {
		t.Errorf("busy message = %q", err)
	}
	if busy.Unwrap() == nil || !strings.Contains(busy.Unwrap().Error(), "thread-priority-watchdog") {
		t.Errorf("cause = %v, want the watchdog error kept for the log", busy.Unwrap())
	}
	if got := calls.Load(); got != brouterAttempts {
		t.Errorf("calls = %d, want %d", got, brouterAttempts)
	}
}

func TestBRouterHonoursContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	b := &BRouter{BaseURL: srv.URL, Client: srv.Client()}
	if _, err := b.Route(ctx, twoPlaces(), "trekking"); err == nil {
		t.Fatal("expected a context error")
	}
}

func twoPlaces() []Place {
	return []Place{{Lat: 49.4, Lon: 8.6}, {Lat: 49.5, Lon: 8.7}}
}

const photonBody = `{"features":[
	{"geometry":{"coordinates":[8.6754223,49.4034737]},
	 "properties":{"name":"Heidelberg Hauptbahnhof","city":"Heidelberg","state":"Baden-Württemberg","country":"Deutschland"}},
	{"geometry":{"coordinates":[8.6,49.4]},
	 "properties":{"street":"Hauptstraße","housenumber":"12","postcode":"69117","city":"Heidelberg","state":"Baden-Württemberg","country":"Deutschland"}},
	{"geometry":{"coordinates":[8.7,49.5]},
	 "properties":{"name":"Königstuhl","city":"Heidelberg","state":"Baden-Württemberg","country":"Deutschland"}}
]}`

func TestPhotonSearch(t *testing.T) {
	var hits int32
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(photonBody))
	}))
	defer srv.Close()

	p := &Photon{BaseURL: srv.URL + "/api/", Client: srv.Client(), Interval: -1}
	res, err := p.Search(context.Background(), "  Heidelberg ", "de", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("results = %d", len(res))
	}
	if !strings.Contains(gotQuery, "lang=de") || !strings.Contains(gotQuery, "limit=3") || !strings.Contains(gotQuery, "q=Heidelberg") {
		t.Errorf("query = %q", gotQuery)
	}
	if res[0].Name != "Heidelberg Hauptbahnhof" {
		t.Errorf("name = %q", res[0].Name)
	}
	if res[0].Label != "Heidelberg Hauptbahnhof, Heidelberg, Baden-Württemberg, Deutschland" {
		t.Errorf("label = %q", res[0].Label)
	}
	if res[0].Lat != 49.4034737 || res[0].Lon != 8.6754223 {
		t.Errorf("coordinates = %.7f, %.7f", res[0].Lat, res[0].Lon)
	}
	if res[1].Name != "Hauptstraße 12" {
		t.Errorf("address name = %q", res[1].Name)
	}
	if res[1].Label != "Hauptstraße 12, 69117 Heidelberg, Baden-Württemberg, Deutschland" {
		t.Errorf("address label = %q", res[1].Label)
	}

	// Same query again is served from the cache.
	if _, err := p.Search(context.Background(), "heidelberg", "de", 3); err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Errorf("server hits = %d, want 1 (second call should be cached)", n)
	}

	// A different limit is a different result, so it must not reuse the
	// cached list: place resolution asks for one, the suggestions for five.
	if _, err := p.Search(context.Background(), "Heidelberg", "de", 1); err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt32(&hits); n != 2 {
		t.Errorf("server hits = %d, want 2 (a different limit is not cached)", n)
	}
}

func TestPhotonSkipsShortQueries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("server must not be called for short queries")
	}))
	defer srv.Close()
	p := &Photon{BaseURL: srv.URL, Client: srv.Client(), Interval: -1}
	res, err := p.Search(context.Background(), "a", "en", 5)
	if err != nil || res != nil {
		t.Errorf("got %v, %v", res, err)
	}
}

func TestPhotonRateLimit(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(photonBody))
	}))
	defer srv.Close()
	p := &Photon{BaseURL: srv.URL, Client: srv.Client(), Interval: 150 * time.Millisecond}
	start := time.Now()
	for _, q := range []string{"one", "two", "three"} {
		if _, err := p.Search(context.Background(), q, "en", 5); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 300*time.Millisecond {
		t.Errorf("three uncached lookups took %v, want at least 300 ms", elapsed)
	}
	if n := atomic.LoadInt32(&hits); n != 3 {
		t.Errorf("hits = %d", n)
	}
}

func TestPhotonErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>bad gateway</html>"))
	}))
	defer srv.Close()
	p := &Photon{BaseURL: srv.URL, Client: srv.Client(), Interval: -1}
	if _, err := p.Search(context.Background(), "Heidelberg", "en", 5); err == nil {
		t.Fatal("expected an error")
	} else if !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("error = %q", err)
	}
}

func TestLangFromAcceptLanguage(t *testing.T) {
	tests := map[string]string{
		"":                         "en",
		"de-DE,de;q=0.9,en;q=0.8":  "de",
		"fr-CA,fr;q=0.9":           "fr",
		"en-US":                    "en",
		"es-ES,es;q=0.9":           "en",
		"nl":                       "en",
		"de;q=0.7, en;q=0.9":       "de",
		"pt-BR,pt;q=0.9,de;q=0.5":  "de", // first supported tag wins
		"it-IT,it;q=0.9,en-US;q=1": "it",
	}
	for header, want := range tests {
		if got := LangFromAcceptLanguage(header); got != want {
			t.Errorf("LangFromAcceptLanguage(%q) = %q, want %q", header, got, want)
		}
	}
}

func TestIsPrivateHost(t *testing.T) {
	for _, h := range []string{"localhost", "foo.localhost", "127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.0.1", "::1", "fe80::1"} {
		if !IsPrivateHost(h) {
			t.Errorf("IsPrivateHost(%q) = false, want true", h)
		}
	}
	for _, h := range []string{"brouter.de", "8.8.8.8", "1.1.1.1"} {
		if IsPrivateHost(h) {
			t.Errorf("IsPrivateHost(%q) = true, want false", h)
		}
	}
}

func TestBRouterClientRefusesPrivateDestinationByDefault(t *testing.T) {
	var hit atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit.Store(true)
	}))
	defer srv.Close()
	b := &BRouter{BaseURL: srv.URL}
	_, err := b.Route(context.Background(), []Place{
		{Label: "A", Lat: 49.4, Lon: 8.6},
		{Label: "B", Lat: 49.41, Lon: 8.61},
	}, "trekking")
	if err == nil {
		t.Fatal("private BRouter destination was allowed")
	}
	if hit.Load() {
		t.Error("the request reached a private destination")
	}
}

func TestBRouterClientIsShared(t *testing.T) {
	b := &BRouter{BaseURL: "https://example.com/brouter"}
	first := b.client()
	if first != b.client() {
		t.Error("guarded client is rebuilt per call")
	}
	p := &BRouter{BaseURL: "http://localhost:17777/brouter", AllowPrivate: true}
	plain := p.client()
	if plain != p.client() {
		t.Error("private client is rebuilt per call")
	}
	if first.Transport == plain.Transport {
		t.Error("the guarded and private clients must not share a transport")
	}
}
