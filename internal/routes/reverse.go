package routes

import (
	"errors"
	"strings"
	"unicode/utf8"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
)

// ReverseSuffix is appended to the name of a reversed copy.
const ReverseSuffix = " (reverse)"

// Reversed returns a new route with the point order flipped, named
// "<name> (reverse)". The profile, ascent and descent are rebuilt from the
// reversed geometry; the original route is left alone.
func (r *Route) Reversed() (*Route, error) {
	if r == nil || len(r.Points) < 2 {
		return nil, errors.New("route has no geometry to reverse")
	}
	coords := make([]geo.Coord, len(r.Points))
	for i, p := range r.Points {
		coords[len(r.Points)-1-i] = geo.Coord{Lat: p.Lat, Lon: p.Lon, Ele: p.Ele}
	}
	prof, err := geo.BuildProfile(coords)
	if err != nil {
		return nil, err
	}
	via := make([]geo.Place, len(r.Via))
	for i := range r.Via {
		via[len(r.Via)-1-i] = r.Via[i]
	}
	return New(reverseName(r.Name), r.Profile, r.To, r.From, via, prof), nil
}

// reverseName appends ReverseSuffix while staying inside the route name
// limit.
func reverseName(name string) string {
	base := strings.TrimSpace(name)
	if base == "" {
		base = "Route"
	}
	limit := fsutil.MaxNameRunes - utf8.RuneCountInString(ReverseSuffix)
	if utf8.RuneCountInString(base) > limit {
		runes := []rune(base)
		base = strings.TrimSpace(string(runes[:limit]))
		if base == "" {
			base = "Route"
		}
	}
	return base + ReverseSuffix
}
