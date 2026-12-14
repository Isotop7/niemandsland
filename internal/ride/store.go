package ride

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"niemandsland/internal/fsutil"
)

// ErrNotFound is returned when a ride ID does not exist.
var ErrNotFound = errors.New("ride not found")

// ErrExists is returned when a ride with the requested ID is already stored.
// The caller decides whether the stored ride is this ride being retried.
var ErrExists = errors.New("ride already stored")

// Store keeps rides as a summary plus a FIT file per ride.
type Store struct {
	dir string
}

// NewStore opens (and creates) a ride directory.
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create ride directory: %w", err)
	}
	return &Store{dir: dir}, nil
}

// ValidID reports whether id is a ride ID this package could have created.
func ValidID(id string) bool { return fsutil.ValidID(id) }

// NewID returns a sortable, unique ride ID based on the ride's start time.
func NewID(start time.Time) string { return fsutil.NewID(start) }

// Save validates the ride, writes its FIT file and stores the summary.
func (s *Store) Save(r *Ride) (Summary, error) {
	if len(r.Samples) == 0 {
		return Summary{}, fmt.Errorf("ride has no samples")
	}
	id := r.ID
	if id == "" {
		id = NewID(time.UnixMilli(r.Samples[0].TS))
	}
	sum, err := Summarize(r, id)
	if err != nil {
		return Summary{}, err
	}
	// A retry of a save the server already answered must not overwrite the
	// stored ride; the handler reads it back instead.
	if _, err := os.Stat(s.metaPath(id)); err == nil {
		return Summary{}, ErrExists
	} else if !os.IsNotExist(err) {
		return Summary{}, fmt.Errorf("check ride %s: %w", id, err)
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
	if err := fsutil.WriteAtomic(s.fitPath(id), data); err != nil {
		return Summary{}, err
	}
	if err := fsutil.WriteAtomic(s.metaPath(id), meta); err != nil {
		os.Remove(s.fitPath(id))
		return Summary{}, err
	}
	return sum, nil
}

func (s *Store) metaPath(id string) string { return filepath.Join(s.dir, id+".json") }
func (s *Store) fitPath(id string) string  { return filepath.Join(s.dir, id+".fit") }

// List returns all ride summaries, newest first. Unreadable entries are
// skipped so one bad file cannot hide the rest.
func (s *Store) List() ([]Summary, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("read ride directory: %w", err)
	}
	out := make([]Summary, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !ValidID(id) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			continue
		}
		var sum Summary
		if err := json.Unmarshal(data, &sum); err != nil || sum.ID != id {
			continue
		}
		out = append(out, sum)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out, nil
}

// Get returns the summary of one ride.
func (s *Store) Get(id string) (Summary, error) {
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

// Delete removes a ride and its FIT file.
func (s *Store) Delete(id string) error {
	if !ValidID(id) {
		return ErrNotFound
	}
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
	return nil
}
