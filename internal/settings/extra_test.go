package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFTPOptionalAndValidated(t *testing.T) {
	base := map[string]string{
		"riderKg": "75", "bikeKg": "10", "maxGrade": "10",
		"crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter",
	}
	get := func(over map[string]string) func(string) string {
		return func(k string) string {
			if v, ok := over[k]; ok {
				return v
			}
			return base[k]
		}
	}
	if s, errs := ParseForm(get(nil)); len(errs) != 0 || s.FTPW != 0 {
		t.Errorf("missing FTP: %+v, %v", s, errs)
	}
	if s, errs := ParseForm(get(map[string]string{"ftpW": " 250 "})); len(errs) != 0 || s.FTPW != 250 {
		t.Errorf("FTP 250: %+v, %v", s, errs)
	}
	if _, errs := ParseForm(get(map[string]string{"ftpW": "abc"})); errs[FieldFTP] == "" {
		t.Errorf("non-numeric FTP accepted")
	}
	if _, errs := ParseForm(get(map[string]string{"ftpW": "10"})); errs[FieldFTP] == "" {
		t.Errorf("too-low FTP accepted")
	}
	s := Defaults()
	s.FTPW = 250
	if errs := s.Check(); len(errs) != 0 {
		t.Errorf("valid FTP rejected: %v", errs)
	}
	s.FTPW = -5
	if s.Check()[FieldFTP] == "" {
		t.Errorf("negative FTP accepted")
	}
}

func TestUnitsDefaultAndValidation(t *testing.T) {
	base := map[string]string{
		"riderKg": "75", "bikeKg": "10", "maxGrade": "10",
		"crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter",
	}
	if d := Defaults(); d.Units != "metric" {
		t.Errorf("default units = %q, want metric", d.Units)
	}
	// A form without the field keeps the default rather than failing.
	s, errs := ParseForm(func(k string) string { return base[k] })
	if len(errs) != 0 || s.Units != "metric" {
		t.Errorf("missing units: %+v, %v", s, errs)
	}
	s, errs = ParseForm(func(k string) string {
		if k == FieldUnits {
			return " imperial "
		}
		return base[k]
	})
	if len(errs) != 0 || s.Units != "imperial" {
		t.Errorf("imperial units: %+v, %v", s, errs)
	}
	if _, errs := ParseForm(func(k string) string {
		if k == FieldUnits {
			return "yards"
		}
		return base[k]
	}); errs[FieldUnits] == "" {
		t.Error("unknown units accepted")
	}
}

func TestLoadUnitsFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	// A file written before the setting existed loads as metric.
	legacy := `{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter"}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := NewStore(path).Load(); err != nil || got.Units != "metric" {
		t.Errorf("legacy settings units = %q, %v", got.Units, err)
	}
	// An unknown stored unit is a corrupt file, like any other bad value.
	bad := `{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter","units":"yards"}`
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := NewStore(path).Load(); !errors.Is(err, ErrCorrupt) || got != Defaults() {
		t.Errorf("invalid stored units: %+v, %v", got, err)
	}
}

func TestAutoPauseDefaultOffAndRoundTrip(t *testing.T) {
	base := map[string]string{
		"riderKg": "75", "bikeKg": "10", "maxGrade": "10",
		"crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter",
	}
	// A form without the checkbox (unchecked boxes submit nothing) turns it off.
	s, errs := ParseForm(func(k string) string { return base[k] })
	if len(errs) != 0 || s.AutoPause {
		t.Errorf("missing checkbox: %+v, %v", s, errs)
	}
	if d := Defaults(); d.AutoPause {
		t.Errorf("auto-pause default = true, want off")
	}
	// A checked box submits its value.
	s, errs = ParseForm(func(k string) string {
		if k == FieldAutoPause {
			return "on"
		}
		return base[k]
	})
	if len(errs) != 0 || !s.AutoPause {
		t.Errorf("checked checkbox: %+v, %v", s, errs)
	}
	// A stored file keeps the choice.
	got, err := Decode([]byte(`{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter","autoPause":true}`))
	if err != nil || !got.AutoPause {
		t.Errorf("stored autoPause: %+v, %v", got, err)
	}
}

func TestPowerAvgDefaultOffAndRoundTrip(t *testing.T) {
	base := map[string]string{
		"riderKg": "75", "bikeKg": "10", "maxGrade": "10",
		"crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter",
	}
	// A form without the checkbox (unchecked boxes submit nothing) turns it off.
	s, errs := ParseForm(func(k string) string { return base[k] })
	if len(errs) != 0 || s.PowerAvg3s {
		t.Errorf("missing checkbox: %+v, %v", s, errs)
	}
	if d := Defaults(); d.PowerAvg3s {
		t.Errorf("3 s power average default = true, want raw")
	}
	// A checked box submits its value.
	s, errs = ParseForm(func(k string) string {
		if k == FieldPowerAvg3s {
			return "on"
		}
		return base[k]
	})
	if len(errs) != 0 || !s.PowerAvg3s {
		t.Errorf("checked checkbox: %+v, %v", s, errs)
	}
	// A stored file keeps the choice; a missing field reads as raw.
	got, err := Decode([]byte(`{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter","powerAvg3s":true}`))
	if err != nil || !got.PowerAvg3s {
		t.Errorf("stored powerAvg3s: %+v, %v", got, err)
	}
	legacy, err := Decode([]byte(`{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter"}`))
	if err != nil || legacy.PowerAvg3s {
		t.Errorf("legacy file without powerAvg3s: %+v, %v", legacy, err)
	}
	// A non-boolean stored value is a corrupt file and resets to defaults.
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	bad := `{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter","powerAvg3s":"yes"}`
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := NewStore(path).Load(); !errors.Is(err, ErrCorrupt) || got != Defaults() {
		t.Errorf("invalid stored powerAvg3s: %+v, %v", got, err)
	}
}

func TestSoundCuesDefaultOffAndRoundTrip(t *testing.T) {
	base := map[string]string{
		"riderKg": "75", "bikeKg": "10", "maxGrade": "10",
		"crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter",
	}
	// A form without the checkbox (unchecked boxes submit nothing) turns it off.
	s, errs := ParseForm(func(k string) string { return base[k] })
	if len(errs) != 0 || s.SoundCues {
		t.Errorf("missing checkbox: %+v, %v", s, errs)
	}
	if d := Defaults(); d.SoundCues {
		t.Errorf("sound cues default = true, want off")
	}
	// A checked box submits its value.
	s, errs = ParseForm(func(k string) string {
		if k == FieldSoundCues {
			return "on"
		}
		return base[k]
	})
	if len(errs) != 0 || !s.SoundCues {
		t.Errorf("checked checkbox: %+v, %v", s, errs)
	}
	// A stored file keeps the choice; a missing field reads as off.
	got, err := Decode([]byte(`{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter","soundCues":true}`))
	if err != nil || !got.SoundCues {
		t.Errorf("stored soundCues: %+v, %v", got, err)
	}
	legacy, err := Decode([]byte(`{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter"}`))
	if err != nil || legacy.SoundCues {
		t.Errorf("legacy file without soundCues: %+v, %v", legacy, err)
	}
	// A non-boolean stored value is a corrupt file and resets to defaults.
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	bad := `{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter","soundCues":"yes"}`
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := NewStore(path).Load(); !errors.Is(err, ErrCorrupt) || got != Defaults() {
		t.Errorf("invalid stored soundCues: %+v, %v", got, err)
	}
}

func TestLoadMarksCorruptWithSentinelAndKeepsFTP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := NewStore(path)
	if _, err := st.Load(); !errors.Is(err, ErrCorrupt) {
		t.Errorf("corrupt load error = %v, want ErrCorrupt", err)
	}
	s := Defaults()
	s.FTPW = 275
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	got, err := st.Load()
	if err != nil || got.FTPW != 275 {
		t.Errorf("round trip FTP = %v, %v", got.FTPW, err)
	}
}

func TestLoadRejectsOutOfRangeValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	for _, body := range []string{
		`{"riderKg":0,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter"}`,
		`{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":99,"estPowerW":150,"brouterUrl":"https://brouter.de/brouter"}`,
		`{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"file:///etc/passwd"}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := NewStore(path).Load()
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("invalid stored settings load error = %v, want ErrCorrupt", err)
		}
		if got != Defaults() {
			t.Errorf("invalid stored settings = %+v, want defaults", got)
		}
	}
	// A private BRouter URL is a valid stored setting; the destination check
	// happens where the URL is used, with the server's allow-private switch.
	if err := os.WriteFile(path, []byte(`{"riderKg":75,"bikeKg":10,"maxGrade":10,"crr":0.004,"estPowerW":150,"brouterUrl":"http://localhost:17777/brouter"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := NewStore(path).Load(); err != nil || got.BRouterURL != "http://localhost:17777/brouter" {
		t.Errorf("local BRouter URL rejected on load: %+v, %v", got, err)
	}
}

func TestCheckDestination(t *testing.T) {
	for _, raw := range []string{
		"http://localhost:17777/brouter",
		"http://127.0.0.1/brouter",
		"http://10.0.0.5/brouter",
		"http://192.168.1.10/brouter",
		"http://[::1]:17777/brouter",
	} {
		if err := CheckDestination(raw, false); err == nil {
			t.Errorf("%s accepted without opt-in", raw)
		}
		if err := CheckDestination(raw, true); err != nil {
			t.Errorf("%s refused with opt-in: %v", raw, err)
		}
	}
	if err := CheckDestination("https://brouter.de/brouter", false); err != nil {
		t.Errorf("public URL refused: %v", err)
	}
}
