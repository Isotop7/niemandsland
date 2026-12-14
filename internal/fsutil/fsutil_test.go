package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteAtomicUnsyncedIsInstalled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	syncDirectory = func(string) error { return errors.New("disk went away") }
	defer func() { syncDirectory = syncDir }()
	err := WriteAtomic(path, []byte("kept"))
	if err == nil {
		t.Fatal("WriteAtomic succeeded with a failing directory sync")
	}
	if !Installed(err) {
		t.Fatalf("Installed(%v) = false, want true", err)
	}
	//nolint:gosec // path is created under t.TempDir.
	if got, readErr := os.ReadFile(path); readErr != nil || string(got) != "kept" {
		t.Fatalf("installed file = %q, %v; want kept", got, readErr)
	}
	if errors.Unwrap(err) == nil {
		t.Errorf("UnsyncedError lost its underlying error")
	}
}

func TestWriteAtomicPreRenameFailureIsNotInstalled(t *testing.T) {
	dir := t.TempDir()
	// A directory at the destination makes the rename fail before install.
	path := filepath.Join(dir, "taken")
	if err := os.Mkdir(path, 0o750); err != nil {
		t.Fatal(err)
	}
	err := WriteAtomic(path, []byte("data"))
	if err == nil {
		t.Fatal("WriteAtomic over a directory succeeded")
	}
	if Installed(err) {
		t.Fatalf("Installed(%v) = true, want false", err)
	}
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

func TestWriteAtomicCreatesAndReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	if err := WriteAtomic(path, []byte("first")); err != nil {
		t.Fatalf("write: %v", err)
	}
	//nolint:gosec // path is created under t.TempDir.
	if got, err := os.ReadFile(path); err != nil || string(got) != "first" {
		t.Fatalf("read back = %q, %v", got, err)
	}
	if err := WriteAtomic(path, []byte("second")); err != nil {
		t.Fatalf("replace: %v", err)
	}
	//nolint:gosec // path is created under t.TempDir.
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

func TestCleanName(t *testing.T) {
	got, err := CleanName("  Morning loop  ")
	if err != nil || got != "Morning loop" {
		t.Errorf("CleanName = %q, %v", got, err)
	}
	for _, bad := range []string{"", "   ", "two\nlines", "tab\there", strings.Repeat("x", MaxNameRunes+1)} {
		if _, err := CleanName(bad); err == nil {
			t.Errorf("CleanName(%q) accepted", bad)
		}
	}
}
