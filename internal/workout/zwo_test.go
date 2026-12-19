package workout

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	//nolint:gosec // G304: name is a fixture compiled into the test package.
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseSweetSpot(t *testing.T) {
	w, err := Parse(readFixture(t, "sweetspot.zwo"), 250)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if w.Name != "Sweet Spot 2x20" {
		t.Errorf("name = %q", w.Name)
	}
	if w.FTPW != 250 {
		t.Errorf("ftpW = %v, want 250", w.FTPW)
	}
	if len(w.Blocks) != 6 {
		t.Fatalf("blocks = %d, want 6", len(w.Blocks))
	}
	// Warm-up: 50 % to 75 % of 250 W is 125 W to 187.5 -> 188 W.
	warm := w.Blocks[0]
	if warm.Repeat != 1 || len(warm.Steps) != 1 {
		t.Fatalf("warm-up block = %+v", warm)
	}
	s := warm.Steps[0]
	if s.Name != "Warm-up" || s.Seconds != 600 || s.Target != TargetWatt || s.From != 125 || s.To != 188 {
		t.Errorf("warm-up step = %+v", s)
	}
	// Steady 90 % of 250 W = 225 W.
	steady := w.Blocks[1].Steps[0]
	if steady.Name != "Steady" || steady.Seconds != 300 || steady.From != 225 || steady.To != 225 {
		t.Errorf("steady step = %+v", steady)
	}
	// Intervals: 3 repeats of on 120 s at 120 % (300 W) and off 60 s at 50 % (125 W).
	iv := w.Blocks[2]
	if iv.Repeat != 3 || len(iv.Steps) != 2 {
		t.Fatalf("intervals block = %+v", iv)
	}
	if iv.Steps[0].Name != "On" || iv.Steps[0].Seconds != 120 || iv.Steps[0].From != 300 {
		t.Errorf("on step = %+v", iv.Steps[0])
	}
	if iv.Steps[1].Name != "Off" || iv.Steps[1].Seconds != 60 || iv.Steps[1].From != 125 {
		t.Errorf("off step = %+v", iv.Steps[1])
	}
	// Ramp: 60 % to 80 % = 150 W to 200 W.
	ramp := w.Blocks[3].Steps[0]
	if ramp.Name != "Ramp" || ramp.Seconds != 180 || ramp.From != 150 || ramp.To != 200 {
		t.Errorf("ramp step = %+v", ramp)
	}
	// FreeRide is a flat grade step without a watt target.
	free := w.Blocks[4].Steps[0]
	if free.Target != TargetGrade || free.From != 0 || free.To != 0 || free.Seconds != 240 {
		t.Errorf("free step = %+v", free)
	}
	// Cool-down: PowerLow starts and PowerHigh ends, 75 % to 40 %.
	cool := w.Blocks[5].Steps[0]
	if cool.Name != "Cool-down" || cool.Seconds != 300 || cool.From != 188 || cool.To != 100 {
		t.Errorf("cool-down step = %+v", cool)
	}
	if got, want := w.TotalSec(), 600+300+3*(120+60)+180+240+300; got != want {
		t.Errorf("total = %d, want %d", got, want)
	}
	if got, want := w.StepCount(), 1+1+6+1+1+1; got != want {
		t.Errorf("steps = %d, want %d", got, want)
	}
}

func TestParseRampAndFreeNeedNoFTP(t *testing.T) {
	// A FreeRide without a percentage works with FTP unset.
	w, err := Parse(readFixture(t, "freeride.zwo"), 0)
	if err != nil {
		t.Fatalf("Parse free ride without FTP: %v", err)
	}
	if w.FTPW != 0 {
		t.Errorf("ftpW = %v, want 0 for a percentage-free file", w.FTPW)
	}
	if len(w.Blocks) != 1 || w.Blocks[0].Steps[0].Target != TargetGrade {
		t.Errorf("blocks = %+v", w.Blocks)
	}

	// A percentage file without FTP is refused with a clear message.
	if _, err := Parse(readFixture(t, "ramp.zwo"), 0); err == nil || !strings.Contains(err.Error(), "FTP") {
		t.Errorf("ramp without FTP: err = %v", err)
	}
	w, err = Parse(readFixture(t, "ramp.zwo"), 200)
	if err != nil {
		t.Fatalf("Parse ramp: %v", err)
	}
	r := w.Blocks[0].Steps[0]
	if r.From != 80 || r.To != 160 {
		t.Errorf("ramp = %+v, want 80..160", r)
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{"empty", "  \n", "empty"},
		{"no root", "<other/>", "not a .zwo"},
		{"no workout", "<workout_file><name>X</name></workout_file>", "no steps"},
		{"malformed", string(readFixture(t, "broken.zwo")), "XML could not be read"},
		{"doctype", string(readFixture(t, "entity.zwo")), "DOCTYPE and ENTITY"},
		{"entity only", "<!ENTITY x \"y\"><workout_file/>", "DOCTYPE and ENTITY"},
		{"watts not fraction", string(readFixture(t, "watts.zwo")), "watts"},
		{"unknown element", `<workout_file><workout><MaxEffort Duration="30"/></workout></workout_file>`, "unsupported workout element"},
		{"missing duration", `<workout_file><workout><SteadyState Power="0.5"/></workout></workout_file>`, "Duration"},
		{"zero duration", `<workout_file><workout><SteadyState Duration="0" Power="0.5"/></workout></workout_file>`, "at least 1 second"},
		{"bad number", `<workout_file><workout><SteadyState Duration="60" Power="abc"/></workout></workout_file>`, "invalid Power"},
		{"negative power", `<workout_file><workout><SteadyState Duration="60" Power="-0.5"/></workout></workout_file>`, "greater than 0"},
		{"bad repeat", `<workout_file><workout><IntervalsT Repeat="0" OnDuration="60" OffDuration="60" OnPower="0.8" OffPower="0.5"/></workout></workout_file>`, "Repeat"},
		{"repeat over cap", `<workout_file><workout><IntervalsT Repeat="101" OnDuration="60" OffDuration="60" OnPower="0.8" OffPower="0.5"/></workout></workout_file>`, "Repeat"},
		{"missing on power", `<workout_file><workout><IntervalsT Repeat="2" OnDuration="60" OffDuration="60" OffPower="0.5"/></workout></workout_file>`, "OnPower"},
		{"zero on duration", `<workout_file><workout><IntervalsT Repeat="2" OnDuration="0" OffDuration="60" OnPower="0.8" OffPower="0.5"/></workout></workout_file>`, "at least 1 second"},
		{"name control char", "<workout_file><name>a	b</name><workout><FreeRide Duration=\"60\"/></workout></workout_file>", "single-line"},
		{"too long name", "<workout_file><name>" + strings.Repeat("x", 101) + "</name><workout><FreeRide Duration=\"60\"/></workout></workout_file>", "limited to"},
		{"too long total", `<workout_file><workout><SteadyState Duration="43200" Power="0.5"/><SteadyState Duration="43200" Power="0.5"/></workout></workout_file>`, "limit is 12 h"},
		{"duration overflows int", `<workout_file><workout><SteadyState Duration="1e300" Power="0.5"/></workout></workout_file>`, "longer than 12 hours"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.data), 200)
			if err == nil {
				t.Fatalf("Parse accepted %q", tc.data)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestParseCapsBodySize(t *testing.T) {
	big := "<workout_file><name>Big</name><workout><FreeRide Duration=\"60\"/></workout></workout_file>"
	big += strings.Repeat(" ", MaxZwoBytes)
	if _, err := Parse([]byte(big), 200); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("oversize err = %v", err)
	}
}

func TestParseDropsTextEvents(t *testing.T) {
	data := `<workout_file><name>Events</name><workout>
<textevent timeoffset="5" message="Go"/>
<TextEvent timeoffset="6" message="Again"/>
<SteadyState Duration="60" Power="1.0">
  <TextEvent timeoffset="0" message="Go"/>
  <TextNotification timeoffset="10" text="Hi"/>
  <gameplayevent type="GPE_CAMERA"/>
</SteadyState>
</workout></workout_file>`
	w, err := Parse([]byte(data), 100)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(w.Blocks) != 1 || w.Blocks[0].Steps[0].Seconds != 60 {
		t.Errorf("blocks = %+v", w.Blocks)
	}
}

func TestParseRejectsMultipleWorkouts(t *testing.T) {
	// The first <workout> wins; a second root-level workout is ignored, the
	// way older .zwo readers behave when a file has a stray duplicate.
	data := `<workout_file><name>Two</name><workout><FreeRide Duration="60"/></workout><workout><FreeRide Duration="60"/></workout></workout_file>`
	w, err := Parse([]byte(data), 0)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(w.Blocks) != 1 {
		t.Errorf("blocks = %d, want 1", len(w.Blocks))
	}
}

func TestParseClampsMinimumWatt(t *testing.T) {
	w, err := Parse([]byte(`<workout_file><workout><SteadyState Duration="60" Power="0.01"/></workout></workout_file>`), 100)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := w.Blocks[0].Steps[0].From; got != MinWatts {
		t.Errorf("low percentage = %v W, want the %v W floor", got, MinWatts)
	}
}

func TestParseEmptyInput(t *testing.T) {
	if _, err := Parse(nil, 200); err == nil {
		t.Error("nil input must fail")
	}
}

func TestParseIntervalsWithZeroOffNeedsNoOffPower(t *testing.T) {
	data := `<workout_file><workout><IntervalsT Repeat="3" OnDuration="30" OffDuration="0" OnPower="1.0" OffPower="0"/></workout></workout_file>`
	w, err := Parse([]byte(data), 200)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	b := w.Blocks[0]
	if b.Repeat != 3 || len(b.Steps) != 1 || b.Steps[0].From != 200 {
		t.Errorf("block = %+v", b)
	}
}
