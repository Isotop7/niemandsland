package chart

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"niemandsland/internal/geo"
)

func profile(t *testing.T, length float64, n int, ele func(d float64) float64) geo.Profile {
	t.Helper()
	coords := make([]geo.Coord, n+1)
	for i := 0; i <= n; i++ {
		d := length * float64(i) / float64(n)
		coords[i] = geo.Coord{Lat: 49.4, Lon: 8.6 + d/72362, Ele: ele(d)}
	}
	p, err := geo.BuildProfile(coords)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// parseBar reads the numbers out of a strip bar path "Mx midVyhwVmidz".
func parseBar(t *testing.T, d string) (x, mid, y, w, end float64) {
	t.Helper()
	flat := strings.NewReplacer("M", " ", "V", " ", "h", " ", "z", " ").Replace(d)
	if _, err := fmt.Sscanf(flat, "%f %f %f %f %f", &x, &mid, &y, &w, &end); err != nil {
		t.Fatalf("bar path %q: %v", d, err)
	}
	return x, mid, y, w, end
}

func TestNewEmptyProfile(t *testing.T) {
	c := New(geo.Profile{})
	if c.Line != "" || c.Area != "" || len(c.Strip) != 0 {
		t.Errorf("empty profile must yield an empty chart: %+v", c)
	}
}

func TestNewClimb(t *testing.T) {
	p := profile(t, 7000, 350, func(d float64) float64 { return 110 + d*0.06 })
	c := New(p)

	if c.Length != p.Length || c.EleLo >= p.MinEle || c.EleHi <= p.MaxEle {
		t.Errorf("scale = %.1f m, %.1f..%.1f for elevation %.1f..%.1f", c.Length, c.EleLo, c.EleHi, p.MinEle, p.MaxEle)
	}
	if len(c.Grid) < 3 || len(c.Grid) > 8 {
		t.Errorf("grid lines = %d, want 3 to 8", len(c.Grid))
	}
	for i, g := range c.Grid {
		if g.Y < PlotY0-0.01 || g.Y > PlotY1+0.01 {
			t.Errorf("grid line %d at y=%.1f, outside the plot", i, g.Y)
		}
		if i > 0 && c.Grid[i-1].Y <= g.Y {
			t.Errorf("grid lines must run top to bottom")
		}
	}
	if len(c.Ticks) < 3 || len(c.Ticks) > 10 {
		t.Errorf("ticks = %d, want 3 to 10", len(c.Ticks))
	}
	if c.Ticks[0].X != PlotX0 || !strings.HasSuffix(c.Ticks[len(c.Ticks)-1].Label, " km") {
		t.Errorf("ticks = %+v", c.Ticks)
	}
	for _, tk := range c.Ticks {
		if tk.X < PlotX0-0.01 || tk.X > PlotX1+0.01 {
			t.Errorf("tick %q at x=%.1f, outside the plot", tk.Label, tk.X)
		}
	}

	// The line starts at the left edge on the profile's first elevation
	// and ends at the right edge on the last one.
	firstY := c.eleY(p.Points[0].Ele)
	lastY := c.eleY(p.Points[len(p.Points)-1].Ele)
	wantStart := "M" + num(PlotX0) + " " + num(firstY)
	if !strings.HasPrefix(c.Line, wantStart) {
		t.Errorf("line starts with %q, want %q", c.Line[:min(len(c.Line), 20)], wantStart)
	}
	wantEnd := "L" + num(PlotX1) + " " + num(lastY)
	if !strings.HasSuffix(c.Line, wantEnd) {
		t.Errorf("line ends with %q, want %q", c.Line[max(0, len(c.Line)-20):], wantEnd)
	}
	if !strings.HasPrefix(c.Area, c.Line) || !strings.HasSuffix(c.Area, "Z") {
		t.Error("area must be the line closed along the baseline")
	}
	if strings.Count(c.Line, "L")+1 > maxLinePoints+4 {
		t.Errorf("line has %d vertices, want at most %d", strings.Count(c.Line, "L")+1, maxLinePoints+4)
	}

	// A steady 6 % climb: every bar points up, the strip tiles the width.
	if len(c.Strip) == 0 || len(c.Strip) > maxBars {
		t.Fatalf("strip bars = %d", len(c.Strip))
	}
	covered := 0.0
	for _, b := range c.Strip {
		if b.Class != "up" || !strings.HasPrefix(b.D, "M") || !strings.HasSuffix(b.D, "z") {
			t.Errorf("bar = %+v, want an upward bar", b)
		}
		_, mid, top, w, end := parseBar(t, b.D)
		if mid != StripMid || end != StripMid || top >= mid || top < StripMid-StripHalf-0.01 || w <= 0 {
			t.Errorf("bar path %q is not an upward bar from the baseline", b.D)
		}
		covered += w
	}
	if math.Abs(covered-(PlotX1-PlotX0)) > 0.5 {
		t.Errorf("strip covers %.1f units, want the full plot width", covered)
	}
}

func TestNewDescentAndFlat(t *testing.T) {
	down := New(profile(t, 2000, 100, func(d float64) float64 { return 300 - d*0.08 }))
	for _, b := range down.Strip {
		_, mid, bottom, _, _ := parseBar(t, b.D)
		if b.Class != "down" || bottom <= mid || bottom > StripMid+StripHalf+0.01 {
			t.Fatalf("bar = %+v, want a downward bar", b)
		}
	}
	flat := New(profile(t, 2000, 100, func(d float64) float64 { return 100 }))
	for _, b := range flat.Strip {
		_, mid, top, _, _ := parseBar(t, b.D)
		if b.Class != "flat" || top >= mid || mid-top > 0.15*StripHalf {
			t.Fatalf("bar = %+v, want a minimal flat bar", b)
		}
	}
}

func TestNewMixedProfile(t *testing.T) {
	p := profile(t, 4000, 200, func(d float64) float64 {
		switch {
		case d < 1000:
			return 100 + d*0.10
		case d < 2000:
			return 200
		default:
			return 200 - (d-2000)*0.05
		}
	})
	c := New(p)
	classes := map[string]int{}
	for _, b := range c.Strip {
		classes[b.Class]++
	}
	for _, cls := range []string{"up", "flat", "down"} {
		if classes[cls] == 0 {
			t.Errorf("no %q bars in %v", cls, classes)
		}
	}
}

func TestDecimationKeepsExtremes(t *testing.T) {
	// A long profile with one narrow spike that plain stride sampling
	// would miss.
	p := profile(t, 200_000, 10000, func(d float64) float64 {
		if math.Abs(d-123_456) < 10 {
			return 900
		}
		return 100
	})
	if p.MaxEle < 150 {
		t.Fatalf("test profile has no spike: max elevation %.1f", p.MaxEle)
	}
	c := New(p)
	if !strings.Contains(c.Line, num(c.eleY(p.MaxEle))) {
		t.Error("the spike is missing from the decimated line")
	}
	if strings.Count(c.Line, "L")+1 > maxLinePoints+4 {
		t.Errorf("line has %d vertices", strings.Count(c.Line, "L")+1)
	}
}

func TestNiceStep(t *testing.T) {
	tests := map[float64]float64{
		0.001: 0.001, 0.3: 0.5, 1: 1, 1.2: 2, 2: 2, 2.1: 2.5, 2.6: 5, 5: 5, 5.1: 10, 16.7: 20, 120: 200,
	}
	for in, want := range tests {
		if got := niceStep(in); math.Abs(got-want) > 1e-9 {
			t.Errorf("niceStep(%v) = %v, want %v", in, got, want)
		}
	}
	if got := niceStep(0); got != 1 {
		t.Errorf("niceStep(0) = %v", got)
	}
	if got := niceStep(-5); got != 1 {
		t.Errorf("niceStep(-5) = %v", got)
	}
}

func TestFormatTick(t *testing.T) {
	for in, want := range map[float64]string{0: "0", 2: "2", 2.5: "2.5", 150: "150", 1234.56: "1234.6"} {
		if got := formatTick(in); got != want {
			t.Errorf("formatTick(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestNumIsValidPathNumber(t *testing.T) {
	for _, v := range []float64{0, 12.34, 944, -0.04, 1e-9} {
		s := num(v)
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			t.Errorf("num(%v) = %q: %v", v, s, err)
		}
		if strings.ContainsAny(s, "eE+ ") {
			t.Errorf("num(%v) = %q, want plain decimal notation", v, s)
		}
	}
}
