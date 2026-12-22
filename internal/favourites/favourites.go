// Package favourites holds the places the rider saved for the From, Via
// and To fields of the route planner.
package favourites

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
)

// Limits for user input and for the list itself.
const (
	MaxFavourites = 50
	MaxNameRunes  = 60
	MaxLabelRunes = 200
)

var (
	// ErrNotFound is returned for an unknown or malformed ID.
	ErrNotFound = errors.New("favourite not found")
	// ErrFull is returned when the list already holds MaxFavourites.
	ErrFull = errors.New("favourites list is full")
	// ErrCorrupt is returned when the file cannot be decoded at all.
	ErrCorrupt = errors.New("favourites file is corrupt")
)

// Favourite is one saved place: a short name the rider chose, the full
// address and its coordinates.
type Favourite struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Label     string    `json:"label"`
	Lat       float64   `json:"lat"`
	Lon       float64   `json:"lon"`
	CreatedAt time.Time `json:"createdAt"`
}

// Store keeps the favourites in a single JSON file. The mutex covers the
// whole load-modify-save cycle, so two quick saves cannot lose each other.
type Store struct {
	path string
	mu   sync.Mutex
}

// NewStore returns a store backed by path.
func NewStore(path string) *Store { return &Store{path: path} }

// Load reads the favourites. A missing file yields an empty list.
func (st *Store) Load() ([]Favourite, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.load()
}

func (st *Store) load() ([]Favourite, error) {
	data, err := os.ReadFile(st.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read favourites: %w", err)
	}
	var list []Favourite
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	// One hand-edited entry must not hide every other place, like the route
	// and ride stores: skip the bad ones.
	valid := make([]Favourite, 0, len(list))
	for _, f := range list {
		if fsutil.ValidID(f.ID) {
			valid = append(valid, f)
		}
	}
	return sortList(valid), nil
}

// Add validates f, gives it an ID and appends it. A place whose
// coordinates match an existing entry is not stored twice: the list comes
// back unchanged and existed reports true.
func (st *Store) Add(f Favourite) (list []Favourite, existed bool, err error) {
	f, err = normalize(f)
	if err != nil {
		return nil, false, err
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	list, err = st.load()
	if err != nil {
		return nil, false, err
	}
	for _, old := range list {
		if samePlace(old, f) {
			return list, true, nil
		}
	}
	if len(list) >= MaxFavourites {
		return nil, false, ErrFull
	}
	f.ID = fsutil.NewID(time.Now())
	f.CreatedAt = time.Now().UTC()
	list = append(list, f)
	sorted := sortList(list)
	if err := st.write(sorted); err != nil {
		if fsutil.Installed(err) {
			return sorted, false, err
		}
		return nil, false, err
	}
	return sorted, false, nil
}

// normalize trims the text fields and applies the input rules of Add.
func normalize(f Favourite) (Favourite, error) {
	f.Name = strings.TrimSpace(f.Name)
	f.Label = strings.TrimSpace(f.Label)
	switch {
	case f.Name == "":
		return Favourite{}, errors.New("a favourite needs a name")
	case utf8.RuneCountInString(f.Name) > MaxNameRunes:
		return Favourite{}, fmt.Errorf("a name is limited to %d characters", MaxNameRunes)
	case f.Label == "":
		return Favourite{}, errors.New("a favourite needs an address")
	case utf8.RuneCountInString(f.Label) > MaxLabelRunes:
		return Favourite{}, fmt.Errorf("a place name is limited to %d characters", MaxLabelRunes)
	}
	if err := geo.ValidateCoord(f.Lat, f.Lon); err != nil {
		return Favourite{}, errors.New("those coordinates are not valid")
	}
	return f, nil
}

// ImportSkipped describes one favourite of a backup that was not stored.
type ImportSkipped struct {
	Name   string
	Reason string
}

// Import merges favourites from a backup into the stored list. An entry must
// pass the rules Add applies, carry an ID of the shape this package creates,
// not duplicate a stored place or ID, and fit under MaxFavourites; anything
// else is skipped and reported. The stored entries win.
func (st *Store) Import(items []Favourite) (added int, skipped []ImportSkipped, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	list, err := st.load()
	if err != nil {
		return 0, nil, err
	}
	ids := make(map[string]bool, len(list))
	for _, f := range list {
		ids[f.ID] = true
	}
	changed := false
	for i, item := range items {
		name := item.Name
		if name == "" {
			name = fmt.Sprintf("entry %d", i+1)
		}
		f, nerr := normalize(item)
		if nerr != nil {
			skipped = append(skipped, ImportSkipped{Name: name, Reason: nerr.Error()})
			continue
		}
		if !fsutil.ValidID(f.ID) {
			skipped = append(skipped, ImportSkipped{Name: name, Reason: "invalid ID"})
			continue
		}
		if ids[f.ID] {
			skipped = append(skipped, ImportSkipped{Name: name, Reason: "duplicate ID"})
			continue
		}
		dup := false
		for _, old := range list {
			if samePlace(old, f) {
				dup = true
				break
			}
		}
		if dup {
			skipped = append(skipped, ImportSkipped{Name: name, Reason: "already saved"})
			continue
		}
		if len(list) >= MaxFavourites {
			skipped = append(skipped, ImportSkipped{Name: name, Reason: "list is full"})
			continue
		}
		if f.CreatedAt.IsZero() {
			f.CreatedAt = time.Now().UTC()
		}
		list = append(list, f)
		ids[f.ID] = true
		added++
		changed = true
	}
	if !changed {
		return 0, skipped, nil
	}
	sorted := sortList(list)
	if err := st.write(sorted); err != nil {
		if fsutil.Installed(err) {
			return added, skipped, err
		}
		return 0, skipped, err
	}
	return added, skipped, nil
}

// Remove deletes the favourite with id and returns the remaining list.
func (st *Store) Remove(id string) ([]Favourite, error) {
	if !fsutil.ValidID(id) {
		return nil, ErrNotFound
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	list, err := st.load()
	if err != nil {
		return nil, err
	}
	kept := make([]Favourite, 0, len(list))
	for _, f := range list {
		if f.ID == id {
			continue
		}
		kept = append(kept, f)
	}
	if len(kept) == len(list) {
		return nil, ErrNotFound
	}
	if err := st.write(kept); err != nil {
		if fsutil.Installed(err) {
			return kept, err
		}
		return nil, err
	}
	return kept, nil
}

func (st *Store) write(list []Favourite) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("encode favourites: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o750); err != nil {
		return fmt.Errorf("create favourites directory: %w", err)
	}
	return fsutil.WriteAtomic(st.path, append(data, '\n'))
}

// SamePlace reports whether two favourites are the same spot. Five
// decimals are about a metre, which absorbs the rounding of the typed
// coordinates.
func (f Favourite) SamePlace(o Favourite) bool {
	return round5(f.Lat) == round5(o.Lat) && round5(f.Lon) == round5(o.Lon)
}

func samePlace(a, b Favourite) bool { return a.SamePlace(b) }

func round5(v float64) float64 { return math.Round(v*1e5) / 1e5 }

// sortList orders the favourites by name, so the picker reads the same
// way every time.
func sortList(list []Favourite) []Favourite {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name)
		if a != b {
			return a < b
		}
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	return list
}
