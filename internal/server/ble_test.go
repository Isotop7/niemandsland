package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"niemandsland/internal/blelink"
	"niemandsland/internal/ftms"
	"niemandsland/internal/settings"
)

// newBLEApp builds the app with a Bluetooth mode and central, without the
// routing upstreams the page tests need.
func newBLEApp(t *testing.T, mode string, central blelink.Central) (*httptest.Server, *Server) {
	t.Helper()
	app, err := New(Config{
		DataDir:    t.TempDir(),
		BLE:        mode,
		BLECentral: central,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	return srv, app
}

// postJSON sends a JSON POST and returns the response.
func postJSON(t *testing.T, srv *httptest.Server, path string, body any) *http.Response {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func decodeBody[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return out
}

// bleTrainerFake builds a fake central with one answering trainer.
func bleTrainerFake() (*blelink.Fake, *blelink.FakeConn, *blelink.FakeChar) {
	f := blelink.NewFake()
	conn := blelink.NewFakeConn()
	ftmsSvc := blelink.UUID16(ftms.ServiceFTMS)
	cp := &blelink.FakeChar{}
	cp.OnWrite = func(p []byte) { cp.Notify([]byte{0x80, p[0], 0x01}) }
	conn.Chars[ftmsSvc+"/"+blelink.UUID16(ftms.CharControlPoint)] = cp
	conn.Chars[ftmsSvc+"/"+blelink.UUID16(ftms.CharIndoorBikeData)] = &blelink.FakeChar{}
	conn.Chars[ftmsSvc+"/"+blelink.UUID16(ftms.CharFeature)] = &blelink.FakeChar{
		Value: []byte{0x02, 0x40, 0x00, 0x00, 0x0c, 0x20, 0x00, 0x00},
	}
	f.Conns["AA:BB:CC:DD:EE:FF"] = conn
	f.Devices = []blelink.Device{{
		ID: "AA:BB:CC:DD:EE:FF", Name: "TestTrainer",
		Services: []string{blelink.UUID16(ftms.ServiceFTMS)},
	}}
	return f, conn, cp
}

func TestBLEBootJSONCarriesMode(t *testing.T) {
	f, _, _ := bleTrainerFake()
	_, app := newBLEApp(t, "server", f)
	var boot struct {
		BLEMode string `json:"bleMode"`
	}
	if err := json.Unmarshal([]byte(app.bootJSON(settings.Defaults())), &boot); err != nil {
		t.Fatal(err)
	}
	if boot.BLEMode != "server" {
		t.Errorf("bleMode = %q, want server", boot.BLEMode)
	}

	// The index page embeds it in #boot for the layout to pick the client.
	// The attribute is HTML-escaped, so unescape before comparing.
	srv, _ := newBLEApp(t, "server", f)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	attr := bootAttrRegex.FindStringSubmatch(string(body))
	if attr == nil {
		t.Fatal("no data-boot attribute on the index page")
	}
	unescaped := htmlUnescapeString(attr[1])
	if !strings.Contains(unescaped, `"bleMode":"server"`) {
		t.Errorf("data-boot = %s", unescaped)
	}

	// The layout loads the server client instead of ble.js and carries the
	// device picker markup.
	page := string(body)
	if !strings.Contains(page, "/static/js/serverble.js") {
		t.Error("server mode page does not load serverble.js")
	}
	if strings.Contains(page, "/static/js/ble.js") {
		t.Error("server mode page still loads ble.js")
	}
	if !strings.Contains(page, `id="ble-picker"`) {
		t.Error("server mode page has no device picker markup")
	}
}

func TestBLEBrowserModeKeepsBleJS(t *testing.T) {
	srv, _ := newTestApp(t)
	req := mustRequest(t, srv.URL+"/")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	page := string(body)
	if !strings.Contains(page, "/static/js/ble.js") {
		t.Error("browser mode page does not load ble.js")
	}
	if strings.Contains(page, "/static/js/serverble.js") {
		t.Error("browser mode page loads serverble.js")
	}
	if !strings.Contains(page, `"bleMode":"browser"`) && !strings.Contains(page, "bleMode") {
		t.Error("browser mode page carries no bleMode in #boot")
	}
}

var bootAttrRegex = regexp.MustCompile(`data-boot="([^"]*)"`)

func htmlUnescapeString(s string) string {
	s = strings.ReplaceAll(s, "&#34;", `"`)
	s = strings.ReplaceAll(s, "&#39;", `'`)
	s = strings.ReplaceAll(s, "&amp;", `&`)
	s = strings.ReplaceAll(s, "&lt;", `<`)
	s = strings.ReplaceAll(s, "&gt;", `>`)
	return s
}

func TestBLEBrowserModeAnswers409(t *testing.T) {
	srv, _ := newTestApp(t)
	resp := postJSON(t, srv, "/ble/scan", map[string]any{"slot": "trainer"})
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", resp.StatusCode)
	}
	resp2, err := srv.Client().Do(mustRequest(t, srv.URL+"/ble/events"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusConflict {
		t.Errorf("events status = %d, want 409", resp2.StatusCode)
	}
}

// mustRequest builds a GET request bound to the test context.
func mustRequest(t *testing.T, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestBLEAutoFallsBackWhenProbeFails(t *testing.T) {
	f := blelink.NewFake()
	f.ProbeErr = errors.New("no adapter")
	_, app := newBLEApp(t, "auto", f)
	if app.bleMode != "browser" {
		t.Errorf("bleMode = %q, want browser fallback", app.bleMode)
	}
	if !app.bleProbeFailed {
		t.Error("bleProbeFailed false after failed probe")
	}
	var boot struct {
		BLEMode string `json:"bleMode"`
	}
	if err := json.Unmarshal([]byte(app.bootJSON(settings.Defaults())), &boot); err != nil {
		t.Fatal(err)
	}
	if boot.BLEMode != "browser" {
		t.Errorf("boot = %+v", boot)
	}
}

// newBLEAppWithLog builds the app with a captured log, for the tests that
// check the operator still sees the full error while clients do not.
func newBLEAppWithLog(t *testing.T, mode string, central blelink.Central) (*httptest.Server, *Server, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	app, err := New(Config{
		DataDir:    t.TempDir(),
		BLE:        mode,
		BLECentral: central,
		Logger:     log.New(&logs, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	return srv, app, &logs
}

// readBody drains a response body as text.
func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The probe error names D-Bus sockets and paths; it belongs in the startup
// log, not in the boot JSON, the page or a 409 (issue #103).
func TestBLEProbeFailureKeepsReasonInLog(t *testing.T) {
	const detail = "dial unix /run/dbus/system_bus_socket: connect: no such file or directory"
	f := blelink.NewFake()
	f.ProbeErr = errors.New(detail)
	srv, app, logs := newBLEAppWithLog(t, "auto", f)

	if boot := app.bootJSON(settings.Defaults()); strings.Contains(boot, detail) || strings.Contains(boot, "bleError") {
		t.Errorf("boot JSON = %s", boot)
	}

	resp, err := srv.Client().Do(mustRequest(t, srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	page := readBody(t, resp)
	if strings.Contains(page, detail) || strings.Contains(page, "/run/dbus") {
		t.Error("index page carries the probe error")
	}

	resp2 := postJSON(t, srv, "/ble/scan", map[string]any{"slot": "trainer"})
	if resp2.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", resp2.StatusCode)
	}
	body := readBody(t, resp2)
	if strings.Contains(body, detail) || strings.Contains(body, "/run/dbus") || strings.Contains(body, "dial unix") {
		t.Errorf("409 body = %s", body)
	}
	if !strings.Contains(body, "unavailable") {
		t.Errorf("409 body = %s, want the unavailable hint", body)
	}

	if !strings.Contains(logs.String(), detail) {
		t.Errorf("log = %q, want the probe error", logs.String())
	}
}

// A failed scan answers a fixed message; the BlueZ text goes to the log.
func TestBLEScanFailureHidesTransportError(t *testing.T) {
	const detail = "blelink: scan: org.bluez.Error.NotReady: /run/dbus/system_bus_socket missing"
	f, _, _ := bleTrainerFake()
	f.ScanErr = errors.New(detail)
	srv, _, logs := newBLEAppWithLog(t, "server", f)

	resp := postJSON(t, srv, "/ble/scan", map[string]any{"slot": "trainer", "seconds": 1})
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", resp.StatusCode)
	}
	body := decodeBody[map[string]string](t, resp)
	if body["error"] != "The scan failed." {
		t.Errorf("error = %q", body["error"])
	}
	if !strings.Contains(logs.String(), detail) {
		t.Errorf("log = %q, want the scan error", logs.String())
	}
}

// Connect and control keep the session's rider-facing messages but never the
// wrapped BlueZ error (issue #103).
func TestBLEConnectAndControlHideTransportErrors(t *testing.T) {
	const detail = "blelink: connect AA:BB:CC:DD:EE:FF: org.bluez.Error.Failed: /run/dbus/system_bus_socket"
	f, _, cp := bleTrainerFake()
	f.ConnectErr = errors.New(detail)
	srv, _, logs := newBLEAppWithLog(t, "server", f)

	resp := postJSON(t, srv, "/ble/connect", map[string]any{"slot": "trainer", "id": "AA:BB:CC:DD:EE:FF"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("connect status = %d, want 400", resp.StatusCode)
	}
	body := decodeBody[map[string]string](t, resp)
	if body["error"] != "The device could not be connected." {
		t.Errorf("connect error = %q", body["error"])
	}
	if strings.Contains(body["error"], "blelink") || strings.Contains(body["error"], "/run/dbus") {
		t.Errorf("connect error leaks transport text: %q", body["error"])
	}

	// A working link whose control point write fails with a BlueZ error.
	f.SetConnectErr(nil)
	resp2 := postJSON(t, srv, "/ble/connect", map[string]any{"slot": "trainer", "id": "AA:BB:CC:DD:EE:FF"})
	decodeBody[map[string]any](t, resp2)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("connect status = %d", resp2.StatusCode)
	}
	cp.WriteErr = errors.New(detail)
	resp3 := postJSON(t, srv, "/ble/control", map[string]any{"op": "setPower", "watts": 200})
	if resp3.StatusCode != http.StatusBadRequest {
		t.Errorf("control status = %d, want 400", resp3.StatusCode)
	}
	body3 := decodeBody[map[string]string](t, resp3)
	if body3["error"] != "The trainer did not accept the command." {
		t.Errorf("control error = %q", body3["error"])
	}

	// The session's own message still reaches the rider, and a rider-facing
	// failure is not logged: only the transport error is.
	resp4 := postJSON(t, srv, "/ble/control", map[string]any{"op": "bogus"})
	body4 := decodeBody[map[string]string](t, resp4)
	if resp4.StatusCode != http.StatusBadRequest || body4["error"] != `Unknown control op "bogus".` {
		t.Errorf("bogus op = %d %q", resp4.StatusCode, body4["error"])
	}
	if strings.Contains(logs.String(), "ble control bogus") {
		t.Errorf("log = %q, logs a rider-facing failure", logs.String())
	}

	if !strings.Contains(logs.String(), detail) {
		t.Errorf("log = %q, want the transport error", logs.String())
	}
}

func TestBLEScanEndpoint(t *testing.T) {
	f, _, _ := bleTrainerFake()
	f.Devices = append(f.Devices, blelink.Device{
		ID: "11:22:33:44:55:66", Name: "Strap",
		Services: []string{blelink.UUID16(ftms.ServiceHeartRate)},
	})
	srv, _ := newBLEApp(t, "server", f)

	resp := postJSON(t, srv, "/ble/scan", map[string]any{"slot": "trainer", "seconds": 1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body struct {
		Devices []blelink.Device `json:"devices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(body.Devices) != 1 || body.Devices[0].ID != "AA:BB:CC:DD:EE:FF" {
		t.Errorf("devices = %v, want only the trainer", body.Devices)
	}

	// An unknown slot is a bad request.
	resp2 := postJSON(t, srv, "/ble/scan", map[string]any{"slot": "toaster"})
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown slot status = %d, want 400", resp2.StatusCode)
	}

	// The Click slots scan unfiltered: both devices come back.
	resp3 := postJSON(t, srv, "/ble/scan", map[string]any{"slot": "click", "seconds": 1})
	var clickBody struct {
		Devices []blelink.Device `json:"devices"`
	}
	if err := json.NewDecoder(resp3.Body).Decode(&clickBody); err != nil {
		t.Fatal(err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK || len(clickBody.Devices) != 2 {
		t.Errorf("click scan = %d devices, status %d; want 2 unfiltered", len(clickBody.Devices), resp3.StatusCode)
	}
}

func TestBLEConnectAndControlEndpoints(t *testing.T) {
	f, _, cp := bleTrainerFake()
	srv, _ := newBLEApp(t, "server", f)

	resp := postJSON(t, srv, "/ble/connect", map[string]any{"slot": "trainer", "id": "AA:BB:CC:DD:EE:FF"})
	decodeBody[map[string]any](t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("connect status = %d", resp.StatusCode)
	}

	// The connect wrote Request Control and the fake answered it.
	writes := cp.Writes()
	if len(writes) != 1 || writes[0][0] != ftms.OpRequestControl {
		t.Fatalf("writes = %x", writes)
	}

	resp2 := postJSON(t, srv, "/ble/control", map[string]any{"op": "setPower", "watts": 200})
	decodeBody[map[string]any](t, resp2)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("control status = %d", resp2.StatusCode)
	}
	writes = cp.Writes()
	if len(writes) != 2 || writes[1][0] != ftms.OpSetTargetPower || writes[1][1] != 0xc8 {
		t.Fatalf("writes = %x", writes)
	}

	// An unknown op is a bad request with the session's message.
	resp3 := postJSON(t, srv, "/ble/control", map[string]any{"op": "bogus"})
	defer func() { _ = resp3.Body.Close() }()
	if resp3.StatusCode != http.StatusBadRequest {
		t.Errorf("bogus op status = %d, want 400", resp3.StatusCode)
	}

	// Disconnect closes the link.
	resp4 := postJSON(t, srv, "/ble/disconnect", map[string]any{"slot": "trainer"})
	decodeBody[map[string]any](t, resp4)
	if resp4.StatusCode != http.StatusOK {
		t.Errorf("disconnect status = %d", resp4.StatusCode)
	}
}

func TestBLEEventsStreamSendsSnapshot(t *testing.T) {
	f, _, _ := bleTrainerFake()
	srv, _ := newBLEApp(t, "server", f)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/ble/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type = %q", ct)
	}

	// Read SSE frames until the snapshot's control event arrives: six
	// device events plus the control event come first. A frame ends at its
	// blank line, so the control data is read before the loop stops.
	scanner := bufio.NewScanner(resp.Body)
	var events []string
	var controlData string
	lastEvent := ""
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if lastEvent == "control" && controlData != "" {
				break
			}
			lastEvent = ""
			continue
		}
		if strings.HasPrefix(line, "event: ") {
			lastEvent = strings.TrimPrefix(line, "event: ")
			events = append(events, lastEvent)
		} else if strings.HasPrefix(line, "data: ") && lastEvent == "control" {
			controlData = strings.TrimPrefix(line, "data: ")
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(events) != 7 {
		t.Fatalf("events = %v, want 6 device + 1 control", events)
	}
	for _, want := range []string{"device", "control"} {
		found := false
		for _, e := range events {
			if e == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no %s event in %v", want, events)
		}
	}
	var control struct {
		HasControl bool `json:"hasControl"`
	}
	if err := json.Unmarshal([]byte(controlData), &control); err != nil {
		t.Fatalf("control data %q: %v", controlData, err)
	}
}
