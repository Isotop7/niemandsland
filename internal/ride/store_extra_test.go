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
		if filepath.Base(path) == r.ID+".json" {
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
	for _, name := range []string{r.ID + ".json", r.ID + ".fit", r.ID + ".trace.json"} {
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
		if filepath.Base(path) == r.ID+".json" {
			return errors.New("disk full")
		}
		return realWrite(path, data)
	}
	defer func() { writeFile = realWrite }()

	if _, err := st.Save(r); err == nil || fsutil.Installed(err) {
		t.Fatalf("err = %v, want a pre-install failure", err)
	}
	for _, ext := range []string{".fit", ".trace.json"} {
		if _, err := os.Stat(filepath.Join(dir, r.ID+ext)); !os.IsNotExist(err) {
			t.Errorf("orphan %s left behind: %v", ext, err)
		}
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
	// A summary without a start time must not anchor the history at year 1.
	if err := os.WriteFile(filepath.Join(dir, "20251212-160200-0000.json"), []byte(`{"id":"20251212-160200-0000","name":"No start"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// A far-future start time must not stretch the history to year 9999.
	if err := os.WriteFile(filepath.Join(dir, "20251212-160300-1111.json"), []byte(`{"id":"20251212-160300-1111","name":"Future","startedAt":"9999-01-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	listing, err := st.ListDetailed()
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Rides) != 1 {
		t.Fatalf("rides = %d, want 1", len(listing.Rides))
	}
	if len(listing.Skipped) != 4 {
		t.Fatalf("skipped = %+v, want 4", listing.Skipped)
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
	if reasons["20251212-160200-0000"] != "missing start time" {
		t.Errorf("zero start time reason = %q", reasons["20251212-160200-0000"])
	}
	if reasons["20251212-160300-1111"] != "start time out of range" {
		t.Errorf("future start time reason = %q", reasons["20251212-160300-1111"])
	}
}

func TestStorePersistsTraceSidecar(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := st.Save(sampleRide())
	if err != nil {
		t.Fatal(err)
	}
	meta, err := os.ReadFile(filepath.Join(dir, sum.ID+".json")) //nolint:gosec // Path is under the test's ride directory.
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(meta), `"trace"`) {
		t.Errorf("summary JSON must stay small without the trace:\n%s", meta)
	}
	trace, err := os.ReadFile(filepath.Join(dir, sum.ID+".trace.json")) //nolint:gosec // Path is under the test's ride directory.
	if err != nil {
		t.Fatalf("trace sidecar missing: %v", err)
	}
	if !strings.Contains(string(trace), `"power"`) {
		t.Errorf("trace sidecar has no power series: %s", trace)
	}
	got, err := st.Get(sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Trace == nil || len(got.Trace.TS) != 10 || len(got.Trace.Power) != 10 || got.Trace.Power[0] != 200 {
		t.Fatalf("stored trace = %+v", got.Trace)
	}
	listing, err := st.ListDetailed()
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Rides) != 1 || listing.Rides[0].Trace != nil {
		t.Errorf("listing must not load sample traces: %+v", listing.Rides)
	}
	if err := st.Delete(sum.ID); err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{".json", ".fit", ".trace.json"} {
		if _, err := os.Stat(filepath.Join(dir, sum.ID+ext)); !os.IsNotExist(err) {
			t.Errorf("%s left behind after delete: %v", ext, err)
		}
	}
}

func TestStoreGetDecodesOldFITWithoutTraceSidecar(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := st.Save(sampleRide())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, sum.ID+".trace.json")); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Trace == nil || len(got.Trace.TS) != 10 || len(got.Trace.Power) != 10 || got.Trace.Power[0] != 200 {
		t.Fatalf("FIT fallback trace = %+v", got.Trace)
	}
}

func TestStoreGetSummaryIgnoresBadTraceAndGetFallsBackToFIT(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := st.Save(sampleRide())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sum.ID+".trace.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	meta, err := st.GetSummary(sum.ID)
	if err != nil {
		t.Fatalf("summary-only read failed on a bad trace sidecar: %v", err)
	}
	if meta.ID != sum.ID || meta.Trace != nil {
		t.Errorf("summary = %+v, want the metadata without a trace", meta)
	}
	got, err := st.Get(sum.ID)
	if err != nil {
		t.Fatalf("Get with bad trace sidecar: %v", err)
	}
	if got.Trace == nil || len(got.Trace.TS) != 10 || got.Trace.Power[0] != 200 {
		t.Fatalf("FIT fallback trace = %+v", got.Trace)
	}
}

func TestCheckImportRejectsUnknownSource(t *testing.T) {
	meta := []byte(`{"id":"20251212-172000-aaaa","startedAt":"2025-12-12T17:20:00Z","samples":1,"source":"simulator"}`)
	err := CheckImport("20251212-172000-aaaa", meta, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "source") {
		t.Errorf("CheckImport error = %v, want rejection of the source", err)
	}
}

func TestStoreRenameKeepsSource(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := sampleRide()
	r.ID = "20251212-172000-cccc"
	r.Name = "Loop (reference power 140 W)"
	r.Source = "reference"
	sum, err := st.Save(r)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Source != "reference" {
		t.Fatalf("saved source = %q, want reference", sum.Source)
	}
	renamed, err := st.Rename(sum.ID, "Sunday spin")
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Source != "reference" {
		t.Errorf("renamed source = %q, want reference", renamed.Source)
	}
	got, err := st.Get(sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != "reference" {
		t.Errorf("stored source after rename = %q, want reference", got.Source)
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
