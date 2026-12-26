package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"niemandsland/internal/demo"
)

// refusingTransport fails any outbound request, so the demo tests prove
// that nothing calls BRouter or Photon.
type refusingTransport struct{}

func (refusingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("network disabled in test")
}

func newDemoApp(t *testing.T) *httptest.Server {
	t.Helper()
	app, err := New(Config{
		DataDir:    t.TempDir(),
		Demo:       true,
		HTTPClient: &http.Client{Transport: refusingTransport{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	return srv
}

func TestDemoIndex(t *testing.T) {
	srv := newDemoApp(t)
	resp := do(t, srv, http.MethodGet, "/", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d", resp.StatusCode)
	}
	body := read(t, resp)
	for _, want := range []string{
		`data-demo="on"`,
		`<script src="/static/js/demo-mock.js" defer></script>`,
		`<script src="/static/js/demo.js" defer></script>`,
		`id="demo-banner"`,
		`6/min route plans, 3/min loop suggestions, 20/min place searches`,
		`data-demo-route="` + demo.SampleID + `"`,
		demo.SampleName,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestDemoMockScriptServed(t *testing.T) {
	srv := newDemoApp(t)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/static/js/demo-mock.js", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "requestDevice") {
		t.Errorf("mock script has no requestDevice")
	}
}

func TestDemoHasSampleRoute(t *testing.T) {
	srv := newDemoApp(t)
	resp := do(t, srv, http.MethodGet, "/routes/"+demo.SampleID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sample route: HTTP %d", resp.StatusCode)
	}
	body := read(t, resp)
	for _, want := range []string{`data-route-id="` + demo.SampleID + `"`, demo.SampleName} {
		if !strings.Contains(body, want) {
			t.Errorf("sample route card missing %q", want)
		}
	}
}

func TestDemoRefusesNetworkServices(t *testing.T) {
	srv := newDemoApp(t)
	// The page still works without outbound access: the sample route is
	// served from the data directory and nothing needs BRouter or Photon.
	body := read(t, do(t, srv, http.MethodPost, "/routes", planForm()))
	if !strings.Contains(body, "The route could not be planned.") {
		t.Errorf("plan without outbound access did not report the failure:\n%s", body)
	}
	if strings.Contains(body, "not available in the demo") {
		t.Errorf("plan in demo still answers with the old demo refusal:\n%s", body)
	}
}

// TestDemoPlansRoutes proves demo mode is a normal planning deployment: with
// reachable upstreams, planning saves and returns a route card.
func TestDemoPlansRoutes(t *testing.T) {
	srv, up := newTestAppIn(t, t.TempDir(), func(c *Config) { c.Demo = true })
	body := read(t, do(t, srv, http.MethodPost, "/routes", planForm()))
	if !strings.Contains(body, `data-route-id=`) {
		t.Fatalf("plan in demo returned no route card:\n%s", body)
	}
	if atomic.LoadInt32(&up.brouterHits) == 0 {
		t.Error("plan in demo did not call BRouter")
	}
	// The response still lists the demo sample route, so the demo keeps it.
	list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil))
	if !strings.Contains(list, demo.SampleName) {
		t.Errorf("sample route missing after a demo plan:\n%s", list)
	}
}

// TestDemoPlanRateLimit caps the BRouter calls a single client can trigger.
func TestDemoPlanRateLimit(t *testing.T) {
	srv, up := newTestAppIn(t, t.TempDir(), func(c *Config) { c.Demo = true })
	for i := range demoPlanBurst {
		body := read(t, do(t, srv, http.MethodPost, "/routes", planForm()))
		if !strings.Contains(body, `data-route-id=`) {
			t.Fatalf("plan %d inside the burst failed:\n%s", i+1, body)
		}
	}
	before := atomic.LoadInt32(&up.brouterHits)
	body := read(t, do(t, srv, http.MethodPost, "/routes", planForm()))
	if !strings.Contains(body, demoPlanLimitNote()) {
		t.Errorf("plan over the limit did not show the note:\n%s", body)
	}
	if after := atomic.LoadInt32(&up.brouterHits); after != before {
		t.Errorf("limited plan still called BRouter: %d hits, was %d", after, before)
	}
}

// TestDemoGeocodeRateLimit caps place lookups per client.
func TestDemoGeocodeRateLimit(t *testing.T) {
	srv, up := newTestAppIn(t, t.TempDir(), func(c *Config) { c.Demo = true })
	for i := range demoGeocodeBurst {
		body := read(t, do(t, srv, http.MethodGet, "/geocode?field=from&from_label=Heidelberg", nil))
		if strings.Contains(body, demoGeocodeLimitNote()) {
			t.Fatalf("lookup %d inside the burst was limited:\n%s", i+1, body)
		}
		if !strings.Contains(body, "Heidelberg Hauptbahnhof") {
			t.Fatalf("lookup %d returned no result:\n%s", i+1, body)
		}
	}
	body := read(t, do(t, srv, http.MethodGet, "/geocode?field=from&from_label=Heidelberg", nil))
	if !strings.Contains(body, demoGeocodeLimitNote()) {
		t.Errorf("lookup over the limit did not show the note:\n%s", body)
	}
	// Photon caches the repeated query, so only a few upstream hits show up;
	// the limit still counts every request.
	if hits := atomic.LoadInt32(&up.photonHits); hits == 0 || hits > demoGeocodeBurst {
		t.Errorf("Photon hits = %d, want 1..%d", hits, demoGeocodeBurst)
	}
}

// TestDemoSuggestRateLimit caps loop suggestions per client, since each one
// fans out into several BRouter calls.
func TestDemoSuggestRateLimit(t *testing.T) {
	srv, up := newTestAppIn(t, t.TempDir(), func(c *Config) { c.Demo = true })
	for i := range demoSuggestBurst {
		body := read(t, do(t, srv, http.MethodPost, "/suggestions", suggestForm()))
		if strings.Contains(body, demoSuggestLimitNote()) {
			t.Fatalf("suggestion %d inside the burst was limited:\n%s", i+1, body)
		}
		if !strings.Contains(body, `class="suggestions"`) {
			t.Fatalf("suggestion %d returned no cards:\n%s", i+1, body)
		}
	}
	before := atomic.LoadInt32(&up.brouterHits)
	body := read(t, do(t, srv, http.MethodPost, "/suggestions", suggestForm()))
	if !strings.Contains(body, demoSuggestLimitNote()) {
		t.Errorf("suggestion over the limit did not show the note:\n%s", body)
	}
	if after := atomic.LoadInt32(&up.brouterHits); after != before {
		t.Errorf("limited suggestion still called BRouter: %d hits, was %d", after, before)
	}
}
