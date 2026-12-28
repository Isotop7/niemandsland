package ride

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"niemandsland/internal/fsutil"
)

// writeFile is fsutil.WriteAtomic, replaceable by tests to inject failures.
var writeFile = fsutil.WriteAtomic

// ErrNotFound is returned when a ride ID does not exist.
var ErrNotFound = errors.New("ride not found")

// ErrExists is returned when a ride with the requested ID is already stored.
// The caller decides whether the stored ride is this ride being retried.
var ErrExists = errors.New("ride already stored")

// ErrInvalid is returned when an imported ride's files are malformed.
var ErrInvalid = errors.New("invalid ride")

// Skipped describes a summary file the listing could not use.
type Skipped struct {
	ID     string
	Reason string
}

// Listing holds the usable ride summaries and the files that were skipped.
type Listing struct {
	Rides   []Summary
	Skipped []Skipped
}

// Store keeps rides as a summary, a compact trace and a FIT file per ride.
// The mutex covers the existence check and the writes, so two saves of the
// same browser chosen ID cannot interleave.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore opens (and creates) a ride directory.
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create ride directory: %w", err)
	}
	return &Store{dir: dir}, nil
}

// ValidID reports whether id is a ride ID this package could have created.
func ValidID(id string) bool { return fsutil.ValidID(id) }

// NewID returns a sortable, unique ride ID based on the ride's start time.
func NewID(start time.Time) string { return fsutil.NewID(start) }

// Save validates the ride, writes its FIT file and stores the summary. A
// nil error means saved. When the summary was installed but its directory
// sync failed, Save returns the summary and an *fsutil.UnsyncedError: the
// ride is stored and must not be reported as failed. Any other error means
// nothing usable was stored under the ID.
func (s *Store) Save(r *Ride) (Summary, error) {
	return s.SaveWithFTP(r, 0)
}

// SaveWithFTP is Save with the rider's FTP, so the stored summary carries a
// training load. An FTP of zero stores a ride without load.
func (s *Store) SaveWithFTP(r *Ride, ftpW float64) (Summary, error) {
	if len(r.Samples) == 0 {
		return Summary{}, fmt.Errorf("ride has no samples")
	}
	id := r.ID
	if id == "" {
		id = NewID(time.UnixMilli(r.Samples[0].TS))
	}
	sum, err := SummarizeWithFTP(r, id, ftpW)
	if err != nil {
		return Summary{}, err
	}
	data, err := EncodeFIT(r, sum)
	if err != nil {
		return Summary{}, fmt.Errorf("encode FIT file: %w", err)
	}
	sum.FITFile = id + ".fit"

	meta, err := json.Marshal(sum)
	if err != nil {
		return Summary{}, fmt.Errorf("encode ride summary: %w", err)
	}
	var trace []byte
	if sum.Trace != nil {
		trace, err = json.Marshal(sum.Trace)
		if err != nil {
			return Summary{}, fmt.Errorf("encode ride trace: %w", err)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// A retry of a save the server already answered must not overwrite the
	// stored ride; the handler reads it back instead.
	if _, err := os.Stat(s.metaPath(id)); err == nil {
		return Summary{}, ErrExists
	} else if !os.IsNotExist(err) {
		return Summary{}, fmt.Errorf("check ride %s: %w", id, err)
	}
	var warning error
	if err := writeFile(s.fitPath(id), data); err != nil {
		if !fsutil.Installed(err) {
			return Summary{}, err
		}
		warning = err
	}
	if trace != nil {
		if err := writeFile(s.tracePath(id), trace); err != nil {
			if !fsutil.Installed(err) {
				_ = os.Remove(s.fitPath(id))
				return Summary{}, err
			}
			if warning == nil {
				warning = err
			}
		}
	}
	if err := writeFile(s.metaPath(id), meta); err != nil {
		if !fsutil.Installed(err) {
			_ = os.Remove(s.fitPath(id))
			_ = os.Remove(s.tracePath(id))
			return Summary{}, err
		}
		if warning == nil {
			warning = err
		}
	}
	return sum, warning
}

func (s *Store) metaPath(id string) string  { return filepath.Join(s.dir, id+".json") }
func (s *Store) tracePath(id string) string { return filepath.Join(s.dir, id+".trace.json") }
func (s *Store) fitPath(id string) string   { return filepath.Join(s.dir, id+".fit") }

// CheckImport validates the files of a ride from a backup without touching
// the disk: the summary must carry the ID the files are named after and a
// plausible start time, the FIT file must decode to a trace of the summary's
// sample count, and an optional trace sidecar must carry the same count. All
// validation failures wrap ErrInvalid.
func CheckImport(id string, meta, fitData, traceData []byte) error {
	if !ValidID(id) {
		return fmt.Errorf("%w: invalid ID %q", ErrInvalid, id)
	}
	var sum Summary
	if err := json.Unmarshal(meta, &sum); err != nil {
		return fmt.Errorf("%w: summary is not JSON", ErrInvalid)
	}
	if sum.ID != id {
		return fmt.Errorf("%w: summary ID does not match its name", ErrInvalid)
	}
	if sum.StartedAt.IsZero() || sum.StartedAt.UnixMilli() < minStartMS || sum.StartedAt.UnixMilli() > maxStartMS {
		return fmt.Errorf("%w: start time out of range", ErrInvalid)
	}
	if sum.Samples <= 0 || sum.Samples > MaxSamples {
		return fmt.Errorf("%w: summary sample count %d is out of range", ErrInvalid, sum.Samples)
	}
	if sum.TimerMS < 0 {
		return fmt.Errorf("%w: moving time is negative", ErrInvalid)
	}
	for _, name := range []string{sum.Name, sum.RouteName} {
		if err := checkName(name); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	if sum.RouteID != "" && !ValidID(sum.RouteID) {
		return fmt.Errorf("%w: summary route ID is invalid", ErrInvalid)
	}
	if sum.FITFile != "" && sum.FITFile != id+".fit" {
		return fmt.Errorf("%w: summary names FIT file %q", ErrInvalid, sum.FITFile)
	}
	if !validSource(sum.Source) {
		return fmt.Errorf("%w: summary source %q must be trainer or reference", ErrInvalid, sum.Source)
	}
	if sum.Trace != nil {
		return fmt.Errorf("%w: summary carries a trace", ErrInvalid)
	}
	tr, err := TraceFromFIT(fitData)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if len(tr.TS) != sum.Samples {
		return fmt.Errorf("%w: FIT has %d records, the summary says %d samples", ErrInvalid, len(tr.TS), sum.Samples)
	}
	if err := checkTraceSeries("FIT", tr); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if len(traceData) > 0 {
		var side Trace
		if err := json.Unmarshal(traceData, &side); err != nil {
			return fmt.Errorf("%w: trace is not JSON", ErrInvalid)
		}
		if len(side.TS) != sum.Samples {
			return fmt.Errorf("%w: trace has %d samples, the summary says %d", ErrInvalid, len(side.TS), sum.Samples)
		}
		if err := checkTraceSeries("trace", &side); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	return nil
}

// Import stores a ride from a backup from its summary JSON, FIT file and
// optional trace sidecar, after CheckImport validates them. An existing
// ride is never overwritten: Import returns ErrExists. An
// *fsutil.UnsyncedError means the ride was installed.
func (s *Store) Import(id string, meta, fitData, traceData []byte) error {
	if err := CheckImport(id, meta, fitData, traceData); err != nil {
		return err
	}
	var trace []byte
	if len(traceData) > 0 {
		trace = traceData
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.metaPath(id)); err == nil {
		return ErrExists
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("check ride %s: %w", id, err)
	}
	var warning error
	if err := writeFile(s.fitPath(id), fitData); err != nil {
		if !fsutil.Installed(err) {
			return err
		}
		warning = err
	}
	if trace != nil {
		if err := writeFile(s.tracePath(id), trace); err != nil {
			if !fsutil.Installed(err) {
				_ = os.Remove(s.fitPath(id))
				return err
			}
			if warning == nil {
				warning = err
			}
		}
	}
	if err := writeFile(s.metaPath(id), meta); err != nil {
		if !fsutil.Installed(err) {
			_ = os.Remove(s.fitPath(id))
			_ = os.Remove(s.tracePath(id))
			return err
		}
		if warning == nil {
			warning = err
		}
	}
	return warning
}

// checkTraceSeries verifies that a trace decoded from a FIT file or a
// sidecar is internally consistent: every present series runs the length of
// TS, the timestamps stay inside the supported range and never go backwards.
func checkTraceSeries(kind string, tr *Trace) error {
	if len(tr.TS) > MaxSamples {
		return fmt.Errorf("%s has %d samples, the limit is %d", kind, len(tr.TS), MaxSamples)
	}
	for _, s := range []struct {
		name string
		n    int
	}{
		{"power", len(tr.Power)}, {"hr", len(tr.HR)}, {"cadence", len(tr.Cadence)},
		{"speed", len(tr.Speed)}, {"grade", len(tr.Grade)},
	} {
		if s.n != 0 && s.n != len(tr.TS) {
			return fmt.Errorf("%s %s series has %d values, want %d", kind, s.name, s.n, len(tr.TS))
		}
	}
	for i, ts := range tr.TS {
		if ts < minStartMS || ts > maxStartMS {
			return fmt.Errorf("%s timestamp %d is out of range", kind, ts)
		}
		if i > 0 && ts < tr.TS[i-1] {
			return fmt.Errorf("%s timestamps go backwards", kind)
		}
	}
	if len(tr.Laps) > MaxLaps {
		return fmt.Errorf("%s has %d lap marks, the limit is %d", kind, len(tr.Laps), MaxLaps)
	}
	if len(tr.Laps) > 0 && len(tr.TS) == 0 {
		return fmt.Errorf("%s has lap marks without samples", kind)
	}
	for i, lap := range tr.Laps {
		if lap < tr.TS[0] || lap > tr.TS[len(tr.TS)-1] {
			return fmt.Errorf("%s lap mark %d is outside the ride", kind, lap)
		}
		if i > 0 && lap < tr.Laps[i-1] {
			return fmt.Errorf("%s lap marks go backwards", kind)
		}
	}
	return nil
}

// ListDetailed returns all usable ride summaries, newest first, together
// with the summary files that could not be read so the caller can report
// them instead of silently shrinking the history.
func (s *Store) ListDetailed() (Listing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return Listing{}, fmt.Errorf("read ride directory: %w", err)
	}
	out := make([]Summary, 0, len(entries))
	skipped := make([]Skipped, 0)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !ValidID(id) {
			continue
		}
		//nolint:gosec // name comes from ReadDir on the store directory.
		data, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			skipped = append(skipped, Skipped{ID: id, Reason: "unreadable"})
			continue
		}
		var sum Summary
		if err := json.Unmarshal(data, &sum); err != nil {
			skipped = append(skipped, Skipped{ID: id, Reason: "invalid JSON"})
			continue
		}
		if sum.ID != id {
			skipped = append(skipped, Skipped{ID: id, Reason: "ID mismatch"})
			continue
		}
		// A summary without a start time, or with a time far outside the
		// valid ride range (older or hand-edited file), would anchor the
		// history at year 1 or year 9999 and make the week loop build
		// hundreds of thousands of empty weeks.
		if sum.StartedAt.IsZero() || sum.StartedAt.UnixMilli() < minStartMS {
			skipped = append(skipped, Skipped{ID: id, Reason: "missing start time"})
			continue
		}
		if sum.StartedAt.UnixMilli() > maxStartMS {
			skipped = append(skipped, Skipped{ID: id, Reason: "start time out of range"})
			continue
		}
		sum.Trace = nil
		out = append(out, sum)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	sort.Slice(skipped, func(i, j int) bool { return skipped[i].ID < skipped[j].ID })
	return Listing{Rides: out, Skipped: skipped}, nil
}

// List returns all ride summaries, newest first. Unreadable entries are
// skipped; use ListDetailed to learn which ones.
func (s *Store) List() ([]Summary, error) {
	listing, err := s.ListDetailed()
	return listing.Rides, err
}

// GetSummary returns the stored summary of one ride without loading its
// trace, so cards, renames and save retries do not read sample arrays.
func (s *Store) GetSummary(id string) (Summary, error) {
	if !ValidID(id) {
		return Summary{}, ErrNotFound
	}
	data, err := os.ReadFile(s.metaPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return Summary{}, ErrNotFound
		}
		return Summary{}, fmt.Errorf("read ride: %w", err)
	}
	var sum Summary
	if err := json.Unmarshal(data, &sum); err != nil {
		return Summary{}, fmt.Errorf("ride %s is corrupt: %w", id, err)
	}
	return sum, nil
}

// Get returns the summary of one ride, including its trace. Rides saved
// before the trace sidecar existed, or with an unreadable sidecar, fall back
// to decoding their FIT file.
func (s *Store) Get(id string) (Summary, error) {
	sum, err := s.GetSummary(id)
	if err != nil {
		return Summary{}, err
	}
	if tr, err := s.Trace(id); err == nil {
		sum.Trace = tr
	} else if !errors.Is(err, ErrNotFound) {
		return Summary{}, fmt.Errorf("ride %s trace: %w", id, err)
	}
	return sum, nil
}

// Trace returns the compact sample series of one ride. It prefers the trace
// sidecar and decodes the FIT file for rides saved before the sidecar, or
// when the sidecar is corrupt.
func (s *Store) Trace(id string) (*Trace, error) {
	if !ValidID(id) {
		return nil, ErrNotFound
	}
	var sidecarErr error
	data, err := os.ReadFile(s.tracePath(id))
	if err == nil {
		var tr Trace
		if unmarshalErr := json.Unmarshal(data, &tr); unmarshalErr == nil {
			return &tr, nil
		} else {
			sidecarErr = fmt.Errorf("ride %s trace is corrupt: %w", id, unmarshalErr)
		}
	} else if !os.IsNotExist(err) {
		sidecarErr = fmt.Errorf("read ride trace: %w", err)
	}
	data, err = os.ReadFile(s.fitPath(id))
	if err == nil {
		tr, decodeErr := TraceFromFIT(data)
		if decodeErr == nil {
			return tr, nil
		}
		if sidecarErr != nil {
			return nil, sidecarErr
		}
		return nil, fmt.Errorf("decode FIT file: %w", decodeErr)
	}
	if sidecarErr != nil {
		return nil, sidecarErr
	}
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	return nil, fmt.Errorf("read FIT file: %w", err)
}

// MetaPath returns the path of a ride's summary file.
func (s *Store) MetaPath(id string) (string, error) {
	if !ValidID(id) {
		return "", ErrNotFound
	}
	path := s.metaPath(id)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("read ride: %w", err)
	}
	return path, nil
}

// FITPath returns the path of a ride's FIT file.
func (s *Store) FITPath(id string) (string, error) {
	if !ValidID(id) {
		return "", ErrNotFound
	}
	path := s.fitPath(id)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("read FIT file: %w", err)
	}
	return path, nil
}

// TracePath returns the path of a ride's trace sidecar.
func (s *Store) TracePath(id string) (string, error) {
	if !ValidID(id) {
		return "", ErrNotFound
	}
	path := s.tracePath(id)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("read ride trace: %w", err)
	}
	return path, nil
}

// Rename changes the display name of a stored ride and leaves its FIT file
// untouched. An installed-but-unsynced write comes back as a warning.
func (s *Store) Rename(id, raw string) (Summary, error) {
	if !ValidID(id) {
		return Summary{}, ErrNotFound
	}
	name, err := fsutil.CleanName(raw)
	if err != nil {
		return Summary{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.metaPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return Summary{}, ErrNotFound
		}
		return Summary{}, fmt.Errorf("read ride: %w", err)
	}
	var sum Summary
	if err := json.Unmarshal(data, &sum); err != nil {
		return Summary{}, fmt.Errorf("ride %s is corrupt: %w", id, err)
	}
	if sum.ID != id {
		return Summary{}, fmt.Errorf("ride %s has mismatched ID %q", id, sum.ID)
	}
	sum.Name = name
	meta, err := json.Marshal(sum)
	if err != nil {
		return Summary{}, fmt.Errorf("encode ride summary: %w", err)
	}
	if err := writeFile(s.metaPath(id), meta); err != nil {
		if fsutil.Installed(err) {
			return sum, err
		}
		return Summary{}, err
	}
	return sum, nil
}

// Delete removes a ride and its FIT and trace files.
func (s *Store) Delete(id string) error {
	if !ValidID(id) {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.metaPath(id)); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return fmt.Errorf("delete ride: %w", err)
	}
	if err := os.Remove(s.metaPath(id)); err != nil {
		return fmt.Errorf("delete ride: %w", err)
	}
	if err := os.Remove(s.fitPath(id)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete FIT file: %w", err)
	}
	if err := os.Remove(s.tracePath(id)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete trace file: %w", err)
	}
	return nil
}
