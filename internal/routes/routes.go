// Package routes stores planned routes together with their elevation
// profile.
package routes

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
)

// ErrNotFound is returned when a route ID does not exist.
var ErrNotFound = errors.New("route not found")

// ErrExists is returned when a route with the requested ID is already stored.
var ErrExists = errors.New("route already stored")

// ErrInvalid is returned when a route's stored content fails Validate.
var ErrInvalid = errors.New("invalid route")

// Validate checks a route for anything that would make it unusable: a bad
// ID or name, an unknown profile, out-of-range coordinates, non-finite
// numbers or a profile too short to ride. It does not check that the ID is
// unique in the store.
func (r *Route) Validate() error {
	if !ValidID(r.ID) {
		return fmt.Errorf("invalid route ID %q", r.ID)
	}
	if _, err := fsutil.CleanName(r.Name); err != nil {
		return err
	}
	if !geo.ValidProfile(r.Profile) {
		return fmt.Errorf("unknown profile %q", r.Profile)
	}
	for _, p := range append([]geo.Place{r.From, r.To}, r.Via...) {
		if err := geo.ValidateCoord(p.Lat, p.Lon); err != nil {
			return err
		}
	}
	if len(r.Points) < 2 {
		return errors.New("route has too few points")
	}
	if len(r.Points) > geo.MaxPoints+1 {
		return fmt.Errorf("route has %d points, the limit is %d", len(r.Points), geo.MaxPoints+1)
	}
	finite := func(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
	if !finite(r.Length) || r.Length <= 0 || !finite(r.Step) || r.Step <= 0 {
		return errors.New("route length or step is out of range")
	}
	for _, v := range []float64{r.Ascent, r.Descent, r.MinEle, r.MaxEle, r.MaxGrade, r.MinGrade} {
		if !finite(v) {
			return errors.New("route figures are not finite")
		}
	}
	for i, pt := range r.Points {
		if err := geo.ValidateCoord(pt.Lat, pt.Lon); err != nil {
			return fmt.Errorf("point %d: %w", i, err)
		}
		if !finite(pt.Ele) || !finite(pt.Grade) || pt.Ele < -500 || pt.Ele > 9500 || pt.Grade < -100 || pt.Grade > 100 {
			return fmt.Errorf("point %d is out of range", i)
		}
	}
	return nil
}

// ValidID reports whether id is a route ID this package could have created.
func ValidID(id string) bool { return fsutil.ValidID(id) }

// Point is one sample of the stored profile. The distance from the start
// is the index times Step; the last point sits exactly at Length.
type Point struct {
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	Ele   float64 `json:"ele"`
	Grade float64 `json:"grade"`
}

// Route is a planned route with its profile.
type Route struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	CreatedAt time.Time   `json:"createdAt"`
	Profile   string      `json:"profile"`
	From      geo.Place   `json:"from"`
	To        geo.Place   `json:"to"`
	Via       []geo.Place `json:"via,omitempty"`
	Length    float64     `json:"length"`
	Step      float64     `json:"step"`
	Ascent    float64     `json:"ascent"`
	Descent   float64     `json:"descent"`
	MinEle    float64     `json:"minEle"`
	MaxEle    float64     `json:"maxEle"`
	MaxGrade  float64     `json:"maxGrade"`
	MinGrade  float64     `json:"minGrade"`
	Points    []Point     `json:"points"`
}

// Summary is a route without its points, for listings.
type Summary struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	Profile   string    `json:"profile"`
	Length    float64   `json:"length"`
	Ascent    float64   `json:"ascent"`
	Descent   float64   `json:"descent"`
	MaxGrade  float64   `json:"maxGrade"`
}

// NewID returns a sortable, unique route ID.
func NewID() string { return fsutil.NewID(time.Now()) }

// New builds a route from a finished profile.
func New(name, profile string, from, to geo.Place, via []geo.Place, p geo.Profile) *Route {
	r := &Route{
		ID:        NewID(),
		Name:      name,
		CreatedAt: time.Now().UTC(),
		Profile:   profile,
		From:      from,
		To:        to,
		Via:       via,
		Length:    p.Length,
		Step:      p.Step,
		Ascent:    p.Ascent,
		Descent:   p.Descent,
		MinEle:    p.MinEle,
		MaxEle:    p.MaxEle,
		MaxGrade:  p.MaxGrade,
		MinGrade:  p.MinGrade,
		Points:    make([]Point, len(p.Points)),
	}
	for i, pt := range p.Points {
		r.Points[i] = Point{Lat: pt.Lat, Lon: pt.Lon, Ele: pt.Ele, Grade: pt.Grade}
	}
	return r
}

// Summary returns the listing view of the route.
func (r *Route) Summary() Summary {
	return Summary{
		ID: r.ID, Name: r.Name, CreatedAt: r.CreatedAt, Profile: r.Profile,
		Length: r.Length, Ascent: r.Ascent, Descent: r.Descent, MaxGrade: r.MaxGrade,
	}
}

// GeoProfile rebuilds the geo profile of the route.
func (r *Route) GeoProfile() geo.Profile {
	p := geo.Profile{
		Length: r.Length, Step: r.Step, Ascent: r.Ascent, Descent: r.Descent,
		MinEle: r.MinEle, MaxEle: r.MaxEle, MaxGrade: r.MaxGrade, MinGrade: r.MinGrade,
		Points: make([]geo.Point, len(r.Points)),
	}
	for i, pt := range r.Points {
		dist := float64(i) * r.Step
		if i == len(r.Points)-1 {
			dist = r.Length
		}
		p.Points[i] = geo.Point{Lat: pt.Lat, Lon: pt.Lon, Ele: pt.Ele, Grade: pt.Grade, Dist: dist}
	}
	return p
}

// ClientJSON renders the profile as compact JSON for the browser: the
// point arrays without the redundant distances.
func (r *Route) ClientJSON() string {
	var b strings.Builder
	b.Grow(len(r.Points) * 40)
	id, _ := json.Marshal(r.ID)
	name, _ := json.Marshal(r.Name)
	b.WriteString(`{"id":`)
	b.Write(id)
	b.WriteString(`,"name":`)
	b.Write(name)
	fmt.Fprintf(&b, `,"length":%s,"step":%s,"ascent":%s,"descent":%s,"n":%d`,
		num(r.Length, 2), num(r.Step, 6), num(r.Ascent, 1), num(r.Descent, 1), len(r.Points))
	writeArray(&b, `,"lat":`, len(r.Points), func(i int) string { return num(r.Points[i].Lat, 6) })
	writeArray(&b, `,"lon":`, len(r.Points), func(i int) string { return num(r.Points[i].Lon, 6) })
	writeArray(&b, `,"ele":`, len(r.Points), func(i int) string { return num(r.Points[i].Ele, 2) })
	writeArray(&b, `,"grade":`, len(r.Points), func(i int) string { return num(r.Points[i].Grade, 2) })
	b.WriteByte('}')
	return b.String()
}

func writeArray(b *strings.Builder, key string, n int, at func(int) string) {
	b.WriteString(key)
	b.WriteByte('[')
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(at(i))
	}
	b.WriteByte(']')
}

func num(v float64, prec int) string {
	s := strconv.FormatFloat(v, 'f', prec, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
	}
	if s == "-0" {
		s = "0"
	}
	return s
}

// Skipped describes a route file the listing could not use.
type Skipped struct {
	ID     string
	Reason string
}

// Listing holds the usable route summaries and the files that were skipped.
type Listing struct {
	Routes  []Summary
	Skipped []Skipped
}

// Store keeps routes as JSON files in a directory. The mutex serializes
// writes and reads of the listing.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore opens (and creates) a route directory.
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create route directory: %w", err)
	}
	return &Store{dir: dir}, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }

// summaryPath is the small listing file next to a route. A route can be
// hundreds of kilobytes of points; reading all of them to draw the list
// makes every page load slower with each saved route.
func (s *Store) summaryPath(id string) string { return filepath.Join(s.dir, id+".summary.json") }

// Save writes a route and its listing file. An *fsutil.UnsyncedError
// warning means the route was installed and must be treated as saved.
func (s *Store) Save(r *Route) error {
	if !ValidID(r.ID) {
		return fmt.Errorf("invalid route ID %q", r.ID)
	}
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode route: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(r, data)
}

// saveLocked writes a route and its listing sidecar. The caller must hold
// s.mu. An *fsutil.UnsyncedError warning means the route was installed.
func (s *Store) saveLocked(r *Route, data []byte) error {
	var warning error
	if err := fsutil.WriteAtomic(s.path(r.ID), data); err != nil {
		if !fsutil.Installed(err) {
			return err
		}
		warning = err
	}
	// Best effort: List falls back to the full file, so a failed sidecar
	// must not turn a saved route into an error.
	if sum, err := json.Marshal(r.Summary()); err == nil {
		if err := fsutil.WriteAtomic(s.summaryPath(r.ID), sum); err != nil {
			if fsutil.Installed(err) && warning == nil {
				warning = err
			}
		}
	}
	return warning
}

// Path returns the path of a route's JSON file.
func (s *Store) Path(id string) (string, error) {
	if !ValidID(id) {
		return "", ErrNotFound
	}
	path := s.path(id)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("read route: %w", err)
	}
	return path, nil
}

// Import adds a route from a backup. It validates the route, refuses to
// overwrite a stored route and writes the listing sidecar. The existence
// check and the write happen under one lock hold so a concurrent save cannot
// slip between them. An *fsutil.UnsyncedError means the route was installed.
func (s *Store) Import(r *Route) error {
	if err := r.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode route: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.path(r.ID)); err == nil {
		return ErrExists
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("check route %s: %w", r.ID, err)
	}
	return s.saveLocked(r, data)
}

// Get loads a route by ID.
func (s *Store) Get(id string) (*Route, error) {
	if !ValidID(id) {
		return nil, ErrNotFound
	}
	data, err := os.ReadFile(s.path(id))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("read route: %w", err)
	}
	var r Route
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("route %s is corrupt: %w", id, err)
	}
	if r.ID != id {
		return nil, fmt.Errorf("route %s has mismatched ID %q", id, r.ID)
	}
	return &r, nil
}

// ListDetailed returns the summaries of all usable routes, newest first,
// together with files that could not be read. It reads the small sidecar
// file, falling back to the full route for routes saved before the sidecar
// existed; a bad sidecar is only reported when the fallback fails too.
func (s *Store) ListDetailed() (Listing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return Listing{}, fmt.Errorf("read route directory: %w", err)
	}
	out := make([]Summary, 0, len(entries))
	skipped := make([]Skipped, 0)
	seen := make(map[string]bool, len(entries))
	sidecarIssues := make(map[string]string)
	reported := make(map[string]bool)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".summary.json") {
			continue
		}
		id := strings.TrimSuffix(name, ".summary.json")
		if !ValidID(id) {
			continue
		}
		//nolint:gosec // name comes from ReadDir on the route directory.
		data, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			sidecarIssues[id] = "unreadable"
			continue
		}
		var sum Summary
		if err := json.Unmarshal(data, &sum); err != nil {
			sidecarIssues[id] = "invalid JSON"
			continue
		}
		if sum.ID != id {
			sidecarIssues[id] = "ID mismatch"
			continue
		}
		seen[id] = true
		out = append(out, sum)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".summary.json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !ValidID(id) || seen[id] {
			continue
		}
		//nolint:gosec // name comes from ReadDir on the route directory.
		data, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			skipped = append(skipped, Skipped{ID: id, Reason: "unreadable"})
			reported[id] = true
			continue
		}
		var sum Summary
		if err := json.Unmarshal(data, &sum); err != nil {
			skipped = append(skipped, Skipped{ID: id, Reason: "invalid JSON"})
			reported[id] = true
			continue
		}
		if sum.ID != id {
			skipped = append(skipped, Skipped{ID: id, Reason: "ID mismatch"})
			reported[id] = true
			continue
		}
		seen[id] = true
		delete(sidecarIssues, id)
		out = append(out, sum)
	}
	for id, reason := range sidecarIssues {
		if seen[id] || reported[id] {
			continue
		}
		skipped = append(skipped, Skipped{ID: id, Reason: reason})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	sort.Slice(skipped, func(i, j int) bool { return skipped[i].ID < skipped[j].ID })
	return Listing{Routes: out, Skipped: skipped}, nil
}

// List returns the usable route summaries, newest first. Use ListDetailed
// to learn which files were skipped.
func (s *Store) List() ([]Summary, error) {
	listing, err := s.ListDetailed()
	return listing.Routes, err
}

// Rename changes the display name of a stored route and its listing sidecar.
// The full route is written first; if the sidecar cannot be written it is
// removed so the listing falls back to the full file's new name.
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
	data, err := os.ReadFile(s.path(id))
	if err != nil {
		if os.IsNotExist(err) {
			return Summary{}, ErrNotFound
		}
		return Summary{}, fmt.Errorf("read route: %w", err)
	}
	var r Route
	if err := json.Unmarshal(data, &r); err != nil {
		return Summary{}, fmt.Errorf("route %s is corrupt: %w", id, err)
	}
	if r.ID != id {
		return Summary{}, fmt.Errorf("route %s has mismatched ID %q", id, r.ID)
	}
	r.Name = name
	full, err := json.Marshal(&r)
	if err != nil {
		return Summary{}, fmt.Errorf("encode route: %w", err)
	}
	var warning error
	if err := fsutil.WriteAtomic(s.path(id), full); err != nil {
		if !fsutil.Installed(err) {
			return Summary{}, err
		}
		warning = err
	}
	if side, err := json.Marshal(r.Summary()); err == nil {
		if err := fsutil.WriteAtomic(s.summaryPath(id), side); err != nil {
			if fsutil.Installed(err) {
				if warning == nil {
					warning = err
				}
			} else {
				_ = os.Remove(s.summaryPath(id))
			}
		}
	}
	return r.Summary(), warning
}

// Delete removes a route.
func (s *Store) Delete(id string) error {
	if !ValidID(id) {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.path(id)); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return fmt.Errorf("delete route: %w", err)
	}
	if err := os.Remove(s.summaryPath(id)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete route summary: %w", err)
	}
	return nil
}
