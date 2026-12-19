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
// "<name> (reverse)". The stored profile is flipped exactly: points in
// reverse order, grades negated and ascent and descent swapped, so the
// smoothing is not applied a second time. The original route is left alone.
func (r *Route) Reversed() (*Route, error) {
	if r == nil || len(r.Points) < 2 {
		return nil, errors.New("route has no geometry to reverse")
	}
	src := r.GeoProfile()
	n := len(src.Points)
	prof := geo.Profile{
		Length:   src.Length,
		Step:     src.Step,
		Ascent:   src.Descent,
		Descent:  src.Ascent,
		MinEle:   src.MinEle,
		MaxEle:   src.MaxEle,
		MaxGrade: -src.MinGrade,
		MinGrade: -src.MaxGrade,
		Points:   make([]geo.Point, n),
	}
	for i := 0; i < n; i++ {
		p := src.Points[n-1-i]
		prof.Points[i] = geo.Point{
			Lat:   p.Lat,
			Lon:   p.Lon,
			Ele:   p.Ele,
			Dist:  src.Length - p.Dist,
			Grade: -p.Grade,
		}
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
