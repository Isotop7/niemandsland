// Package fsutil holds small helpers shared by the on-disk stores.
package fsutil

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxNameRunes limits a renamed ride or route.
const MaxNameRunes = 100

// CleanName trims a user-entered name and rejects empty, control-character
// or overlong names.
func CleanName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("a name is required")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", errors.New("a name must be plain single-line text")
		}
	}
	if utf8.RuneCountInString(name) > MaxNameRunes {
		return "", fmt.Errorf("a name is limited to %d characters", MaxNameRunes)
	}
	return name, nil
}

// UnsyncedError reports a write whose rename succeeded, so the file is
// visible at its destination, but whose directory sync failed, so durability
// across a crash is uncertain.
type UnsyncedError struct{ Err error }

func (e *UnsyncedError) Error() string { return "file installed but not synced: " + e.Err.Error() }

// Unwrap returns the underlying sync error.
func (e *UnsyncedError) Unwrap() error { return e.Err }

// Installed reports whether err came from a write that installed the file
// before failing. Callers must not roll back such a write.
func Installed(err error) bool {
	var u *UnsyncedError
	return errors.As(err, &u)
}

// syncDirectory is syncDir, replaceable by tests to inject a sync failure.
var syncDirectory = syncDir

var validID = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{4}$`)

// ValidID reports whether id has the shape NewID produces.
func ValidID(id string) bool { return validID.MatchString(id) }

// NewID returns a sortable, unique ID based on t (UTC).
func NewID(t time.Time) string {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail in practice; fall back to the clock.
		return t.UTC().Format("20060102-150405") + "-" + fmt.Sprintf("%04x", t.UnixNano()&0xffff)
	}
	return t.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// WriteAtomic writes data to path via a temporary file and a rename, so a
// crash never leaves a half-written file behind. The file and its directory
// are synced before returning: a rename alone is durable only once the
// directory entry reaches the disk, and the caller may drop its copy of the
// data as soon as this returns. A directory sync failure comes back as
// *UnsyncedError: the file is installed and must not be rolled back
// (see Installed).
func WriteAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("replace %s: %w", path, err)
	}
	if err := syncDirectory(dir); err != nil {
		return &UnsyncedError{Err: err}
	}
	return nil
}

func syncDir(dir string) error {
	//nolint:gosec // dir is the caller's store directory, not request input.
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return fmt.Errorf("sync %s: %w", dir, err)
	}
	return d.Close()
}
