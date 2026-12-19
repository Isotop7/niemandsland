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

// jointLine joins the line data of every segment, so tests can inspect the
// whole elevation line.
func jointLine(c Chart) string {
	var b strings.Builder
	for _, s := range c.Segments {
		b.WriteString(s.Line)
	}
	return b.String()
}

func TestNewEmptyProfile(t *testing.T) {
	c := New(geo.Profile{})
	if len(c.Segments) != 0 || len(c.Strip) != 0 {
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
	line := jointLine(c)
	wantStart := "M" + num(PlotX0) + " " + num(firstY)
	if !strings.HasPrefix(line, wantStart) {
		t.Errorf("line starts with %q, want %q", line[:min(len(line), 20)], wantStart)
	}
	lastSeg := c.Segments[len(c.Segments)-1]
	wantEnd := "L" + num(PlotX1) + " " + num(lastY)
	if !strings.HasSuffix(lastSeg.Line, wantEnd) {
		t.Errorf("line ends with %q, want %q", lastSeg.Line[max(0, len(lastSeg.Line)-20):], wantEnd)
	}
	area := c.Segments[0].Area
	if !strings.HasPrefix(area, c.Segments[0].Line) || !strings.HasSuffix(area, "Z") {
		t.Error("area must be the line closed along the baseline")
	}
	vertices := len(c.Segments)
	for _, s := range c.Segments {
		vertices += strings.Count(s.Line, "L")
	}
	if vertices > maxLinePoints+4 {
		t.Errorf("line has %d vertices, want at most %d", vertices, maxLinePoints+4)
	}

	// Every stretch of a steady climb is one class, and the segments meet
	// without a gap.
	end := 0.0
	for i, s := range c.Segments {
		if s.Class != "up" {
			t.Fatalf("segment %d on a climb is %q", i, s.Class)
		}
		if i == 0 && !strings.HasPrefix(s.Line, "M"+num(PlotX0)+" ") {
			t.Errorf("the climb does not start at x=%.0f: %.30q", PlotX0, s.Line)
		}
		if i > 0 && !strings.HasPrefix(s.Line, "M"+num(end)+" ") {
			t.Errorf("segment %d starts at %.30q, want x=%v", i, s.Line, end)
		}
		lastL := s.Line[strings.LastIndex(s.Line, "L")+1:]
		end, _ = strconv.ParseFloat(strings.Fields(lastL)[0], 64)
	}
	if math.Abs(end-PlotX1) > 0.01 {
		t.Errorf("the climb ends at x=%v, want %.0f", end, PlotX1)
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

func TestNewWithUnitsImperial(t *testing.T) {
	p := profile(t, 7000, 350, func(d float64) float64 { return 110 + d*0.06 })
	metric := NewWithUnits(p, "metric")
	imperial := NewWithUnits(p, "imperial")

	if len(imperial.Ticks) < 3 || len(imperial.Ticks) > 10 {
		t.Fatalf("imperial ticks = %d", len(imperial.Ticks))
	}
	last := imperial.Ticks[len(imperial.Ticks)-1].Label
	if !strings.HasSuffix(last, " mi") {
		t.Errorf("last imperial tick = %q, want a mile label", last)
	}
	if !strings.HasSuffix(metric.Ticks[len(metric.Ticks)-1].Label, " km") {
		t.Errorf("last metric tick = %q, want a km label", metric.Ticks[len(metric.Ticks)-1].Label)
	}
	if imperial.Ticks[0].X != PlotX0 {
		t.Errorf("first distance tick must sit at the plot start: %+v", imperial.Ticks)
	}
	for _, tk := range imperial.Ticks {
		if tk.X < PlotX0-0.01 || tk.X > PlotX1+0.01 {
			t.Errorf("tick %q at x=%.1f, outside the plot", tk.Label, tk.X)
		}
	}
	// The elevation grid keeps its round numbers in the display unit and
	// the same top-to-bottom order.
	for i, g := range imperial.Grid {
		if g.Y < PlotY0-0.01 || g.Y > PlotY1+0.01 {
			t.Errorf("imperial grid line %d at y=%.1f, outside the plot", i, g.Y)
		}
		if i > 0 && imperial.Grid[i-1].Y <= g.Y {
			t.Errorf("imperial grid lines must run top to bottom: %+v", imperial.Grid)
		}
	}
	if imperial.Grid[len(imperial.Grid)-1].Label == metric.Grid[len(metric.Grid)-1].Label {
		t.Error("imperial elevation labels must differ from metric")
	}
	// The geometry stays the same for both unit systems.
	if jointLine(imperial) != jointLine(metric) {
		t.Error("unit labels must not move the elevation line")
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
	for _, s := range down.Segments {
		if s.Class != "down" {
			t.Errorf("segment on a descent is %q", s.Class)
		}
	}
	flat := New(profile(t, 2000, 100, func(d float64) float64 { return 100 }))
	for _, b := range flat.Strip {
		_, mid, top, _, _ := parseBar(t, b.D)
		if b.Class != "flat" || top >= mid || mid-top > 0.15*StripHalf {
			t.Fatalf("bar = %+v, want a minimal flat bar", b)
		}
	}
	for _, s := range flat.Segments {
		if s.Class != "flat" {
			t.Errorf("segment on flat ground is %q", s.Class)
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
	// The line is split the same way. Transitions are smoothed, so a class
	// may last a few points into the next stretch.
	lineClasses := map[string]int{}
	for _, s := range c.Segments {
		lineClasses[s.Class]++
	}
	for _, cls := range []string{"up", "flat", "down"} {
		if lineClasses[cls] == 0 {
			t.Errorf("no %q segments in %v", cls, lineClasses)
		}
	}
	// Neighbouring segments never repeat a class: runs are merged.
	for i := 1; i < len(c.Segments); i++ {
		if c.Segments[i].Class == c.Segments[i-1].Class {
			t.Errorf("segments %d and %d share the class %q", i-1, i, c.Segments[i].Class)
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
	line := jointLine(c)
	if !strings.Contains(line, num(c.eleY(p.MaxEle))) {
		t.Error("the spike is missing from the decimated line")
	}
	vertices := len(c.Segments)
	for _, s := range c.Segments {
		vertices += strings.Count(s.Line, "L")
	}
	if vertices > maxLinePoints+4 {
		t.Errorf("line has %d vertices", vertices)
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
