package demo

import (
	"math"
	"testing"

	"niemandsland/internal/routes"
)

func TestSampleRoute(t *testing.T) {
	r, err := SampleRoute()
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != SampleID || !routes.ValidID(r.ID) {
		t.Errorf("ID = %q", r.ID)
	}
	if r.Name != SampleName {
		t.Errorf("name = %q", r.Name)
	}
	if math.Abs(r.Length-8000) > 1 {
		t.Errorf("length = %.1f, want 8000", r.Length)
	}
	if r.Ascent < 70 || r.Ascent > 140 {
		t.Errorf("ascent = %.1f, want a climb of roughly 100 m", r.Ascent)
	}
	if r.Descent < 60 || r.MaxGrade <= 0 || r.MinGrade >= 0 {
		t.Errorf("descent = %.1f, grade range %.2f..%.2f", r.Descent, r.MinGrade, r.MaxGrade)
	}
	if len(r.Points) < 100 {
		t.Errorf("points = %d", len(r.Points))
	}
}

func TestEnsureSample(t *testing.T) {
	store, err := routes.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureSample(store); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSample(store); err != nil {
		t.Fatal(err)
	}
	list, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != SampleID {
		t.Fatalf("routes = %+v, want only the sample", list)
	}
}
