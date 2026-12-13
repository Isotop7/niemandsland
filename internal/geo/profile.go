// Package geo turns raw route geometry into a rideable elevation profile
// and talks to the BRouter routing service and the Photon geocoder.
package geo

import (
	"errors"
	"fmt"
	"math"
)

// earthRadius is the IUGG mean radius in metres.
const earthRadius = 6371008.8

// Tuning of the profile builder.
const (
	// DefaultStep is the distance between profile points in metres.
	DefaultStep = 20.0
	// MaxPoints caps the number of intervals; longer routes get a bigger step.
	MaxPoints = 6000
	// SmoothWindow is the half-width in metres of the window used to fit a
	// line through the raw elevation samples. Raw elevation data is noisy at
	// short distances, which would make the trainer resistance jump.
	SmoothWindow = 60.0
	// MaxGrade clamps the grade in percent.
	MaxGrade = 30.0
)

// ErrTooFewPoints is returned when a route has fewer than two distinct points.
var ErrTooFewPoints = errors.New("route needs at least two distinct points")

// Place is a named location.
type Place struct {
	Label string  `json:"label"`
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
}

// Coord is one raw sample of the route geometry.
type Coord struct {
	Lat, Lon, Ele float64
}

// Point is one sample of a finished profile.
type Point struct {
	Lat, Lon, Ele float64
	Dist          float64 // metres from the start
	Grade         float64 // percent
}

// Profile is a route resampled to equal distance steps.
type Profile struct {
	Points   []Point
	Length   float64 // metres
	Step     float64 // metres between points
	Ascent   float64 // metres
	Descent  float64 // metres
	MinEle   float64
	MaxEle   float64
	MaxGrade float64 // percent
	MinGrade float64 // percent
}

// Haversine returns the great-circle distance in metres between two
// WGS84 coordinates.
func Haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const toRad = math.Pi / 180
	la1, lo1 := lat1*toRad, lon1*toRad
	la2, lo2 := lat2*toRad, lon2*toRad
	sinLat := math.Sin((la2 - la1) / 2)
	sinLon := math.Sin((lo2 - lo1) / 2)
	h := sinLat*sinLat + math.Cos(la1)*math.Cos(la2)*sinLon*sinLon
	if h > 1 {
		h = 1
	}
	return 2 * earthRadius * math.Asin(math.Sqrt(h))
}

// BuildProfile resamples coords to equal distance steps, smooths the
// elevation and derives the grade at every point.
func BuildProfile(coords []Coord) (Profile, error) {
	raw := dedupe(coords)
	if len(raw) < 2 {
		return Profile{}, ErrTooFewPoints
	}

	cum := make([]float64, len(raw))
	for i := 1; i < len(raw); i++ {
		cum[i] = cum[i-1] + Haversine(raw[i-1].Lat, raw[i-1].Lon, raw[i].Lat, raw[i].Lon)
	}
	total := cum[len(raw)-1]
	if total < 1 {
		return Profile{}, ErrTooFewPoints
	}

	step := DefaultStep
	if n := math.Ceil(total / step); n > MaxPoints {
		step = total / MaxPoints
	}
	n := int(math.Ceil(total / step))

	pts := make([]Point, n+1)
	seg := 0
	for i := 0; i <= n; i++ {
		dist := total * float64(i) / float64(n)
		if i == n {
			dist = total
		}
		for seg < len(raw)-2 && cum[seg+1] < dist {
			seg++
		}
		span := cum[seg+1] - cum[seg]
		t := 0.0
		if span > 0 {
			t = (dist - cum[seg]) / span
		}
		t = clamp(t, 0, 1)
		pts[i] = Point{
			Lat:  lerp(raw[seg].Lat, raw[seg+1].Lat, t),
			Lon:  lerp(raw[seg].Lon, raw[seg+1].Lon, t),
			Ele:  lerp(raw[seg].Ele, raw[seg+1].Ele, t),
			Dist: dist,
		}
	}

	smoothElevation(pts, step)
	deriveGrade(pts, step)

	p := Profile{Points: pts, Length: total, Step: total / float64(n)}
	for i, pt := range pts {
		if i > 0 {
			d := pt.Ele - pts[i-1].Ele
			if d > 0 {
				p.Ascent += d
			} else {
				p.Descent -= d
			}
		}
		if i == 0 || pt.Ele < p.MinEle {
			p.MinEle = pt.Ele
		}
		if i == 0 || pt.Ele > p.MaxEle {
			p.MaxEle = pt.Ele
		}
		if i == 0 || pt.Grade > p.MaxGrade {
			p.MaxGrade = pt.Grade
		}
		if i == 0 || pt.Grade < p.MinGrade {
			p.MinGrade = pt.Grade
		}
	}
	return p, nil
}

// At returns the profile interpolated at dist metres from the start.
// Distances outside the route clamp to the first or last point.
func (p Profile) At(dist float64) Point {
	n := len(p.Points)
	if n == 0 {
		return Point{}
	}
	if dist <= 0 {
		return p.Points[0]
	}
	if dist >= p.Length {
		return p.Points[n-1]
	}
	i := int(dist / p.Step)
	if i >= n-1 {
		return p.Points[n-1]
	}
	a, b := p.Points[i], p.Points[i+1]
	span := b.Dist - a.Dist
	t := 0.0
	if span > 0 {
		t = (dist - a.Dist) / span
	}
	return Point{
		Lat:   lerp(a.Lat, b.Lat, t),
		Lon:   lerp(a.Lon, b.Lon, t),
		Ele:   lerp(a.Ele, b.Ele, t),
		Dist:  dist,
		Grade: lerp(a.Grade, b.Grade, t),
	}
}

func dedupe(coords []Coord) []Coord {
	out := make([]Coord, 0, len(coords))
	for _, c := range coords {
		if math.IsNaN(c.Lat) || math.IsNaN(c.Lon) || math.IsNaN(c.Ele) ||
			math.IsInf(c.Lat, 0) || math.IsInf(c.Lon, 0) || math.IsInf(c.Ele, 0) {
			continue
		}
		if len(out) > 0 {
			last := out[len(out)-1]
			if last.Lat == c.Lat && last.Lon == c.Lon {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// smoothElevation replaces each elevation by the mean of the samples within
// SmoothWindow metres on either side. Outside the profile the signal is
// extended by point reflection, which keeps a constant slope unbiased at
// the ends. A plain mean never overshoots, so a step in the raw data
// cannot turn into a phantom climb.
func smoothElevation(pts []Point, step float64) {
	n := len(pts)
	if n < 3 {
		return
	}
	w := int(math.Round(SmoothWindow / step))
	if w < 1 {
		w = 1
	}
	if w > n-1 {
		w = n - 1
	}

	out := make([]float64, n)
	for i := 0; i < n; i++ {
		sum := 0.0
		for k := i - w; k <= i+w; k++ {
			switch {
			case k < 0:
				sum += 2*pts[0].Ele - pts[-k].Ele
			case k > n-1:
				sum += 2*pts[n-1].Ele - pts[2*(n-1)-k].Ele
			default:
				sum += pts[k].Ele
			}
		}
		out[i] = sum / float64(2*w+1)
	}
	for i := range pts {
		pts[i].Ele = out[i]
	}
}

// deriveGrade computes the grade by central differences and then applies a
// short moving average so the resistance changes gradually.
func deriveGrade(pts []Point, step float64) {
	n := len(pts)
	g := make([]float64, n)
	for i := 0; i < n; i++ {
		lo, hi := i-1, i+1
		if lo < 0 {
			lo = 0
		}
		if hi > n-1 {
			hi = n - 1
		}
		span := pts[hi].Dist - pts[lo].Dist
		if span <= 0 {
			continue
		}
		g[i] = (pts[hi].Ele - pts[lo].Ele) / span * 100
	}

	w := int(math.Round(40.0 / step))
	if w < 1 {
		w = 1
	}
	sum := make([]float64, n+1)
	for i := 0; i < n; i++ {
		sum[i+1] = sum[i] + g[i]
	}
	for i := 0; i < n; i++ {
		lo, hi := i-w, i+w
		if lo < 0 {
			lo = 0
		}
		if hi > n-1 {
			hi = n - 1
		}
		v := (sum[hi+1] - sum[lo]) / float64(hi-lo+1)
		pts[i].Grade = clamp(v, -MaxGrade, MaxGrade)
	}
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ValidateCoord checks that a coordinate is inside the WGS84 range.
func ValidateCoord(lat, lon float64) error {
	if math.IsNaN(lat) || math.IsNaN(lon) || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return fmt.Errorf("coordinate out of range: %v, %v", lat, lon)
	}
	return nil
}
