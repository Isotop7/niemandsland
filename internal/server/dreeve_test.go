package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"niemandsland/internal/settings"
)

// fakeDreeve stands in for a Dreeve instance.
type fakeDreeve struct {
	server     *httptest.Server
	statusCode int
	statusBody string
	uploadCode int
	uploadBody string
	importBody string
	uploadHits int32
	lastAuth   atomic.Value // stores string; guarded against handler-goroutine writes
}

func newFakeDreeve(t *testing.T) *fakeDreeve {
	t.Helper()
	fd := &fakeDreeve{
		statusCode: http.StatusOK,
		statusBody: `{"app":"dreeve","version":"v5.2.3","canUpload":true}`,
		uploadCode: http.StatusAccepted,
		uploadBody: `{"status":"queued","message":"File queued for import."}`,
		importBody: `[]`,
	}
	fd.lastAuth.Store("")
	fd.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fd.lastAuth.Store(r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/api/v1/status":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(fd.statusCode)
			_, _ = io.WriteString(w, fd.statusBody)
		case "/api/v1/activity/upload":
			atomic.AddInt32(&fd.uploadHits, 1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(fd.uploadCode)
			_, _ = io.WriteString(w, fd.uploadBody)
		case "/api/v1/file-imports":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, fd.importBody)
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(fd.server.Close)
	return fd
}

// testServer extracts the *Server from an httptest.Server created by
// newTestAppIn. It fails the test if the handler is not a *Server.
func testServer(t *testing.T, srv *httptest.Server) *Server {
	t.Helper()
	app, ok := srv.Config.Handler.(*Server)
	if !ok {
		t.Fatalf("handler is %T, want *Server", srv.Config.Handler)
	}
	return app
}

// newDreeveTestApp builds a test server with Dreeve configured against the fake.
// It preserves the existing settings (e.g. the fake BRouter URL) and only
// updates the Dreeve fields.
func newDreeveTestApp(t *testing.T, fd *fakeDreeve, mode string) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir, func(cfg *Config) {
		cfg.DreeveAPIKey = "drv_testkey123"
		cfg.AllowPrivateDreeve = true
	})
	app := testServer(t, srv)
	set, err := app.settings.Load()
	if err != nil {
		t.Fatal(err)
	}
	set.DreeveURL = fd.server.URL
	set.DreeveUpload = mode
	if err := app.settings.Save(set); err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestDreeveUploadOnDemandSuccess(t *testing.T) {
	fd := newFakeDreeve(t)
	srv := newDreeveTestApp(t, fd, settings.DreeveUploadOnDemand)

	// Save a ride first.
	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: %d %s", resp.StatusCode, body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatal(err)
	}

	// On-demand upload.
	resp = do(t, srv, http.MethodPost, "/rides/"+saved.ID+"/dreeve?context=row", nil)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload: %d", resp.StatusCode)
	}
	if atomic.LoadInt32(&fd.uploadHits) != 1 {
		t.Errorf("upload hits = %d, want 1", fd.uploadHits)
	}
	if fd.lastAuth.Load().(string) != "Bearer drv_testkey123" {
		t.Errorf("auth = %q", fd.lastAuth.Load().(string))
	}
	body = read(t, resp)
	if !strings.Contains(body, "queued") {
		t.Errorf("response missing queued status:\n%s", body)
	}
}

func TestDreeveUploadOnDemandFailure(t *testing.T) {
	fd := newFakeDreeve(t)
	fd.uploadCode = http.StatusUnauthorized
	fd.uploadBody = `{"error":"invalid_token","message":"Invalid API token"}`
	srv := newDreeveTestApp(t, fd, settings.DreeveUploadOnDemand)

	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: %d %s", resp.StatusCode, body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatal(err)
	}

	// Upload fails but the ride is still saved and the response is 200
	// with the failure state embedded.
	resp = do(t, srv, http.MethodPost, "/rides/"+saved.ID+"/dreeve?context=row", nil)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload: %d, want 200", resp.StatusCode)
	}
	body = read(t, resp)
	if !strings.Contains(body, "failed") {
		t.Errorf("response missing failed status:\n%s", body)
	}
}

func TestDreeveUploadInvalidRideID(t *testing.T) {
	fd := newFakeDreeve(t)
	srv := newDreeveTestApp(t, fd, settings.DreeveUploadOnDemand)

	resp := do(t, srv, http.MethodPost, "/rides/../../etc/passwd/dreeve?context=row", nil)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
	if atomic.LoadInt32(&fd.uploadHits) != 0 {
		t.Error("Dreeve should not have been contacted")
	}
}

func TestDreeveUploadNotConfigured(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir)
	// No DreeveURL, no API key — Dreeve is not configured.

	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: %d %s", resp.StatusCode, body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatal(err)
	}

	resp = do(t, srv, http.MethodPost, "/rides/"+saved.ID+"/dreeve?context=row", nil)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestDreeveImportStatusSuccess(t *testing.T) {
	fd := newFakeDreeve(t)
	srv := newDreeveTestApp(t, fd, settings.DreeveUploadOnDemand)

	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: %d %s", resp.StatusCode, body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatal(err)
	}
	fd.importBody = `[{"filename":"` + saved.ID + `.fit","status":"success","activityId":42}]`

	resp = do(t, srv, http.MethodGet, "/rides/"+saved.ID+"/dreeve/import?context=row", nil)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import status: %d", resp.StatusCode)
	}
	body = read(t, resp)
	if !strings.Contains(body, "success") {
		t.Errorf("response missing success status:\n%s", body)
	}
}

func TestDreeveImportStatusRideNotFound(t *testing.T) {
	fd := newFakeDreeve(t)
	srv := newDreeveTestApp(t, fd, settings.DreeveUploadOnDemand)

	resp := do(t, srv, http.MethodGet, "/rides/20250101-000000-abcd/dreeve/import?context=row", nil)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

func TestDreeveSettingsSaveValidatesStatus(t *testing.T) {
	fd := newFakeDreeve(t)
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir, func(cfg *Config) {
		cfg.DreeveAPIKey = "drv_testkey123"
		cfg.AllowPrivateDreeve = true
	})

	// Save settings with Dreeve enabled — should validate against the fake.
	body := read(t, do(t, srv, http.MethodPost, "/settings", url.Values{
		"riderKg":      {"75"},
		"bikeKg":       {"10"},
		"maxGrade":     {"10"},
		"crr":          {"0.004"},
		"estPowerW":    {"150"},
		"brouterUrl":   {settings.Defaults().BRouterURL},
		"dreeveUrl":    {fd.server.URL},
		"dreeveUpload": {"onDemand"},
	}))
	if !strings.Contains(body, "Settings saved.") {
		t.Errorf("settings save failed:\n%s", body)
	}
}

func TestDreeveSettingsSaveRejectsCanUploadFalse(t *testing.T) {
	fd := newFakeDreeve(t)
	fd.statusBody = `{"app":"dreeve","version":"v5.2.3","canUpload":false}`
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir, func(cfg *Config) {
		cfg.DreeveAPIKey = "drv_testkey123"
		cfg.AllowPrivateDreeve = true
	})

	body := read(t, do(t, srv, http.MethodPost, "/settings", url.Values{
		"riderKg":      {"75"},
		"bikeKg":       {"10"},
		"maxGrade":     {"10"},
		"crr":          {"0.004"},
		"estPowerW":    {"150"},
		"brouterUrl":   {settings.Defaults().BRouterURL},
		"dreeveUrl":    {fd.server.URL},
		"dreeveUpload": {"onDemand"},
	}))
	if strings.Contains(body, "Settings saved.") {
		t.Error("settings should not save when canUpload is false")
	}
	if !strings.Contains(body, "canUpload") {
		t.Errorf("error message missing canUpload reference:\n%s", body)
	}
}

func TestDreeveSettingsSaveRejectsNoAPIKey(t *testing.T) {
	fd := newFakeDreeve(t)
	dir := t.TempDir()
	// No DreeveAPIKey in config.
	srv, _ := newTestAppIn(t, dir, func(cfg *Config) {
		cfg.AllowPrivateDreeve = true
	})

	body := read(t, do(t, srv, http.MethodPost, "/settings", url.Values{
		"riderKg":      {"75"},
		"bikeKg":       {"10"},
		"maxGrade":     {"10"},
		"crr":          {"0.004"},
		"estPowerW":    {"150"},
		"brouterUrl":   {settings.Defaults().BRouterURL},
		"dreeveUrl":    {fd.server.URL},
		"dreeveUpload": {"onDemand"},
	}))
	if strings.Contains(body, "Settings saved.") {
		t.Error("settings should not save without an API key")
	}
	if !strings.Contains(body, "NL_DREEVE_API_KEY") {
		t.Errorf("error message missing env var reference:\n%s", body)
	}
}

func TestDreeveDeleteRemovesStateFile(t *testing.T) {
	fd := newFakeDreeve(t)
	dir := t.TempDir()
	srv, _ := newTestAppIn(t, dir, func(cfg *Config) {
		cfg.DreeveAPIKey = "drv_testkey123"
		cfg.AllowPrivateDreeve = true
	})
	app := testServer(t, srv)
	set, err := app.settings.Load()
	if err != nil {
		t.Fatal(err)
	}
	set.DreeveURL = fd.server.URL
	set.DreeveUpload = settings.DreeveUploadOnDemand
	if err := app.settings.Save(set); err != nil {
		t.Fatal(err)
	}

	resp, body := postRide(t, srv, ridePayload())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save ride: %d %s", resp.StatusCode, body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatal(err)
	}

	// Upload to create a state file.
	resp = do(t, srv, http.MethodPost, "/rides/"+saved.ID+"/dreeve?context=row", nil)
	_ = resp.Body.Close()

	// Verify state file exists.
	statePath := app.dreeveStatePath(saved.ID)
	if statePath == "" {
		t.Fatal("state path is empty")
	}
	if st := app.loadDreeveState(saved.ID); st == nil {
		t.Fatal("state file should exist after upload")
	}

	// Delete the ride.
	resp = do(t, srv, http.MethodDelete, "/rides/"+saved.ID, nil)
	_ = resp.Body.Close()

	// State file should be gone.
	if st := app.loadDreeveState(saved.ID); st != nil {
		t.Error("state file should be removed after ride delete")
	}
}
