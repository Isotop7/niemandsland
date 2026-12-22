// Package units converts the stored metric values to the rider's display
// units. Stored routes, rides and summaries stay metric; conversion happens
// at the display boundary, in the template helpers and the client formatters.
package units

import (
	"math"
	"strconv"
)

// The unit systems a rider can pick in Settings.
const (
	Metric   = "metric"
	Imperial = "imperial"
)

// Exact conversion factors.
const (
	MetresPerMile = 1609.344
	MetresPerFoot = 0.3048
	MpsToKmh      = 3.6
	MpsToMph      = 2.2369362920544
)

// Valid reports whether mode names a known unit system.
func Valid(mode string) bool {
	return mode == Metric || mode == Imperial
}

func normal(mode string) string {
	if mode == Imperial {
		return Imperial
	}
	return Metric
}

// Distance converts metres to kilometres or miles.
func Distance(m float64, mode string) float64 {
	if normal(mode) == Imperial {
		return m / MetresPerMile
	}
	return m / 1000
}

// Elevation converts metres to metres or feet.
func Elevation(m float64, mode string) float64 {
	if normal(mode) == Imperial {
		return m / MetresPerFoot
	}
	return m
}

// Speed converts metres per second to km/h or mph.
func Speed(ms float64, mode string) float64 {
	if normal(mode) == Imperial {
		return ms * MpsToMph
	}
	return ms * MpsToKmh
}

// DistanceUnit is the short distance label, km or mi.
func DistanceUnit(mode string) string {
	if normal(mode) == Imperial {
		return "mi"
	}
	return "km"
}

// ElevationUnit is the short elevation label, m or ft.
func ElevationUnit(mode string) string {
	if normal(mode) == Imperial {
		return "ft"
	}
	return "m"
}

// SpeedUnit is the short speed label, km/h or mph.
func SpeedUnit(mode string) string {
	if normal(mode) == Imperial {
		return "mph"
	}
	return "km/h"
}

// DistanceWord is the written-out distance unit for prose.
func DistanceWord(mode string) string {
	if normal(mode) == Imperial {
		return "miles"
	}
	return "kilometres"
}

// ElevationWord is the written-out elevation unit for prose.
func ElevationWord(mode string) string {
	if normal(mode) == Imperial {
		return "feet"
	}
	return "metres"
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// formatDistance renders metres as kilometres or miles with the given
// number of decimal places.
func formatDistance(m float64, mode string, digits int) string {
	v := Distance(m, mode)
	if !finite(v) {
		return "–"
	}
	return strconv.FormatFloat(v, 'f', digits, 64) + " " + DistanceUnit(mode)
}

// FormatDistance renders metres as kilometres or miles with one decimal.
func FormatDistance(m float64, mode string) string {
	return formatDistance(m, mode, 1)
}

// FormatElevation renders metres as whole metres or feet.
func FormatElevation(m float64, mode string) string {
	v := Elevation(m, mode)
	if !finite(v) {
		return "–"
	}
	return strconv.FormatFloat(v, 'f', 0, 64) + " " + ElevationUnit(mode)
}

// FormatSpeed renders metres per second as km/h or mph with one decimal.
func FormatSpeed(ms float64, mode string) string {
	v := Speed(ms, mode)
	if !finite(v) {
		return "–"
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + " " + SpeedUnit(mode)
}

// FormatLoopLength renders a suggested loop length in whole kilometres or
// one-decimal miles, matching the client stepper's label.
func FormatLoopLength(m float64, mode string) string {
	if normal(mode) == Imperial {
		return formatDistance(m, mode, 1)
	}
	return formatDistance(m, Metric, 0)
}
