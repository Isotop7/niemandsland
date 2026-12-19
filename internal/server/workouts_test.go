package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

const zwoSweetSpot = `<workout_file>
  <name>Sweet Spot 2x20</name>
  <workout>
    <Warmup Duration="600" PowerLow="0.50" PowerHigh="0.75"/>
    <SteadyState Duration="300" Power="0.90"/>
    <IntervalsT Repeat="3" OnDuration="120" OffDuration="60" OnPower="1.20" OffPower="0.50"/>
    <Cooldown Duration="300" PowerLow="0.75" PowerHigh="0.40"/>
  </workout>
</workout_file>`

// uploadWorkout sends a multipart .zwo upload the way the Free pane does.
func uploadWorkout(t *testing.T, srv *httptest.Server, filename, body string) (*http.Response, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(fw, body); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/workouts", &buf)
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
	return resp, read(t, resp)
}

func setFTP(t *testing.T, srv *httptest.Server, ftp string) {
	t.Helper()
	// Settings are saved through the form handler.
	form := settingsForm("http://example.com/brouter")
	form.Set("ftpW", ftp)
	resp := do(t, srv, http.MethodPost, "/settings", form)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings: HTTP %d", resp.StatusCode)
	}
	read(t, resp)
}

func TestWorkoutImportAndList(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	setFTP(t, srv, "250")

	// The empty library is on the page and in the fragment.
	page := read(t, do(t, srv, http.MethodGet, "/", nil))
	for _, want := range []string{
		`id="workout-library"`, `id="workout-upload"`, `hx-post="/workouts"`,
		`id="workout-file"`, `No workouts yet.`, `/static/js/workouts.js`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("index lacks %q", want)
		}
	}

	// A percentage workout resolves against the FTP setting.
	resp, body := uploadWorkout(t, srv, "sweetspot.zwo", zwoSweetSpot)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload: HTTP %d", resp.StatusCode)
	}
	for _, want := range []string{
		"Saved as Sweet Spot 2x20.",
		`data-workout-id="`, `class="workout-pick"`, `data-workout="`,
		"Sweet Spot 2x20", "9 steps", "peak 300 W", "120 % FTP",
		`hx-delete="/workouts/`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list after import lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "is-danger") {
		t.Errorf("import reported an error:\n%s", body)
	}
	// The embedded JSON carries the resolved watts, HTML-escaped like the
	// route card's data-route.
	if !strings.Contains(body, `data-workout="{&#34;id&#34;`) || !strings.Contains(body, "&#34;from&#34;:188") {
		t.Errorf("client JSON lacks the resolved warm-up end:\n%s", body)
	}

	// The index lists it after a reload.
	page = read(t, do(t, srv, http.MethodGet, "/", nil))
	if !strings.Contains(page, "Sweet Spot 2x20") || !strings.Contains(page, "9 steps") {
		t.Errorf("index lacks the imported workout:\n%s", page)
	}

	// A new app on the same directory reads the stored library.
	restarted, _ := newTestAppIn(t, dir)
	body = read(t, do(t, restarted, http.MethodGet, "/workouts", nil))
	if !strings.Contains(body, "Sweet Spot 2x20") {
		t.Errorf("workouts fragment after restart:\n%s", body)
	}
}

func TestWorkoutImportErrors(t *testing.T) {
	srv, _ := newTestApp(t)
	// No FTP yet: a percentage file is refused with a hint, nothing stored.
	_, body := uploadWorkout(t, srv, "ramp.zwo", zwoSweetSpot)
	if !strings.Contains(body, "FTP") || !strings.Contains(body, "is-danger") {
		t.Errorf("import without FTP:\n%s", body)
	}
	if strings.Contains(body, "data-workout-id") {
		t.Errorf("a refused import was stored:\n%s", body)
	}

	for _, c := range []struct {
		what, file, body, want string
	}{
		{"wrong extension", "workout.xml", zwoSweetSpot, "Import a .zwo"},
		{"malformed xml", "broken.zwo", "<workout_file><workout>", "could not be read"},
		{"doctype", "entity.zwo", `<!DOCTYPE x><workout_file/>`, "DOCTYPE and ENTITY"},
		{"no name falls back to file name", "Morning Spin.zwo", `<workout_file><workout><FreeRide Duration="60"/></workout></workout_file>`, "Saved as Morning Spin."},
	} {
		_, body = uploadWorkout(t, srv, c.file, c.body)
		if !strings.Contains(body, c.want) {
			t.Errorf("%s: want %q in:\n%s", c.what, c.want, body)
		}
	}

	// A missing file part is a clear error, not a 500.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/workouts", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("HX-Request", "true")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body = read(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Choose a .zwo") {
		t.Errorf("missing file: HTTP %d\n%s", resp.StatusCode, body)
	}

	// A plain request is redirected like every fragment.
	plain, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/workouts", nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err = client.Do(plain)
	if err != nil {
		t.Fatal(err)
	}
	read(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("plain /workouts: HTTP %d, want 303", resp.StatusCode)
	}
}

func TestWorkoutDelete(t *testing.T) {
	srv, _ := newTestApp(t)
	setFTP(t, srv, "200")
	_, body := uploadWorkout(t, srv, "spin.zwo", `<workout_file><workout><FreeRide Duration="60"/></workout></workout_file>`)
	id := regexp.MustCompile(`data-workout-id="([^"]+)"`).FindStringSubmatch(body)
	if id == nil {
		t.Fatalf("no workout in list:\n%s", body)
	}
	body = read(t, do(t, srv, http.MethodDelete, "/workouts/"+id[1], nil))
	if strings.Contains(body, "data-workout-id") || !strings.Contains(body, "No workouts yet.") {
		t.Errorf("delete left the workout:\n%s", body)
	}
	body = read(t, do(t, srv, http.MethodDelete, "/workouts/"+id[1], nil))
	if !strings.Contains(body, "That workout no longer exists.") {
		t.Errorf("second delete:\n%s", body)
	}
	// A malformed ID is not a path: it just reports missing.
	body = read(t, do(t, srv, http.MethodDelete, "/workouts/..%2F..%2Fsettings.json", nil))
	if !strings.Contains(body, "That workout no longer exists.") {
		t.Errorf("bad ID delete:\n%s", body)
	}
}

func TestWorkoutSettingsFTPChangeAppliesOnImport(t *testing.T) {
	srv, _ := newTestApp(t)
	setFTP(t, srv, "200")
	resp, body := uploadWorkout(t, srv, "steady.zwo", `<workout_file><name>Steady</name><workout><SteadyState Duration="60" Power="0.5"/></workout></workout_file>`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "peak 100 W") {
		t.Errorf("at FTP 200: HTTP %d\n%s", resp.StatusCode, body)
	}
	setFTP(t, srv, "300")
	_, body = uploadWorkout(t, srv, "steady.zwo", `<workout_file><name>Steady 2</name><workout><SteadyState Duration="60" Power="0.5"/></workout></workout_file>`)
	if !strings.Contains(body, "peak 150 W") {
		t.Errorf("at FTP 300 the new import should resolve to 150 W:\n%s", body)
	}
}

func TestWorkoutListEmbeddedJSONIsValid(t *testing.T) {
	srv, _ := newTestApp(t)
	setFTP(t, srv, "200")
	_, body := uploadWorkout(t, srv, "spin.zwo", `<workout_file><name>Spin</name><workout><SteadyState Duration="60" Power="1.0"/></workout></workout_file>`)
	m := regexp.MustCompile(`data-workout="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no data-workout in:\n%s", body)
	}
	raw := htmlUnescape(m[1])
	var w struct {
		Name   string `json:"name"`
		Blocks []struct {
			Steps []struct {
				Seconds int     `json:"seconds"`
				Target  string  `json:"target"`
				From    float64 `json:"from"`
			} `json:"steps"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(raw), &w); err != nil {
		t.Fatalf("data-workout is not JSON: %v\n%s", err, raw)
	}
	if w.Name != "Spin" || len(w.Blocks) != 1 || w.Blocks[0].Steps[0].From != 200 {
		t.Errorf("data-workout = %+v", w)
	}
}

func htmlUnescape(s string) string {
	s = strings.ReplaceAll(s, "&#34;", `"`)
	s = strings.ReplaceAll(s, "&quot;", `"`)
	s = strings.ReplaceAll(s, "&amp;", "&")
	return s
}
