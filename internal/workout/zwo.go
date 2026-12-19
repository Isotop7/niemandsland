package workout

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// Parse reads a Zwift .zwo workout. Power values are fractions of FTP and are
// resolved to watts against ftpW; a workout that only needs no percentage
// (a FreeRide or grade step) works with ftpW zero. The body size is capped
// both here and by the upload handler.
func Parse(data []byte, ftpW float64) (*Workout, error) {
	if len(data) > MaxZwoBytes {
		return nil, fmt.Errorf("the file is larger than %d kB", MaxZwoBytes/1024)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("the file is empty")
	}
	if err := checkDeclarations(data); err != nil {
		return nil, err
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	w := &Workout{}
	p := &zwoParser{dec: dec, ftpW: ftpW, out: w}

	// The root element must be workout_file; anything else is not a .zwo.
	var root *xml.StartElement
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the file has no workout_file element")
		}
		if err != nil {
			return nil, fmt.Errorf("the XML could not be read: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok {
			root = &se
			break
		}
	}
	if !strings.EqualFold(root.Name.Local, "workout_file") {
		return nil, fmt.Errorf("the file is not a .zwo workout (root element <%s>)", root.Name.Local)
	}
	seenWorkout := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the XML could not be read: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case strings.EqualFold(t.Name.Local, "workout"):
				if !seenWorkout {
					if err := p.workout(); err != nil {
						return nil, err
					}
					seenWorkout = true
				} else if err := dec.Skip(); err != nil {
					return nil, fmt.Errorf("the XML could not be read: %w", err)
				}
			case strings.EqualFold(t.Name.Local, "name"):
				var name string
				if err := dec.DecodeElement(&name, &t); err != nil {
					return nil, fmt.Errorf("the workout name could not be read: %w", err)
				}
				w.Name = strings.TrimSpace(name)
			default:
				if err := dec.Skip(); err != nil {
					return nil, fmt.Errorf("the XML could not be read: %w", err)
				}
			}
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, root.Name.Local) {
				return p.finish()
			}
		}
	}
	return p.finish()
}

// finish validates the parsed body and, when the file named a workout,
// that name too.
func (p *zwoParser) finish() (*Workout, error) {
	if p.out.Name != "" {
		if err := validateName(p.out.Name, "workout name"); err != nil {
			return nil, err
		}
	}
	if err := p.out.validateBody(); err != nil {
		return nil, err
	}
	return p.out, nil
}

// checkDeclarations refuses DOCTYPE and ENTITY declarations before the XML
// decoder sees them. encoding/xml never fetches external entities, but a
// history of parser tricks does not belong in a workout upload either.
func checkDeclarations(data []byte) error {
	lower := bytes.ToLower(data)
	if bytes.Contains(lower, []byte("<!doctype")) || bytes.Contains(lower, []byte("<!entity")) {
		return errors.New("DOCTYPE and ENTITY declarations are not allowed")
	}
	return nil
}

type zwoParser struct {
	dec  *xml.Decoder
	ftpW float64
	used bool // a percentage was resolved against FTP
	out  *Workout
}

func (p *zwoParser) workout() error {
	for {
		tok, err := p.dec.Token()
		if err != nil {
			return fmt.Errorf("the workout could not be read: %w", err)
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "workout") {
				if p.used {
					p.out.FTPW = p.ftpW
				}
				return nil
			}
		case xml.StartElement:
			tag := t.Name.Local
			switch {
			case strings.EqualFold(tag, "Warmup"):
				b, err := p.rampBlock(&t, "Warm-up")
				if err != nil {
					return err
				}
				p.out.Blocks = append(p.out.Blocks, b)
			case strings.EqualFold(tag, "Cooldown"):
				b, err := p.rampBlock(&t, "Cool-down")
				if err != nil {
					return err
				}
				p.out.Blocks = append(p.out.Blocks, b)
			case strings.EqualFold(tag, "Ramp"):
				b, err := p.rampBlock(&t, "Ramp")
				if err != nil {
					return err
				}
				p.out.Blocks = append(p.out.Blocks, b)
			case strings.EqualFold(tag, "SteadyState"):
				b, err := p.steadyBlock(&t)
				if err != nil {
					return err
				}
				p.out.Blocks = append(p.out.Blocks, b)
			case strings.EqualFold(tag, "IntervalsT"):
				b, err := p.intervalsBlock(&t)
				if err != nil {
					return err
				}
				p.out.Blocks = append(p.out.Blocks, b)
			case strings.EqualFold(tag, "FreeRide"):
				b, err := p.freeRideBlock(&t)
				if err != nil {
					return err
				}
				p.out.Blocks = append(p.out.Blocks, b)
			case strings.EqualFold(tag, "textevent") ||
				strings.EqualFold(tag, "TextNotification") || strings.EqualFold(tag, "gameplayevent"):
				if err := p.dec.Skip(); err != nil {
					return fmt.Errorf("the workout could not be read: %w", err)
				}
			default:
				return fmt.Errorf("unsupported workout element <%s>", tag)
			}
			if len(p.out.Blocks) > MaxBlocks {
				return fmt.Errorf("the workout has more than %d blocks", MaxBlocks)
			}
		}
	}
}

// attrs lower-cases attribute names, so Duration and duration both work.
func attrs(se *xml.StartElement) map[string]string {
	out := make(map[string]string, len(se.Attr))
	for _, a := range se.Attr {
		out[strings.ToLower(a.Name.Local)] = strings.TrimSpace(a.Value)
	}
	return out
}

func parseFloatAttr(a map[string]string, tag, name string) (float64, error) {
	raw, ok := a[strings.ToLower(name)]
	if !ok || raw == "" {
		return 0, fmt.Errorf("<%s> needs a %s attribute", tag, name)
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("<%s> has an invalid %s value %q", tag, name, raw)
	}
	return v, nil
}

func parseDuration(a map[string]string, tag, name string, allowZero bool) (int, error) {
	v, err := parseFloatAttr(a, tag, name)
	if err != nil {
		return 0, err
	}
	// Check the float against the cap before converting: int(math.Round(1e300))
	// wraps to the smallest int64 and would slip past a range test.
	if v > MaxDurationSec {
		return 0, fmt.Errorf("<%s> %s is longer than %d hours", tag, name, MaxDurationSec/3600)
	}
	sec := int(math.Round(v))
	if sec < 0 || (!allowZero && sec == 0) {
		if allowZero {
			return 0, fmt.Errorf("<%s> %s must not be negative", tag, name)
		}
		return 0, fmt.Errorf("<%s> %s must be at least 1 second", tag, name)
	}
	return sec, nil
}

// watts turns an FTP fraction into a trainer watt target. FTP must be set
// in Settings before a percentage workout can be resolved.
func (p *zwoParser) watts(a map[string]string, tag, name string) (float64, error) {
	frac, err := parseFloatAttr(a, tag, name)
	if err != nil {
		return 0, err
	}
	if frac <= 0 || frac > 3 {
		if frac > 3 {
			return 0, fmt.Errorf("<%s> %s=%s looks like watts; .zwo power values are fractions of FTP (0.85 for 85 %%)", tag, name, strconv.FormatFloat(frac, 'g', -1, 64))
		}
		return 0, fmt.Errorf("<%s> %s must be greater than 0", tag, name)
	}
	if !p.used {
		if p.ftpW == 0 {
			return 0, errors.New("set your FTP in Settings before importing a workout with percentage targets")
		}
		if !inRange(p.ftpW, MinFTP, MaxFTP) {
			return 0, fmt.Errorf("the FTP setting must be between %d and %d W", int(MinFTP), int(MaxFTP))
		}
		p.used = true
	}
	w := math.Round(frac * p.ftpW)
	if w < MinWatts {
		w = MinWatts
	}
	if w > MaxWatts {
		w = MaxWatts
	}
	return w, nil
}

func (p *zwoParser) rampBlock(se *xml.StartElement, name string) (Block, error) {
	tag := se.Name.Local
	a := attrs(se)
	sec, err := parseDuration(a, tag, "Duration", false)
	if err != nil {
		return Block{}, err
	}
	low, err := p.watts(a, tag, "PowerLow")
	if err != nil {
		return Block{}, err
	}
	high, err := p.watts(a, tag, "PowerHigh")
	if err != nil {
		return Block{}, err
	}
	if err := p.dec.Skip(); err != nil {
		return Block{}, fmt.Errorf("the XML could not be read: %w", err)
	}
	return Block{Repeat: 1, Steps: []Step{{
		Name: name, Seconds: sec, Target: TargetWatt, From: low, To: high,
	}}}, nil
}

func (p *zwoParser) steadyBlock(se *xml.StartElement) (Block, error) {
	tag := se.Name.Local
	a := attrs(se)
	sec, err := parseDuration(a, tag, "Duration", false)
	if err != nil {
		return Block{}, err
	}
	power, err := p.watts(a, tag, "Power")
	if err != nil {
		return Block{}, err
	}
	if err := p.dec.Skip(); err != nil {
		return Block{}, fmt.Errorf("the XML could not be read: %w", err)
	}
	return Block{Repeat: 1, Steps: []Step{{
		Name: "Steady", Seconds: sec, Target: TargetWatt, From: power, To: power,
	}}}, nil
}

func (p *zwoParser) intervalsBlock(se *xml.StartElement) (Block, error) {
	tag := se.Name.Local
	a := attrs(se)
	repeat := 1
	if raw, ok := a["repeat"]; ok && raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil {
			return Block{}, fmt.Errorf("<%s> has an invalid Repeat value %q", tag, raw)
		}
		repeat = v
	}
	if repeat < 1 || repeat > MaxRepeat {
		return Block{}, fmt.Errorf("<%s> Repeat must be between 1 and %d", tag, MaxRepeat)
	}
	onSec, err := parseDuration(a, tag, "OnDuration", false)
	if err != nil {
		return Block{}, err
	}
	offSec, err := parseDuration(a, tag, "OffDuration", true)
	if err != nil {
		return Block{}, err
	}
	onPower, err := p.watts(a, tag, "OnPower")
	if err != nil {
		return Block{}, err
	}
	offPower := 0.0
	if offSec > 0 {
		offPower, err = p.watts(a, tag, "OffPower")
		if err != nil {
			return Block{}, err
		}
	}
	if err := p.dec.Skip(); err != nil {
		return Block{}, fmt.Errorf("the XML could not be read: %w", err)
	}
	steps := []Step{{Name: "On", Seconds: onSec, Target: TargetWatt, From: onPower, To: onPower}}
	if offSec > 0 {
		steps = append(steps, Step{Name: "Off", Seconds: offSec, Target: TargetWatt, From: offPower, To: offPower})
	}
	return Block{Repeat: repeat, Steps: steps}, nil
}

// FreeRide is Zwift's "ERG off" block: the trainer simulates a flat road and
// the rider picks the power, so it becomes a grade 0 step.
func (p *zwoParser) freeRideBlock(se *xml.StartElement) (Block, error) {
	tag := se.Name.Local
	a := attrs(se)
	sec, err := parseDuration(a, tag, "Duration", false)
	if err != nil {
		return Block{}, err
	}
	if err := p.dec.Skip(); err != nil {
		return Block{}, fmt.Errorf("the XML could not be read: %w", err)
	}
	return Block{Repeat: 1, Steps: []Step{{
		Name: "Free ride", Seconds: sec, Target: TargetGrade, From: 0, To: 0,
	}}}, nil
}
