package efforts

import (
	"math"
	"testing"
	"time"

	"niemandsland/internal/ride"
)

func intPtr(v int) *int { return &v }

func at(sec int) time.Time { return time.Date(2026, 1, 12, 10, 0, sec, 0, time.UTC) }

func TestBuildPicksFastestAndStrongest(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "a", RouteID: "r1", StartedAt: at(0), TimerMS: 300000, Distance: 1000, AvgPower: intPtr(200)},
		{ID: "b", RouteID: "r1", StartedAt: at(10), TimerMS: 240000, Distance: 1000, AvgPower: intPtr(180)},
		{ID: "c", RouteID: "r1", StartedAt: at(20), TimerMS: 280000, Distance: 1000, AvgPower: intPtr(260)},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest == nil || best.Fastest.RideID != "b" {
		t.Errorf("fastest = %+v, want ride b", best.Fastest)
	}
	if best.Power == nil || best.Power.RideID != "c" {
		t.Errorf("strongest = %+v, want ride c", best.Power)
	}
	if best.Rides != 3 {
		t.Errorf("rides = %d, want 3", best.Rides)
	}
}

func TestBuildSkipsRidesWithoutRoute(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "a", StartedAt: at(0), TimerMS: 120000, Distance: 1000, AvgPower: intPtr(300)},
	}
	best := Build(summaries, routes)
	if len(best) != 1 {
		t.Fatalf("best = %+v, want only route r1", best)
	}
	got := best["r1"]
	if !got.Known {
		t.Errorf("r1 = %+v, want Known", got)
	}
	if got.Fastest != nil || got.Power != nil || got.Rides != 0 {
		t.Errorf("r1 = %+v, want no ride counted", got)
	}
}

func TestBuildSkipsMalformedSummaries(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "", RouteID: "r1", StartedAt: at(0), TimerMS: 120000, Distance: 1000},
		{ID: "b", RouteID: "r1", StartedAt: time.Time{}, TimerMS: 120000, Distance: 1000},
		{ID: "c", RouteID: "r1", StartedAt: at(0), TimerMS: 0, Distance: 1000},
		{ID: "d", RouteID: "r1", StartedAt: at(0), TimerMS: 120000, Distance: math.NaN()},
		{ID: "e", RouteID: "r1", StartedAt: at(0), TimerMS: 120000, Distance: -1},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest != nil || best.Power != nil {
		t.Errorf("best = %+v, want no record", best)
	}
	if best.Rides != 0 {
		t.Errorf("rides = %d, want 0 malformed summaries counted", best.Rides)
	}
}

func TestBuildCountsOnlyFinishedRides(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "a", RouteID: "r1", StartedAt: at(0), TimerMS: 120000, Distance: 400, AvgPower: intPtr(300)},
		{ID: "b", RouteID: "r1", StartedAt: at(10), TimerMS: 240000, Distance: 1000, AvgPower: intPtr(200)},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest == nil || best.Fastest.RideID != "b" {
		t.Errorf("fastest = %+v, want ride b", best.Fastest)
	}
	if best.Power == nil || best.Power.RideID != "b" {
		t.Errorf("strongest = %+v, want ride b", best.Power)
	}
	if best.Rides != 2 {
		t.Errorf("rides = %d, want 2", best.Rides)
	}
}

func TestBuildTiesKeepTheFirstRecord(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "late", RouteID: "r1", StartedAt: at(30), TimerMS: 240000, Distance: 1000, AvgPower: intPtr(250)},
		{ID: "early", RouteID: "r1", StartedAt: at(10), TimerMS: 240000, Distance: 1000, AvgPower: intPtr(250)},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest == nil || best.Fastest.RideID != "early" {
		t.Errorf("fastest = %+v, want the earlier ride", best.Fastest)
	}
	if best.Power == nil || best.Power.RideID != "early" {
		t.Errorf("strongest = %+v, want the earlier ride", best.Power)
	}
}

func TestBuildTiesWithTheSameStartBreakOnRideID(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "b", RouteID: "r1", StartedAt: at(0), TimerMS: 240000, Distance: 1000},
		{ID: "a", RouteID: "r1", StartedAt: at(0), TimerMS: 240000, Distance: 1000},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest == nil || best.Fastest.RideID != "a" {
		t.Errorf("fastest = %+v, want ride a", best.Fastest)
	}
}

func TestBuildKeepsARideWithoutPower(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "a", RouteID: "r1", StartedAt: at(0), TimerMS: 240000, Distance: 1000},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest == nil || best.Fastest.RideID != "a" {
		t.Errorf("fastest = %+v, want ride a", best.Fastest)
	}
	if best.Power != nil {
		t.Errorf("strongest = %+v, want none", best.Power)
	}
}

func TestBuildExcludesReferenceSourceRides(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "a", RouteID: "r1", StartedAt: at(0), TimerMS: 240000, Distance: 1000, AvgPower: intPtr(250), Source: "reference"},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest != nil || best.Power != nil {
		t.Errorf("best = %+v, want no record", best)
	}
	if best.Rides != 0 {
		t.Errorf("rides = %d, want 0", best.Rides)
	}
}

func TestBuildKeepsTrainerSourceRides(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "a", RouteID: "r1", StartedAt: at(0), TimerMS: 240000, Distance: 1000, AvgPower: intPtr(250), Source: "trainer"},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest == nil || best.Fastest.RideID != "a" {
		t.Errorf("fastest = %+v, want ride a", best.Fastest)
	}
	if best.Power == nil || best.Power.RideID != "a" {
		t.Errorf("strongest = %+v, want ride a", best.Power)
	}
	if best.Rides != 1 {
		t.Errorf("rides = %d, want 1", best.Rides)
	}
}

func TestBuildExcludesLegacyReferenceSuffix(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "a", Name: "Loop (reference power 140 W)", RouteID: "r1", StartedAt: at(0), TimerMS: 240000, Distance: 1000, AvgPower: intPtr(250)},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest != nil || best.Power != nil {
		t.Errorf("best = %+v, want no record", best)
	}
	if best.Rides != 0 {
		t.Errorf("rides = %d, want 0", best.Rides)
	}
}

func TestBuildKeepsOtherLegacyReferenceNames(t *testing.T) {
	names := []string{
		"Loop (reference power fast)",
		"Loop reference power 140 W",
		"Loop (reference power 140 W) extra",
		"Loop (reference power 140.5 W)",
		"Loop (reference power  140 W)",
		"Loop (reference power -140 W)",
		"Loop [reference power 140 W]",
	}
	routes := []Route{{ID: "r1", Length: 1000}}
	for i, name := range names {
		summaries := []ride.Summary{
			{ID: "a", Name: name, RouteID: "r1", StartedAt: at(0), TimerMS: 240000, Distance: 1000, AvgPower: intPtr(250)},
		}
		best := Build(summaries, routes)["r1"]
		if best.Fastest == nil || best.Fastest.RideID != "a" {
			t.Errorf("name %d (%q): fastest = %+v, want ride a", i, name, best.Fastest)
		}
		if best.Power == nil || best.Power.RideID != "a" {
			t.Errorf("name %d (%q): strongest = %+v, want ride a", i, name, best.Power)
		}
		if best.Rides != 1 {
			t.Errorf("name %d (%q): rides = %d, want 1", i, name, best.Rides)
		}
	}
}

func TestBuildExplicitTrainerSourceOverridesLegacySuffix(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "a", Name: "Loop (reference power 140 W)", RouteID: "r1", StartedAt: at(0), TimerMS: 240000, Distance: 1000, AvgPower: intPtr(250), Source: "trainer"},
	}
	best := Build(summaries, routes)["r1"]
	if best.Fastest == nil || best.Fastest.RideID != "a" {
		t.Errorf("fastest = %+v, want ride a", best.Fastest)
	}
	if best.Power == nil || best.Power.RideID != "a" {
		t.Errorf("strongest = %+v, want ride a", best.Power)
	}
	if best.Rides != 1 {
		t.Errorf("rides = %d, want 1", best.Rides)
	}
}

func TestBuildSkipsUnknownRoutes(t *testing.T) {
	routes := []Route{{ID: "r1", Length: 1000}}
	summaries := []ride.Summary{
		{ID: "a", RouteID: "gone", StartedAt: at(0), TimerMS: 240000, Distance: 5000, AvgPower: intPtr(300)},
	}
	best := Build(summaries, routes)
	if _, ok := best["gone"]; ok {
		t.Fatalf("best[gone] = %+v, want unknown route skipped", best["gone"])
	}
	got := best["r1"]
	if !got.Known || got.Fastest != nil || got.Power != nil || got.Rides != 0 {
		t.Errorf("r1 = %+v, want known route without rides", got)
	}
}

func TestBuildExcludesStoredReferenceRideAfterRename(t *testing.T) {
	st, err := ride.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 12, 9, 0, 0, 0, time.UTC).UnixMilli()
	power := 250
	r := &ride.Ride{
		ID:       "20260112-090000-aaaa",
		Name:     "Loop (reference power 140 W)",
		RouteID:  "r1",
		Source:   "reference",
		TimerMS:  60000,
		Samples:  []ride.Sample{{TS: base, Dist: 0, Power: &power}, {TS: base + 60000, Dist: 1000, Power: &power}},
		Events:   nil,
		TimeZone: "UTC",
	}
	sum, err := st.Save(r)
	if err != nil {
		t.Fatal(err)
	}
	// The legacy suffix that used to mark the ride is gone after the rename;
	// the stored source is what keeps it out of the records.
	if _, err := st.Rename(sum.ID, "Sunday spin"); err != nil {
		t.Fatal(err)
	}
	summaries, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	best := Build(summaries, []Route{{ID: "r1", Length: 1000}})["r1"]
	if best.Fastest != nil || best.Power != nil {
		t.Errorf("best = %+v, want no record", best)
	}
	if best.Rides != 0 {
		t.Errorf("rides = %d, want 0", best.Rides)
	}
}
