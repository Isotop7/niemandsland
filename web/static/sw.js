/*
 * Service worker: cache the app shell so an installed PWA shows a helpful
 * offline page instead of a browser error when the Go server is unreachable.
 * The server stays required for BLE, route planning and ride recording;
 * this only covers the static shell and a graceful offline message.
 */
'use strict';

const CACHE = 'niemandsland-shell-v1';
const OFFLINE_URL = '/offline';

// Static assets that make up the app shell. These are cached on install and
// served cache-first: they change only when the binary is rebuilt.
const SHELL_ASSETS = [
  '/offline',
  '/static/css/app.css',
  '/static/css/cockpit.css',
  '/static/css/desk.css',
  '/static/vendor/bulma.min.css',
  '/static/vendor/leaflet/leaflet.css',
  '/static/vendor/htmx.min.js',
  '/static/vendor/leaflet/leaflet.js',
  '/static/js/units.js',
  '/static/js/ftms.js',
  '/static/js/click.js',
  '/static/js/blelog.js',
  '/static/js/sim.js',
  '/static/js/profiles.js',
  '/static/js/workouts.js',
  '/static/js/looplength.js',
  '/static/js/ble.js',
  '/static/js/ride.js',
  '/static/js/chart.js',
  '/static/js/livechart.js',
  '/static/js/map.js',
  '/static/js/app.js',
  '/static/favicon.svg',
  '/static/icons/icon-180.png',
  '/static/icons/icon-192.png',
  '/static/icons/icon-512.png',
  '/static/icons/icon-512-maskable.png',
  '/manifest.webmanifest',
];

self.addEventListener('install', function (event) {
  event.waitUntil(
    caches.open(CACHE)
      .then(function (cache) { return cache.addAll(SHELL_ASSETS); })
      .then(function () { return self.skipWaiting(); })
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

self.addEventListener('fetch', function (event) {
  const request = event.request;
  const url = new URL(request.url);

  // Only handle same-origin GET requests.
  if (request.method !== 'GET' || url.origin !== self.location.origin) return;

  // Navigations: network-first, fall back to cache, then to the offline page.
  if (request.mode === 'navigate') {
    event.respondWith(
      fetch(request)
        .then(function (response) {
          // Cache successful navigations for offline reuse.
          if (response.ok) {
            const copy = response.clone();
            caches.open(CACHE).then(function (cache) { cache.put(request, copy); });
          }
          return response;
        })
        .catch(function () {
          return caches.match(request).then(function (cached) {
            return cached || caches.match(OFFLINE_URL);
          });
        })
    );
    return;
  }

  // Static assets: cache-first, falling back to network.
  if (url.pathname.startsWith('/static/') || url.pathname === '/manifest.webmanifest') {
    event.respondWith(
      caches.match(request).then(function (cached) {
        return cached || fetch(request).then(function (response) {
          if (response.ok) {
            const copy = response.clone();
            caches.open(CACHE).then(function (cache) { cache.put(request, copy); });
          }
          return response;
        });
      })
    );
    return;
  }

  // Everything else (API calls, tiles, htmx fragments): network only.
  // These need the live server and must not be served stale.
});
