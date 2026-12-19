package ride

import (
	"fmt"
	"math"
)

// The training load of a ride: the normalised power, the intensity factor,
// the training stress score and the time spent in each power zone. The
// zones are the Coggan zones the live tile shows (POWER_ZONES in
// web/static/js/sim.js), so a stored ride reports the same bands.

const (
	// npWindowMS is the length of the rolling average behind the
	// normalised power.
	npWindowMS = 30_000
	// npMinDataMS is the power a ride needs before its load says anything.
	npMinDataMS = 30_000
	// sampleMS is the time one recorded sample stands for.
	sampleMS = 1_000
	// pauseGapMS is the longest gap between two samples that still counts
	// as continuous riding. The trace chart uses the same pause length.
	pauseGapMS = 1_500
)

// Load is the training load of a ride.
type Load struct {
	// NP is the normalised power in watts.
	NP float64 `json:"np"`
	// IF is the intensity factor: the normalised power over the FTP.
	IF float64 `json:"if"`
	// TSS is the training stress score.
	TSS float64 `json:"tss"`
	// FTPW is the FTP in watts the load was computed with.
	FTPW float64 `json:"ftpW"`
	// Zones holds the time spent in each power zone.
	Zones []ZoneTime `json:"zones"`
}

// TotalMS returns the time the ride spent in any power zone.
func (l *Load) TotalMS() int64 {
	var total int64
	for _, z := range l.Zones {
		total += z.MS
	}
	return total
}

// ZoneTime is the time a ride spent in one power zone.
type ZoneTime struct {
	// Zone is the number of the zone, 1 to 7.
	Zone int `json:"zone"`
	// Name is the name of the zone.
	Name string `json:"name"`
	// Range is the share of the FTP the zone covers.
	Range string `json:"range"`
	// MS is the time in the zone in milliseconds.
	MS int64 `json:"ms"`
}

// powerZone is one of the seven Coggan power zones.
type powerZone struct {
	zone int
	name string
	// max is the upper bound of the zone as a share of the FTP. The zone
	// reaches up to it and the next zone starts there.
	max float64
}

// powerZones are the Coggan zones. The bounds are the same as POWER_ZONES
// in web/static/js/sim.js.
var powerZones = []powerZone{
	{zone: 1, name: "Recovery", max: 0.55},
	{zone: 2, name: "Endurance", max: 0.75},
	{zone: 3, name: "Tempo", max: 0.90},
	{zone: 4, name: "Threshold", max: 1.05},
	{zone: 5, name: "VO2max", max: 1.20},
	{zone: 6, name: "Anaerobic", max: 1.50},
	{zone: 7, name: "Neuromuscular", max: math.Inf(1)},
}

// zoneRange describes a power zone as a range of percentages of the FTP.
func zoneRange(i int) string {
	z := powerZones[i]
	switch {
	case math.IsInf(z.max, 1):
		return fmt.Sprintf("%.0f %% and more", powerZones[i-1].max*100)
	case i == 0:
		return fmt.Sprintf("under %.0f %%", z.max*100)
	default:
		return fmt.Sprintf("%.0f-%.0f %%", powerZones[i-1].max*100, z.max*100)
	}
}

// powerPoint is one recorded power reading and the time it stands for.
type powerPoint struct {
	ts    int64
	watts float64
	ms    int64
}

// computeLoad returns the training load of a ride, or nil when the ride
// recorded too little power data or the rider has no FTP. TSS is scaled by
// the power-covered time, not the moving time, so a dropped power reading
// does not count as time ridden at the normalised power.
func computeLoad(samples []Sample, ftpW float64) *Load {
	if math.IsNaN(ftpW) || math.IsInf(ftpW, 0) || ftpW <= 0 {
		return nil
	}
	runs := powerRuns(samples)
	coverage := powerCoverage(runs)
	if coverage < npMinDataMS {
		return nil
	}
	np, ok := normalisedPower(runs)
	if !ok {
		return nil
	}
	intensity := np / ftpW
	return &Load{
		NP:    np,
		IF:    intensity,
		TSS:   (float64(coverage) / 1000) * np * intensity / (ftpW * 3600) * 100,
		FTPW:  ftpW,
		Zones: zoneTimes(runs, ftpW),
	}
}

// powerRuns splits the recorded power readings into stretches of continuous
// riding. A stretch ends at a pause: the ride engine records no sample
// while the rider is stopped, so the rolling average never reaches across
// it. A sample without a power reading is skipped: it carries no work and
// has no zone.
func powerRuns(samples []Sample) [][]powerPoint {
	var runs [][]powerPoint
	start := 0
	for i := 1; i <= len(samples); i++ {
		if i < len(samples) && samples[i].TS-samples[i-1].TS <= pauseGapMS {
			continue
		}
		runs = append(runs, runPoints(samples[start:i]))
		start = i
	}
	return runs
}

// runPoints returns the power readings of one stretch. A reading stands for
// the time until the next sample; the last sample of the stretch stands for
// a second.
func runPoints(samples []Sample) []powerPoint {
	out := make([]powerPoint, 0, len(samples))
	for i, s := range samples {
		if s.Power == nil || *s.Power < 0 {
			continue
		}
		ms := int64(sampleMS)
		if i+1 < len(samples) {
			ms = samples[i+1].TS - s.TS
		}
		if ms <= 0 {
			// A sample sharing its timestamp with the next one stands for no
			// time, so it carries no weight in the averages or the zones.
			continue
		}
		out = append(out, powerPoint{ts: s.TS, watts: float64(*s.Power), ms: ms})
	}
	return out
}

// powerCoverage returns the time the recorded power readings stand for. A
// pause and a sample without a power reading are not part of it.
func powerCoverage(runs [][]powerPoint) int64 {
	var total int64
	for _, run := range runs {
		for _, p := range run {
			total += p.ms
		}
	}
	return total
}

// normalisedPower returns the normalised power of a ride in watts and
// reports whether the readings say anything.
//
// The normalised power is the fourth root of the mean of the 30 second
// rolling average raised to the fourth power. The rolling average covers
// the last 30 seconds of readings, a sample without a power reading is
// skipped instead of counting as zero watts, and a pause ends the stretch
// of riding, so the window never reaches across it. Both the rolling
// average and the mean over the ride are weighted by the time each reading
// stands for, so a dropped tick or a late sample does not skew them.
func normalisedPower(runs [][]powerPoint) (float64, bool) {
	var sum, weight float64
	for _, run := range runs {
		first := 0
		for i := range run {
			for first < i && run[i].ts-run[first].ts >= npWindowMS {
				first++
			}
			avg := 0.0
			span := 0.0
			for _, p := range run[first : i+1] {
				avg += p.watts * float64(p.ms)
				span += float64(p.ms)
			}
			avg /= span
			w := float64(run[i].ms)
			sum += avg * avg * avg * avg * w
			weight += w
		}
	}
	if weight <= 0 {
		return 0, false
	}
	return math.Pow(sum/weight, 0.25), true
}

// zoneTimes returns the time a ride spent in each power zone.
func zoneTimes(runs [][]powerPoint, ftpW float64) []ZoneTime {
	out := make([]ZoneTime, len(powerZones))
	for i, z := range powerZones {
		out[i] = ZoneTime{Zone: z.zone, Name: z.name, Range: zoneRange(i)}
	}
	for _, run := range runs {
		for _, p := range run {
			out[zoneOf(p.watts, ftpW)].MS += p.ms
		}
	}
	return out
}

// zoneOf returns the index of the zone a power reading falls into. The
// bounds are lower-inclusive, so exactly 55 % of the FTP is already zone 2.
func zoneOf(watts, ftpW float64) int {
	pct := watts / ftpW
	for i, z := range powerZones {
		if pct < z.max {
			return i
		}
	}
	return len(powerZones) - 1
}
