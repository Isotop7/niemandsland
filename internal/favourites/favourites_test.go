package favourites

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(filepath.Join(t.TempDir(), "favourites.json"))
}

func TestLoadMissingFile(t *testing.T) {
	list, err := newTestStore(t).Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("Load = %v, want empty", list)
	}
}

func TestAddAndLoad(t *testing.T) {
	st := newTestStore(t)
	list, existed, err := st.Add(Favourite{Name: "  Home ", Label: "Hauptstraße 1, 69117 Heidelberg", Lat: 49.41, Lon: 8.67})
	if err != nil || existed {
		t.Fatalf("Add = %v, %v, want nil, false", err, existed)
	}
	if len(list) != 1 {
		t.Fatalf("Add returned %d favourites, want 1", len(list))
	}
	if list[0].Name != "Home" || list[0].Label != "Hauptstraße 1, 69117 Heidelberg" {
		t.Fatalf("Add stored %+v", list[0])
	}
	if list[0].ID == "" || list[0].CreatedAt.IsZero() {
		t.Fatalf("Add left ID or CreatedAt empty: %+v", list[0])
	}

	// A second store on the same file sees the same entry.
	again, err := NewStore(st.path).Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(again) != 1 || again[0].ID != list[0].ID || again[0].Lat != 49.41 || again[0].Lon != 8.67 {
		t.Fatalf("Load = %+v, want %+v", again, list)
	}
}

func TestAddSortsByName(t *testing.T) {
	st := newTestStore(t)
	for i, name := range []string{"work", "Home", "Café"} {
		if _, _, err := st.Add(Favourite{Name: name, Label: name, Lat: 49 + float64(i)/100, Lon: 8}); err != nil {
			t.Fatalf("Add %s: %v", name, err)
		}
	}
	list, err := st.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	var names []string
	for _, f := range list {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, ","); got != "Café,Home,work" {
		t.Fatalf("order = %s, want Café,Home,work", got)
	}
}

func TestAddDeduplicatesByCoordinates(t *testing.T) {
	st := newTestStore(t)
	if _, _, err := st.Add(Favourite{Name: "Home", Label: "Hauptstraße 1", Lat: 49.410001, Lon: 8.670001}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	list, existed, err := st.Add(Favourite{Name: "Other name", Label: "Hauptstraße 1", Lat: 49.410002, Lon: 8.670002})
	if err != nil || !existed {
		t.Fatalf("Add = %v, %v, want nil, true", err, existed)
	}
	if len(list) != 1 || list[0].Name != "Home" {
		t.Fatalf("Add kept %+v, want the first entry only", list)
	}
	// A clearly different place is still added.
	if list, _, err = st.Add(Favourite{Name: "Work", Label: "Alte Poststraße 2", Lat: 49.42, Lon: 8.68}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("Add returned %d favourites, want 2", len(list))
	}
}

func TestAddRejectsBadInput(t *testing.T) {
	st := newTestStore(t)
	long := strings.Repeat("ä", MaxNameRunes+1)
	cases := []struct {
		what string
		f    Favourite
	}{
		{"empty name", Favourite{Label: "Somewhere", Lat: 49, Lon: 8}},
		{"name too long", Favourite{Name: long, Label: "Somewhere", Lat: 49, Lon: 8}},
		{"empty label", Favourite{Name: "Home", Lat: 49, Lon: 8}},
		{"label too long", Favourite{Name: "Home", Label: strings.Repeat("x", MaxLabelRunes+1), Lat: 49, Lon: 8}},
		{"latitude out of range", Favourite{Name: "Home", Label: "Somewhere", Lat: 91, Lon: 8}},
		{"longitude out of range", Favourite{Name: "Home", Label: "Somewhere", Lat: 49, Lon: -181}},
	}
	for _, c := range cases {
		if _, _, err := st.Add(c.f); err == nil {
			t.Errorf("Add(%s) = nil, want an error", c.what)
		}
	}
	if list, _ := st.Load(); len(list) != 0 {
		t.Fatalf("rejected favourites were stored: %+v", list)
	}
}

func TestAddStopsAtTheLimit(t *testing.T) {
	st := newTestStore(t)
	for i := 0; i < MaxFavourites; i++ {
		if _, _, err := st.Add(Favourite{Name: "Place", Label: "Somewhere", Lat: float64(i) / 1000, Lon: 8}); err != nil {
			t.Fatalf("Add %d: %v", i, err)
		}
	}
	_, _, err := st.Add(Favourite{Name: "One too many", Label: "Somewhere", Lat: 60, Lon: 8})
	if !errors.Is(err, ErrFull) {
		t.Fatalf("Add = %v, want ErrFull", err)
	}
	if list, _ := st.Load(); len(list) != MaxFavourites {
		t.Fatalf("stored %d favourites, want %d", len(list), MaxFavourites)
	}
}

func TestRemove(t *testing.T) {
	st := newTestStore(t)
	list, _, err := st.Add(Favourite{Name: "Home", Label: "Hauptstraße 1", Lat: 49.41, Lon: 8.67})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	id := list[0].ID
	kept, err := st.Remove(id)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(kept) != 0 {
		t.Fatalf("Remove kept %+v", kept)
	}
	if list, _ := st.Load(); len(list) != 0 {
		t.Fatalf("Remove left %+v on disk", list)
	}
	for _, bad := range []string{"", "../escape", "20251212-100000-BAD1"} {
		if _, err := st.Remove(bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Remove(%q) = %v, want ErrNotFound", bad, err)
		}
	}
	if _, err := st.Remove(id); !errors.Is(err, ErrNotFound) {
		t.Errorf("Remove of a deleted ID = %v, want ErrNotFound", err)
	}
}

func TestLoadCorruptFile(t *testing.T) {
	st := newTestStore(t)
	if err := os.WriteFile(st.path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(); err == nil {
		t.Fatal("Load of a corrupt file = nil, want an error")
	}

	// A hand-edited entry with an ID that is not ours is skipped, so it can
	// never become a path-like ID, and it does not hide the valid entries.
	if err := os.WriteFile(st.path, []byte(`[{"id":"../escape","name":"Evil","label":"x","lat":49,"lon":8},{"id":"20260101-120000-abcd","name":"Home","label":"x","lat":49,"lon":8}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := st.Load()
	if err != nil {
		t.Fatalf("Load with one bad entry = %v", err)
	}
	if len(list) != 1 || list[0].Name != "Home" {
		t.Errorf("Load with one bad entry = %+v, want only Home", list)
	}
	// Add refuses to append to a file it cannot read.
	if err := os.WriteFile(st.path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Add(Favourite{Name: "Home", Label: "Somewhere", Lat: 49, Lon: 8}); err == nil {
		t.Fatal("Add on a corrupt file = nil, want an error")
	}
}
