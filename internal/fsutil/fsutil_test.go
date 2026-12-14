package fsutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteAtomicCreatesAndReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	if err := WriteAtomic(path, []byte("first")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "first" {
		t.Fatalf("read back = %q, %v", got, err)
	}
	if err := WriteAtomic(path, []byte("second")); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "second" {
		t.Fatalf("read back after replace = %q, %v", got, err)
	}
	// The temporary file must not survive the rename.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Errorf("temporary file %q left behind", e.Name())
		}
	}
}

func TestValidID(t *testing.T) {
	for _, id := range []string{"20260101-120000-abcd", "20261231-235959-0000"} {
		if !ValidID(id) {
			t.Errorf("ValidID(%q) = false, want true", id)
		}
	}
	for _, id := range []string{
		"", "../escape", "20260101-120000-abcdx", "20260101-120000-ABCD",
		"2026010-120000-abcd", "20260101_120000-abcd", "20260101-120000-abcd/..",
	} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true, want false", id)
		}
	}
}

func TestNewID(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	id := NewID(at)
	if !ValidID(id) {
		t.Fatalf("NewID(%v) = %q, not a valid ID", at, id)
	}
	if !strings.HasPrefix(id, "20260102-030405-") {
		t.Errorf("NewID(%v) = %q, want the UTC start prefix", at, id)
	}
	// Two IDs for the same second differ in the random suffix.
	if again := NewID(at); again == id {
		t.Errorf("two IDs for %v are identical: %q", at, id)
	}
}
