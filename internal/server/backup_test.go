package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"niemandsland/internal/workout"
)

// buildZip packs entries into an in-memory ZIP archive.
func buildZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// postBackup uploads data as the file field of a multipart request.
func postBackup(t *testing.T, srv *httptest.Server, data []byte) (int, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "backup.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/backup/import", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("HX-Request", "true")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

// exportZip fetches the backup archive from srv.
func exportZip(t *testing.T, srv *httptest.Server) map[string][]byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/rides/export.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = b
	}
	return files
}

// seedBackupData stores one route, one favourite, one ride, one workout and
// changes the settings, so an export of dir covers every kind of file.
func seedBackupData(t *testing.T) (*httptest.Server, *fakeUpstreams, string, string) {
	t.Helper()
	dir := t.TempDir()
	srv, up := newTestAppIn(t, dir)
	routeID := createRoute(t, srv)
	body := read(t, do(t, srv, http.MethodPost, "/favourites", url.Values{
		"field": {"from"}, "from_label": {"Hauptstraße 1, Heidelberg"},
		"from_lat": {"49.41"}, "from_lon": {"8.67"}, "fav_name": {"Home"},
	}))
	if !strings.Contains(body, "Saved as Home.") {
		t.Fatalf("save favourite:\n%s", body)
	}
	payload := ridePayload()
	payload["id"] = "20251212-172000-abc1"
	if resp, body := postRide(t, srv, payload); resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}
	form := settingsForm(up.brouter.URL + "/brouter")
	form.Set("riderKg", "82")
	form.Set("ftpW", "250")
	if body := read(t, do(t, srv, http.MethodPost, "/settings", form)); !strings.Contains(body, "Settings saved.") {
		t.Fatalf("save settings:\n%s", body)
	}
	// The percentage .zwo needs the FTP saved above.
	_, wbody := uploadWorkout(t, srv, "sweet-spot.zwo", zwoSweetSpot)
	if !strings.Contains(wbody, "Saved as Sweet Spot 2x20.") {
		t.Fatalf("import workout:\n%s", wbody)
	}
	m := regexp.MustCompile(`data-workout-id="([^"]+)"`).FindStringSubmatch(wbody)
	if m == nil {
		t.Fatalf("no workout ID in list:\n%s", wbody)
	}
	return srv, up, routeID, m[1]
}

func TestBackupExportIncludesAllData(t *testing.T) {
	srv, _, routeID, workoutID := seedBackupData(t)
	files := exportZip(t, srv)
	for _, want := range []string{
		"20251212-172000-abc1.fit",
		"20251212-172000-abc1.json",
		"20251212-172000-abc1.trace.json",
		"routes/" + routeID + ".json",
		"workouts/" + workoutID + ".json",
		"favourites.json",
		"settings.json",
	} {
		if _, ok := files[want]; !ok {
			t.Errorf("export lacks %s", want)
		}
	}
	if !bytes.Contains(files["favourites.json"], []byte("Heidelberg")) {
		t.Errorf("favourites.json = %s", files["favourites.json"])
	}
	if !bytes.Contains(files["settings.json"], []byte(`"riderKg": 82`)) {
		t.Errorf("settings.json = %s", files["settings.json"])
	}
	var wk workout.Workout
	if err := json.Unmarshal(files["workouts/"+workoutID+".json"], &wk); err != nil {
		t.Fatalf("exported workout is not JSON: %v", err)
	}
	if wk.ID != workoutID || wk.Name != "Sweet Spot 2x20" || wk.FTPW != 250 || len(wk.Blocks) == 0 {
		t.Errorf("exported workout = %+v", wk)
	}
}

func TestBackupExportReportsSkippedWorkout(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	const badID = "20251212-160000-badd"
	if err := os.WriteFile(filepath.Join(dir, "workouts", badID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := exportZip(t, srv)
	skipped, ok := files["skipped.txt"]
	if !ok {
		t.Fatal("export lacks skipped.txt")
	}
	if !strings.Contains(string(skipped), "workout "+badID+": invalid JSON") {
		t.Errorf("skipped.txt = %s", skipped)
	}
	if _, ok := files["workouts/"+badID+".json"]; ok {
		t.Error("corrupt workout was exported")
	}
}

func TestBackupImportRoundTrip(t *testing.T) {
	src, _, routeID, workoutID := seedBackupData(t)
	archive := exportZip(t, src)
	zipData := buildZip(t, archive)

	dir := t.TempDir()
	dst, _ := newTestAppIn(t, dir)
	code, body := postBackup(t, dst, zipData)
	if code != http.StatusOK {
		t.Fatalf("import: HTTP %d\n%s", code, body)
	}
	for _, want := range []string{"Imported 1 route, 1 ride, 1 workout, 1 favourite and settings.", routeID} {
		if !strings.Contains(body, want) {
			t.Errorf("report lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "These entries were skipped") {
		t.Errorf("unexpected skipped entries:\n%s", body)
	}
	// Routes, rides, workouts and favourites are listed by the restarted app.
	if list := read(t, do(t, dst, http.MethodGet, "/partials/routes", nil)); !strings.Contains(list, "Hbf → Königstuhl") {
		t.Errorf("imported route missing:\n%s", list)
	}
	if list := read(t, do(t, dst, http.MethodGet, "/partials/rides", nil)); !strings.Contains(list, "Evening ride") {
		t.Errorf("imported ride missing:\n%s", list)
	}
	if list := read(t, do(t, dst, http.MethodGet, "/workouts", nil)); !strings.Contains(list, "Sweet Spot 2x20") {
		t.Errorf("imported workout missing:\n%s", list)
	}
	// The import response swaps the workout library in out of band, so the
	// new workout appears in the Free pane without a reload.
	if !strings.Contains(body, `id="workouts-list" class="workouts-list" hx-swap-oob="true"`) || !strings.Contains(body, `data-workout-id="`+workoutID+`"`) {
		t.Errorf("report lacks the out-of-band workout library:\n%s", body)
	}
	if fav := read(t, do(t, dst, http.MethodGet, "/favourites?field=from", nil)); !strings.Contains(fav, "data-label=\"Hauptstraße 1, Heidelberg\"") {
		t.Errorf("imported favourite missing:\n%s", fav)
	}
	form := read(t, do(t, dst, http.MethodGet, "/settings", nil))
	if !strings.Contains(form, `value="82"`) {
		t.Errorf("imported settings missing:\n%s", form)
	}
	// The imported archive carried the boot values for the page.
	if !strings.Contains(body, `id="boot"`) || !strings.Contains(body, `&#34;riderKg&#34;:82`) {
		t.Errorf("report lacks the imported boot values:\n%s", body)
	}
	// The imported ride keeps its trace and FIT file.
	if _, err := os.Stat(filepath.Join(dir, "rides", "20251212-172000-abc1.trace.json")); err != nil {
		t.Errorf("trace sidecar missing: %v", err)
	}
	// The imported workout keeps its ID, steps, targets and FTP value.
	var wantWk, gotWk workout.Workout
	if err := json.Unmarshal(archive["workouts/"+workoutID+".json"], &wantWk); err != nil {
		t.Fatalf("exported workout is not JSON: %v", err)
	}
	stored, err := os.ReadFile(filepath.Join(dir, "workouts", workoutID+".json")) //nolint:gosec // Path is under the test's temporary directory.
	if err != nil {
		t.Fatalf("imported workout missing: %v", err)
	}
	if err := json.Unmarshal(stored, &gotWk); err != nil {
		t.Fatalf("imported workout is not JSON: %v", err)
	}
	if !reflect.DeepEqual(gotWk, wantWk) {
		t.Errorf("imported workout = %+v, want %+v", gotWk, wantWk)
	}
	if gotWk.ID != workoutID || gotWk.FTPW != 250 || gotWk.StepCount() == 0 {
		t.Errorf("imported workout lost its data: %+v", gotWk)
	}
}

func TestBackupImportRejectsMaliciousArchive(t *testing.T) {
	srv, _ := newTestApp(t)
	cases := []struct {
		name    string
		entries map[string][]byte
		want    string
	}{
		{
			"path traversal",
			map[string][]byte{"../evil.txt": []byte("x")},
			"unexpected archive entry",
		},
		{
			"absolute path",
			map[string][]byte{"/tmp/evil.txt": []byte("x")},
			"unexpected archive entry",
		},
		{
			"nested route path",
			map[string][]byte{"routes/../evil.json": []byte("x")},
			"unexpected archive entry",
		},
		{
			"unknown root file",
			map[string][]byte{"notes.txt": []byte("x")},
			"unexpected archive entry",
		},
		{
			"bad route file name",
			map[string][]byte{"routes/not-an-id.json": []byte("{}")},
			"unexpected archive entry",
		},
		{
			"nested workout path",
			map[string][]byte{"workouts/../evil.json": []byte("{}")},
			"unexpected archive entry",
		},
		{
			"bad workout file name",
			map[string][]byte{"workouts/not-an-id.json": []byte("{}")},
			"unexpected archive entry",
		},
	}
	for _, c := range cases {
		code, body := postBackup(t, srv, buildZip(t, c.entries))
		if code != http.StatusOK {
			t.Errorf("%s: HTTP %d, want the fragment's 200", c.name, code)
		}
		if !strings.Contains(body, "The backup was rejected") || !strings.Contains(body, c.want) {
			t.Errorf("%s: report lacks %q:\n%s", c.name, c.want, body)
		}
		if strings.Contains(body, "Notice is-success") || strings.Contains(body, "is-success") {
			t.Errorf("%s: rejected archive reported as success:\n%s", c.name, body)
		}
	}
	// Nothing was written outside the data directory or stored at all.
	if _, err := os.Stat(filepath.Join(filepath.Dir(t.TempDir()), "evil.txt")); err == nil {
		t.Error("rejected archive wrote a file")
	}
}

func TestBackupImportRejectsOversizedEntry(t *testing.T) {
	srv, _ := newTestApp(t)
	oldEntry, oldTotal := maxBackupEntry, maxBackupTotal
	maxBackupEntry = 32
	maxBackupTotal = 1 << 20
	t.Cleanup(func() {
		maxBackupEntry, maxBackupTotal = oldEntry, oldTotal
	})
	code, body := postBackup(t, srv, buildZip(t, map[string][]byte{
		"settings.json": bytes.Repeat([]byte(" "), 200),
	}))
	if code != http.StatusOK {
		t.Fatalf("HTTP %d\n%s", code, body)
	}
	if !strings.Contains(body, "The backup was rejected") || !strings.Contains(body, "too large") {
		t.Errorf("oversized entry not rejected:\n%s", body)
	}
}

func TestBackupImportRejectsTooManyEntries(t *testing.T) {
	srv, _ := newTestApp(t)
	oldEntries := maxBackupEntries
	maxBackupEntries = 2
	t.Cleanup(func() { maxBackupEntries = oldEntries })
	entries := map[string][]byte{}
	for _, id := range []string{"20251212-160000-aaaa", "20251212-160001-bbbb", "20251212-160002-cccc"} {
		entries["routes/"+id+".json"] = []byte("{}")
	}
	_, body := postBackup(t, srv, buildZip(t, entries))
	if !strings.Contains(body, "The backup was rejected") || !strings.Contains(body, "more than 2 entries") {
		t.Errorf("too many entries not rejected:\n%s", body)
	}
}

func TestBackupImportSkipsInvalidEntries(t *testing.T) {
	srv, _ := newTestApp(t)
	route := `{"id":"20251212-160000-aaaa","name":"Good","profile":"trekking",` +
		`"from":{"label":"Hbf","lat":49.4,"lon":8.6},"to":{"label":"K","lat":49.41,"lon":8.7},` +
		`"length":100,"step":10,"points":[{"lat":49.4,"lon":8.6,"ele":100,"grade":0},{"lat":49.41,"lon":8.7,"ele":105,"grade":5}]}`
	// wrongID keeps aaaa inside a file named bbbb.
	wrongID := route
	badCoords := strings.Replace(route, `"id":"20251212-160000-aaaa"`, `"id":"20251212-160000-cccc"`, 1)
	badCoords = strings.Replace(badCoords, `"lat":49.41,"lon":8.7}`, `"lat":99,"lon":8.7}`, 1)
	badJSON := `{"name":`
	favs := `[
		{"id":"20251212-100000-aaaa","name":"Home","label":"Hauptstraße 1","lat":49.41,"lon":8.67},
		{"id":"bad","name":"Broken ID","label":"Somewhere","lat":49.42,"lon":8.68},
		{"id":"20251212-100001-bbbb","name":"Out of range","label":"Nowhere","lat":91,"lon":8.68},
		{"id":"20251212-100002-cccc","name":"Home again","label":"Hauptstraße 1","lat":49.410001,"lon":8.670001}
	]`
	entries := map[string][]byte{
		"routes/20251212-160000-aaaa.json": []byte(route),
		"routes/20251212-160000-bbbb.json": []byte(wrongID),
		"routes/20251212-160000-cccc.json": []byte(badCoords),
		"routes/20251212-160000-dddd.json": []byte(badJSON),
		"favourites.json":                  []byte(favs),
	}
	code, body := postBackup(t, srv, buildZip(t, entries))
	if code != http.StatusOK {
		t.Fatalf("HTTP %d\n%s", code, body)
	}
	for _, want := range []string{
		"Imported 1 route and 1 favourite.",
		"route 20251212-160000-bbbb: ID does not match its file name",
		"route 20251212-160000-cccc:",
		"route 20251212-160000-dddd: invalid JSON",
		"favourite Broken ID: invalid ID",
		"favourite Out of range: those coordinates are not valid",
		"favourite Home again: already saved",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("report lacks %q:\n%s", want, body)
		}
	}
	if list := read(t, do(t, srv, http.MethodGet, "/partials/routes", nil)); !strings.Contains(list, "Good") || strings.Contains(list, "bbbb") {
		t.Errorf("routes after import:\n%s", list)
	}
}

func TestBackupImportSkipsInvalidWorkout(t *testing.T) {
	srv, _ := newTestApp(t)
	good := `{"id":"20251212-160000-aaaa","name":"Good workout","createdAt":"2025-12-12T16:00:00Z","ftpW":250,` +
		`"blocks":[{"repeat":1,"steps":[{"name":"Steady","seconds":60,"target":"watt","from":200,"to":200}]}]}`
	badTarget := strings.Replace(good, `"target":"watt"`, `"target":"bogus"`, 1)
	badTarget = strings.Replace(badTarget, `"id":"20251212-160000-aaaa"`, `"id":"20251212-160000-cccc"`, 1)
	entries := map[string][]byte{
		"workouts/20251212-160000-aaaa.json": []byte(good),
		// bbbb holds aaaa's ID, so it is refused as mismatched.
		"workouts/20251212-160000-bbbb.json": []byte(good),
		"workouts/20251212-160000-cccc.json": []byte(badTarget),
		"workouts/20251212-160000-dddd.json": []byte(`{"name":`),
	}
	code, body := postBackup(t, srv, buildZip(t, entries))
	if code != http.StatusOK {
		t.Fatalf("HTTP %d\n%s", code, body)
	}
	for _, want := range []string{
		"Imported 1 workout.",
		"workout 20251212-160000-bbbb: ID does not match its file name",
		"workout 20251212-160000-cccc: block 1 step 1: unknown target",
		"workout 20251212-160000-dddd: invalid JSON",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("report lacks %q:\n%s", want, body)
		}
	}
	list := read(t, do(t, srv, http.MethodGet, "/workouts", nil))
	if !strings.Contains(list, "Good workout") || strings.Contains(list, "20251212-160000-bbbb") {
		t.Errorf("workouts after import:\n%s", list)
	}
}

func TestBackupImportDoesNotOverwriteExistingWorkout(t *testing.T) {
	dir := t.TempDir()
	srv, up := newTestAppIn(t, dir)
	form := settingsForm(up.brouter.URL + "/brouter")
	form.Set("ftpW", "250")
	if body := read(t, do(t, srv, http.MethodPost, "/settings", form)); !strings.Contains(body, "Settings saved.") {
		t.Fatalf("save settings:\n%s", body)
	}
	_, wbody := uploadWorkout(t, srv, "sweet-spot.zwo", zwoSweetSpot)
	m := regexp.MustCompile(`data-workout-id="([^"]+)"`).FindStringSubmatch(wbody)
	if m == nil {
		t.Fatalf("no workout ID in list:\n%s", wbody)
	}
	id := m[1]
	storedPath := filepath.Join(dir, "workouts", id+".json")
	before, err := os.ReadFile(storedPath) //nolint:gosec // Path is under the test's temporary directory.
	if err != nil {
		t.Fatal(err)
	}
	archive := exportZip(t, srv)
	// Change the archive's workout name to prove the stored file wins.
	modified := map[string][]byte{}
	for name, data := range archive {
		if name == "workouts/"+id+".json" {
			data = bytes.ReplaceAll(data, []byte("Sweet Spot 2x20"), []byte("Imported workout"))
		}
		modified[name] = data
	}
	code, body := postBackup(t, srv, buildZip(t, modified))
	if code != http.StatusOK {
		t.Fatalf("HTTP %d\n%s", code, body)
	}
	if !strings.Contains(body, "Nothing was imported.") || !strings.Contains(body, "workout "+id+": already stored") {
		t.Errorf("existing workout not reported as skipped:\n%s", body)
	}
	after, err := os.ReadFile(storedPath) //nolint:gosec // Path is under the test's temporary directory.
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("stored workout was overwritten:\n%s", after)
	}
	list := read(t, do(t, srv, http.MethodGet, "/workouts", nil))
	if !strings.Contains(list, "Sweet Spot 2x20") || strings.Contains(list, "Imported workout") {
		t.Errorf("existing workout was overwritten:\n%s", list)
	}
}

func TestBackupImportRejectsRideWithWrongID(t *testing.T) {
	srv, _ := newTestApp(t)
	meta := `{"id":"20251212-170000-aaaa","name":"Mislabelled","startedAt":"2025-12-12T17:00:00Z","samples":10}`
	entries := map[string][]byte{
		"20251212-170000-bbbb.json": []byte(meta),
		"20251212-170000-bbbb.fit":  []byte("not a fit file"),
	}
	_, body := postBackup(t, srv, buildZip(t, entries))
	if !strings.Contains(body, "ride 20251212-170000-bbbb:") {
		t.Errorf("wrong-ID ride not reported:\n%s", body)
	}
	if list := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil)); !strings.Contains(list, "No rides yet") {
		t.Errorf("invalid ride was stored:\n%s", list)
	}
}

func TestBackupImportRejectsSettingsOutOfRange(t *testing.T) {
	srv, _ := newTestApp(t)
	good, _ := json.Marshal(map[string]any{
		"riderKg": 500, "bikeKg": 10, "maxGrade": 10, "crr": 0.004, "estPowerW": 150,
	})
	badURL, _ := json.Marshal(map[string]any{
		"riderKg": 80, "bikeKg": 10, "maxGrade": 10, "crr": 0.004, "estPowerW": 150, "brouterUrl": "file:///etc/passwd",
	})
	_, body := postBackup(t, srv, buildZip(t, map[string][]byte{"settings.json": good}))
	if !strings.Contains(body, "settings.json: Rider weight must be between 20 and 250 kg.") {
		t.Errorf("out-of-range settings not reported:\n%s", body)
	}
	if strings.Contains(body, "and settings") {
		t.Errorf("out-of-range settings counted as imported:\n%s", body)
	}
	_, body = postBackup(t, srv, buildZip(t, map[string][]byte{"settings.json": badURL}))
	if !strings.Contains(body, "settings.json: BRouter URL must start with http:// or https://") {
		t.Errorf("invalid BRouter URL not reported:\n%s", body)
	}
	form := read(t, do(t, srv, http.MethodGet, "/settings", nil))
	if !strings.Contains(form, `value="75"`) || strings.Contains(form, "file://") {
		t.Errorf("invalid settings replaced the stored ones:\n%s", form)
	}
}

func TestBackupImportDoesNotOverwriteExistingRide(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	payload := ridePayload()
	payload["id"] = "20251212-172000-abc1"
	payload["name"] = "Original ride"
	if resp, body := postRide(t, srv, payload); resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: HTTP %d\n%s", resp.StatusCode, body)
	}
	// Rename the stored ride so a change would be visible.
	if resp := do(t, srv, http.MethodPatch, "/rides/20251212-172000-abc1", url.Values{"name": {"Stored name"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("rename: HTTP %d", resp.StatusCode)
	}
	archive := exportZip(t, srv)

	// Change the archive's summary name to prove the stored ride wins.
	modified := map[string][]byte{}
	for name, data := range archive {
		if name == "20251212-172000-abc1.json" {
			data = bytes.ReplaceAll(data, []byte("Stored name"), []byte("Imported name"))
		}
		modified[name] = data
	}
	code, body := postBackup(t, srv, buildZip(t, modified))
	if code != http.StatusOK {
		t.Fatalf("HTTP %d\n%s", code, body)
	}
	if !strings.Contains(body, "Nothing was imported.") || !strings.Contains(body, "ride 20251212-172000-abc1: already stored") {
		t.Errorf("existing ride not reported as skipped:\n%s", body)
	}
	list := read(t, do(t, srv, http.MethodGet, "/partials/rides", nil))
	if !strings.Contains(list, "Stored name") || strings.Contains(list, "Imported name") {
		t.Errorf("existing ride was overwritten:\n%s", list)
	}
	// The summary reports identical rides individually; count the items.
	if got := strings.Count(list, `class="ride-item"`); got != 1 {
		t.Errorf("rides after import = %d, want 1", got)
	}
}

// dataSnapshot reads every file under dir into a map for comparison.
func dataSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path) //nolint:gosec // Path is under the test's temporary directory.
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameSnapshot(a, b map[string]string) string {
	for name, data := range a {
		if b[name] != data {
			return "changed: " + name
		}
	}
	for name := range b {
		if _, ok := a[name]; !ok {
			return "added: " + name
		}
	}
	return ""
}

func TestBackupImportFailedWriteLeavesDataUnchanged(t *testing.T) {
	src, _, _, _ := seedBackupData(t)
	archive := buildZip(t, exportZip(t, src))

	dir := t.TempDir()
	dst, _ := newTestAppIn(t, dir)
	// Save one existing favourite and keep the pre-import files to compare.
	body := read(t, do(t, dst, http.MethodPost, "/favourites", url.Values{
		"field": {"from"}, "from_label": {"Existing"}, "from_lat": {"49.40"}, "from_lon": {"8.60"}, "fav_name": {"Existing"},
	}))
	if !strings.Contains(body, "Saved as Existing.") {
		t.Fatalf("seed favourite:\n%s", body)
	}
	before := dataSnapshot(t, dir)

	// Fail on the settings write, after the route, ride and favourites have
	// already been written. All of them must be rolled back.
	oldStep := importStep
	importStep = func(name string) error {
		if name == "settings.json" {
			return errors.New("disk full")
		}
		return nil
	}
	t.Cleanup(func() { importStep = oldStep })

	code, resp := postBackup(t, dst, archive)
	if code != http.StatusOK {
		t.Fatalf("HTTP %d\n%s", code, resp)
	}
	if !strings.Contains(resp, "The backup could not be restored") || strings.Contains(resp, "is-success") {
		t.Errorf("failed import not reported as an error:\n%s", resp)
	}
	after := dataSnapshot(t, dir)
	if diff := sameSnapshot(before, after); diff != "" {
		t.Errorf("failed import changed the data directory: %s", diff)
	}
	// The app sees the original state: no imported route, ride or favourite.
	if list := read(t, do(t, dst, http.MethodGet, "/partials/routes", nil)); !strings.Contains(list, "No saved routes yet") {
		t.Errorf("routes after failed import:\n%s", list)
	}
	if list := read(t, do(t, dst, http.MethodGet, "/partials/rides", nil)); !strings.Contains(list, "No rides yet") {
		t.Errorf("rides after failed import:\n%s", list)
	}
	if fav := read(t, do(t, dst, http.MethodGet, "/favourites?field=from", nil)); strings.Contains(fav, "Hauptstraße") {
		t.Errorf("favourite after failed import:\n%s", fav)
	}
	if list := read(t, do(t, dst, http.MethodGet, "/workouts", nil)); strings.Contains(list, "Sweet Spot") {
		t.Errorf("workout after failed import:\n%s", list)
	}
}

func TestBackupImportRollsBackAfterFavouritesWriteFails(t *testing.T) {
	src, _, _, _ := seedBackupData(t)
	archive := buildZip(t, exportZip(t, src))

	dir := t.TempDir()
	dst, _ := newTestAppIn(t, dir)
	before := dataSnapshot(t, dir)

	oldStep := importStep
	importStep = func(name string) error {
		if name == "favourites.json" {
			return errors.New("disk full")
		}
		return nil
	}
	t.Cleanup(func() { importStep = oldStep })

	_, resp := postBackup(t, dst, archive)
	if !strings.Contains(resp, "The backup could not be restored") {
		t.Errorf("failed import not reported as an error:\n%s", resp)
	}
	if diff := sameSnapshot(before, dataSnapshot(t, dir)); diff != "" {
		t.Errorf("failed import changed the data directory: %s", diff)
	}
	if list := read(t, do(t, dst, http.MethodGet, "/workouts", nil)); strings.Contains(list, "Sweet Spot") {
		t.Errorf("workout after failed import:\n%s", list)
	}
}

func TestBackupImportRejectsBadManifest(t *testing.T) {
	srv, _ := newTestApp(t)
	cases := []struct {
		name, manifest, want string
	}{
		{"wrong format", `{"format":"something-else","version":1}`, "not a Niemandsland backup"},
		{"future version", `{"format":"niemandsland-backup","version":99}`, "version 99 is not supported"},
		{"zero version", `{"format":"niemandsland-backup","version":0}`, "version 0 is not supported"},
		{"not JSON", `{`, "manifest is not valid JSON"},
	}
	for _, c := range cases {
		entries := map[string][]byte{
			"manifest.json":   []byte(c.manifest),
			"favourites.json": []byte(`[{"id":"20251212-100000-aaaa","name":"Home","label":"Hauptstraße 1","lat":49.41,"lon":8.67}]`),
		}
		_, body := postBackup(t, srv, buildZip(t, entries))
		if !strings.Contains(body, "The backup was rejected") || !strings.Contains(body, c.want) {
			t.Errorf("%s: report lacks %q:\n%s", c.name, c.want, body)
		}
	}
	if fav := read(t, do(t, srv, http.MethodGet, "/favourites?field=from", nil)); strings.Contains(fav, "Hauptstraße") {
		t.Errorf("rejected archive imported a favourite:\n%s", fav)
	}
}

func TestBackupImportRejectsBadExtensionAndUnknownID(t *testing.T) {
	srv, _ := newTestApp(t)
	archive := exportZip(t, srv)
	// A ZIP that is not an archive at all.
	_, body := postBackup(t, srv, []byte("not a zip"))
	if !strings.Contains(body, "not a valid ZIP archive") {
		t.Errorf("non-ZIP upload not rejected:\n%s", body)
	}
	// A ride file with a valid ID but the wrong extension is unknown.
	entries := map[string][]byte{}
	for name, data := range archive {
		entries[name] = data
	}
	entries["20251212-170000-aaaa.txt"] = []byte("junk")
	_, body = postBackup(t, srv, buildZip(t, entries))
	if !strings.Contains(body, "unexpected archive entry") || !strings.Contains(body, "txt") {
		t.Errorf("unknown extension not rejected:\n%s", body)
	}
	// An unknown ID on a directory entry is rejected too.
	entries = map[string][]byte{}
	for name, data := range archive {
		entries[name] = data
	}
	entries["rides/loose.json"] = []byte("{}")
	_, body = postBackup(t, srv, buildZip(t, entries))
	if !strings.Contains(body, "unexpected archive entry") {
		t.Errorf("unknown ID not rejected:\n%s", body)
	}
}
