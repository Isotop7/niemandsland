// Package workout holds structured workouts imported from .zwo files and
// the library that stores them on disk.
package workout

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"niemandsland/internal/fsutil"
)

// Limits for a parsed or stored workout. The parser caps the upload size;
// the rest keeps a hand-edited file from exhausting the browser chart or
// the trainer.
const (
	MaxZwoBytes      = 256 << 10
	MaxBlocks        = 200
	MaxExpandedSteps = 1000
	MaxRepeat        = 100
	MaxDurationSec   = 12 * 3600

	MinWatts = 20.0
	MaxWatts = 1000.0
	MinFTP   = 50.0
	MaxFTP   = 1000.0
	MinGrade = -40.0
	MaxGrade = 40.0

	// Target values of a step: an ERG watt target or a simulation grade.
	TargetWatt  = "watt"
	TargetGrade = "grade"
)

// Workout is a structured workout: timed blocks of steps with a target.
// A block repeats as a whole, so an interval pair keeps its on and off
// phases together.
type Workout struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	// FTPW is the FTP the percentages were resolved against; 0 when the
	// file used absolute watts only and no FTP was set.
	FTPW   float64 `json:"ftpW"`
	Blocks []Block `json:"blocks"`
}

// Block is a list of steps repeated Repeat times.
type Block struct {
	Repeat int    `json:"repeat"`
	Steps  []Step `json:"steps"`
}

// Step is one timed target. From and To are equal for a steady step; a ramp
// names its start and end target and the runner interpolates between them.
type Step struct {
	Name    string  `json:"name"`
	Seconds int     `json:"seconds"`
	Target  string  `json:"target"` // "watt" or "grade"
	From    float64 `json:"from"`
	To      float64 `json:"to"`
}

// TotalSec is the length of the workout with repeats counted.
func (w *Workout) TotalSec() int {
	total := 0
	for _, b := range w.Blocks {
		repeat := b.Repeat
		if repeat < 1 {
			repeat = 1
		}
		for _, s := range b.Steps {
			total += repeat * s.Seconds
		}
	}
	return total
}

// StepCount is the number of timed steps after expanding the repeats.
func (w *Workout) StepCount() int {
	n := 0
	for _, b := range w.Blocks {
		repeat := b.Repeat
		if repeat < 1 {
			repeat = 1
		}
		n += repeat * len(b.Steps)
	}
	return n
}

// ClientJSON renders the workout compactly for the browser, which rebuilds
// its segment list with workouts.js.
func (w *Workout) ClientJSON() string {
	data, err := json.Marshal(w)
	if err != nil {
		return "{}"
	}
	return string(data)
}

// Validate checks a workout before it is stored or after it is loaded. The
// parser already applies these rules; this keeps a hand-edited file from
// reaching the trainer with impossible values.
func (w *Workout) Validate() error {
	if _, err := fsutil.CleanName(w.Name); err != nil {
		return fmt.Errorf("workout name: %w", err)
	}
	return w.validateBody()
}

// validateBody checks everything but the workout name, which the upload
// handler may fill in from the file name when the .zwo carries none.
func (w *Workout) validateBody() error {
	if w.FTPW != 0 && !inRange(w.FTPW, MinFTP, MaxFTP) {
		return fmt.Errorf("FTP is outside %d to %d W", int(MinFTP), int(MaxFTP))
	}
	if len(w.Blocks) == 0 {
		return fmt.Errorf("the workout has no steps")
	}
	if len(w.Blocks) > MaxBlocks {
		return fmt.Errorf("the workout has %d blocks, the limit is %d", len(w.Blocks), MaxBlocks)
	}
	total, steps := 0, 0
	for bi, b := range w.Blocks {
		where := fmt.Sprintf("block %d", bi+1)
		if b.Repeat < 1 || b.Repeat > MaxRepeat {
			return fmt.Errorf("%s: repeat must be between 1 and %d", where, MaxRepeat)
		}
		if len(b.Steps) == 0 {
			return fmt.Errorf("%s: no steps", where)
		}
		for si, s := range b.Steps {
			at := fmt.Sprintf("%s step %d", where, si+1)
			if err := validateName(s.Name, at+" name"); err != nil {
				return err
			}
			if s.Seconds < 1 || s.Seconds > MaxDurationSec {
				return fmt.Errorf("%s: duration out of range", at)
			}
			switch s.Target {
			case TargetWatt:
				if !inRange(s.From, MinWatts, MaxWatts) || !inRange(s.To, MinWatts, MaxWatts) {
					return fmt.Errorf("%s: watt target is outside %d to %d W", at, int(MinWatts), int(MaxWatts))
				}
			case TargetGrade:
				if !inRange(s.From, MinGrade, MaxGrade) || !inRange(s.To, MinGrade, MaxGrade) {
					return fmt.Errorf("%s: grade target is outside %d to %d %%", at, int(MinGrade), int(MaxGrade))
				}
			default:
				return fmt.Errorf("%s: unknown target %q", at, s.Target)
			}
			total += b.Repeat * s.Seconds
			steps += b.Repeat
		}
	}
	if steps > MaxExpandedSteps {
		return fmt.Errorf("the workout has %d steps, the limit is %d", steps, MaxExpandedSteps)
	}
	if total > MaxDurationSec {
		return fmt.Errorf("the workout lasts %d h, the limit is %d h", total/3600, MaxDurationSec/3600)
	}
	return nil
}

func validateName(name, what string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%s is missing", what)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s must be plain single-line text", what)
		}
	}
	if utf8.RuneCountInString(name) > fsutil.MaxNameRunes {
		return fmt.Errorf("%s is limited to %d characters", what, fsutil.MaxNameRunes)
	}
	return nil
}

func inRange(v, lo, hi float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi
}
