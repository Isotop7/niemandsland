package server

import (
	"net/http"
	"strings"
	"testing"

	"niemandsland/internal/version"
)

func TestD100Page(t *testing.T) {
	srv, _ := newTestApp(t)
	resp := do(t, srv, http.MethodGet, "/d100", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d", resp.StatusCode)
	}
	page := read(t, resp)
	for _, want := range []string{
		`<body data-d100-page="on"`,
		`id="d100-steps"`,
		`id="d100-step"`,
		`id="d100-action"`,
		`id="d100-download"`,
		`data-d100-version="` + version.Version + `"`,
		`<script src="/static/js/d100.js" defer></script>`,
		`<script src="/static/js/d100page.js" defer></script>`,
		`<script src="/static/js/ble.js" defer></script>`,
		`<script src="/static/js/blelog.js" defer></script>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("d100 page missing %q", want)
		}
	}
	// The wizard talks to the trainer directly; the ride engine stays out.
	if strings.Contains(page, "/static/js/ride.js") || strings.Contains(page, "/static/js/app.js") {
		t.Errorf("d100 page loads the ride engine or app wiring:\n%s", page)
	}
}

func TestD100UsesTheBluetoothLog(t *testing.T) {
	srv, _ := newTestApp(t)
	page := read(t, do(t, srv, http.MethodGet, "/d100", nil))
	if strings.Contains(page, `id="ble-warning"`) {
		t.Errorf("d100 page reuses the desk warning block")
	}
	if !strings.Contains(page, `id="d100-warning"`) {
		t.Errorf("d100 page lacks its own Web Bluetooth warning")
	}
}
