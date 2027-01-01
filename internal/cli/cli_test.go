package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"niemandsland/internal/geo"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestDefaults(t *testing.T) {
	opts, warnings, err := Parse(nil, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %q", warnings)
	}
	want := Options{
		Addr:       "127.0.0.1:8443",
		DataDir:    "data",
		PhotonURL:  geo.DefaultPhotonURL,
		BLE:        "browser",
		BLEAdapter: "hci0",
	}
	if !reflect.DeepEqual(opts, want) {
		t.Fatalf("options = %#v, want %#v", opts, want)
	}
}

func TestEnvironment(t *testing.T) {
	opts, warnings, err := Parse(nil, env(map[string]string{
		"NL_ADDR":                  "0.0.0.0:9000",
		"NL_DATA":                  "/var/lib/nl",
		"NL_PHOTON":                "https://photon.example",
		"NL_CERT":                  "/tls/cert.pem",
		"NL_KEY":                   "/tls/key.pem",
		"NL_CERT_INFO":             "YES",
		"NL_ALLOWED_HOSTS":         " ride.example , phone.example:8443 ,,",
		"NL_ALLOW_PRIVATE_BROUTER": "on",
		"NL_BLE":                   "server",
		"NL_BLE_ADAPTER":           "hci1",
		"NL_AUTH_TOKEN":            "s3cret token",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %q", warnings)
	}
	want := Options{
		Addr:                "0.0.0.0:9000",
		DataDir:             "/var/lib/nl",
		PhotonURL:           "https://photon.example",
		CertFile:            "/tls/cert.pem",
		KeyFile:             "/tls/key.pem",
		CertInfo:            true,
		AllowedHosts:        []string{"ride.example", "phone.example:8443"},
		AllowPrivateBRouter: true,
		BLE:                 "server",
		BLEAdapter:          "hci1",
		AuthToken:           "s3cret token",
	}
	if !reflect.DeepEqual(opts, want) {
		t.Fatalf("options = %#v, want %#v", opts, want)
	}
}

func TestBooleanSpellings(t *testing.T) {
	for _, value := range []string{"true", "TRUE", "1", "yes", "on", " On "} {
		opts, _, err := Parse(nil, env(map[string]string{"NL_CERT_INFO": value}))
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		if !opts.CertInfo {
			t.Fatalf("%q parsed as false", value)
		}
	}
	for _, value := range []string{"false", "FALSE", "0", "no", "off"} {
		if _, _, err := Parse(nil, env(map[string]string{"NL_CERT_INFO": value})); err != nil {
			t.Fatalf("%q: %v", value, err)
		}
	}
}

func TestFlagBeatsEnvironment(t *testing.T) {
	getenv := env(map[string]string{
		"NL_ADDR":                  "0.0.0.0:9000",
		"NL_DATA":                  "/env",
		"NL_CERT_INFO":             "true",
		"NL_ALLOW_PRIVATE_BROUTER": "true",
	})
	opts, warnings, err := Parse([]string{
		"--addr", "127.0.0.1:8443",
		"--data=/flag",
		"--cert-info=false",
		"--allow-private-brouter=no",
	}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %q", warnings)
	}
	if opts.Addr != "127.0.0.1:8443" || opts.DataDir != "/flag" {
		t.Fatalf("flags did not win: %#v", opts)
	}
	if opts.CertInfo || opts.AllowPrivateBRouter {
		t.Fatalf("false flags did not win: %#v", opts)
	}
}

func TestEmptyEnvironmentIsUnset(t *testing.T) {
	opts, _, err := Parse(nil, env(map[string]string{"NL_DATA": "", "NL_CERT_INFO": ""}))
	if err != nil {
		t.Fatal(err)
	}
	if opts.DataDir != "data" || opts.CertInfo {
		t.Fatalf("empty environment changed options: %#v", opts)
	}
}

func TestInvalidEnvironment(t *testing.T) {
	_, _, err := Parse(nil, env(map[string]string{"NL_ALLOW_PRIVATE_BROUTER": "maybe"}))
	if err == nil || !strings.Contains(err.Error(), "NL_ALLOW_PRIVATE_BROUTER") || !strings.Contains(err.Error(), "maybe") {
		t.Fatalf("err = %v, want variable and value", err)
	}
}

func TestInvalidFlag(t *testing.T) {
	_, _, err := Parse([]string{"--cert-info=maybe"}, env(nil))
	if err == nil || !strings.Contains(err.Error(), "--cert-info") {
		t.Fatalf("err = %v, want flag name", err)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"-addr", "127.0.0.1:8443"}, "must start with --"},
		{[]string{"-h"}, "must start with --"},
		{[]string{"--unknown"}, "unknown flag --unknown"},
		{[]string{"file"}, "unexpected argument"},
		{[]string{"--addr"}, "needs a value"},
		{[]string{"--data"}, "needs a value"},
		{[]string{"--data", ""}, "must not be empty"},
		{[]string{"--addr", "--data", "x"}, "unexpected argument"},
	}
	for _, tt := range tests {
		_, _, err := Parse(tt.args, env(nil))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: err = %v, want %q", tt.args, err, tt.want)
		}
	}
}

func TestBLEFlag(t *testing.T) {
	for _, value := range []string{"browser", "server", "auto"} {
		opts, _, err := Parse([]string{"--ble", value}, env(nil))
		if err != nil {
			t.Fatalf("--ble %s: %v", value, err)
		}
		if opts.BLE != value {
			t.Errorf("--ble %s: got %q", value, opts.BLE)
		}
	}
	opts, _, err := Parse(nil, env(map[string]string{"NL_BLE": "server"}))
	if err != nil || opts.BLE != "server" {
		t.Errorf("NL_BLE: opts %#v, err %v", opts, err)
	}
	if _, _, err := Parse([]string{"--ble", "sideways"}, env(nil)); err == nil {
		t.Error("--ble sideways accepted")
	}

	opts, _, err = Parse([]string{"--ble-adapter", "hci2"}, env(nil))
	if err != nil || opts.BLEAdapter != "hci2" {
		t.Errorf("--ble-adapter: opts %#v, err %v", opts, err)
	}
	opts, _, err = Parse(nil, env(map[string]string{"NL_BLE_ADAPTER": "hci3"}))
	if err != nil || opts.BLEAdapter != "hci3" {
		t.Errorf("NL_BLE_ADAPTER: opts %#v, err %v", opts, err)
	}
	if _, _, err := Parse([]string{"--ble-adapter", ""}, env(nil)); err == nil {
		t.Error("empty --ble-adapter accepted")
	}
}

func TestAuthTokenFlag(t *testing.T) {
	opts, _, err := Parse([]string{"--auth-token", "abc123"}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if opts.AuthToken != "abc123" {
		t.Fatalf("--auth-token: %#v", opts)
	}
	opts, _, err = Parse([]string{"--auth-token=from-flag"}, env(map[string]string{"NL_AUTH_TOKEN": "from-env"}))
	if err != nil {
		t.Fatal(err)
	}
	if opts.AuthToken != "from-flag" {
		t.Fatalf("flag did not win: %q", opts.AuthToken)
	}
	opts, _, err = Parse(nil, env(map[string]string{"NL_AUTH_TOKEN": "from-env"}))
	if err != nil || opts.AuthToken != "from-env" {
		t.Fatalf("NL_AUTH_TOKEN: %#v, err %v", opts, err)
	}
	if _, _, err := Parse([]string{"--auth-token", ""}, env(nil)); err == nil || !strings.Contains(err.Error(), "--auth-token") {
		t.Fatalf("empty --auth-token: err = %v, want refusal", err)
	}
	// A token padded by an env file is trimmed so it matches the bearer
	// header, which trims when parsed, and a whitespace-only one is refused.
	opts, _, err = Parse(nil, env(map[string]string{"NL_AUTH_TOKEN": "  padded token \n"})) //nolint:gosec // Test fixture, not a credential.
	if err != nil {
		t.Fatal(err)
	}
	if opts.AuthToken != "padded token" {
		t.Fatalf("padded env token = %q, want trimmed", opts.AuthToken)
	}
	if _, _, err := Parse(nil, env(map[string]string{"NL_AUTH_TOKEN": "   "})); err == nil || !strings.Contains(err.Error(), "--auth-token") {
		t.Fatalf("whitespace env token: err = %v, want refusal", err)
	}
	if _, _, err := Parse([]string{"--auth-token", "  "}, env(nil)); err == nil || !strings.Contains(err.Error(), "--auth-token") {
		t.Fatalf("whitespace flag token: err = %v, want refusal", err)
	}
	var buf bytes.Buffer
	Usage(&buf)
	if !strings.Contains(buf.String(), "--auth-token") || !strings.Contains(buf.String(), "NL_AUTH_TOKEN") {
		t.Errorf("usage missing auth token reference:\n%s", buf.String())
	}
}

func TestHelp(t *testing.T) {
	_, _, err := Parse([]string{"--help"}, env(nil))
	if !errors.Is(err, ErrHelp) {
		t.Fatalf("err = %v, want ErrHelp", err)
	}
	var buf bytes.Buffer
	Usage(&buf)
	out := buf.String()
	for _, want := range []string{"--addr", "NL_ADDR", "--allow-private-brouter", "NL_ALLOW_PRIVATE_BROUTER", "127.0.0.1:8443", "--ble", "NL_BLE", "--ble-adapter", "NL_BLE_ADAPTER"} {
		if !strings.Contains(out, want) {
			t.Errorf("usage missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "  -addr") {
		t.Errorf("usage shows a single-dash flag:\n%s", out)
	}
}

func TestCertificatePair(t *testing.T) {
	if _, _, err := Parse([]string{"--cert", "c.pem"}, env(nil)); err == nil || !strings.Contains(err.Error(), "--cert and --key") {
		t.Fatalf("only --cert: err = %v", err)
	}
	opts, _, err := Parse([]string{"--key", "k.pem"}, env(map[string]string{"NL_CERT": "c.pem"}))
	if err != nil {
		t.Fatal(err)
	}
	if opts.CertFile != "c.pem" || opts.KeyFile != "k.pem" {
		t.Fatalf("mixed sources = %#v", opts)
	}
	if _, _, err := Parse([]string{"--cert", "c.pem", "--key", "k.pem"}, env(nil)); err != nil {
		t.Fatal(err)
	}
}

func TestDeprecatedEnvironment(t *testing.T) {
	getenv := env(map[string]string{"NIEMANDSLAND_ALLOW_PRIVATE_BROUTER": "yes"})
	opts, warnings, err := Parse(nil, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if !opts.AllowPrivateBRouter {
		t.Fatal("old variable not applied")
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "deprecated") {
		t.Fatalf("warnings = %q", warnings)
	}

	getenv = env(map[string]string{
		"NIEMANDSLAND_ALLOW_PRIVATE_BROUTER": "yes",
		"NL_ALLOW_PRIVATE_BROUTER":           "false",
	})
	opts, warnings, err = Parse(nil, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if opts.AllowPrivateBRouter || len(warnings) != 0 {
		t.Fatalf("new variable did not win: %#v, warnings %q", opts, warnings)
	}
}

func TestDemoFlag(t *testing.T) {
	opts, _, err := Parse([]string{"--demo"}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Demo || opts.DataDir != "data-demo" {
		t.Fatalf("--demo: %#v, want Demo and data-demo", opts)
	}

	opts, _, err = Parse(nil, env(map[string]string{"NL_DEMO": "on"}))
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Demo || opts.DataDir != "data-demo" {
		t.Fatalf("NL_DEMO: %#v, want Demo and data-demo", opts)
	}

	dir := filepath.Join(t.TempDir(), "demo-data")
	opts, _, err = Parse([]string{"--demo", "--data", dir}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if opts.DataDir != dir {
		t.Fatalf("explicit data dir = %q, want %q", opts.DataDir, dir)
	}
}

func TestDemoRefusesRealData(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Parse([]string{"--demo", "--data", dir}, env(nil)); err == nil || !strings.Contains(err.Error(), "refuses") {
		t.Fatalf("real data dir: err = %v, want refusal", err)
	}
	marked := t.TempDir()
	if err := os.WriteFile(filepath.Join(marked, ".demo"), []byte("demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(marked, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Parse([]string{"--demo", "--data", marked}, env(nil)); err != nil {
		t.Fatalf("marked demo dir refused: %v", err)
	}
}

func TestDreeveFlags(t *testing.T) {
	// Flag parsing.
	opts, _, err := Parse([]string{"--dreeve-api-key", "drv_test123", "--allow-private-dreeve"}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if opts.DreeveAPIKey != "drv_test123" {
		t.Errorf("--dreeve-api-key: got %q", opts.DreeveAPIKey)
	}
	if !opts.AllowPrivateDreeve {
		t.Error("--allow-private-dreeve: got false")
	}

	// Environment parsing.
	opts, _, err = Parse(nil, env(map[string]string{
		"NL_DREEVE_API_KEY":       "drv_env456",
		"NL_ALLOW_PRIVATE_DREEVE": "true",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if opts.DreeveAPIKey != "drv_env456" {
		t.Errorf("NL_DREEVE_API_KEY: got %q", opts.DreeveAPIKey)
	}
	if !opts.AllowPrivateDreeve {
		t.Error("NL_ALLOW_PRIVATE_DREEVE: got false")
	}

	// Flag beats environment.
	opts, _, err = Parse([]string{"--dreeve-api-key", "from-flag"}, env(map[string]string{"NL_DREEVE_API_KEY": "from-env"}))
	if err != nil {
		t.Fatal(err)
	}
	if opts.DreeveAPIKey != "from-flag" {
		t.Errorf("flag did not win: got %q", opts.DreeveAPIKey)
	}

	// Defaults: both unset.
	opts, _, err = Parse(nil, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if opts.DreeveAPIKey != "" || opts.AllowPrivateDreeve {
		t.Errorf("defaults: got key=%q allowPrivate=%t", opts.DreeveAPIKey, opts.AllowPrivateDreeve)
	}

	// Usage mentions both options.
	var buf bytes.Buffer
	Usage(&buf)
	out := buf.String()
	for _, want := range []string{"--dreeve-api-key", "NL_DREEVE_API_KEY", "--allow-private-dreeve", "NL_ALLOW_PRIVATE_DREEVE"} {
		if !strings.Contains(out, want) {
			t.Errorf("usage missing %q", want)
		}
	}
}
