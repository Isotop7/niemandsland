package workout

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

// ErrNotFound is returned for an unknown or malformed workout ID.
var ErrNotFound = errors.New("workout not found")

// ErrCorrupt is returned when a workout file cannot be decoded or fails
// validation. A listing skips such files and reports them.
var ErrCorrupt = errors.New("workout file is corrupt")

// ErrExists is returned by Import when a workout with the same ID is already
// stored. An import never overwrites a stored workout.
var ErrExists = errors.New("workout already stored")

// writeFile is fsutil.WriteAtomic, replaceable by tests.
var writeFile = fsutil.WriteAtomic

// Skipped describes a workout file the listing could not use.
type Skipped struct {
	ID     string
	Reason string
}

// Listing holds the usable workout summaries and the files that were skipped.
// JSON maps each usable workout ID to its compact client JSON, read in the
// same pass so the library page does not read every file twice.
type Listing struct {
	Workouts []Summary
	JSON     map[string]string
	Skipped  []Skipped
}

// Summary is a workout without its steps, for the library list.
type Summary struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	CreatedAt  time.Time `json:"createdAt"`
	FTPW       float64   `json:"ftpW"`
	Seconds    int       `json:"seconds"`
	Steps      int       `json:"steps"`
	Blocks     int       `json:"blocks"`
	MaxWatt    float64   `json:"maxWatt"`
	MaxPercent float64   `json:"maxPercent"`
}

// Summary returns the listing view of the workout, resolving its peak
// percentages against the stored FTP when the workout has one.
func (w *Workout) Summary() Summary {
	s := Summary{
		ID:        w.ID,
		Name:      w.Name,
		CreatedAt: w.CreatedAt,
		FTPW:      w.FTPW,
		Seconds:   w.TotalSec(),
		Steps:     w.StepCount(),
		Blocks:    len(w.Blocks),
	}
	for _, b := range w.Blocks {
		for _, st := range b.Steps {
			if st.Target != TargetWatt {
				continue
			}
			if st.From > s.MaxWatt {
				s.MaxWatt = st.From
			}
			if st.To > s.MaxWatt {
				s.MaxWatt = st.To
			}
		}
	}
	if s.FTPW > 0 {
		s.MaxPercent = s.MaxWatt / s.FTPW * 100
	}
	return s
}

// Store keeps workouts as JSON files in a directory.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore opens (and creates) a workout directory.
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create workout directory: %w", err)
	}
	return &Store{dir: dir}, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }

// Save validates w, gives it an ID when it has none and writes it. An
// *fsutil.UnsyncedError means the workout was installed and must be treated
// as saved.
func (s *Store) Save(w *Workout) error {
	if w.ID == "" {
		w.ID = fsutil.NewID(time.Now())
	}
	if !fsutil.ValidID(w.ID) {
		return fmt.Errorf("invalid workout ID %q", w.ID)
	}
	if w.CreatedAt.IsZero() {
		w.CreatedAt = time.Now().UTC()
	}
	if err := w.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(w)
	if err != nil {
		return fmt.Errorf("encode workout: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeFile(s.path(w.ID), data)
}

// Path returns the path of a workout's JSON file.
func (s *Store) Path(id string) (string, error) {
	if !fsutil.ValidID(id) {
		return "", ErrNotFound
	}
	path := s.path(id)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("read workout: %w", err)
	}
	return path, nil
}

// Import adds a workout from a backup. It validates the workout, refuses to
// overwrite a stored workout and writes the file. The existence check and the
// write happen under one lock hold so a concurrent save cannot slip between
// them. An *fsutil.UnsyncedError means the workout was installed.
func (s *Store) Import(w *Workout) error {
	if !fsutil.ValidID(w.ID) {
		return fmt.Errorf("invalid workout ID %q", w.ID)
	}
	if err := w.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(w)
	if err != nil {
		return fmt.Errorf("encode workout: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.path(w.ID)); err == nil {
		return ErrExists
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("check workout %s: %w", w.ID, err)
	}
	return writeFile(s.path(w.ID), data)
}

// Update replaces a stored workout with w. The ID must name an existing
// workout, and the stored CreatedAt is kept so an edit does not move the
// workout in the library order. An *fsutil.UnsyncedError means the workout
// was installed.
func (s *Store) Update(w *Workout) error {
	if !fsutil.ValidID(w.ID) {
		return ErrNotFound
	}
	if err := w.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.path(w.ID)
	//nolint:gosec // the ID passed ValidID above, so the path stays in the store directory.
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return fmt.Errorf("read workout: %w", err)
	}
	var stored Workout
	if err := json.Unmarshal(raw, &stored); err != nil {
		return fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	if stored.ID != w.ID {
		return fmt.Errorf("%w: workout %s has mismatched ID %q", ErrCorrupt, w.ID, stored.ID)
	}
	w.CreatedAt = stored.CreatedAt
	data, err := json.Marshal(w)
	if err != nil {
		return fmt.Errorf("encode workout: %w", err)
	}
	return writeFile(path, data)
}

// Get loads a workout by ID.
func (s *Store) Get(id string) (*Workout, error) {
	if !fsutil.ValidID(id) {
		return nil, ErrNotFound
	}
	data, err := os.ReadFile(s.path(id))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("read workout: %w", err)
	}
	var w Workout
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	if w.ID != id {
		return nil, fmt.Errorf("%w: workout %s has mismatched ID %q", ErrCorrupt, id, w.ID)
	}
	if err := w.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	return &w, nil
}

// ListDetailed returns the summaries of all usable workouts, newest first,
// together with files that could not be read. One bad file never hides the
// rest of the library.
func (s *Store) ListDetailed() (Listing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return Listing{}, fmt.Errorf("read workout directory: %w", err)
	}
	out := make([]Summary, 0, len(entries))
	jsons := make(map[string]string, len(entries))
	skipped := make([]Skipped, 0)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !fsutil.ValidID(id) {
			continue
		}
		//nolint:gosec // name comes from ReadDir on the workout directory.
		data, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			skipped = append(skipped, Skipped{ID: id, Reason: "unreadable"})
			continue
		}
		var w Workout
		if err := json.Unmarshal(data, &w); err != nil {
			skipped = append(skipped, Skipped{ID: id, Reason: "invalid JSON"})
			continue
		}
		if w.ID != id {
			skipped = append(skipped, Skipped{ID: id, Reason: "ID mismatch"})
			continue
		}
		if err := w.Validate(); err != nil {
			skipped = append(skipped, Skipped{ID: id, Reason: "invalid workout"})
			continue
		}
		out = append(out, w.Summary())
		jsons[w.ID] = w.ClientJSON()
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	sort.Slice(skipped, func(i, j int) bool { return skipped[i].ID < skipped[j].ID })
	return Listing{Workouts: out, JSON: jsons, Skipped: skipped}, nil
}

// List returns the usable workout summaries, newest first.
func (s *Store) List() ([]Summary, error) {
	listing, err := s.ListDetailed()
	return listing.Workouts, err
}

// Delete removes a workout.
func (s *Store) Delete(id string) error {
	if !fsutil.ValidID(id) {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.path(id)); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return fmt.Errorf("delete workout: %w", err)
	}
	return nil
}
