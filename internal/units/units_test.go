package units

import "testing"

func TestConversions(t *testing.T) {
	if got := Distance(1000, Metric); got != 1 {
		t.Errorf("1000 m metric = %v, want 1", got)
	}
	if got := Distance(MetresPerMile, Imperial); got != 1 {
		t.Errorf("1 mi imperial = %v, want 1", got)
	}
	if got := Elevation(1000, Metric); got != 1000 {
		t.Errorf("1000 m elevation metric = %v, want 1000", got)
	}
	if got := Elevation(MetresPerFoot, Imperial); got != 1 {
		t.Errorf("1 ft imperial = %v, want 1", got)
	}
	if got := Speed(1, Metric); got != 3.6 {
		t.Errorf("1 m/s metric = %v, want 3.6", got)
	}
	if got := Speed(1, Imperial); got != MPS_TO_MPH {
		t.Errorf("1 m/s imperial = %v, want %v", got, MPS_TO_MPH)
	}
	if got := Speed(10, Imperial); got != 10*MPS_TO_MPH {
		t.Errorf("10 m/s imperial = %v, want %v", got, 10*MPS_TO_MPH)
	}
}

func TestUnits(t *testing.T) {
	if !Valid(Metric) || !Valid(Imperial) || Valid("yards") || Valid("") {
		t.Errorf("Valid is wrong")
	}
	if DistanceUnit(Metric) != "km" || DistanceUnit(Imperial) != "mi" {
		t.Errorf("distance units are wrong")
	}
	if ElevationUnit(Metric) != "m" || ElevationUnit(Imperial) != "ft" {
		t.Errorf("elevation units are wrong")
	}
	if SpeedUnit(Metric) != "km/h" || SpeedUnit(Imperial) != "mph" {
		t.Errorf("speed units are wrong")
	}
	if DistanceWord(Metric) != "kilometres" || DistanceWord(Imperial) != "miles" {
		t.Errorf("distance words are wrong")
	}
	if ElevationWord(Metric) != "metres" || ElevationWord(Imperial) != "feet" {
		t.Errorf("elevation words are wrong")
	}
}

func TestFormatters(t *testing.T) {
	if got := FormatDistance(5000, Metric); got != "5.0 km" {
		t.Errorf("metric distance = %q", got)
	}
	if got := FormatDistance(5000, Imperial); got != "3.1 mi" {
		t.Errorf("imperial distance = %q", got)
	}
	if got := FormatElevation(40, Metric); got != "40 m" {
		t.Errorf("metric elevation = %q", got)
	}
	if got := FormatElevation(40, Imperial); got != "131 ft" {
		t.Errorf("imperial elevation = %q", got)
	}
	if got := FormatSpeed(10, Metric); got != "36.0 km/h" {
		t.Errorf("metric speed = %q", got)
	}
	if got := FormatSpeed(10, Imperial); got != "22.4 mph" {
		t.Errorf("imperial speed = %q", got)
	}
	if got := FormatLoopLength(20000, Metric); got != "20 km" {
		t.Errorf("metric loop length = %q", got)
	}
	if got := FormatLoopLength(20000, Imperial); got != "12.4 mi" {
		t.Errorf("imperial loop length = %q", got)
	}
	// Unknown modes fall back to metric rather than leaking a unit.
	if got := FormatDistance(1000, "furlongs"); got != "1.0 km" {
		t.Errorf("unknown mode = %q", got)
	}
}
