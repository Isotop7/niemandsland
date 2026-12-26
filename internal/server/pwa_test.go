package server

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"niemandsland/web"
)

var (
	scriptSrcPattern = regexp.MustCompile(`<script[^>]*\bsrc="([^"]+)"`)
	linkHrefPattern  = regexp.MustCompile(`<link\b[^>]*\bhref="([^"]+)"`)
)

func embeddedShellAssets(t *testing.T) (sw []byte, assets []string) {
	t.Helper()
	sw, err := fs.ReadFile(web.FS, serviceWorkerPath)
	if err != nil {
		t.Fatal(err)
	}
	assets, err = shellAssetPaths(sw)
	if err != nil {
		t.Fatal(err)
	}
	return sw, assets
}

// Every URL the worker precaches must exist in the embedded tree. A typo or a
// renamed file would otherwise turn into a 404 that cache.add skips silently.
func TestShellAssetsMatchEmbeddedTree(t *testing.T) {
	_, assets := embeddedShellAssets(t)
	for _, url := range assets {
		name, ok := shellAssetFile(url)
		if !ok {
			t.Errorf("shell asset %q has no embedded file mapping", url)
			continue
		}
		if _, err := fs.Stat(web.FS, name); err != nil {
			t.Errorf("shell asset %q: %v", url, err)
		}
	}
}

// Every script and stylesheet the templates load must be in SHELL_ASSETS.
// serverble.js, demo.js and demo-mock.js went missing this way before.
func TestShellAssetsCoverTemplates(t *testing.T) {
	_, assets := embeddedShellAssets(t)
	listed := make(map[string]bool, len(assets))
	for _, url := range assets {
		listed[url] = true
	}
	templates, err := fs.Glob(web.FS, "templates/*.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	partials, err := fs.Glob(web.FS, "templates/partials/*.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	templates = append(templates, partials...)
	if len(templates) == 0 {
		t.Fatal("no templates found in web.FS")
	}
	seen := 0
	for _, name := range templates {
		data, err := fs.ReadFile(web.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, re := range []*regexp.Regexp{scriptSrcPattern, linkHrefPattern} {
			for _, m := range re.FindAllStringSubmatch(string(data), -1) {
				ref := m[1]
				if !strings.HasPrefix(ref, "/static/") {
					continue
				}
				seen++
				if !listed[ref] {
					t.Errorf("%s loads %s, missing from SHELL_ASSETS in %s", name, ref, serviceWorkerPath)
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("no static references found in the templates")
	}
}

func TestShellCacheHashChangesWithContent(t *testing.T) {
	fsys := fstest.MapFS{
		"static/app.js":  {Data: []byte("one")},
		"static/app.css": {Data: []byte("css")},
	}
	assets := []string{"/static/app.js", "/static/app.css"}
	first, err := shellCacheHash(fsys, assets)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 16 {
		t.Errorf("hash length = %d, want 16 hex characters", len(first))
	}
	again, err := shellCacheHash(fsys, assets)
	if err != nil {
		t.Fatal(err)
	}
	if again != first {
		t.Errorf("hash is not deterministic: %s vs %s", first, again)
	}
	fsys["static/app.js"] = &fstest.MapFile{Data: []byte("two")}
	changed, err := shellCacheHash(fsys, assets)
	if err != nil {
		t.Fatal(err)
	}
	if changed == first {
		t.Error("changing a shell asset must change the cache hash")
	}
	shorter, err := shellCacheHash(fsys, []string{"/static/app.js"})
	if err != nil {
		t.Fatal(err)
	}
	if shorter == changed {
		t.Error("dropping a shell asset must change the cache hash")
	}
	if _, err := shellCacheHash(fsys, []string{"/static/missing.js"}); err == nil {
		t.Error("a missing asset must fail the hash")
	}
	if _, err := shellCacheHash(fsys, []string{"https://example.com/a.js"}); err == nil {
		t.Error("a URL outside the embedded tree must fail the hash")
	}
}

func TestRenderServiceWorkerNeedsOnePlaceholder(t *testing.T) {
	if _, err := renderServiceWorker([]byte("const CACHE = 'fixed';"), "abc"); err == nil {
		t.Error("want an error when the placeholder is missing")
	}
	if _, err := renderServiceWorker([]byte("__SHELL_HASH__ and __SHELL_HASH__"), "abc"); err == nil {
		t.Error("want an error on a duplicate placeholder")
	}
	out, err := renderServiceWorker([]byte("'niemandsland-shell-__SHELL_HASH__'"), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "'niemandsland-shell-abc'" {
		t.Errorf("rendered worker = %q", out)
	}
}

// The served worker carries the hash of the embedded shell assets, so an
// asset change changes the response bytes and the browser installs the new
// worker whose activate handler drops the old cache.
func TestServiceWorkerCarriesAssetHash(t *testing.T) {
	srv, _ := newTestApp(t)
	body := read(t, do(t, srv, http.MethodGet, "/sw.js", nil))
	_, assets := embeddedShellAssets(t)
	hash, err := shellCacheHash(web.FS, assets)
	if err != nil {
		t.Fatal(err)
	}
	want := "const CACHE = 'niemandsland-shell-" + hash + "';"
	if !strings.Contains(body, want) {
		t.Errorf("service worker lacks %q", want)
	}
	if strings.Contains(body, cacheNamePlaceholder) {
		t.Errorf("service worker serves the unreplaced %s placeholder", cacheNamePlaceholder)
	}
}
