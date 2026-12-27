package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"niemandsland/internal/version"
)

func settingsForm(brouter string) url.Values {
	return url.Values{
		"riderKg": {"75"}, "bikeKg": {"10"}, "maxGrade": {"10"},
		"crr": {"0.004"}, "estPowerW": {"150"}, "brouterUrl": {brouter},
	}
}

func TestSettingsAutoPauseOption(t *testing.T) {
	srv, up := newTestApp(t)

	body := read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(body, `name="autoPause"`) {
		t.Fatalf("settings form lacks the auto-pause checkbox:\n%s", body)
	}
	if strings.Contains(body, `name="autoPause" type="checkbox" value="on" checked`) {
		t.Errorf("auto-pause must be off by default:\n%s", body)
	}

	vals := settingsForm(up.brouter.URL + "/brouter")
	vals.Set("autoPause", "on")
	saved := read(t, do(t, srv, http.MethodPost, "/settings", vals))
	if !strings.Contains(saved, "Settings saved.") || !strings.Contains(saved, `&#34;autoPause&#34;:true`) {
		t.Errorf("saving auto-pause:\n%s", saved)
	}
	index := read(t, do(t, srv, http.MethodGet, "/", nil))
	if !strings.Contains(index, `&#34;autoPause&#34;:true`) {
		t.Errorf("boot JSON lacks the auto-pause setting:\n%s", index)
	}
	body = read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(body, `name="autoPause" type="checkbox" value="on" checked`) {
		t.Errorf("saved auto-pause is not shown checked:\n%s", body)
	}

	// An unchecked box submits nothing for its field and turns it off again.
	saved = read(t, do(t, srv, http.MethodPost, "/settings", settingsForm(up.brouter.URL+"/brouter")))
	if !strings.Contains(saved, `&#34;autoPause&#34;:false`) {
		t.Errorf("unchecked auto-pause:\n%s", saved)
	}
}

func TestSettingsPowerAverageOption(t *testing.T) {
	srv, up := newTestApp(t)

	body := read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(body, `name="powerAvg3s"`) {
		t.Fatalf("settings form lacks the power average checkbox:\n%s", body)
	}
	if strings.Contains(body, `name="powerAvg3s" type="checkbox" value="on" checked`) {
		t.Errorf("the 3 s power average must be off by default:\n%s", body)
	}

	vals := settingsForm(up.brouter.URL + "/brouter")
	vals.Set("powerAvg3s", "on")
	saved := read(t, do(t, srv, http.MethodPost, "/settings", vals))
	if !strings.Contains(saved, "Settings saved.") || !strings.Contains(saved, `&#34;powerAvg3s&#34;:true`) {
		t.Errorf("saving the power average:\n%s", saved)
	}
	index := read(t, do(t, srv, http.MethodGet, "/", nil))
	if !strings.Contains(index, `&#34;powerAvg3s&#34;:true`) {
		t.Errorf("boot JSON lacks the power average setting:\n%s", index)
	}
	body = read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(body, `name="powerAvg3s" type="checkbox" value="on" checked`) {
		t.Errorf("saved power average is not shown checked:\n%s", body)
	}

	// An unchecked box submits nothing for its field and turns it off again.
	saved = read(t, do(t, srv, http.MethodPost, "/settings", settingsForm(up.brouter.URL+"/brouter")))
	if !strings.Contains(saved, `&#34;powerAvg3s&#34;:false`) {
		t.Errorf("unchecked power average:\n%s", saved)
	}
}

func TestSettingsSoundCuesOption(t *testing.T) {
	srv, up := newTestApp(t)

	body := read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(body, `name="soundCues"`) {
		t.Fatalf("settings form lacks the sound cues checkbox:\n%s", body)
	}
	if strings.Contains(body, `name="soundCues" type="checkbox" value="on" checked`) {
		t.Errorf("sound cues must be off by default:\n%s", body)
	}

	vals := settingsForm(up.brouter.URL + "/brouter")
	vals.Set("soundCues", "on")
	saved := read(t, do(t, srv, http.MethodPost, "/settings", vals))
	if !strings.Contains(saved, "Settings saved.") || !strings.Contains(saved, `&#34;soundCues&#34;:true`) {
		t.Errorf("saving sound cues:\n%s", saved)
	}
	index := read(t, do(t, srv, http.MethodGet, "/", nil))
	if !strings.Contains(index, `&#34;soundCues&#34;:true`) {
		t.Errorf("boot JSON lacks the sound cues setting:\n%s", index)
	}
	body = read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(body, `name="soundCues" type="checkbox" value="on" checked`) {
		t.Errorf("saved sound cues are not shown checked:\n%s", body)
	}

	// An unchecked box submits nothing for its field and turns it off again.
	saved = read(t, do(t, srv, http.MethodPost, "/settings", settingsForm(up.brouter.URL+"/brouter")))
	if !strings.Contains(saved, `&#34;soundCues&#34;:false`) {
		t.Errorf("unchecked sound cues:\n%s", saved)
	}
}

// A ride long enough for a load: 40 s at 200 W against the FTP setting.
func rideWithLoad(t *testing.T, srv *httptest.Server, id string, ts int64, power int) {
	t.Helper()
	payload := ridePayload()
	payload["id"] = id
	var samples []map[string]any
	for i := 0; i < 40; i++ {
		samples = append(samples, map[string]any{
			"ts": ts + int64(i)*1000, "dist": i * 8.0, "power": power,
		})
	}
	payload["samples"] = samples
	payload["events"] = []map[string]any{
		{"ts": ts, "type": "start"}, {"ts": ts + 39_000, "type": "stop"},
	}
	payload["timerMs"] = 39_000
	if resp, body := postRide(t, srv, payload); resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}
}

func TestHistoryTSSBarChart(t *testing.T) {
	srv, up := newTestApp(t)
	vals := settingsForm(up.brouter.URL + "/brouter")
	vals.Set("ftpW", "200")
	if body := read(t, do(t, srv, http.MethodPost, "/settings", vals)); !strings.Contains(body, "Settings saved.") {
		t.Fatalf("settings save failed: %s", body)
	}

	// One ride with a load (week of 8 Dec 2025), one ride without power in
	// the following week: the bar titles and the values table must agree.
	rideWithLoad(t, srv, "20251212-172000-10ad", 1765560000000, 200)
	plain := ridePayload()
	plain["id"] = "20251215-172000-abcd"
	plain["name"] = "No power ride"
	plain["samples"] = []map[string]any{{"ts": 1765821600000, "dist": 0}}
	plain["events"] = []map[string]any{{"ts": 1765821600000, "type": "start"}}
	plain["timerMs"] = 1000
	if resp, body := postRide(t, srv, plain); resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}

	page := read(t, do(t, srv, http.MethodGet, "/history", nil))
	for _, want := range []string{"Weekly training stress (TSS)", `id="hist-tss-title"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("history page lacks %q:\n%s", want, page)
		}
	}

	// The TSS card's bars against the TSS column of the values table, week for
	// week. The labels carry no year, so position is the only safe key.
	card := page[strings.Index(page, `id="hist-tss-title"`):]
	if end := strings.Index(card, "</article>"); end >= 0 {
		card = card[:end]
	}
	barGroup := card
	if i := strings.Index(card, `<g class="history-bars">`); i >= 0 {
		barGroup = card[i:]
	}
	if end := strings.Index(barGroup, "</g>"); end >= 0 {
		barGroup = barGroup[:end]
	}
	type tssBar struct {
		label, num string
		tided      bool
	}
	var bars []tssBar
	for _, m := range regexp.MustCompile(`<rect [^>]*>(?:<title>([^<]*)</title>)?</rect>`).FindAllStringSubmatch(barGroup, -1) {
		b := tssBar{}
		if m[1] != "" {
			label, num, ok := strings.Cut(m[1], ": ")
			b.label, b.num, b.tided = label, num, ok
		}
		bars = append(bars, b)
	}
	var table [][2]string
	for _, m := range regexp.MustCompile(`<tr><td>([^<]+)</td><td>\d+</td><td>[^<]*</td><td>([^<]*)</td></tr>`).FindAllStringSubmatch(page, -1) {
		table = append(table, [2]string{m[1], m[2]})
	}
	if len(table) == 0 {
		t.Fatalf("values table has no TSS column:\n%s", page)
	}
	if len(bars) != len(table) {
		t.Fatalf("TSS card has %d bars, values table %d rows", len(bars), len(table))
	}
	compared := 0
	for i, row := range table {
		b := bars[i]
		if row[1] == "–" {
			// A week without a load draws no bar title; the table shows a dash.
			if b.tided {
				t.Errorf("week %s has no load, bar title %q, want none", row[0], b.label+": "+b.num)
			}
			continue
		}
		if !b.tided || b.num != row[1] || b.label != row[0] {
			t.Errorf("week %s: bar title %q, values table shows %s", row[0], b.label+": "+b.num, row[1])
		}
		compared++
	}
	if compared == 0 {
		t.Errorf("no weekly TSS bar matched the values table:\n%s", card)
	}
}

func TestRideDetailPage(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatalf("save reply: %v\n%s", err, body)
	}

	pageResp := do(t, srv, http.MethodGet, "/rides/"+saved.ID, nil)
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("ride page: HTTP %d", pageResp.StatusCode)
	}
	page := read(t, pageResp)
	for _, want := range []string{
		"Evening ride",
		`data-ride-page="on"`,
		`class="ride-chart-svg"`,
		`id="ride-chart-title"`,
		`class="live-lane is-power"`,
		`class="live-lane is-hr"`,
		`class="live-lane is-cadence"`,
		`class="live-lane is-speed"`,
		`class="live-lane is-grade"`,
		`class="live-line is-power"`,
		`/rides/` + saved.ID + `/fit`,
		`/static/js/history.js`,
		"Download FIT",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("ride page lacks %q", want)
		}
	}
	if strings.Contains(page, `/static/js/app.js`) {
		t.Error("ride page must not load the ride engine and Bluetooth scripts")
	}

	list := read(t, do(t, srv, http.MethodGet, "/history", nil))
	if !strings.Contains(list, `href="/rides/`+saved.ID+`"`) {
		t.Errorf("history list has no link to the ride detail page:\n%s", list)
	}

	// Older rides have no trace sidecar; the detail page decodes the FIT.
	if err := os.Remove(filepath.Join(dir, "rides", saved.ID+".trace.json")); err != nil {
		t.Fatal(err)
	}
	fallback := read(t, do(t, srv, http.MethodGet, "/rides/"+saved.ID, nil))
	if !strings.Contains(fallback, `class="live-line is-power"`) {
		t.Errorf("detail page did not fall back to the FIT trace")
	}
	// A corrupt sidecar must not hide a ride whose FIT file still decodes.
	if err := os.WriteFile(filepath.Join(dir, "rides", saved.ID+".trace.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptResp := do(t, srv, http.MethodGet, "/rides/"+saved.ID, nil)
	if corruptResp.StatusCode != http.StatusOK {
		t.Errorf("corrupt trace sidecar page: HTTP %d", corruptResp.StatusCode)
	} else if body := read(t, corruptResp); !strings.Contains(body, `class="live-line is-power"`) {
		t.Errorf("corrupt trace sidecar did not fall back to the FIT trace")
	}

	missing := do(t, srv, http.MethodGet, "/rides/20251212-160000-zzzz", nil)
	if missing.StatusCode != http.StatusNotFound {
		t.Errorf("missing ride page: HTTP %d", missing.StatusCode)
	}
}

func TestHistoryPage(t *testing.T) {
	srv, _ := newTestApp(t)
	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatalf("save reply: %v\n%s", err, body)
	}

	page := read(t, do(t, srv, http.MethodGet, "/history", nil))
	for _, want := range []string{
		"History", "Weekly moving time", "Weekly distance", "Weekly ascent",
		"v" + version.Version,
		"Power and heart rate, last 12 weeks", "Evening ride",
		`class="history-svg"`, `role="img"`, `<title id="hist-time-title">`,
		`hx-get="/rides/` + saved.ID + `/card"`, `id="ride-result"`,
		`<details class="history-values">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("history page lacks %q", want)
		}
	}
	// This ride has no FTP-derived load, so the TSS card stays hidden.
	if strings.Contains(page, "Weekly training stress (TSS)") {
		t.Errorf("history page shows the TSS card without any TSS:\n%s", page)
	}
}

func TestRideFilterStaysOutsideSwappedList(t *testing.T) {
	srv, _ := newTestApp(t)
	if resp, body := postRide(t, srv, ridePayload()); resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}

	for _, path := range []string{"/", "/history"} {
		page := read(t, do(t, srv, http.MethodGet, path, nil))
		filter := strings.Index(page, `data-ride-filter hidden`)
		list := strings.Index(page, `id="rides-list"`)
		if filter < 0 || list < 0 || filter > list {
			t.Errorf("%s does not place the ride filter before the swapped list (filter %d, list %d)", path, filter, list)
		}
		for _, want := range []string{
			`aria-label="Filter rides by name"`, `aria-label="Filter rides by month"`,
			`data-ride-filter-empty`, "No rides match", `/static/js/ridefilter.js`,
		} {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks ride filter markup %q", path, want)
			}
		}
	}

	fragment := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil))
	if strings.Contains(fragment, "data-ride-filter") {
		t.Errorf("the swapped rides fragment must not replace the filter controls:\n%s", fragment)
	}
}

func TestRouteRenameGPXAndClimbs(t *testing.T) {
	srv, _ := newTestApp(t)
	id := createRoute(t, srv)

	card := read(t, do(t, srv, http.MethodGet, "/routes/"+id, nil))
	for _, want := range []string{`class="climbs"`, `class="chart-climb"`, "1 climb"} {
		if !strings.Contains(card, want) {
			t.Errorf("route card lacks %q", want)
		}
	}

	renamed := read(t, do(t, srv, http.MethodPatch, "/routes/"+id, url.Values{"name": {"Morning loop"}}))
	if !strings.Contains(renamed, "Morning loop") || !strings.Contains(renamed, `data-name="Morning loop"`) {
		t.Errorf("rename row:\n%s", renamed)
	}
	card = read(t, do(t, srv, http.MethodGet, "/routes/"+id, nil))
	if !strings.Contains(card, "Morning loop") {
		t.Errorf("renamed card lacks the new name")
	}

	invalid := read(t, do(t, srv, http.MethodPatch, "/routes/"+id, url.Values{"name": {"  "}}))
	if !strings.Contains(invalid, "A name is required") || !strings.Contains(invalid, `class="rename-form"`) {
		t.Errorf("invalid rename row:\n%s", invalid)
	}
	card = read(t, do(t, srv, http.MethodGet, "/routes/"+id, nil))
	if !strings.Contains(card, "Morning loop") {
		t.Errorf("invalid rename changed the route")
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/routes/"+id+"/gpx", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GPX HTTP %d\n%s", resp.StatusCode, data)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/gpx+xml") {
		t.Errorf("GPX content type = %q", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, ".gpx") {
		t.Errorf("GPX disposition = %q", cd)
	}
	if !strings.Contains(string(data), "<gpx") || !strings.Contains(string(data), "Morning loop") {
		t.Errorf("GPX body:\n%s", data)
	}
}

func TestRideRenameAndHistoryRow(t *testing.T) {
	srv, _ := newTestApp(t)
	_, body := postRide(t, srv, ridePayload())
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatal(err)
	}
	row := read(t, do(t, srv, http.MethodPatch, "/rides/"+saved.ID, url.Values{"name": {"Recovery spin"}}))
	if !strings.Contains(row, "Recovery spin") || !strings.Contains(row, `data-row`) {
		t.Errorf("ride rename row:\n%s", row)
	}
	list := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil))
	if !strings.Contains(list, "Recovery spin") {
		t.Errorf("rides list lacks the new name:\n%s", list)
	}
	invalid := read(t, do(t, srv, http.MethodPatch, "/rides/"+saved.ID, url.Values{"name": {"\t"}}))
	if !strings.Contains(invalid, "name is required") {
		t.Errorf("invalid ride rename:\n%s", invalid)
	}
	list = read(t, do(t, srv, http.MethodGet, "/partials/rides", nil))
	if !strings.Contains(list, "Recovery spin") {
		t.Errorf("invalid rename changed the ride")
	}
}

func TestSkippedRideIsReportedAndManifestedInZip(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}
	const badID = "20251212-160000-eeee"
	if err := os.WriteFile(filepath.Join(dir, "rides", badID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A second ride whose ID does not match its file is skipped too.
	if err := os.WriteFile(filepath.Join(dir, "rides", "20251212-160100-ffff.json"), []byte(`{"id":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	list := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil))
	if !strings.Contains(list, badID) || !strings.Contains(list, "could not be read") {
		t.Errorf("rides list does not report the skipped file:\n%s", list)
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/rides/export.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	zresp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zresp.Body.Close() }()
	raw, err := io.ReadAll(zresp.Body)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var manifest string
	found := false
	for _, f := range zr.File {
		if f.Name == "skipped.txt" {
			found = true
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(rc)
			if err := rc.Close(); err != nil {
				t.Error(err)
			}
			manifest = string(data)
		}
	}
	if !found {
		t.Fatal("export has no skipped.txt")
	}
	if !strings.Contains(manifest, badID) || !strings.Contains(manifest, "invalid JSON") || !strings.Contains(manifest, "ID mismatch") {
		t.Errorf("manifest:\n%s", manifest)
	}
}

func TestCorruptSettingsNeedExplicitReset(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	index := read(t, do(t, srv, http.MethodGet, "/", nil))
	if !strings.Contains(index, "Saved settings could not be read") {
		t.Errorf("index does not warn about corrupt settings")
	}
	form := read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(form, "Reset to defaults") || !strings.Contains(form, `hx-post="/settings/reset"`) || !strings.Contains(form, `id="settings-reset"`) {
		t.Errorf("settings form has no reset action:\n%s", form)
	}
	save := read(t, do(t, srv, http.MethodPost, "/settings", settingsForm("https://brouter.de/brouter")))
	if !strings.Contains(save, "Reset them to defaults before saving") {
		t.Errorf("save was not refused:\n%s", save)
	}
	if data, _ := os.ReadFile(path); string(data) != "{broken" { //nolint:gosec // Path is under the test's temporary directory.
		t.Errorf("refused save touched the corrupt file: %q", data)
	}
	reset := read(t, do(t, srv, http.MethodPost, "/settings/reset", nil))
	if !strings.Contains(reset, "Settings saved.") {
		t.Errorf("reset response:\n%s", reset)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "{broken") || !strings.Contains(string(data), "brouter.de") { //nolint:gosec // Path is under the test's temporary directory.
		t.Errorf("reset did not write defaults: %s", data)
	}
}

func TestHostAllowlistAndBRouterDestination(t *testing.T) {
	srv, _ := newTestApp(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example"
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body := read(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("rebinding Host status = %d, want 403", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("rebinding Host Content-Type = %q, want text/html", ct)
	}
	for _, want := range []string{"<!DOCTYPE html>", "403", "Forbidden", "host not allowed"} {
		if !strings.Contains(body, want) {
			t.Errorf("rebinding Host body missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<script") || strings.Contains(body, "<link") {
		t.Errorf("rebinding Host page loads external assets:\n%s", body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("refused request Cache-Control = %q, want no-store", got)
	}

	// A refused vendor asset must not carry the public cache header.
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/static/vendor/htmx.min.js", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example"
	resp, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	read(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("rebinding vendor Host status = %d, want 403", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("refused vendor asset Cache-Control = %q, want no-store", got)
	}

	// Origin null and cross-origin mutations are refused.
	req, err = http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/settings", strings.NewReader(settingsForm("https://brouter.de/brouter").Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("Origin", "null")
	resp, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("Origin null status = %d, want 403", resp.StatusCode)
	}

	// A fresh app without the private-BRouter opt-in rejects literal private hosts.
	dir := t.TempDir()
	app, err := New(Config{DataDir: dir, PhotonURL: "http://127.0.0.1:1/api/", HTTPClient: http.DefaultClient})
	if err != nil {
		t.Fatal(err)
	}
	plain := httptest.NewServer(app)
	t.Cleanup(plain.Close)
	blocked := read(t, do(t, plain, http.MethodPost, "/settings", settingsForm("http://192.168.1.10/brouter")))
	if !strings.Contains(blocked, "must be public") {
		t.Errorf("private BRouter URL was not rejected:\n%s", blocked)
	}
	local := read(t, do(t, plain, http.MethodPost, "/settings", settingsForm("http://localhost:17777/brouter")))
	if !strings.Contains(local, "must be public") {
		t.Errorf("loopback BRouter URL was not rejected:\n%s", local)
	}
	public := read(t, do(t, plain, http.MethodPost, "/settings", settingsForm("https://brouter.de/brouter")))
	if !strings.Contains(public, "Settings saved.") {
		t.Errorf("public BRouter URL refused:\n%s", public)
	}
}

// rideForRoute posts a ride that covered dist metres of a route, with the
// given timer and power, and returns the stored ride id.
func rideForRoute(t *testing.T, srv *httptest.Server, routeID string, dist float64, timerMS int64, power int) string {
	t.Helper()
	payload := ridePayload()
	payload["routeId"] = routeID
	payload["routeName"] = "Hbf → Königstuhl"
	payload["timerMs"] = timerMS
	payload["name"] = "Route ride"
	samples := payload["samples"].([]map[string]any)
	for i, s := range samples {
		s["dist"] = dist * float64(i) / float64(len(samples)-1)
		s["power"] = power
	}
	resp, body := postRide(t, srv, payload)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatalf("save reply: %v\n%s", err, body)
	}
	return saved.ID
}

func TestRouteBestEfforts(t *testing.T) {
	srv, _ := newTestApp(t)
	routeID := createRoute(t, srv)

	// A route without rides shows the honest empty state on card and row.
	card := read(t, do(t, srv, http.MethodGet, "/routes/"+routeID, nil))
	if !strings.Contains(card, "No best effort yet") || strings.Contains(card, "Best time") {
		t.Errorf("fresh route card must show no best effort:\n%s", card)
	}
	list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil))
	if !strings.Contains(list, "No best effort yet") || strings.Contains(list, "Best time") {
		t.Errorf("fresh route list must show no best effort:\n%s", list)
	}

	// A ride that stopped well short of the route length is not an effort.
	shortID := rideForRoute(t, srv, routeID, 100, 9000, 400)
	list = read(t, do(t, srv, http.MethodGet, "/partials/routes", nil))
	if strings.Contains(list, "Best time") || !strings.Contains(list, "No best effort yet") {
		t.Errorf("short ride must not count as a best effort:\n%s", list)
	}
	if strings.Contains(list, "/rides/"+shortID+`"`) {
		t.Errorf("short ride must not be linked as a best effort:\n%s", list)
	}

	// A fast ride and a slower, stronger ride set the best time and power.
	fullID := rideForRoute(t, srv, routeID, 1000, 8000, 200)
	powerID := rideForRoute(t, srv, routeID, 1000, 9000, 320)
	list = read(t, do(t, srv, http.MethodGet, "/partials/routes", nil))
	for _, want := range []string{
		"Best time 0:08", "best power 320 W",
		`href="/rides/` + fullID + `"`,
	} {
		if !strings.Contains(list, want) {
			t.Errorf("route list lacks %q:\n%s", want, list)
		}
	}
	if strings.Contains(list, "No best effort yet") {
		t.Errorf("route list still claims no best effort:\n%s", list)
	}
	card = read(t, do(t, srv, http.MethodGet, "/routes/"+routeID, nil))
	for _, want := range []string{
		"Best time", "0:08", "320 W",
		`href="/rides/` + fullID + `"`, `href="/rides/` + powerID + `"`,
	} {
		if !strings.Contains(card, want) {
			t.Errorf("route card lacks %q:\n%s", want, card)
		}
	}

	// Another route with only a short ride keeps its empty state.
	otherID := createRoute(t, srv)
	rideForRoute(t, srv, otherID, 50, 9000, 300)
	card = read(t, do(t, srv, http.MethodGet, "/routes/"+otherID, nil))
	if !strings.Contains(card, "No best effort yet") || strings.Contains(card, "Best time") {
		t.Errorf("partly ridden route must show no best effort:\n%s", card)
	}
}

func TestRouteBestEffortsHiddenWhenRidesUnreadable(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	routeID := createRoute(t, srv)

	// Turn the ride store into a file so reading its directory fails.
	ridesDir := filepath.Join(dir, "rides")
	if err := os.RemoveAll(ridesDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ridesDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	card := read(t, do(t, srv, http.MethodGet, "/routes/"+routeID, nil))
	if strings.Contains(card, "No best effort yet") || strings.Contains(card, "Best time") {
		t.Errorf("unreadable rides must hide best efforts on the card:\n%s", card)
	}
	list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil))
	if strings.Contains(list, "No best effort yet") || strings.Contains(list, "Best time") {
		t.Errorf("unreadable rides must hide best efforts in the list:\n%s", list)
	}
	if !strings.Contains(list, routeID) {
		t.Errorf("route list lost the route:\n%s", list)
	}
}
