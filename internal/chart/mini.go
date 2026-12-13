package chart

import (
	"strings"

	"niemandsland/internal/geo"
)

// Mini is the outline of an elevation profile for a small card: no axes,
// no grid, no cursor.
type Mini struct {
	Line string // path data of the outline
	Area string // path data of the filled area below it
}

const (
	miniWidth  = 200.0
	miniHeight = 60.0
	miniPad    = 4.0
	miniPoints = 160
)

// MiniProfile builds the outline for a profile.
func MiniProfile(p geo.Profile) Mini {
	if len(p.Points) < 2 || p.Length <= 0 {
		return Mini{}
	}
	lo, hi := p.MinEle, p.MaxEle
	if hi-lo < 1 {
		hi = lo + 1
	}
	x := func(dist float64) float64 { return miniPad + dist/p.Length*(miniWidth-2*miniPad) }
	y := func(ele float64) float64 {
		return miniHeight - miniPad - (ele-lo)/(hi-lo)*(miniHeight-2*miniPad)
	}

	idx := decimate(p.Points, miniPoints)
	var b strings.Builder
	b.Grow(len(idx) * 12)
	for i, k := range idx {
		if i > 0 {
			b.WriteByte('L')
		}
		b.WriteString(num(x(p.Points[k].Dist)))
		b.WriteByte(' ')
		b.WriteString(num(y(p.Points[k].Ele)))
	}
	line := "M" + b.String()
	baseline := num(miniHeight - miniPad)
	area := line + "L" + num(x(p.Length)) + " " + baseline + "L" + num(x(0)) + " " + baseline + "Z"
	return Mini{Line: line, Area: area}
}
