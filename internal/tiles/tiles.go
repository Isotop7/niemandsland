// Package tiles fetches map tiles from OpenStreetMap and keeps a copy on
// disk, so the browser only talks to this app and tiles seen once are there
// without a network.
package tiles

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"niemandsland/internal/fsutil"
)

// MaxZoom caps the zoom levels the proxy serves.
const MaxZoom = 19

// maxTileSize is larger than any real tile; anything bigger is not a tile.
const maxTileSize = 8 << 20

// upstreamBackoff is how long a failed provider is left alone. One map view
// asks for dozens of tiles; without it every one of them waits out its own
// timeout when the network is down.
const upstreamBackoff = 10 * time.Second

// maxLocks bounds the per-tile lock map. It is reset when it grows past
// this, which at worst lets one tile be fetched twice.
const maxLocks = 4096

// Client identifies the app to the tile provider, as their policies ask.
const Client = "niemandsland/0.1 (bike trainer controller; +https://github.com/isotop7/niemandsland)"

// SetOSM names the only tile set: the standard OpenStreetMap raster tiles.
// It is part of the tile path and of the cache directory, so a different
// provider later never shares a path with this one.
const SetOSM = "osm"

// provider is the tile URL template of that set. OpenStreetMap serves it
// without a key from any address.
const provider = "https://tile.openstreetmap.org/{z}/{x}/{y}.png"

// Handler serves /tiles/{set}/{z}/{x}/{y}.png from the cache, fetching
// missing tiles from the provider.
type Handler struct {
	dir    string
	client *http.Client
	log    *log.Logger
	// upstream is the tile URL template. Tests point it at a local server.
	upstream string

	mu        sync.Mutex
	locks     map[string]*sync.Mutex
	lastErr   time.Time
	failUntil time.Time
}

// NewHandler serves tiles below dir.
func NewHandler(dir string, client *http.Client, logger *log.Logger) *Handler {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &Handler{dir: dir, client: client, log: logger, upstream: provider, locks: map[string]*sync.Mutex{}}
}

// contentType guesses the image type from the bytes, so a provider that
// answers with JPEG or WebP is served correctly.
func contentType(data []byte) string {
	switch {
	case len(data) > 8 && string(data[1:4]) == "PNG":
		return "image/png"
	case len(data) > 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) > 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	case len(data) > 3 && string(data[0:3]) == "GIF":
		return "image/gif"
	}
	return "application/octet-stream"
}

// ServeHTTP handles GET /tiles/{set}/{z}/{x}/{y}.png.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	set, z, x, y, ok := parsePath(r.URL.Path)
	if !ok {
		http.Error(w, "not a tile", http.StatusNotFound)
		return
	}
	body, err := h.tile(r.Context(), set, referer(r), z, x, y)
	if err != nil {
		h.logError(err)
		http.Error(w, "tile not available", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", contentType(body))
	w.Header().Set("Cache-Control", "public, max-age=604800")
	if _, err := w.Write(body); err != nil { //nolint:gosec // body is an image with a verified image content type.
		h.logError(err)
	}
}

// parsePath turns /tiles/{set}/{z}/{x}/{y}.png into numbers, refusing
// anything that cannot be a tile. Nothing here can leave the cache directory.
func parsePath(path string) (set string, z, x, y int, ok bool) {
	parts := strings.Split(strings.TrimPrefix(path, "/tiles/"), "/")
	if len(parts) != 4 {
		return "", 0, 0, 0, false
	}
	set = parts[0]
	if set != SetOSM {
		return "", 0, 0, 0, false
	}
	yPart, found := strings.CutSuffix(parts[3], ".png")
	if !found {
		return "", 0, 0, 0, false
	}
	z, err1 := strconv.Atoi(parts[1])
	x, err2 := strconv.Atoi(parts[2])
	y, err3 := strconv.Atoi(yPart)
	if err1 != nil || err2 != nil || err3 != nil {
		return "", 0, 0, 0, false
	}
	if z < 0 || z > MaxZoom || x < 0 || y < 0 {
		return "", 0, 0, 0, false
	}
	// At zoom z the map has 2^z tiles per side.
	max := 1 << z
	if x >= max || y >= max {
		return "", 0, 0, 0, false
	}
	return set, z, x, y, true
}

// referer is the address of this app, which is where the tile is used. The
// tile policy asks a proxy to pass it on rather than blank it.
func referer(r *http.Request) string {
	if r.Host == "" {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/"
}

func (h *Handler) tile(ctx context.Context, set, ref string, z, x, y int) ([]byte, error) {
	path := h.path(set, z, x, y)
	if data, err := os.ReadFile(path); err == nil { //nolint:gosec // path comes from the parsed tile cache coordinates.
		return data, nil
	}

	// One fetch per tile, even when the map asks twice at once.
	lock := h.lockFor(path)
	lock.Lock()
	defer lock.Unlock()

	if data, err := os.ReadFile(path); err == nil { //nolint:gosec // path comes from the parsed tile cache coordinates.
		return data, nil
	}
	// A provider that just failed is not asked again for every tile of the
	// same map view; cached tiles above are still served.
	h.mu.Lock()
	cooling := time.Now().Before(h.failUntil)
	h.mu.Unlock()
	if cooling {
		return nil, fmt.Errorf("tile provider is not answering; retrying shortly")
	}
	data, transient, err := h.fetch(ctx, h.upstream, ref, z, x, y)
	if err != nil {
		// Only an unreachable or broken provider is worth backing off from.
		// A 404 or a wrong content type means this one tile is not there,
		// and the next tile may well be.
		if transient && ctx.Err() == nil {
			h.mu.Lock()
			h.failUntil = time.Now().Add(upstreamBackoff)
			h.mu.Unlock()
		}
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create tile directory: %w", err)
	}
	if err := fsutil.WriteAtomic(path, data); err != nil {
		return nil, err
	}
	return data, nil
}

// path is where a tile is cached. The set is part of the path, so changing
// the provider never mixes with the old cache.
func (h *Handler) path(set string, z, x, y int) string {
	return filepath.Join(h.dir, set, strconv.Itoa(z), strconv.Itoa(x), strconv.Itoa(y)+".png")
}

func (h *Handler) lockFor(path string) *sync.Mutex {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.locks) > maxLocks {
		// Panning a map creates a lock per tile and nothing would ever
		// remove it. Resetting can let one tile be fetched twice, which is
		// harmless; an unbounded map is not.
		h.locks = map[string]*sync.Mutex{}
	}
	lock := h.locks[path]
	if lock == nil {
		lock = &sync.Mutex{}
		h.locks[path] = lock
	}
	return lock
}

// tileURL fills in the placeholders of a provider URL template.
func tileURL(template string, z, x, y int) (string, error) {
	if !strings.HasPrefix(template, "https://") {
		return "", fmt.Errorf("tile URL is not HTTPS")
	}
	// A subdomain letter is asked for by some providers; the cache does not
	// care which one answers, so pick one by position.
	raw := strings.ReplaceAll(template, "{s}", string("abc"[(x+y)%3]))
	raw = strings.ReplaceAll(raw, "{r}", "")
	raw = strings.ReplaceAll(raw, "{z}", strconv.Itoa(z))
	raw = strings.ReplaceAll(raw, "{x}", strconv.Itoa(x))
	raw = strings.ReplaceAll(raw, "{y}", strconv.Itoa(y))
	return raw, nil
}

// fetch returns the tile, and whether the failure (if any) suggests the
// provider itself is unreachable rather than this tile being absent.
func (h *Handler) fetch(ctx context.Context, template, ref string, z, x, y int) (data []byte, transient bool, err error) {
	raw, err := tileURL(template, z, x, y)
	if err != nil {
		return nil, false, err
	}
	// A tile the browser abandoned (a pan moves on) must not keep its
	// request open for the whole client timeout.
	//nolint:gosec // The tile URL comes from the fixed HTTPS provider template.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, false, fmt.Errorf("tile URL: %w", err)
	}
	req.Header.Set("User-Agent", Client)
	if ref != "" {
		req.Header.Set("Referer", ref)
	}
	resp, err := h.client.Do(req) //nolint:gosec // Same fixed provider URL as the request above.
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("tile provider answered HTTP %d", resp.StatusCode)
	}
	if kind := resp.Header.Get("Content-Type"); !strings.HasPrefix(kind, "image/") {
		return nil, false, fmt.Errorf("tile provider answered with %q", kind)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxTileSize+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > maxTileSize {
		return nil, false, fmt.Errorf("tile is larger than %d bytes", maxTileSize)
	}
	if len(data) == 0 {
		return nil, false, fmt.Errorf("tile is empty")
	}
	// A provider may answer 200 with a notice image or an error page. Only
	// a known image signature is a tile, so such an answer never reaches
	// the cache or the browser.
	if contentType(data) == "application/octet-stream" {
		return nil, false, fmt.Errorf("tile is not an image")
	}
	return data, false, nil
}

// logError reports a failing provider, at most once a minute: without a
// network the map asks for many tiles at once.
func (h *Handler) logError(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if time.Since(h.lastErr) < time.Minute {
		return
	}
	h.lastErr = time.Now()
	h.log.Printf("map tiles: %v", err)
}
