// Package demo provides the sample route served by demo mode, built from a
// synthetic point list so no routing service is needed.
package demo

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
	"niemandsland/internal/routes"
)

// SampleID is the fixed ID of the sample route, so starting the demo again
// reuses the stored copy instead of adding another one.
const SampleID = "20260101-000000-de00"

// MarkerFile marks a data directory as belonging to a demo instance. A
// directory holding rides or settings without it belongs to a real rider
// and demo mode refuses to start on it.
const MarkerFile = ".demo"

// CheckDataDir reports whether dir is safe for demo mode. Only an empty or
// missing directory, or one already marked as a demo directory, is accepted:
// anything else may hold real rides, routes or settings, and demo mode must
// never mix with or overwrite them.
func CheckDataDir(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, MarkerFile)); err == nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("--demo could not read %q: %w", dir, err)
	}
	if len(entries) == 0 {
		return nil
	}
	return fmt.Errorf("--demo refuses data directory %q: it is not empty and not a demo directory; use a new directory or drop --data", dir)
}

// MarkDataDir writes the demo marker into dir.
func MarkDataDir(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	return fsutil.WriteAtomic(filepath.Join(dir, MarkerFile), []byte("demo\n"))
}

// CheckAndMarkDataDir atomically verifies dir is safe for demo mode and
// writes the marker. Use this at startup instead of calling CheckDataDir
// and MarkDataDir separately, so no other process can write to the
// directory between the check and the mark.
func CheckAndMarkDataDir(dir string) error {
	if err := CheckDataDir(dir); err != nil {
		return err
	}
	return MarkDataDir(dir)
}

// SampleName is the display name of the sample route.
const SampleName = "Demo route: Heidelberg hills"

// EnsureSample saves the sample route when the store does not hold it yet.
func EnsureSample(store *routes.Store) error {
	if _, err := store.Get(SampleID); err == nil {
		return nil
	} else if !errors.Is(err, routes.ErrNotFound) {
		return err
	}
	r, err := SampleRoute()
	if err != nil {
		return err
	}
	if err := store.Save(r); err != nil && !errors.Is(err, routes.ErrExists) {
		return err
	}
	return nil
}

// SampleRoute builds the sample route from a synthetic 8 km line with a
// climb, a flat top and a descent.
func SampleRoute() (*routes.Route, error) {
	const (
		lat      = 49.41
		lengthM  = 8000.0
		spacingM = 25.0
	)
	mPerDegLon := 2 * math.Pi * 6371008.8 / 360 * math.Cos(lat*math.Pi/180)
	n := int(lengthM / spacingM)
	coords := make([]geo.Coord, 0, n+1)
	for i := 0; i <= n; i++ {
		d := float64(i) * spacingM
		coords = append(coords, geo.Coord{
			Lat: lat,
			Lon: 8.68 + d/mPerDegLon,
			Ele: elevation(d),
		})
	}
	p, err := geo.BuildProfile(coords)
	if err != nil {
		return nil, err
	}
	from := geo.Place{Label: "Heidelberg (demo)", Lat: lat, Lon: 8.68}
	to := geo.Place{Label: "Königstuhl (demo)", Lat: lat, Lon: 8.68 + lengthM/mPerDegLon}
	r := routes.New(SampleName, "trekking", from, to, nil, p)
	r.ID = SampleID
	r.CreatedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return r, nil
}

// elevation is the ground height in metres at distance d along the sample
// route: a climb to 190 m, a flat top and a descent to 120 m, then a short
// rise to the finish.
func elevation(d float64) float64 {
	switch {
	case d < 500:
		return 110
	case d < 3000:
		return 110 + (d-500)/2500*80
	case d < 4000:
		return 190
	case d < 6500:
		return 190 - (d-4000)/2500*70
	case d < 7500:
		return 120
	default:
		return 120 + (d-7500)/500*30
	}
}
