---
title: Development
---

# Development

[Back to index](index.md)

## Files on disk

```
data/
  settings.json          rider, bike, limits, FTP, BRouter address
  favourites.json        saved places: name, address, coordinates
  tls/cert.pem           self-signed certificate (created on first start)
  tls/key.pem            its private key, readable by the owner only
  tiles/osm             cached OpenStreetMap tiles
  routes/<id>.json       saved routes with their profile
  routes/<id>.summary.json  small sidecar for the saved-routes list
  rides/<id>.json        ride summary (includes timeZone)
  rides/<id>.fit         FIT file
  rides/<id>.trace.json  compact per-sample trace sidecar
  workouts/<id>.json     saved workout library entry
```

A ride sample in the posted JSON may carry `rr`, an array of heart rate RR intervals in milliseconds (200 to 3000 ms, at most 16 per sample). Older rides without it stay readable; the field is validated and kept in the upload only, not written to the summary, trace or FIT file.

A workout sample may also carry `targetW`, the prescribed watt target of the current workout step. It is stored in the trace sidecar and shown as a dashed companion line on the saved-ride chart's power lane. The Garmin FIT SDK defines no native target-power field on activity `record` messages, so the FIT file does not preserve targets; the trace sidecar is the preservation format. Rides saved before the sidecar existed are rebuilt from the FIT file on demand and therefore have no target series.

Certificate about to expire replaced on next start.

## Project layout

```
cmd/niemandsland/    entry point
internal/fit/        FIT file encoder
internal/geo/        profile builder, BRouter and Photon clients
internal/routes/     route model and store
internal/ride/       ride model, summary, FIT export, store
internal/settings/   settings model and store
internal/favourites/ saved places and store
internal/chart/      geometry of the elevation chart, full, mini and history charts
internal/climbs/     climb detection from a route profile
internal/history/    weekly aggregation of ride summaries
internal/suggest/    loop search, intensity labels, candidate ranking
internal/tlscert/    self-signed certificate
internal/tiles/      map tile proxy and disk cache
internal/server/     HTTP handlers, templates, middleware
web/                 templates, CSS, JavaScript, vendored assets
                     (map.js holds the map and its zoom steps)
e2e/                 browser test with simulated Bluetooth devices
Taskfile.yml         task run, build, test, check, e2e, hooks, clean
```

Server render HTML, htmx swap fragments (routes, suggestions, rides, settings, favourites). JavaScript only for what server cannot do: Web Bluetooth, live readouts, ride loop, chart cursor, map.

## Tests

```sh
npm ci          # ESLint and Playwright development tools
task test       # go test ./...
task test:js    # node --test web/static/js/*.test.js
task lint       # golangci-lint and ESLint
task vuln       # govulncheck
task check      # gofmt, vet, lint and vulnerability scan
```

Go tests cover FIT encoder (including round trip through small reader), profile builder, both upstream clients against fake servers, stores, certificate, every HTTP handler. JavaScript tests cover FTMS packet parser, control point commands, simulation helpers, map zoom maths; need Node 22 or newer, not required to run app.

`task lint` runs golangci-lint (including staticcheck, errcheck, errorlint, noctx and gosec) and ESLint. `task vuln` runs govulncheck. Tool versions are pinned in `tools.env`; the Docker build and CI use the same Go version as `go.mod`.

Browser test drive real app in Chromium with simulated FTMS trainer and heart rate strap. Plan route against public services, ride, save, download FIT file, check map, time estimate, layout, touch targets, icon placement at four screen sizes. Needs the Playwright development dependency:

```sh
npx playwright install chromium
task e2e
```

`task e2e` start app on port 8444 with own data directory, run `e2e/e2e.js`, stop app again. Screenshots go to `e2e/screenshots`.

`task screenshots` captures the README images into `docs/screenshots`: dark and light themes, planning and riding, desktop and phone, plus the diagonal dark/light hero. It uses a clean data directory seeded from `e2e/fixtures/readme-route.json`, never `data/`, and needs network for map tiles.
