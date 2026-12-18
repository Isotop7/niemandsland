package ride

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"niemandsland/internal/fsutil"
)

func TestStoreConcurrentSameIDSavesOnce(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := sampleRide()
	first.ID = "20251212-172000-aaaa"
	second := sampleRide()
	second.ID = first.ID

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, r := range []*Ride{first, second} {
		wg.Add(1)
		go func(slot int, ride *Ride) {
			defer wg.Done()
			_, errs[slot] = st.Save(ride)
		}(i, r)
	}
	wg.Wait()
	ok, exists := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrExists):
			exists++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 || exists != 1 {
		t.Fatalf("results = %v; want one success and one ErrExists", errs)
	}
}

func TestStoreUnsyncedSummaryIsInstalledAndKeepsFIT(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := sampleRide()
	r.ID = "20251212-172000-bbbb"
	realWrite := writeFile
	writeFile = func(path string, data []byte) error {
		if filepath.Ext(path) == ".json" {
			if err := realWrite(path, data); err != nil {
				return err
			}
			return &fsutil.UnsyncedError{Err: errors.New("sync failed")}
		}
		return realWrite(path, data)
	}
	defer func() { writeFile = realWrite }()

	sum, err := st.Save(r)
	if err == nil {
		t.Fatal("expected a warning for the unsynced summary")
	}
	if !fsutil.Installed(err) {
		t.Fatalf("err = %v, want Installed", err)
	}
	if sum.ID != r.ID {
		t.Errorf("summary ID = %q", sum.ID)
	}
	for _, name := range []string{r.ID + ".json", r.ID + ".fit"} {
		if _, statErr := os.Stat(filepath.Join(dir, name)); statErr != nil {
			t.Errorf("installed file missing: %v", statErr)
		}
	}
	// A retry still sees the ride as stored.
	if _, again := st.Save(r); !errors.Is(again, ErrExists) {
		t.Errorf("retry error = %v, want ErrExists", again)
	}
}

func TestStoreFailedSummaryRemovesOrphanFIT(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := sampleRide()
	r.ID = "20251212-172000-cccc"
	realWrite := writeFile
	writeFile = func(path string, data []byte) error {
		if filepath.Ext(path) == ".json" {
			return errors.New("disk full")
		}
		return realWrite(path, data)
	}
	defer func() { writeFile = realWrite }()

	if _, err := st.Save(r); err == nil || fsutil.Installed(err) {
		t.Fatalf("err = %v, want a pre-install failure", err)
	}
	if _, err := os.Stat(filepath.Join(dir, r.ID+".fit")); !os.IsNotExist(err) {
		t.Errorf("orphan FIT left behind: %v", err)
	}
}

func TestListDetailedReportsSkippedFiles(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Save(sampleRide()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "20251212-160000-eeee.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "20251212-160100-ffff.json"), []byte(`{"id":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	listing, err := st.ListDetailed()
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Rides) != 1 {
		t.Fatalf("rides = %d, want 1", len(listing.Rides))
	}
	if len(listing.Skipped) != 2 {
		t.Fatalf("skipped = %+v, want 2", listing.Skipped)
	}
	reasons := map[string]string{}
	for _, sk := range listing.Skipped {
		reasons[sk.ID] = sk.Reason
	}
	if reasons["20251212-160000-eeee"] != "invalid JSON" {
		t.Errorf("bad JSON reason = %q", reasons["20251212-160000-eeee"])
	}
	if reasons["20251212-160100-ffff"] != "ID mismatch" {
		t.Errorf("ID mismatch reason = %q", reasons["20251212-160100-ffff"])
	}
}

func TestStorePersistsTraceInSummary(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := st.Save(sampleRide())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, sum.ID+".json")) //nolint:gosec // Path is under the test's ride directory.
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"trace"`) {
		t.Errorf("summary JSON has no trace:\n%s", data)
	}
	got, err := st.Get(sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Trace == nil || len(got.Trace.TS) != 10 || got.Trace.Power == nil || *got.Trace.Power[0] != 200 {
		t.Fatalf("stored trace = %+v", got.Trace)
	}
	listing, err := st.ListDetailed()
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Rides) != 1 || listing.Rides[0].Trace != nil {
		t.Errorf("listing must not load sample traces: %+v", listing.Rides)
	}
}

func TestStoreRename(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := st.Save(sampleRide())
	if err != nil {
		t.Fatal(err)
	}
	fitBefore, err := os.ReadFile(filepath.Join(dir, sum.ID+".fit")) //nolint:gosec // Path is under the test's ride directory.
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := st.Rename(sum.ID, "  Sunday spin  ")
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Name != "Sunday spin" {
		t.Errorf("renamed = %q", renamed.Name)
	}
	got, err := st.Get(sum.ID)
	if err != nil || got.Name != "Sunday spin" {
		t.Errorf("stored name = %q, %v", got.Name, err)
	}
	fitAfter, err := os.ReadFile(filepath.Join(dir, sum.ID+".fit")) //nolint:gosec // Path is under the test's ride directory.
	if err != nil || string(fitAfter) != string(fitBefore) {
		t.Errorf("rename modified the FIT file")
	}
	if _, err := st.Rename(sum.ID, "bad\nname"); err == nil {
		t.Error("multiline name accepted")
	}
	if got, _ := st.Get(sum.ID); got.Name != "Sunday spin" {
		t.Errorf("invalid rename changed the name to %q", got.Name)
	}
	if _, err := st.Rename("20251212-172000-zzzz", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing rename = %v", err)
	}
}
