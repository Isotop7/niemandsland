package server

import (
	"net/http"
	"strings"
	"testing"

	"niemandsland/internal/version"
)

func TestVerifyPage(t *testing.T) {
	srv, _ := newTestApp(t)
	resp := do(t, srv, http.MethodGet, "/verify", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d", resp.StatusCode)
	}
	page := read(t, resp)
	for _, want := range []string{
		`<body data-verify-page="on"`,
		`id="verify-steps"`,
		`id="verify-step"`,
		`id="verify-action"`,
		`id="verify-download"`,
		`data-verify-version="` + version.Version + `"`,
		`<script src="/static/js/verify.js" defer></script>`,
		`<script src="/static/js/verifypage.js" defer></script>`,
		`<script src="/static/js/ble.js" defer></script>`,
		`<script src="/static/js/blelog.js" defer></script>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("verify page missing %q", want)
		}
	}
	// The wizard talks to the trainer directly; the ride engine stays out.
	if strings.Contains(page, "/static/js/ride.js") || strings.Contains(page, "/static/js/app.js") {
		t.Errorf("verify page loads the ride engine or app wiring:\n%s", page)
	}
	// The wizard is model-neutral: no D100 wording in the page itself.
	if strings.Contains(page, "Van Rysel D100 verification") {
		t.Errorf("verify page is still titled for the D100")
	}
}

func TestVerifyPageHasItsOwnWarning(t *testing.T) {
	srv, _ := newTestApp(t)
	page := read(t, do(t, srv, http.MethodGet, "/verify", nil))
	if strings.Contains(page, `id="ble-warning"`) {
		t.Errorf("verify page reuses the desk warning block")
	}
	if !strings.Contains(page, `id="verify-warning"`) {
		t.Errorf("verify page lacks its own Web Bluetooth warning")
	}
}

// The verify button sits in the topbar next to History, so the wizard is
// reachable without knowing the URL.
func TestTopbarLinksVerify(t *testing.T) {
	srv, _ := newTestApp(t)
	page := read(t, do(t, srv, http.MethodGet, "/", nil))
	// The link carries an aria-label and its label span, so the icon-only
	// topbar below 1366px keeps a name.
	if !strings.Contains(page, `href="/verify" aria-label="Verify trainer"`) {
		t.Errorf("topbar lacks the Verify link:\n%s", page)
	}
}
