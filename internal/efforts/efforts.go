// Package efforts derives the best efforts recorded on a route from the
// stored ride summaries.
package efforts

import (
	"math"
	"regexp"
	"time"

	"niemandsland/internal/ride"
)

// referenceSuffix matches the marker ride.js used to append to the name of
// a reference ride before the source field existed.
var referenceSuffix = regexp.MustCompile(` \(reference power [0-9]+ W\)$`)

// lengthSlack covers the rounding of the recorded distance and of the route
// length: the browser compares them in centimetres, so a ride that stopped
// a hair short of the line still finished its route.
const lengthSlack = 0.1

// Route is a route the efforts are measured against.
type Route struct {
	// ID is the route id the ride summaries refer to.
	ID string
	// Length is the length of the route in metres.
	Length float64
}

// Record is one ride behind a best effort.
type Record struct {
	// RideID is the id of the ride in the ride store.
	RideID string
	// StartedAt is when the ride started.
	StartedAt time.Time
	// TimerMS is the moving time of the ride.
	TimerMS int64
	// AvgPower is the average power of the ride in watts. It is nil when
	// the ride recorded no power.
	AvgPower *int
}

// Best holds the best efforts recorded on one route.
type Best struct {
	// Fastest is the ride that covered the route in the least moving time.
	// It is nil when no ride finished the route.
	Fastest *Record
	// Power is the ride with the highest average power among the rides
	// that finished the route. It is nil when none of them recorded power.
	Power *Record
	// Rides counts the rides recorded on the route, finished or not.
	Rides int
	// Known is true when the ride summaries were available. Build sets it
	// for every route it returns; the zero value means the summaries could
	// not be read, so a view hides the best efforts instead of claiming the
	// route has none.
	Known bool
}

// Build groups the ride summaries by route and keeps the best effort of
// every route in routes. A ride counts as finished when it covered its
// route; summaries that cannot describe a ride are skipped. Every route
// with a positive length gets an entry with Known set, even without rides.
func Build(summaries []ride.Summary, routes []Route) map[string]Best {
	lengths := make(map[string]float64, len(routes))
	for _, r := range routes {
		if r.ID != "" && r.Length > 0 {
			lengths[r.ID] = r.Length
		}
	}
	out := make(map[string]Best, len(lengths))
	for id := range lengths {
		out[id] = Best{Known: true}
	}
	for _, sum := range summaries {
		if sum.RouteID == "" {
			continue
		}
		length, known := lengths[sum.RouteID]
		if !known {
			continue
		}
		if !usable(sum) {
			continue
		}
		if effectivelyReference(sum) {
			continue
		}
		best := out[sum.RouteID]
		best.Rides++
		out[sum.RouteID] = best
		if sum.Distance+lengthSlack < length {
			continue
		}
		rec := Record{
			RideID:    sum.ID,
			StartedAt: sum.StartedAt,
			TimerMS:   sum.TimerMS,
			AvgPower:  sum.AvgPower,
		}
		best = out[sum.RouteID]
		if best.Fastest == nil || faster(rec, *best.Fastest) {
			best.Fastest = &rec
		}
		if sum.AvgPower != nil && (best.Power == nil || stronger(rec, *best.Power)) {
			best.Power = &rec
		}
		out[sum.RouteID] = best
	}
	return out
}

// effectivelyReference reports whether a ride was driven by the simulation
// rather than a trainer, so it cannot hold a route best effort. An explicit
// source decides on its own. A summary with an empty source predates the
// field and follows the legacy rule: a name that still ends with the exact
// marker " (reference power <N> W)" counts as reference. Renamed historical
// simulations without the suffix cannot be recovered.
func effectivelyReference(sum ride.Summary) bool {
	if sum.Source != "" {
		return sum.Source == "reference"
	}
	return referenceSuffix.MatchString(sum.Name)
}

// usable reports whether the summary describes a ride that can hold a
// record.
func usable(sum ride.Summary) bool {
	if sum.ID == "" || sum.TimerMS <= 0 || sum.StartedAt.IsZero() {
		return false
	}
	if math.IsNaN(sum.Distance) || math.IsInf(sum.Distance, 0) || sum.Distance < 0 {
		return false
	}
	return true
}

// faster reports whether a beats b as the fastest ride. A tie goes to the
// ride that started earlier, so the first record stands.
func faster(a, b Record) bool {
	if a.TimerMS != b.TimerMS {
		return a.TimerMS < b.TimerMS
	}
	return earlier(a, b)
}

// stronger reports whether a beats b as the strongest average. A tie goes to
// the ride that started earlier, so the first record stands.
func stronger(a, b Record) bool {
	if *a.AvgPower != *b.AvgPower {
		return *a.AvgPower > *b.AvgPower
	}
	return earlier(a, b)
}

// earlier reports whether a started before b. The ride id breaks the tie so
// the result does not depend on the order of the summaries.
func earlier(a, b Record) bool {
	if !a.StartedAt.Equal(b.StartedAt) {
		return a.StartedAt.Before(b.StartedAt)
	}
	return a.RideID < b.RideID
}
