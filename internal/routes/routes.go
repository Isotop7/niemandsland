// Package routes stores planned routes together with their elevation
// profile.
package routes

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
)

// ErrNotFound is returned when a route ID does not exist.
var ErrNotFound = errors.New("route not found")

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

// Store keeps routes as JSON files in a directory.
type Store struct {
	dir string
}

// NewStore opens (and creates) a route directory.
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create route directory: %w", err)
	}
	return &Store{dir: dir}, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }

// summaryPath is the small listing file next to a route. A route can be
// hundreds of kilobytes of points; reading all of them to draw the list
// makes every page load slower with each saved route.
func (s *Store) summaryPath(id string) string { return filepath.Join(s.dir, id+".summary.json") }

// Save writes a route and its listing file.
func (s *Store) Save(r *Route) error {
	if !ValidID(r.ID) {
		return fmt.Errorf("invalid route ID %q", r.ID)
	}
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode route: %w", err)
	}
	if err := fsutil.WriteAtomic(s.path(r.ID), data); err != nil {
		return err
	}
	// Best effort: List falls back to the full file, so a failed sidecar
	// must not turn a saved route into an error.
	if sum, err := json.Marshal(r.Summary()); err == nil {
		_ = fsutil.WriteAtomic(s.summaryPath(r.ID), sum)
	}
	return nil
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

// List returns the summaries of all routes, newest first. It reads the
// small sidecar file, falling back to the full route for routes saved before
// the sidecar existed. Unreadable files are skipped so one bad file cannot
// hide the rest.
func (s *Store) List() ([]Summary, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("read route directory: %w", err)
	}
	out := make([]Summary, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".summary.json") {
			continue
		}
		id := strings.TrimSuffix(name, ".summary.json")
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
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// Delete removes a route.
func (s *Store) Delete(id string) error {
	if !ValidID(id) {
		return ErrNotFound
	}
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
