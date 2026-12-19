package ride

import (
	"testing"
)

func TestTargetWSurvivesValidateAndTrace(t *testing.T) {
	r := &Ride{
		Name:    "Workout ride",
		TimerMS: 2000,
		Samples: []Sample{
			{TS: 1765560000000, Dist: 0, Power: intp(150), TargetW: intp(180)},
			{TS: 1765560001000, Dist: 8, Power: intp(180), TargetW: intp(200)},
			{TS: 1765560002000, Dist: 16, Power: intp(200)},
		},
	}
	if err := Validate(r); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	sum, err := Summarize(r, "20260101-120000-abcd")
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if sum.Trace == nil || len(sum.Trace.TargetW) != 3 {
		t.Fatalf("trace targetW = %+v", sum.Trace)
	}
	if sum.Trace.TargetW[0] != 180 || sum.Trace.TargetW[1] != 200 || sum.Trace.TargetW[2] != MissingInt {
		t.Errorf("trace targetW = %v", sum.Trace.TargetW)
	}

	// Out-of-range targets are rejected like the other sample values.
	r.Samples[0].TargetW = intp(6000)
	if err := Validate(r); err == nil {
		t.Error("target power above the limit accepted")
	}
	r.Samples[0].TargetW = intp(-1)
	if err := Validate(r); err == nil {
		t.Error("negative target power accepted")
	}
}

func intp(v int) *int { return &v }
