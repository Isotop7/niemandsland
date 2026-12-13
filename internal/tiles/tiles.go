// Package tiles fetches map tiles from a tile provider and keeps a copy on
// disk, so the browser only talks to this app and tiles seen once are there
// without a network.
package tiles

import (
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

// Client identifies the app to the tile provider, as their policies ask.
const Client = "niemandsland/0.1 (bike trainer controller)"

// Attribution is the credit the tile provider asks for.
const Attribution = "© Stadia Maps, © OpenStreetMap contributors"

// The two themes the map follows. Stadia serves these without a key as
// long as the app is reached on a local address.
const (
	ThemeLight = "light"
	ThemeDark  = "dark"
)

// provider is the tile URL template for each theme.
var provider = map[string]string{
	ThemeLight: "https://tiles.stadiamaps.com/tiles/alidade_smooth/{z}/{x}/{y}.png",
	ThemeDark:  "https://tiles.stadiamaps.com/tiles/alidade_smooth_dark/{z}/{x}/{y}.png",
}

// Handler serves /tiles/{theme}/{z}/{x}/{y}.png from the cache, fetching
// missing tiles from the provider.
type Handler struct {
	dir    string
	client *http.Client
	log    *log.Logger
	// upstream maps a theme to its tile URL template. Tests point it at a
	// local server.
	upstream map[string]string

	mu      sync.Mutex
	locks   map[string]*sync.Mutex
	lastErr time.Time
}

// NewHandler serves tiles below dir.
func NewHandler(dir string, client *http.Client, logger *log.Logger) *Handler {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	upstream := make(map[string]string, len(provider))
	for k, v := range provider {
		upstream[k] = v
	}
	return &Handler{dir: dir, client: client, log: logger, upstream: upstream, locks: map[string]*sync.Mutex{}}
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

// ServeHTTP handles GET /tiles/{theme}/{z}/{x}/{y}.png.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	theme, z, x, y, ok := parsePath(r.URL.Path)
	if !ok {
		http.Error(w, "not a tile", http.StatusNotFound)
		return
	}
	template, ok := h.upstream[theme]
	if !ok {
		http.Error(w, "unknown map theme", http.StatusNotFound)
		return
	}
	body, err := h.tile(template, theme, referer(r), z, x, y)
	if err != nil {
		h.logError(err)
		http.Error(w, "tile not available", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", contentType(body))
	w.Header().Set("Cache-Control", "public, max-age=604800")
	w.Write(body)
}

// parsePath turns /tiles/{theme}/{z}/{x}/{y}.png into numbers, refusing
// anything that cannot be a tile. Nothing here can leave the cache directory.
func parsePath(path string) (theme string, z, x, y int, ok bool) {
	parts := strings.Split(strings.TrimPrefix(path, "/tiles/"), "/")
	if len(parts) != 4 {
		return "", 0, 0, 0, false
	}
	theme = parts[0]
	if theme != ThemeLight && theme != ThemeDark {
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
	return theme, z, x, y, true
}

// referer is the address of this app, which is where the tile is used.
// Providers that serve without a key on a local address look at it.
func referer(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/"
}

func (h *Handler) tile(template, theme, ref string, z, x, y int) ([]byte, error) {
	path := h.path(theme, z, x, y)
	if data, err := os.ReadFile(path); err == nil {
		return data, nil
	}

	// One fetch per tile, even when the map asks twice at once.
	lock := h.lockFor(path)
	lock.Lock()
	defer lock.Unlock()

	if data, err := os.ReadFile(path); err == nil {
		return data, nil
	}
	data, err := h.fetch(template, ref, z, x, y)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create tile directory: %w", err)
	}
	if err := fsutil.WriteAtomic(path, data); err != nil {
		return nil, err
	}
	return data, nil
}

// path is where a tile is cached. The theme is part of the path, so the
// two tile sets never mix.
func (h *Handler) path(theme string, z, x, y int) string {
	return filepath.Join(h.dir, theme, strconv.Itoa(z), strconv.Itoa(x), strconv.Itoa(y)+".png")
}

func (h *Handler) lockFor(path string) *sync.Mutex {
	h.mu.Lock()
	defer h.mu.Unlock()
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

func (h *Handler) fetch(template, ref string, z, x, y int) ([]byte, error) {
	raw, err := tileURL(template, z, x, y)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return nil, fmt.Errorf("tile URL: %w", err)
	}
	req.Header.Set("User-Agent", Client)
	if ref != "" {
		req.Header.Set("Referer", ref)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tile provider answered HTTP %d", resp.StatusCode)
	}
	if kind := resp.Header.Get("Content-Type"); !strings.HasPrefix(kind, "image/") {
		return nil, fmt.Errorf("tile provider answered with %q", kind)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxTileSize {
		return nil, fmt.Errorf("tile is larger than %d bytes", maxTileSize)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("tile is empty")
	}
	return data, nil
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
