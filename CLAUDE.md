# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

Tasks are defined in `Taskfile.yml` (go-task is installed); the `go` equivalents are in the README.

```sh
task run                      # go run ./cmd/niemandsland -addr 127.0.0.1:8443 -data data
task run ADDR=0.0.0.0:8443    # run tasks take ADDR and DATA variables
task build                    # go build -o niemandsland ./cmd/niemandsland
task test                     # go test ./...
task test:js                  # node --test web/static/js/{ftms,sim,profiles,map}.test.js
task check                    # gofmt -l . && go vet ./...
task e2e                      # builds, runs on 127.0.0.1:8444 with .e2e-data, drives e2e/e2e.js
task clean                    # removes the binary and .e2e-data
```

Single tests:

```sh
go test ./internal/ride -run TestSummarize
node --test web/static/js/ftms.test.js
```

`task e2e` needs Playwright (`npm i --no-save playwright && npx playwright install chromium`). It plans a route against the public BRouter and Photon instances, so it needs network access. It uses its own port and data directory so it never touches `data/`.

## Architecture

Go 1.22, standard library only, no dependencies. `web/embed.go` embeds templates and static files, so the binary is self-contained.

### Server: HTML plus htmx fragments

`internal/server` renders full pages and htmx fragments; JavaScript is reserved for what the server cannot do (Web Bluetooth, live readouts, ride loop, chart cursor, map).

- Fragment endpoints call `requireHTMX`: without an `HX-Request` header they redirect to `/`.
- Every response goes through `securityHeaders` and `sameOriginOnly`. The CSP is `script-src 'self'` and `app.js` sets `htmx.config.allowEval = false`, so no inline scripts or event handlers. Inline styles are allowed.
- Route planning (`POST /routes`): `resolvePlace` uses the hidden `*_lat`/`*_lon` fields when a suggestion was picked, otherwise geocodes the typed text with Photon; then BRouter, then `geo.BuildProfile`, then `routes.Store.Save`. The response is a route card with a server-rendered SVG chart and the profile as JSON in `data-route`.
- `GET /geocode?field=from|via|to` returns the suggestion list for one field.

### Client: globals loaded in order

`web/templates/layout.gohtml` loads the scripts with `defer` in dependency order: `ftms.js`, `sim.js`, `profiles.js`, `ble.js`, `ride.js`, `chart.js`, `map.js`, `app.js`. They attach globals rather than use modules.

- `ftms.js`, `sim.js`, `profiles.js`, `map.js` are UMD and free of DOM and Bluetooth, which is why they run under `node --test`. Everything protocol-level (UUIDs, packet layouts, control point opcodes) is in `ftms.js`.
- `ble.js` owns GATT connections, reconnection, and the control point write queue: one write at a time, each waiting for the trainer's indication with a 4 s timeout.
- `ride.js` is the ride engine: state machine (`idle`, `running`, `paused`, `saving`), a 250 ms tick, one recorded sample per second, trainer control once per second, autosave to `localStorage` every 10 s.
- `chart.js` moves the ride cursor and the hover circle on the server-rendered SVG; `app.js` wires DOM, htmx events, toasts and the settings dialog, and links the profile's hover to the map's (`Chart.onHover` ↔ `RouteMap.onHover`).

### The route JSON contract

`routes.ClientJSON` and `sim.js` must stay in agreement. The browser gets compact parallel arrays:

```
{id, name, length, step, ascent, descent, n, lat[], lon[], ele[], grade[]}
```

Point `i` is at distance `i * step`; the last point sits exactly at `length`. `SIM.at`, `SIM.segment` and `SIM.climbLeft` index by `dist / step` on this shape. The stored form (`routes.Point`) has no distance field either; `Route.GeoProfile` rebuilds it.

### Gradient control

Grade comes from the profile at the current distance, is clamped to the settings' maximum grade and the trainer's inclination range, eased 60 % of the way per control step, then sent with *Set Indoor Bike Simulation Parameters*. If the trainer answers "not supported", the engine remembers that and maps grade linearly onto *Set Target Resistance Level*. Distance integrates the trainer's reported speed; without a speed reading it is derived from power with `SIM.virtualSpeed`.

### Free-mode profiles

`internal` knows nothing about them; the whole feature is client-side. `profiles.js` holds the preset catalogue and the pure segment maths: `build(preset, params, maxGrade)` clamps the parameters to their slider ranges and the maximum-grade setting, then returns timed segments with a target grade. *Rolling hills* alternates flat and climb blocks until its duration; *staged intervals* place an optional warm-up, the rounds (flat, rising or pyramid grades) and an optional cool-down.

`ride.js` drives the same grade path as the route: `profileSeconds` advances with moving time only while the ride runs in free mode, so a pause freezes the workout and another mode suspends it. The first block ramps up from 0 %, and the workout auto-finishes and saves when the clock reaches the total. Samples carry the profile's target grade, never a synthetic position. `app.js` owns the Free pane: segmented pickers, the knobs, the `localStorage` copy of the last-used values (`niemandsland.freeProfile.v1`) and the SVG strip that shows grade over time with the current block highlighted. The autosave carries the preset, the values and the segment clock so a restored ride continues the workout.

### Rides and storage

`POST /api/rides` receives the whole ride as JSON: `ride.Validate`, `ride.Summarize`, `ride.EncodeFIT`, then `<id>.fit` and `<id>.json` in `data/rides`. A failed save keeps the ride in the browser so the rider can retry.

- IDs come from `fsutil.NewID` (`YYYYMMDD-HHMMSS-xxxx`); every store checks `fsutil.ValidID` before touching a path.
- All writes go through `fsutil.WriteAtomic`.
- Stores skip unreadable files in listings so one bad file cannot hide the rest.
- `internal/fittest` is a FIT reader used only by tests; its CRC is deliberately independent of the encoder's.

### Settings

`data/settings.json` holds rider and bike weight, maximum grade, rolling resistance, estimate power, the BRouter URL and the map tiles (URL template, optional API key, attribution). The page embeds them as JSON in `#boot` (`data-boot`); `app.js` passes the simulation values to `Ride.setSettings` and only the attribution to `RouteMap.configure`, rebuilding the map when the attribution changes. The wind coefficient is derived on the server: `0.0044 * (rider + bike)` kg. The BRouter URL is read per request, so a settings change applies to the next route without a restart.

Map tiles never reach the browser directly: `internal/tiles` fetches `/tiles/{z}/{x}/{y}.png` from the provider in the settings, caches it under `data/tiles/<provider hash>/`, and serves it; the CSP stays `img-src 'self'`. A tile URL must be HTTPS and contain `{z}`, `{x}` and `{y}`; `{key}` is replaced server-side, so the key never reaches the page. The default is CARTO dark, which needs no key. Cached tiles are served when the provider is unreachable.

### Light and dark theme

The cockpit is dark by default and has a light theme for daylight. The colours are tokens in `web/static/css/app.css`: `:root` holds the light values, `:root[data-theme="dark"]` the dark ones, and the `data-theme` attribute on `<html>` picks the set. The header carries a switch next to the settings button; `app.js` flips the attribute, updates the `color-scheme` and `theme-color` metas and stores the choice in the `nl_theme` cookie. The server reads that cookie when it renders the layout, so a page load never flashes the wrong colours. New colours go into the token blocks, never into a rule, so both themes stay in step.

## Testing conventions

- Go tests never reach the network. `internal/geo` tests point `BRouter` and `Photon` structs at an `httptest` server. `internal/server` tests build the app with `Config.PhotonURL` and `Config.HTTPClient` from fakes, and save the fake BRouter URL as the `BRouterURL` setting, because that setting decides where routes are planned.
- The e2e test installs a fake `navigator.bluetooth` with `addInitScript` (simulated FTMS trainer and heart rate strap), then rides, saves, downloads the FIT file and audits layout at four screen sizes.

## Constraints

- HTTPS only: Web Bluetooth needs a secure context. Without `-cert` and `-key`, a self-signed certificate is created in `data/tls` on first start and renewed when it is close to expiry.
- There is no login; the app is meant to stay on localhost.
- The protocol code has been run only against a simulated trainer, not a physical Van Rysel D100.
