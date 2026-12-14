package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func form(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

func TestDefaultsAreValid(t *testing.T) {
	d := Defaults()
	if err := d.Validate(); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
	if got, want := d.Cw(), 0.0044*85; got != want {
		t.Errorf("Cw = %v, want %v", got, want)
	}
}

func TestParseForm(t *testing.T) {
	s, errs := ParseForm(form(map[string]string{
		"riderKg": " 82.5 ", "bikeKg": "9", "maxGrade": "8", "crr": "0.0045",
		"estPowerW": " 210 ", "brouterUrl": " http://localhost:17777/brouter ",
	}))
	if len(errs) != 0 {
		t.Fatalf("unexpected problems: %v", errs)
	}
	if s.RiderKG != 82.5 || s.BikeKG != 9 || s.MaxGrade != 8 || s.Crr != 0.0045 || s.EstPowerW != 210 {
		t.Errorf("parsed = %+v", s)
	}
	if s.BRouterURL != "http://localhost:17777/brouter" {
		t.Errorf("URL = %q", s.BRouterURL)
	}
	if got, want := s.Cw(), 0.0044*91.5; got != want {
		t.Errorf("Cw = %v, want %v", got, want)
	}
}

func TestParseFormProblems(t *testing.T) {
	tests := []struct {
		name  string
		form  map[string]string
		field string
		want  string
	}{
		{"missing rider", map[string]string{"bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter"}, FieldRider, "required"},
		{"rider not a number", map[string]string{"riderKg": "75kg", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter"}, FieldRider, "Enter a number"},
		{"rider with trailing junk", map[string]string{"riderKg": "75abc", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter"}, FieldRider, "Enter a number"},
		{"rider NaN", map[string]string{"riderKg": "NaN", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter"}, FieldRider, "Enter a number"},
		{"rider too light", map[string]string{"riderKg": "5", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter"}, FieldRider, "between 20 and 250"},
		{"bike negative", map[string]string{"riderKg": "75", "bikeKg": "-1", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter"}, FieldBike, "between 0 and 250"},
		{"grade too steep", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "60", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter"}, FieldMaxGrade, "between 0 and 40"},
		{"crr too high", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "10", "crr": "0.03", "estPowerW": "150", "brouterUrl": "https://brouter.de/brouter"}, FieldCrr, "between 0.0000 and 0.0255"},
		{"missing power", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "brouterUrl": "https://brouter.de/brouter"}, FieldEstPower, "required"},
		{"power too low", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "0", "brouterUrl": "https://brouter.de/brouter"}, FieldEstPower, "between 20 and 1000"},
		{"power too high", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "5000", "brouterUrl": "https://brouter.de/brouter"}, FieldEstPower, "between 20 and 1000"},
		{"empty URL", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": ""}, FieldBRouterURL, "required"},
		{"file URL", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "file:///etc/passwd"}, FieldBRouterURL, "http:// or https://"},
		{"URL without host", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https:///brouter"}, FieldBRouterURL, "needs a host"},
		{"URL with space", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/a b"}, FieldBRouterURL, "spaces"},
		{"URL too long", map[string]string{"riderKg": "75", "bikeKg": "10", "maxGrade": "10", "crr": "0.004", "estPowerW": "150", "brouterUrl": "https://brouter.de/" + strings.Repeat("x", 300)}, FieldBRouterURL, "too long"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := ParseForm(form(tc.form))
			msg, ok := errs[tc.field]
			if !ok {
				t.Fatalf("no problem reported for %s: %v", tc.field, errs)
			}
			if !strings.Contains(msg, tc.want) {
				t.Errorf("message = %q, want it to mention %q", msg, tc.want)
			}
		})
	}
}

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "settings.json")
	st := NewStore(path)

	s, err := st.Load()
	if err != nil {
		t.Fatalf("missing file must load defaults: %v", err)
	}
	if s != Defaults() {
		t.Errorf("defaults = %+v", s)
	}

	s.RiderKG = 80
	s.BRouterURL = "http://localhost:17777/brouter"
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	back, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if back != s {
		t.Errorf("round trip = %+v, want %+v", back, s)
	}

	// A legitimate zero survives a reload: 0 % maximum grade and zero
	// rolling resistance are valid settings, not missing fields.
	zero := Defaults()
	zero.MaxGrade = 0
	zero.Crr = 0
	if err := st.Save(zero); err != nil {
		t.Fatal(err)
	}
	if back, err = st.Load(); err != nil || back.MaxGrade != 0 || back.Crr != 0 {
		t.Errorf("zeros reverted on load: %+v, %v", back, err)
	}
	s, _ = st.Load()
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}

	if err := st.Save(Settings{RiderKG: 1}); err == nil {
		t.Error("invalid settings were saved")
	}
	if back, _ = st.Load(); back != s {
		t.Error("a rejected save must not change the file")
	}

	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if back, err = st.Load(); err == nil {
		t.Error("corrupt file must report an error")
	} else if back != Defaults() {
		t.Errorf("corrupt file must fall back to defaults, got %+v", back)
	}

	// A file without the newer fields still loads.
	if err := os.WriteFile(path, []byte(`{"riderKg":90,"bikeKg":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	back, err = st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if back.RiderKG != 90 || back.BikeKG != 8 || back.BRouterURL == "" || back.Crr == 0 || back.MaxGrade == 0 || back.EstPowerW != Defaults().EstPowerW {
		t.Errorf("partial file = %+v", back)
	}
	if err := back.Validate(); err != nil {
		t.Errorf("filled-in settings invalid: %v", err)
	}
}
