package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

// cacheNamePlaceholder is replaced in the served sw.js with a hash of the
// shell assets. An installed PWA installs a new worker only when its bytes
// change, and the worker drops every cache whose name differs from CACHE, so
// the asset hash is what invalidates the old shell after an upgrade.
const cacheNamePlaceholder = "__SHELL_HASH__"

// shellAssetPattern matches the single-quoted URL entries of SHELL_ASSETS.
var shellAssetPattern = regexp.MustCompile(`'([^']+)'`)

// shellAssetPaths returns the URLs in the worker's SHELL_ASSETS list, in the
// order sw.js declares them.
func shellAssetPaths(sw []byte) ([]string, error) {
	src := string(sw)
	start := strings.Index(src, "const SHELL_ASSETS = [")
	if start < 0 {
		return nil, errors.New("sw.js: SHELL_ASSETS list not found")
	}
	rest := src[start:]
	end := strings.Index(rest, "];")
	if end < 0 {
		return nil, errors.New("sw.js: SHELL_ASSETS list is not closed")
	}
	var out []string
	for _, m := range shellAssetPattern.FindAllStringSubmatch(rest[:end], -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		return nil, errors.New("sw.js: SHELL_ASSETS list is empty")
	}
	return out, nil
}

// shellAssetFile maps a shell URL to its path inside web.FS.
func shellAssetFile(url string) (string, bool) {
	switch {
	case strings.HasPrefix(url, "/static/"):
		return "static/" + strings.TrimPrefix(url, "/static/"), true
	case url == "/offline":
		return "static/offline.html", true
	case url == "/manifest.webmanifest":
		return "static/manifest.webmanifest", true
	}
	return "", false
}

// shellCacheHash hashes the content of every asset the worker precaches. The
// URL is part of the input, so a renamed or added file changes the hash too.
func shellCacheHash(fsys fs.FS, assets []string) (string, error) {
	h := sha256.New()
	for _, url := range assets {
		name, ok := shellAssetFile(url)
		if !ok {
			return "", fmt.Errorf("shell asset %q has no file in the embedded tree", url)
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return "", fmt.Errorf("shell asset %q: %w", url, err)
		}
		_, _ = h.Write([]byte(url))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// renderServiceWorker inserts the cache hash into the worker source.
func renderServiceWorker(sw []byte, hash string) ([]byte, error) {
	if n := strings.Count(string(sw), cacheNamePlaceholder); n != 1 {
		return nil, fmt.Errorf("sw.js: want exactly one %s placeholder, found %d", cacheNamePlaceholder, n)
	}
	return []byte(strings.Replace(string(sw), cacheNamePlaceholder, hash, 1)), nil
}

// buildServiceWorker reads the embedded worker, hashes its shell assets and
// returns the source the server answers for /sw.js.
func buildServiceWorker(fsys fs.FS) ([]byte, error) {
	sw, err := fs.ReadFile(fsys, serviceWorkerPath)
	if err != nil {
		return nil, fmt.Errorf("read sw.js: %w", err)
	}
	assets, err := shellAssetPaths(sw)
	if err != nil {
		return nil, err
	}
	hash, err := shellCacheHash(fsys, assets)
	if err != nil {
		return nil, err
	}
	return renderServiceWorker(sw, hash)
}
