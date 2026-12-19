package history

import (
	"math"
	"testing"
	"time"

	"niemandsland/internal/ride"
)

func intPtr(v int) *int { return &v }

func TestWeekUsesRideTimeZone(t *testing.T) {
	// Sunday 23:30 UTC is Monday 00:30 in Berlin.
	started := time.Date(2026, 1, 4, 23, 30, 0, 0, time.UTC)
	now := time.Date(2026, 1, 12, 12, 0, 0, 0, time.UTC)
	withZone := ride.Summary{ID: "a", StartedAt: started, TimeZone: "Europe/Berlin", TimerMS: 60000}
	withoutZone := ride.Summary{ID: "b", StartedAt: started, TimerMS: 60000}

	rep := Build([]ride.Summary{withZone}, now, time.UTC)
	found := false
	for _, w := range rep.Weeks {
		if w.Key == "2026-01-05" && w.Rides == 1 {
			found = true
		}
		if w.Key == "2025-12-29" && w.Rides == 1 {
			t.Errorf("Berlin ride landed in the UTC week %s", w.Key)
		}
	}
	if !found {
		t.Errorf("Berlin ride not in the week of 5 Jan: %+v", rep.Weeks)
	}

	rep = Build([]ride.Summary{withoutZone}, now, time.UTC)
	found = false
	for _, w := range rep.Weeks {
		if w.Key == "2025-12-29" && w.Rides == 1 {
			found = true
		}
	}
	if !found {
		t.Errorf("old summary without zone did not use the fallback: %+v", rep.Weeks)
	}
}

func TestEmptyWeeksAndAverages(t *testing.T) {
	now := time.Date(2026, 1, 19, 12, 0, 0, 0, time.UTC) // Monday
	jan5 := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	jan19 := time.Date(2026, 1, 19, 10, 0, 0, 0, time.UTC)
	s := []ride.Summary{
		{ID: "1", StartedAt: jan5, TimerMS: 3600000, Distance: 30000, Ascent: 400, AvgPower: intPtr(200), AvgHR: intPtr(140)},
		{ID: "2", StartedAt: jan5.Add(time.Hour), TimerMS: 1800000, Distance: 15000, Ascent: 100, AvgPower: intPtr(180)},
		{ID: "3", StartedAt: jan19, TimerMS: 900000, Distance: 5000, Ascent: 20},
	}
	rep := Build(s, now, time.UTC)
	if rep.Totals.Rides != 3 || rep.Totals.TimeMS != 6300000 || rep.Totals.Distance != 50000 || rep.Totals.Ascent != 520 {
		t.Errorf("totals = %+v", rep.Totals)
	}
	if len(rep.Weeks) != 3 {
		t.Fatalf("weeks = %d, want 3 (5, 12, 19 Jan): %+v", len(rep.Weeks), rep.Weeks)
	}
	if rep.Weeks[0].Key != "2026-01-05" || rep.Weeks[1].Key != "2026-01-12" || rep.Weeks[2].Key != "2026-01-19" {
		t.Fatalf("week keys = %+v", rep.Weeks)
	}
	if rep.Weeks[1].Rides != 0 || rep.Weeks[1].AvgPower != nil || rep.Weeks[1].AvgHR != nil {
		t.Errorf("empty week = %+v", rep.Weeks[1])
	}
	if rep.Weeks[0].AvgPower == nil || math.Abs(*rep.Weeks[0].AvgPower-190) > 0.01 {
		t.Errorf("week 0 avg power = %v, want 190", rep.Weeks[0].AvgPower)
	}
	if rep.Weeks[0].AvgHR == nil || *rep.Weeks[0].AvgHR != 140 {
		t.Errorf("week 0 avg HR = %v, want 140 (missing HR omitted)", rep.Weeks[0].AvgHR)
	}
	if rep.Weeks[2].AvgPower != nil || rep.Weeks[2].AvgHR != nil {
		t.Errorf("ride without sensors produced averages: %+v", rep.Weeks[2])
	}
	// Recent is the tail, capped at 12 weeks.
	if len(rep.Recent) != 3 {
		t.Errorf("recent = %d, want 3", len(rep.Recent))
	}
}

func TestRecentCapsAtTwelveWeeks(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	s := []ride.Summary{{ID: "1", StartedAt: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}}
	rep := Build(s, now, time.UTC)
	if len(rep.Weeks) < 12 {
		t.Fatalf("weeks = %d", len(rep.Weeks))
	}
	if len(rep.Recent) != 12 {
		t.Errorf("recent = %d, want 12", len(rep.Recent))
	}
	if rep.Recent[len(rep.Recent)-1].Key != "2026-12-14" {
		t.Errorf("recent ends at %s, want the current week", rep.Recent[len(rep.Recent)-1].Key)
	}
}

func TestTSSTotalsAndWeekly(t *testing.T) {
	now := time.Date(2026, 1, 19, 12, 0, 0, 0, time.UTC)
	jan5 := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	jan19 := time.Date(2026, 1, 19, 10, 0, 0, 0, time.UTC)
	s := []ride.Summary{
		{ID: "1", StartedAt: jan5, Load: &ride.Load{TSS: 60}},
		{ID: "2", StartedAt: jan5.Add(time.Hour), Load: &ride.Load{TSS: 40}},
		{ID: "3", StartedAt: jan19},
	}
	rep := Build(s, now, time.UTC)
	if rep.Totals.TSS == nil || math.Abs(*rep.Totals.TSS-100) > 1e-9 {
		t.Fatalf("total TSS = %v, want 100", rep.Totals.TSS)
	}
	// Weeks: 5 Jan (100), 12 Jan (0, no load), 19 Jan (no load).
	if rep.Weeks[0].TSS == nil || math.Abs(*rep.Weeks[0].TSS-100) > 1e-9 {
		t.Errorf("week 0 TSS = %v, want 100", rep.Weeks[0].TSS)
	}
	if rep.Weeks[1].TSS != nil {
		t.Errorf("empty week TSS = %v, want nil", *rep.Weeks[1].TSS)
	}
	if rep.Weeks[2].TSS != nil {
		t.Errorf("ride without load gave week TSS = %v, want nil", *rep.Weeks[2].TSS)
	}

	// No ride with load: both total and weekly stay nil.
	plain := Build([]ride.Summary{{ID: "4", StartedAt: jan5}}, now, time.UTC)
	if plain.Totals.TSS != nil || plain.Weeks[0].TSS != nil {
		t.Errorf("no load: total=%v week=%v, want nil", plain.Totals.TSS, plain.Weeks[0].TSS)
	}
}
