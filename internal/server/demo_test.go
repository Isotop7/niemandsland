package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
	body := read(t, do(t, srv, http.MethodPost, "/routes", planForm()))
	if !strings.Contains(body, "Route planning is not available in the demo") {
		t.Errorf("plan in demo did not answer with the demo message:\n%s", body)
	}
	body = read(t, do(t, srv, http.MethodPost, "/suggestions", suggestForm()))
	if !strings.Contains(body, "not available in the demo") {
		t.Errorf("suggest in demo did not answer with the demo message:\n%s", body)
	}
	body = read(t, do(t, srv, http.MethodGet, "/geocode?field=from&from_label=Heidelberg", nil))
	if !strings.Contains(body, "not available in the demo") {
		t.Errorf("geocode in demo did not answer with the demo message:\n%s", body)
	}
}
