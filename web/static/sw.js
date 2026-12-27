/*
 * Service worker: cache the app shell so an installed PWA shows a helpful
 * offline page instead of a browser error when the Go server is unreachable.
 * The server stays required for BLE, route planning and ride recording;
 * this only covers the static shell and a graceful offline message.
 *
 * The browser only re-installs the worker when this file's bytes change, and
 * the activate handler deletes caches whose name does not match CACHE. The
 * server therefore replaces the hash placeholder in the cache name with a
 * hash of the shell assets, so a changed asset byte changes this response and
 * drops the old cache. No hand bump.
 */
'use strict';

const CACHE = 'niemandsland-shell-__SHELL_HASH__';
const OFFLINE_URL = '/offline';

// Static assets that make up the app shell. These are cached on install and
// served cache-first: every template script and stylesheet belongs here, and
// a test keeps the list in step with the templates.
const SHELL_ASSETS = [
  '/offline',
  '/static/css/app.css',
  '/static/css/cockpit.css',
  '/static/css/desk.css',
  '/static/vendor/bulma.min.css',
  '/static/vendor/leaflet/leaflet.css',
  '/static/vendor/htmx.min.js',
  '/static/vendor/leaflet/leaflet.js',
  '/static/vendor/fonts/fira-code-latin-wght-normal.woff2',
  '/static/vendor/fonts/fira-code-latin-ext-wght-normal.woff2',
  '/static/vendor/fonts/fira-sans-latin-400-normal.woff2',
  '/static/vendor/fonts/fira-sans-latin-500-normal.woff2',
  '/static/vendor/fonts/fira-sans-latin-600-normal.woff2',
  '/static/vendor/fonts/fira-sans-latin-700-normal.woff2',
  '/static/vendor/fonts/fira-sans-latin-ext-400-normal.woff2',
  '/static/vendor/fonts/fira-sans-latin-ext-500-normal.woff2',
  '/static/vendor/fonts/fira-sans-latin-ext-600-normal.woff2',
  '/static/vendor/fonts/fira-sans-latin-ext-700-normal.woff2',
  '/static/vendor/fonts/fira-sans-condensed-latin-600-normal.woff2',
  '/static/vendor/fonts/fira-sans-condensed-latin-700-normal.woff2',
  '/static/vendor/fonts/fira-sans-condensed-latin-ext-600-normal.woff2',
  '/static/vendor/fonts/fira-sans-condensed-latin-ext-700-normal.woff2',
  '/static/js/units.js',
  '/static/js/ftms.js',
  '/static/js/click.js',
  '/static/js/blelog.js',
  '/static/js/sim.js',
  '/static/js/profiles.js',
  '/static/js/workouts.js',
  '/static/js/looplength.js',
  '/static/js/serverble.js',
  '/static/js/demo-mock.js',
  '/static/js/demo.js',
  '/static/js/ble.js',
  '/static/js/ride.js',
  '/static/js/sound.js',
  '/static/js/chart.js',
  '/static/js/livechart.js',
  '/static/js/map.js',
  '/static/js/ridefilter.js',
  '/static/js/app.js',
  '/static/js/history.js',
  '/static/js/verify.js',
  '/static/js/verifypage.js',
  '/static/favicon.svg',
  '/static/icons/icon-180.png',
  '/static/icons/icon-192.png',
  '/static/icons/icon-512.png',
  '/static/icons/icon-512-maskable.png',
  '/static/screenshots/desktop.png',
  '/static/screenshots/mobile.png',
  '/manifest.webmanifest',
];

self.addEventListener('install', function (event) {
  event.waitUntil(
    caches.open(CACHE)
      .then(function (cache) {
        // Cache each asset independently. cache.addAll is all-or-nothing:
        // one failed fetch (a 404, a TLS error, a timeout) rejects the entire
        // install, the worker goes redundant, and navigator.serviceWorker.ready
        // never resolves — hanging any caller that awaits it. A partial shell
        // is strictly better than no worker at all.
        return Promise.all(
          SHELL_ASSETS.map(function (url) {
            return cache.add(url).catch(function () { /* skip failed asset */ });
          })
        );
      })
  );
});

self.addEventListener('activate', function (event) {
  event.waitUntil(
    caches.keys()
      .then(function (keys) {
        return Promise.all(
          keys.filter(function (key) { return key !== CACHE; })
            .map(function (key) { return caches.delete(key); })
        );
      })
      .then(function () { return self.clients.claim(); })
  );
});

// Cache a response, waiting for the put to complete before resolving.
// Fire-and-forget cache.put inside respondWith can be killed when the
// worker is terminated, losing the entry. Cache write errors (quota,
// storage pressure) are swallowed — the response must still reach the
// page; a failed cache put must not turn a successful fetch into an
// offline page.
function cachePut(request, response) {
  if (!response.ok) return Promise.resolve(response);
  const copy = response.clone();
  return caches.open(CACHE)
    .then(function (cache) { return cache.put(request, copy); })
    .catch(function () { /* cache write failed — serve the response anyway */ })
    .then(function () { return response; });
}

self.addEventListener('fetch', function (event) {
  const request = event.request;
  const url = new URL(request.url);

  // Only handle same-origin GET requests.
  if (request.method !== 'GET' || url.origin !== self.location.origin) return;

  // Navigations: network-first, fall back to cache, then to the offline page.
  // Only the app shell root is cached — dynamic pages (/history, /rides/{id},
  // /verify) carry user data and must never be served stale.
  if (request.mode === 'navigate') {
    event.respondWith(
      fetch(request)
        .then(function (response) {
          if (url.pathname === '/') return cachePut(request, response);
          return response;
        })
        .catch(function () {
          // caches.match can itself reject (storage error). Chain a final
          // .catch so the inline Response is always the last resort.
          return caches.match(request)
            .then(function (cached) {
              return cached || caches.match(OFFLINE_URL);
            })
            .catch(function () { return undefined; })
            .then(function (response) {
              // Cache eviction under storage pressure can leave no offline
              // page. Fall back to a minimal inline response rather than
              // respondWith(undefined), which causes a network error.
              return response || new Response(
                '<!DOCTYPE html><title>Offline</title><p>Server unreachable.</p>',
                { headers: { 'Content-Type': 'text/html; charset=utf-8' } }
              );
            });
        })
    );
    return;
  }

  // Static assets: cache-first, falling back to network.
  if (url.pathname.startsWith('/static/') || url.pathname === '/manifest.webmanifest') {
    event.respondWith(
      caches.match(request)
        .catch(function () { return undefined; })
        .then(function (cached) {
          return cached || fetch(request).then(function (response) {
            return cachePut(request, response);
          });
        })
    );
    return;
  }

  // Everything else (API calls, tiles, htmx fragments): network only.
  // These need the live server and must not be served stale.
});
