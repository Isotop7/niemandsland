package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"niemandsland/internal/cli"
)

func TestLogOptions(t *testing.T) {
	var buf bytes.Buffer
	opts := cli.Options{ //nolint:gosec // Test fixture token, not a credential.
		Addr:                "0.0.0.0:8443",
		DataDir:             "data",
		PhotonURL:           "https://photon.example",
		CertFile:            "cert.pem",
		KeyFile:             "key.pem",
		CertInfo:            true,
		AllowedHosts:        []string{"a.example", "b.example:8443"},
		AllowPrivateBRouter: true,
		Demo:                true,
		AuthToken:           "do-not-print-this-token",
	}
	logOptions(log.New(&buf, "", 0), opts)
	got := buf.String()
	for _, want := range []string{
		`config: addr="0.0.0.0:8443"`,
		`data="data"`,
		`photon="https://photon.example"`,
		`cert="cert.pem"`,
		`key="key.pem"`,
		`cert-info=true`,
		`allowed-hosts="a.example,b.example:8443"`,
		`allow-private-brouter=true`,
		`demo=true`,
		`auth=true`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q: %s", want, got)
		}
	}
	if strings.Contains(got, "do-not-print-this-token") {
		t.Errorf("log leaks the auth token: %s", got)
	}
}

func TestLogOptionsEmptyList(t *testing.T) {
	var buf bytes.Buffer
	logOptions(log.New(&buf, "", 0), cli.Options{Addr: "127.0.0.1:8443", DataDir: "data"})
	got := buf.String()
	if !strings.Contains(got, `allowed-hosts=""`) {
		t.Errorf("empty allowed-hosts not rendered: %s", got)
	}
	if !strings.Contains(got, `cert=""`) || !strings.Contains(got, `key=""`) {
		t.Errorf("empty cert/key not rendered: %s", got)
	}
}

func TestLogSettingsDefaults(t *testing.T) {
	var buf bytes.Buffer
	logSettings(log.New(&buf, "", 0), t.TempDir())
	got := buf.String()
	for _, want := range []string{
		`settings: riderKg=75`,
		`bikeKg=10`,
		`maxGrade=10`,
		`estPowerW=150`,
		`brouterUrl=`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q: %s", want, got)
		}
	}
}

func TestLogSettingsStored(t *testing.T) {
	dir := t.TempDir()
	data := `{"riderKg":82,"bikeKg":9,"maxGrade":12,"crr":0.005,"estPowerW":200,"ftpW":260,"brouterUrl":"https://brouter.example"}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	logSettings(log.New(&buf, "", 0), dir)
	got := buf.String()
	for _, want := range []string{
		`riderKg=82`,
		`bikeKg=9`,
		`maxGrade=12`,
		`crr=0.005`,
		`estPowerW=200`,
		`ftpW=260`,
		`brouterUrl="https://brouter.example"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q: %s", want, got)
		}
	}
}

func TestLogSettingsUnreadable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	logSettings(log.New(&buf, "", 0), dir)
	got := buf.String()
	if !strings.Contains(got, "settings:") || strings.Contains(got, "riderKg") {
		t.Errorf("corrupt settings should log error without values: %s", got)
	}
}
