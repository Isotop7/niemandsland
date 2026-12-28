package workout

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"niemandsland/internal/fsutil"
)

func sampleWorkout(t *testing.T) *Workout {
	t.Helper()
	w, err := Parse(readFixture(t, "sweetspot.zwo"), 250)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestStoreRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workouts")
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := sampleWorkout(t)
	if err := st.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !fsutil.ValidID(w.ID) {
		t.Fatalf("saved ID %q is not valid", w.ID)
	}
	if w.CreatedAt.IsZero() {
		t.Error("Save did not set CreatedAt")
	}
	if _, err := os.Stat(filepath.Join(dir, w.ID+".json")); err != nil {
		t.Fatalf("workout file missing: %v", err)
	}

	got, err := st.Get(w.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name != w.Name || got.FTPW != 250 || len(got.Blocks) != len(w.Blocks) {
		t.Errorf("round trip lost data: %+v", got)
	}
	if got.Blocks[2].Repeat != 3 || got.Blocks[2].Steps[0].From != 300 {
		t.Errorf("interval block changed: %+v", got.Blocks[2])
	}
	if got.TotalSec() != w.TotalSec() {
		t.Errorf("total = %d, want %d", got.TotalSec(), w.TotalSec())
	}

	list, err := st.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
	sum := list[0]
	if sum.ID != w.ID || sum.Seconds != w.TotalSec() || sum.Steps != w.StepCount() || sum.Blocks != 6 {
		t.Errorf("summary = %+v", sum)
	}
	if sum.MaxWatt != 300 || sum.MaxPercent != 120 {
		t.Errorf("peak = %v W / %v %%, want 300 W / 120 %%", sum.MaxWatt, sum.MaxPercent)
	}

	// A fresh store on the same directory reads the same file.
	st2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st2.Get(w.ID); err != nil {
		t.Errorf("Get after restart: %v", err)
	}
}

func TestStoreRejectsBadWorkouts(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bad := []*Workout{
		{Name: "", Blocks: []Block{{Repeat: 1, Steps: []Step{{Name: "A", Seconds: 60, Target: TargetWatt, From: 100, To: 100}}}}},
		{Name: "No blocks"},
		{Name: "Bad repeat", Blocks: []Block{{Repeat: 0, Steps: []Step{{Name: "A", Seconds: 60, Target: TargetWatt, From: 100, To: 100}}}}},
		{Name: "Bad grade", Blocks: []Block{{Repeat: 1, Steps: []Step{{Name: "A", Seconds: 60, Target: TargetGrade, From: 50, To: 50}}}}},
		{Name: "Bad target", Blocks: []Block{{Repeat: 1, Steps: []Step{{Name: "A", Seconds: 60, Target: "slope", From: 1, To: 1}}}}},
		{Name: "Zero seconds", Blocks: []Block{{Repeat: 1, Steps: []Step{{Name: "A", Seconds: 0, Target: TargetWatt, From: 100, To: 100}}}}},
		{Name: "Too long", Blocks: []Block{{Repeat: 1, Steps: []Step{{Name: "A", Seconds: MaxDurationSec, Target: TargetWatt, From: 100, To: 100}, {Name: "B", Seconds: 1, Target: TargetWatt, From: 100, To: 100}}}}},
	}
	for _, w := range bad {
		if err := st.Save(w); err == nil {
			t.Errorf("Save accepted %q", w.Name)
		}
	}
	if _, err := st.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
}

func TestStoreSkipsUnreadableFiles(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	good := sampleWorkout(t)
	if err := st.Save(good); err != nil {
		t.Fatal(err)
	}
	// Junk files that must not hide the good workout.
	for name, body := range map[string]string{
		"20260101-120000-aaaa.json": "{not json",
		"20260101-120000-bbbb.json": `{"id":"20260101-120000-cccc","name":"Mismatch","blocks":[]}`,
		"20260101-120001-dddd.json": `{"id":"20260101-120001-dddd","name":"Invalid","blocks":[]}`,
		"not-an-id.json":            `{"id":"x"}`,
		"notes.txt":                 "ignore me",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listing, err := st.ListDetailed()
	if err != nil {
		t.Fatalf("ListDetailed: %v", err)
	}
	if len(listing.Workouts) != 1 || listing.Workouts[0].ID != good.ID {
		t.Errorf("workouts = %+v", listing.Workouts)
	}
	if !strings.Contains(listing.JSON[good.ID], `"name":"Sweet Spot 2x20"`) {
		t.Errorf("listing JSON = %q", listing.JSON[good.ID])
	}
	if len(listing.Skipped) != 3 {
		t.Errorf("skipped = %+v, want 3", listing.Skipped)
	}
}

func TestStoreDeleteAndLookupErrors(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := sampleWorkout(t)
	if err := st.Save(w); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(w.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := st.Delete(w.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Delete = %v, want ErrNotFound", err)
	}
	if err := st.Delete("../escape"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bad ID Delete = %v, want ErrNotFound", err)
	}
	if _, err := st.Get("../escape"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bad ID Get = %v, want ErrNotFound", err)
	}
	if _, err := st.Get("20260101-120000-aaaa"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing Get = %v, want ErrNotFound", err)
	}
}

func TestStoreImportAndPath(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Path("../escape"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bad ID Path = %v, want ErrNotFound", err)
	}
	if _, err := st.Path("20260101-120000-aaaa"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing Path = %v, want ErrNotFound", err)
	}
	w := sampleWorkout(t)
	w.ID = "20260101-120000-aaaa"
	w.CreatedAt = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := st.Import(w); err != nil {
		t.Fatalf("Import: %v", err)
	}
	path, err := st.Path(w.ID)
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if path != filepath.Join(dir, w.ID+".json") {
		t.Errorf("Path = %q", path)
	}
	got, err := st.Get(w.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != w.ID || got.Name != w.Name || got.FTPW != 250 || !got.CreatedAt.Equal(w.CreatedAt) {
		t.Errorf("imported workout = %+v", got)
	}
	// A second import refuses to overwrite the stored workout.
	other := sampleWorkout(t)
	other.ID = w.ID
	other.Name = "Replacement"
	if err := st.Import(other); !errors.Is(err, ErrExists) {
		t.Errorf("second Import = %v, want ErrExists", err)
	}
	unchanged, err := st.Get(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Name != w.Name {
		t.Errorf("stored workout was overwritten: %+v", unchanged)
	}
	// Bad IDs and invalid workouts are refused.
	bad := sampleWorkout(t)
	bad.ID = "../escape"
	if err := st.Import(bad); err == nil {
		t.Error("Import accepted a bad ID")
	}
	empty := &Workout{ID: "20260101-120001-bbbb", Name: "Empty"}
	if err := st.Import(empty); err == nil {
		t.Error("Import accepted a workout without steps")
	}
}

func TestStoreUpdate(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := sampleWorkout(t)
	if err := st.Save(w); err != nil {
		t.Fatal(err)
	}
	created := w.CreatedAt

	// An update keeps the ID and the creation time and replaces the body.
	edited := sampleWorkout(t)
	edited.ID = w.ID
	edited.Name = "Edited"
	edited.Blocks = edited.Blocks[:1]
	if err := st.Update(edited); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, err := st.Get(w.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name != "Edited" || len(got.Blocks) != 1 {
		t.Errorf("updated workout = %+v", got)
	}
	if !got.CreatedAt.Equal(created) {
		t.Errorf("CreatedAt = %v, want the stored %v", got.CreatedAt, created)
	}

	// Unknown and malformed IDs are refused, invalid bodies too.
	missing := sampleWorkout(t)
	missing.ID = "20260101-120000-aaaa"
	if err := st.Update(missing); !errors.Is(err, ErrNotFound) {
		t.Errorf("Update of a missing workout = %v, want ErrNotFound", err)
	}
	bad := sampleWorkout(t)
	bad.ID = "../escape"
	if err := st.Update(bad); !errors.Is(err, ErrNotFound) {
		t.Errorf("Update with a bad ID = %v, want ErrNotFound", err)
	}
	invalid := sampleWorkout(t)
	invalid.ID = w.ID
	invalid.Blocks = nil
	if err := st.Update(invalid); err == nil {
		t.Error("Update accepted a workout without steps")
	}
	unchanged, err := st.Get(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Name != "Edited" {
		t.Errorf("a refused update changed the stored workout: %+v", unchanged)
	}
}

func TestStoreListsNewestFirst(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := sampleWorkout(t)
	old.ID = "20260101-120000-aaaa"
	old.CreatedAt = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := st.Save(old); err != nil {
		t.Fatal(err)
	}
	recent := sampleWorkout(t)
	recent.ID = "20260201-120000-bbbb"
	recent.CreatedAt = time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	if err := st.Save(recent); err != nil {
		t.Fatal(err)
	}
	list, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != recent.ID || list[1].ID != old.ID {
		t.Errorf("order = %+v", list)
	}
}

func TestClientJSONIsCompact(t *testing.T) {
	w := sampleWorkout(t)
	w.ID = "20260101-120000-aaaa"
	js := w.ClientJSON()
	if !strings.HasPrefix(js, `{"id":"20260101-120000-aaaa"`) {
		t.Errorf("client JSON = %.80q", js)
	}
	if strings.Contains(js, "\n") {
		t.Error("client JSON contains a newline")
	}
	if !strings.Contains(js, `"repeat":3`) || !strings.Contains(js, `"target":"watt"`) {
		t.Errorf("client JSON lacks blocked steps: %s", js)
	}
}
