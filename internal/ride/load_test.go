package ride

import (
	"math"
	"testing"
)

// twoRunSamples builds two short stretches separated by a pause: 20 samples
// at 100 W and 20 samples at 300 W. Each stretch is shorter than the 30 s
// normalised-power window, so every rolling average is flat and the fourth
// root is hand-computable: ((100^4 + 300^4) / 2)^0.25.
func twoRunSamples() []Sample {
	var samples []Sample
	ts := int64(baseMS)
	for i := 0; i < 20; i++ {
		samples = append(samples, Sample{TS: ts + int64(i)*1000, Power: iptr(100)})
	}
	ts = baseMS + 30_000
	for i := 0; i < 20; i++ {
		samples = append(samples, Sample{TS: ts + int64(i)*1000, Power: iptr(300)})
	}
	return samples
}

func TestComputeLoad(t *testing.T) {
	const ftp = 250.0
	load := computeLoad(twoRunSamples(), 40_000, ftp)
	if load == nil {
		t.Fatal("load is nil")
	}
	wantNP := math.Pow((math.Pow(100, 4)+math.Pow(300, 4))/2, 0.25)
	if math.Abs(load.NP-wantNP) > 1e-6 {
		t.Errorf("NP = %.6f, want %.6f", load.NP, wantNP)
	}
	wantIF := wantNP / ftp
	if math.Abs(load.IF-wantIF) > 1e-9 || load.FTPW != ftp {
		t.Errorf("IF = %.6f, FTP = %.0f, want %.6f, %.0f", load.IF, load.FTPW, wantIF, ftp)
	}
	wantTSS := 40 * wantNP * wantIF / (ftp * 3600) * 100
	if math.Abs(load.TSS-wantTSS) > 1e-9 {
		t.Errorf("TSS = %.6f, want %.6f", load.TSS, wantTSS)
	}
	if len(load.Zones) != len(powerZones) {
		t.Fatalf("zones = %d, want %d", len(load.Zones), len(powerZones))
	}
	if load.Zones[0].MS != 20_000 || load.Zones[5].MS != 20_000 || load.TotalMS() != 40_000 {
		t.Errorf("zones = %+v, want 20 s in zones 1 and 6", load.Zones)
	}
}

func TestComputeLoadNilWithoutFTPOrPower(t *testing.T) {
	if got := computeLoad(twoRunSamples(), 40_000, 0); got != nil {
		t.Errorf("FTP 0: load = %+v, want nil", got)
	}
	short := twoRunSamples()[:29]
	if got := computeLoad(short, 29_000, 250); got != nil {
		t.Errorf("under 30 s of power: load = %+v, want nil", got)
	}
	var noPower []Sample
	for i := 0; i < 40; i++ {
		noPower = append(noPower, Sample{TS: baseMS + int64(i)*1000})
	}
	if got := computeLoad(noPower, 40_000, 250); got != nil {
		t.Errorf("no power: load = %+v, want nil", got)
	}
}

func TestZoneBoundaries(t *testing.T) {
	const ftp = 200.0
	// Bounds are lower-inclusive: exactly 55 % of FTP is zone 2.
	cases := []struct {
		watts float64
		index int
	}{
		{109.9, 0}, {110, 1}, {150, 2}, {180, 3}, {210, 4}, {240, 5}, {300, 6},
	}
	for _, c := range cases {
		if got := zoneOf(c.watts, ftp); got != c.index {
			t.Errorf("zoneOf(%v W, FTP %v) = %d, want %d", c.watts, ftp, got, c.index)
		}
	}
}

func TestSummarizeWithFTPComputesLoad(t *testing.T) {
	r := &Ride{Name: "Load ride", TimerMS: 40_000, Samples: twoRunSamples()}
	s, err := SummarizeWithFTP(r, "id", 250)
	if err != nil {
		t.Fatal(err)
	}
	if s.Load == nil || s.Load.FTPW != 250 || s.Load.TSS <= 0 {
		t.Errorf("load = %+v", s.Load)
	}
	plain, err := Summarize(r, "id")
	if err != nil {
		t.Fatal(err)
	}
	if plain.Load != nil {
		t.Errorf("Summarize without FTP set load = %+v, want nil", plain.Load)
	}
}
