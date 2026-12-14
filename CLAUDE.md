# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

Tasks are defined in `Taskfile.yml` (go-task is installed); the `go` equivalents are in the README.

```sh
task run                      # go run ./cmd/niemandsland --addr 127.0.0.1:8443 --data data
task run ADDR=0.0.0.0:8443    # run tasks take ADDR and DATA variables
task build                    # go build -o niemandsland ./cmd/niemandsland
task test                     # go test ./...
task test:js                  # node --test web/static/js/*.test.js
task lint                     # golangci-lint and ESLint
task vuln                     # govulncheck
task check                    # gofmt, go vet, lint and vulnerability scan
task e2e                      # builds, runs on 127.0.0.1:8444 with .e2e-data, drives e2e/e2e.js
task clean                    # removes the binary and .e2e-data
```

Single tests:

```sh
go test ./internal/ride -run TestSummarize
node --test web/static/js/ftms.test.js
```

`task e2e` needs the dev dependencies (`npm ci`) and Chromium (`npx playwright install chromium`). It plans a route against the public BRouter and Photon instances, so it needs network access. It uses its own port and data directory so it never touches `data/`.

## Architecture

Go 1.27.5, standard library only, no runtime dependencies. JavaScript development tools (ESLint and Playwright) are dev dependencies in `package.json`; Go analysis tools are pinned in `tools.env` and run with `go run`, so they never enter `go.mod`. `web/embed.go` embeds templates and static files, so the binary is self-contained.

### Server: HTML plus htmx fragments

`internal/server` renders full pages and htmx fragments; JavaScript is reserved for what the server cannot do (Web Bluetooth, live readouts, ride loop, chart cursor, map).

- Fragment endpoints call `requireHTMX`: without an `HX-Request` header they redirect to `/`.
- Every response goes through `securityHeaders` and `sameOriginOnly`. The CSP is `script-src 'self'` and `app.js` sets `htmx.config.allowEval = false`, so no inline scripts or event handlers. Inline styles are allowed.
- Route planning (`POST /routes`): `resolvePlace` uses the hidden `*_lat`/`*_lon` fields when a suggestion was picked, otherwise geocodes the typed text with Photon; then BRouter, then `geo.BuildProfile`, then `routes.Store.Save`. The response is a route card with a server-rendered SVG chart and the profile as JSON in `data-route`. `Save` also writes a small `<id>.summary.json`, which `List` reads so a page load does not parse every route's points; routes without one fall back to the full file.
- `GET /geocode?field=from|via|to` returns the suggestion list for one field.
- Favourite places: `GET /favourites?field=…`, `POST /favourites` and `DELETE /favourites/{id}?field=…` render the dropdown of one field (`favourites_list` in `partials/favourites.gohtml`). The save reuses `resolvePlace`, so picked coordinates are stored as they are and typed text is geocoded; the name comes from `fav_name` or `shortLabel`. A successful save answers with an `HX-Trigger: {"fav-saved":{field,name,existed}}` header, which fills the star. `internal/favourites` keeps the list in `data/favourites.json` (one file like the settings, mutex over load-modify-save, `fsutil.WriteAtomic`); it holds at most 50 places, sorted by name, and stores a place only once per coordinates rounded to five decimals.
- Loop suggestions: `POST /suggestions` resolves only From, generates loops through `internal/suggest`, and renders candidate cards. `POST /suggestions/{token}/pick/{index}` saves the chosen route and returns the normal route card. Candidate sets live in an in-memory `suggest.Store` (30 min, 20 sets), so a restart expires them.

### Client: globals loaded in order

`web/templates/layout.gohtml` loads the scripts with `defer` in dependency order: `ftms.js`, `blelog.js`, `sim.js`, `profiles.js`, `ble.js`, `ride.js`, `chart.js`, `livechart.js`, `map.js`, `app.js`. They attach globals rather than use modules.

- `ftms.js`, `blelog.js`, `sim.js`, `profiles.js`, `map.js` are UMD and free of DOM and Bluetooth, which is why they run under `node --test`. Everything protocol-level (UUIDs, packet layouts, control point opcodes) is in `ftms.js`.
- `ble.js` owns GATT connections, reconnection, and the control point write queue: one write at a time, each waiting for the trainer's indication with a 4 s timeout. A timeout is a failure (`no response`), not a silent success, so the ride can report a trainer that stopped answering. Reconnection backs off 2, 4, 8, 16 s and then keeps trying every 30 s with the granted device, so a trainer that wakes late needs no chooser. Disconnect queues the reset and keeps the link usable until it is answered. Every interesting event also goes through its `trace()` helper into `BLELog`; the helper returns after one boolean test while logging is off.
- `blelog.js` is the optional debug capture behind the *Bluetooth data* panel: two capped rings (60 000 notifications, 10 000 events), flat pre-formatted entries, enable state in `localStorage` (`niemandsland.bleDebug`). `ble.js` logs every notification with its raw hex, both directions of the control point with latency and timeouts, connect-time reads, reconnects and every error `optional()` would otherwise swallow. `app.js` repaints the log at most four times a second while the panel is open and offers Copy, Download and Clear. While recording, `body[data-ble-log="on"]` keeps the panel reachable during a ride: in the cockpit it docks under the profile in the workspace's second row, opened and closed from `#ble-log-ride` in the Control panel head (which starts capture when it is off), with the log scroll inside the panel. On the idle desk the panel is the `Bluetooth data` sheet in the bottom tray, opened as an overlay over the workspace. Below 1024 it expands inline. The older packet and control point views sit behind a closed *Older packet views* disclosure. The log is not persisted: download before reloading.
- `ride.js` is the ride engine: state machine (`idle`, `running`, `paused`, `finished`, `saving`), a 250 ms tick, one recorded sample per second, trainer control once per second, autosave to `localStorage` every 10 s. Every ending — the Finish button, the end of a route, the end of a free-mode workout — calls `finish(reason)`, which records a closing sample, pauses the trainer and waits in `finished`. Nothing is posted until `save()`; `discard()` drops the ride and its autosave and resets the trainer; `keepRiding()` returns a manual finish to `paused` (refused after a completed route or workout, where the tick would end it again). The summary snapshot taken at `finish()` feeds both the dialog and the payload, so a route swap or a settings change while the dialog is open cannot alter what is saved. `state.source` (`trainer` or `reference`) is orthogonal to `state.mode` and says what drives a route ride. The source picker in the Route pane chooses it; it is fixed at the start of a ride and returns to `trainer` after a save. A reference ride needs no trainer: distance advances at `SIM.referenceSpeed` from the reference power, which starts at the settings' estimate and can be stepped on the plan screen; the ride freezes it, and every trainer command is skipped, including when a trainer connects or drops mid-ride. Strap heart rate and the cadence sensor still record; the name gets a `(reference power N W)` suffix.
- `chart.js` moves the ride cursor and the hover circle on the server-rendered SVG; `app.js` wires DOM, htmx events, toasts and the settings dialog, and links the profile's hover to the map's (`Chart.onHover` ↔ `RouteMap.onHover`).
- `livechart.js` is the client-drawn live ride chart (`LiveChart`, UMD with pure geometry at the top so it runs under Node). It plots the recorded samples as small multiples on one moving-time axis — Power, Heart rate, Cadence, Speed, Grade — omitting lanes without data and breaking lines at missing readings. Pause gaps are compressed by the clock, paths are min/max decimated per pixel, y domains use nice steps with a zero baseline for grade, and pointer/keyboard hover shows every series at a sample time. `Ride.getSamples()` exposes the sample array; `getState().samples` is its count. The active chart view is `body[data-chart]` (`profile` or `live`). Route rides default to Profile with a `Profile | Live` switch in the route head; free and ERG rides default to Live. The `#live-chart` mount sits outside `#route-result` so htmx swaps never remove it. The SVG is drawn in CSS pixels and fills the route panel's chart cell (or the whole panel when there is no route/map). History paths are rebuilt once per sample in time coordinates and scaled by one group transform; a requestAnimationFrame loop advances the continuous time window and the live tip between samples using `timerMs`, then stops when the ride pauses or the chart is hidden.
- `map.js` has two views: `setRoute` for the active route (line, pins, rider, hover circle) and `setRoutes` for the candidate overview (one line per loop, start pin only, `highlightRoute` from card hover). `setPosition` and `setHover` are inert in the overview. The active route stays loaded while suggestions are shown; dismiss restores its map. While riding, `setPosition` only records a target: an internal `requestAnimationFrame` loop eases the distance over one observed update gap, derives the heading from the eased distance along the shortest arc, snaps on the first call, rewinds, jumps over 40 m and gaps over 1 s, and eases follow panning by at most 6 px a frame; the projection for hover is rebuilt lazily after the map moves. The eased distance goes through `RouteMap.onRiderMove` so `Chart.setCursor` glides with the arrow.
- The planner has two tabs, `#tab-plan` and `#tab-suggest`, both inside one `#route-form`. From is shared; the plan pane holds Via, To and the profile, the suggest pane holds length and intensity. `setPlannerTab` toggles `#pane-plan`/`#pane-suggest`, toggles To's `required` and aborts a suggestion request if the rider leaves the tab. From 1024px up `#route-form` itself is the grid: on the fixed desk it is one row (From, Via, To, bike profile, Plan route; Plan mode keeps `#pane-plan` as `display: contents`) and the Plan button drops its label below 1200px; in Suggest mode From takes the whole row and `#pane-suggest` keeps its own three columns below. On the stacked page the form is a single column. `data-planner` on the form carries the mode to the CSS; saved routes are no longer inside the planner but in `#routes-sheet`. The ride-mode tabs share the `.mode-tabs` styling but are scoped to `#control`; never select `.mode-tabs` globally.
- Place fields: every one follows the `<field>` naming (`from`, `via`, `to`) — `#<field>-label`, the hidden `#<field>-lat`/`#<field>-lon`, the geocode list `#<field>-suggest` and the favourites list `#<field>-fav`, both `.suggest`. The star button (`[data-action="toggle-favourites"]`) opens and closes the favourites list through `htmx.ajax`; entries are ordinary `[data-pick]` buttons, so picking one goes through the same handler as a geocode result. Typing in a field clears its coordinates, its favourites list and the star's `aria-pressed`; the star is filled while the field holds a saved place. The dropdown lives inside `#route-form`, so it holds no `<form>` and every button is `type="button"`; Enter in the name input is turned into a click on the save button so it cannot submit the route form. `closeSuggestions(keepField)` empties every `.suggest` except the lists of `keepField`, and resets `aria-expanded` on the stars.

### Desk layout

From 1024px up the idle planning view is a fixed desk of its own (`web/static/css/desk.css`, all rules scoped `body[data-ride="idle"]`; `<body>` starts with `data-ride="idle"`). `body` is locked to `100dvh`; `.page` is a flex column (notices, slim strip, workspace) so hidden notices cost no gap. `.workspace` is a grid: route (1fr) over planner (auto) in column 1, `#control` spanning both rows in column 2 (`clamp(360px, 30%, 420px)`), and `.desk-tray` in a 44px third row across both columns.

- The idle strip shows the four sensor cells in the same divided-strip style as the cockpit; a short window hides their sub lines.
- The route panel repeats the cockpit's technique: with a card it is `3fr / 2fr` (chart + legend left, map right) and the chart fills its cell with the same counter-scaled text and dots; without a card the empty state is centred and the map is hidden. The map bar is a single-row icon overlay; `suggestions` overlays the chart cell (whole panel when no card), so the map stays visible for loop highlighting.
- The planner is one row — From, Via, To, profile, Plan route — with its title hidden. Below 1200px the Plan button drops its label (kept named by `aria-label`) so the From and Via inputs stay usable. From/Via share a row and To's bottom equals the button's, as the e2e geometry checks expect.
- `#control` is a flex column that clips rather than grows; only the visible `.mode-pane` scrolls, and only when the Free knobs or the reference note do not fit.
- Saved routes, rides and Bluetooth are three `<details data-sheet>` in `.desk-tray`. An open sheet is absolutely positioned over the whole workspace (the tray keeps its 44px), its summary is the header, and `#routes-list`, `#rides-list` and the log scroll inside; Chromium lays out `<details>` children outside the flex flow, so the bodies are absolutely positioned too. `app.js` keeps one open at a time, closes them on Escape, opens the rides sheet when a saved card arrives, closes the saved-routes sheet after a route is loaded, and keeps the counts. Below 1024 the same markup is a normal stacked tray and `syncSheets()` opens saved routes and rides at boot.
- `setPlannerTab` and the resume banner call `refreshMapSoon()`, because both change the map box height; sheet and suggestion overlays do not.
- `deskFit` in `e2e/e2e.js` checks the desk contract at 1440×900, 1366×650, 1280×600, 1024×650 and 1024×600: no page scroll, workspace and tray inside the viewport, 44px tray headers, every live readout in view, the chart filling its cell, and nothing cut off outside scrollable sheets.

### Ride layout

All ride-state rules live in `web/static/css/cockpit.css`, loaded after `desk.css`; base styles stay in `app.css`. The split lets the desk and the cockpit share tokens without a 3 000-line file.

From 1024px up, a ride in progress (`data-ride` is `running`, `paused`, `saving` or `finished`) turns the page into a cockpit that fits the viewport at any height: `body` is locked to `100dvh`, `.page` becomes `auto auto minmax(0,1fr)` (metric strip, notices, workspace) and the workspace splits into the route column and a `minmax(380px, max(380px, 30%))` control column. The planner, rides panel and candidate loops are hidden. `#route-result` and `.route-card` become `display: contents`, so the route head, the chart, the legend and the map are cells of the route panel's own grid — profile left, map right — and the head collapses to one line (name, facts; estimate and Clear hidden). The topbar also leaves the flow, so the body's only row is `#main` and the chart and map gain its height. `#ride-tools` in the Control panel head brings it back as a fixed overlay drawer (`body[data-ride-tools="on"]`) with the full device chips, the theme switch and Settings; `app.js` closes it on Escape and when the ride leaves the cockpit, one layer per press.

- The metrics are one divided strip of eight cells (Power, heart rate, cadence, speed, grade, distance, to go, time); the live chart repeats the current sensor values at its lane edges. The `dl.readout` in the route pane was removed. Idle hides the four route cells, so the desk shows the sensor four. Speed, to go and climb left moved into the strip.
- The chart fills its cell: the SVG carries `preserveAspectRatio="none"` and is stretched by CSS; `.chart` is a size container, and its text and cursor dots are counter-scaled with `scaleY(1/ky)` so they keep their shape. `chart.js` uses the vertical scale `box.height / 300` for the tooltip.
- While riding the source picker gives way to `#source-chip`, Start is hidden (Pause and Finish take the row), the map bar becomes an icon overlay inside the map frame, and the Bluetooth log docks in a second workspace row under the profile, opened from `#ble-log-ride`. The profile and map shrink while it is open; the log gives the workspace a second row, and only then does the control column span both rows. With the log closed both panels share row 1 and end on the same bottom edge (the panel's Bulma bottom margin is reset). Toggling the log calls `RouteMap.refresh()` because the map box changes size. Toasts move bottom left. A short window (`max-height: 640px`) drops tile sub lines, the status line, the profile axis, the workout total and the trim hint; below 600px of height a mode pane scrolls as a last resort.
- The map fills its cell, so `app.js` calls `RouteMap.refresh()` whenever `data-ride` changes; Leaflet 1.9 only watches the window. Nothing animates the layout change, because the map measures its box once.
- Below 1024px the page keeps stacking and the fixed ride buttons, but a ride hides the planner, the rides panel and the candidate loops and pins the eight metrics to the top as a four-by-two cluster (one row on a landscape phone). The Bluetooth panel stays reachable. The map's Leaflet container uses `touch-action: pan-y`, so a vertical drag scrolls the page instead of trapping it.
- While a ride is busy, `app.js` refuses an htmx swap into `#route-result` unless it carries the ride's own route (or `resumeRouteId` for the restored one), so a request that resolves mid-ride cannot leave the profile and map showing a different route than the engine.
- `rideFit` in `e2e/e2e.js` checks the fit: no page scroll, the visible chart (profile or live) and map side by side, nothing cut off, no inner scroll in the control panel, every live readout inside the viewport, and the visible chart filling its cell.

### The route JSON contract

`routes.ClientJSON` and `sim.js` must stay in agreement. The browser gets compact parallel arrays:

```
{id, name, length, step, ascent, descent, n, lat[], lon[], ele[], grade[]}
```

Point `i` is at distance `i * step`; the last point sits exactly at `length`. `SIM.at`, `SIM.segment` and `SIM.climbLeft` index by `dist / step` on this shape. The stored form (`routes.Point`) has no distance field either; `Route.GeoProfile` rebuilds it.

### Gradient control

Grade comes from the profile at the current distance, is clamped to the settings' maximum grade and the trainer's inclination range, moved by the rider's power trim (see below), clamped again, eased 60 % of the way per control step, then sent with *Set Indoor Bike Simulation Parameters* at the protocol's 0.01 % resolution. If the trainer answers "not supported", the engine remembers that and maps grade linearly onto *Set Target Resistance Level*. Distance integrates the trainer's reported speed; without a speed reading it is derived from power with `SIM.virtualSpeed`. A reference ride instead uses `SIM.referenceSpeed`, the same clamp (1 m/s to 60 km/h) the route time estimate uses, so a playback lasts about as long as the estimate on the card.

### Power adjustment

One −10 / +10 W row sits in `#control` outside the mode panes and works in every ride mode; Reset is hidden in ERG. ERG steps `state.ergTarget`, a reference ride steps `state.refPowerW` inside 20–1000 W, and a route ride or a free-mode profile steps `state.powerTrim` (±300 W) as a grade trim. Free manual resistance has no grade and no honest watt figure, so the buttons are disabled there.

`SIM.trimmedGrade(grade, trimW, speedMs, massKg, crr)` returns the grade at which the same speed costs `trimW` watts more or less. The aero term cancels at a fixed speed, so it is closed form: with `s = sinθ + crr cosθ + T/(v m g)`, `θ′ = asin(s/√(1+crr²)) − atan(crr)`. Below 1 m/s the conversion is floored, so a trim grows stronger at a crawl instead of dividing by zero; with no speed reading it does nothing. The trim is applied between the two clamps so a negative trim still eases a profile steeper than the maximum grade, and a positive trim still saturates at the cap.

`applyControl` runs at most one exchange at a time (`controlInFlight`), so a slow or unanswered write cannot stack a queue, and it skips a command whose rounded target equals the last acknowledged one (`lastControlKey`, cleared by neutral, resume and a trainer drop). Targets are clamped to the trainer's reported power and resistance ranges, not to fixed 0–2000 W and 0–25.5; a trainer without simulation maps grade onto its own resistance range.

The conversion speed is a running mean of the measured speed (α = 0.3), updated at most once a second. Raw speed makes grade and speed pump each other between control steps (up to ±7 percentage points in a simulated weak-rider climb); the filter converges in every simulated case. Recorded samples keep the true route or profile grade, and no new event type is added. `powerTrim` is autosaved and restored; `start()` keeps a trim set while idle, `setProfile()`, a genuinely different `setRoute()` and a successful save reset it. `getState()` exposes `powerTrim`, `effectiveGrade` and `sentGrade`; `app.js` renders the row (`renderPower`) and the grade line `profile % → sent %`.

### Free-mode profiles

`internal` knows nothing about them; the whole feature is client-side. `profiles.js` holds the preset catalogue and the pure segment maths: `build(preset, params, maxGrade)` clamps the parameters to their slider ranges and the maximum-grade setting, then returns timed segments with a target grade. *Rolling hills* alternates flat and climb blocks until its duration; *staged intervals* place an optional warm-up, the rounds (flat, rising or pyramid grades) and an optional cool-down.

`ride.js` drives the same grade path as the route: `profileSeconds` advances with moving time only while the ride runs in free mode, so a pause freezes the workout and another mode suspends it. The first block ramps up from 0 %, and the workout ends at its total into the same save/discard dialog as every other ending. Samples carry the profile's target grade, never a synthetic position. `app.js` owns the Free pane: segmented pickers, the knobs, the `localStorage` copy of the last-used values (`niemandsland.freeProfile.v1`) and the SVG strip that shows grade over time with the current block highlighted. The autosave carries the preset, the values and the segment clock so a restored ride continues the workout.

### Loop suggestions

The whole feature is Go plus the existing card pipeline; `internal/suggest` is the only new package.

- BRouter has no round-trip profile. `geo.BRouter.Loop` uses the round-trip engine: `engineMode=4`, `roundTripDistance` (the circle radius, integer metres), `roundTripPoints=5` and `direction`. Loop length is roughly `6.1 × radius`; the factor was measured in flat terrain.
- `suggest.Generate` makes up to six sequential calls (parallel calls can make the public instance kill its own thread), each with its own 30 s timeout; the handler stops at 75 s and returns what exists. A failed call is skipped; only an all-call failure is an error, and an all-filtered result is an empty list.
- Loops under 3 km or outside 0.5×–2× the requested length are dropped. Levels are measured from the finished profile: hard above 25 m/km or 15 % of points over +6 %, easy below 10 m/km and under 5 % steep, moderate otherwise. Ranking is level gap, then metres per kilometre outside the requested band, then length. Dedupe drops a loop sharing more than 60 % of its points on a 44 m grid with one already kept.
- Keep 3 candidates. Names are `<short start label> loop`; picking saves the route like any other. The browser disables Suggest, Pick, Plan route, saved-route Load and Clear while a ride is running or paused; `Ride.setRoute` refuses the swap as well, so the rule holds below 1024px where those controls stay visible.
- `chart.MiniProfile` draws the card sparkline. Candidate cards carry `data-route` with the normal client JSON, so `app.js` computes the time estimate and feeds `RouteMap.setRoutes` without a second request. On the fixed desk `#suggestions` overlays the chart cell (the whole route panel when no card is loaded) and scrolls; below 1024 the cards sit below the map as before. `ColorIndex` (candidate index mod 3) drives the card accent, swatch and sparkline, matching `.map-line.is-alt-0/1/2` (blue, orange, cyan). The level badge keeps the green/amber/red intensity colours.
- The bearing of the first loop is random per request (`Config.SuggestBearing` overrides it in tests), and the rest are spaced evenly, so pressing Suggest again explores other sides of the start.

### Rides and storage

`POST /api/rides` receives the whole ride as JSON: `ride.Validate`, `ride.Summarize`, `ride.EncodeFIT`, then `<id>.fit` and `<id>.json` in `data/rides`. A failed save keeps the ride and the dialog open with the error, so the rider can retry or discard.

The ride summary dialog (`#ride-summary-modal` in `layout.gohtml`) follows the engine state: `app.js`'s `syncSummary` opens it while `data-ride` is `finished` or `saving` and closes it otherwise, so no event can leave it stuck. It shows the ride name and a `readout` of time, distance, climb, average speed, average and max power, and average heart rate and cadence. Save calls `Ride.save()`, Discard arms on the first click and drops on the second (`Ride.discard()`), and Keep riding (`Ride.keepRiding()`, Escape or the backdrop) is offered only for a manual finish. The page behind is `inert` while it is open, and focus goes to the card rather than Save so a held Enter cannot save by accident.

- IDs come from `fsutil.NewID` (`YYYYMMDD-HHMMSS-xxxx`); every store checks `fsutil.ValidID` before touching a path.
- The browser chooses the ride ID once, in `finish()`; `save()` posts it. The server stores that ID and `ride.Store.Save` refuses to overwrite an existing one (`ErrExists`). The handler then answers a retry with the stored summary (200) when the start time matches, and stores a different ride under a fresh ID, so a lost response never duplicates or overwrites a ride. `save()` aborts after 15 s and the summary dialog can download the exact JSON payload when the server cannot be reached.
- All writes go through `fsutil.WriteAtomic`, which syncs the file and its directory before returning; the caller may drop its copy once it returns.
- Stores skip unreadable files in listings so one bad file cannot hide the rest; favourites also skip entries whose ID is not theirs, rather than rejecting the file.
- The rides panel lists every ride and offers `GET /rides/export.zip`, a ZIP of each ride's `.fit` and `.json`; a list that cannot be read says so instead of claiming the history is empty. The ride card and each ride row also offer Upload to Strava: the link downloads the FIT and `app.js` opens `https://www.strava.com/upload/select` in a new tab, because a page cannot attach a local file to an external site; the rider picks the downloaded file in Strava.
- A ride whose samples carry a position is written as a virtual ride (`session.sub_sport = 58`, `virtual_activity`); a ride without one stays `indoor_cycling` (6). The rule is "any sample with a position", read from the samples rather than from `RouteID`, because the browser drops `routeId` when a ride ends in free or ERG mode. Route rides record a position every second, so Strava has a track to draw; indoor cycling would hide it. Old files keep their `sub_sport`.
- `internal/fittest` is a FIT reader used only by tests; its CRC is deliberately independent of the encoder's.

### Settings

`data/settings.json` holds rider and bike weight, maximum grade, rolling resistance, estimate power and the BRouter URL. The page embeds them as JSON in `#boot` (`data-boot`); `app.js` passes the simulation values to `Ride.setSettings`. The estimate power doubles as the reference power of a ride without a trainer, so it must not be labelled as estimate-only. The wind coefficient is derived on the server: `0.0044 * (rider + bike)` kg. The BRouter URL is read per request, so a settings change applies to the next route without a restart.

Map tiles never reach the browser from the provider: `internal/tiles` fetches `/tiles/osm/{z}/{x}/{y}.png` from a fixed OpenStreetMap URL, caches it under `data/tiles/osm/`, and serves it; the CSP stays `img-src 'self'`. The fetch follows the request context, and after an unreachable provider it stops asking for 10 s, so one map view does not wait out one timeout per tile; a tile-specific 404 or wrong content type does not cool the provider down. There is one tile set; the dark theme inverts `.leaflet-tile-pane` with the `--nl-map-filter` token in `app.css`, so `map.js` reads `data-theme` from `<html>` and `RouteMap.setTheme` only records it. Cached tiles are served when the provider is unreachable.

### Light and dark theme

The cockpit is dark by default and has a light theme for daylight. The colours are tokens in `web/static/css/app.css`: `:root` holds the light values, `:root[data-theme="dark"]` the dark ones, and the `data-theme` attribute on `<html>` picks the set. The header carries a switch next to the settings button; `app.js` flips the attribute, updates the `color-scheme` and `theme-color` metas and stores the choice in the `nl_theme` cookie. The server reads that cookie when it renders the layout, so a page load never flashes the wrong colours. New colours go into the token blocks, never into a rule, so both themes stay in step.

Semantic tokens sit on top of the palette: `--nl-accent` (with `--nl-accent-ink`) is the action the rider takes now — primary and CTA buttons, the selected planner tab, the live cursor — and `--nl-route`, `--nl-live`, `--nl-warn`, `--nl-danger`, `--nl-descent` name the rest. Blue belongs to the route; primary actions are orange in both themes. Numerals use `--nl-font-num`, Fira Sans Condensed 600/700 (vendored under `web/static/vendor/fonts/`), with Fira Sans as the fallback; body text and the log keep Fira Sans and Fira Code.

## Testing conventions

- `.golangci.yml` enables the standard correctness linters plus bodyclose, noctx, errorlint, nilerr, exhaustive, misspell and gosec. Fix findings; narrow exclusions and `//nolint` comments need a specific reason. ESLint checks undefined names, unused bindings, dead assignments and error causes in browser, Node test and E2E code.
- CI is one workflow: Go and JS checks and the E2E test must pass before the Docker job starts. It builds and smoke-tests the image first and pushes only on `main` after the smoke test succeeds.
- Go tests never reach the network. `internal/geo` tests point `BRouter` and `Photon` structs at an `httptest` server. `internal/server` tests build the app with `Config.PhotonURL` and `Config.HTTPClient` from fakes, and save the fake BRouter URL as the `BRouterURL` setting, because that setting decides where routes are planned.
- The e2e test installs a fake `navigator.bluetooth` with `addInitScript` (simulated FTMS trainer and heart rate strap), then rides, saves, downloads the FIT file and audits layout at four screen sizes. Its reference-power section runs without a trainer and fast-forwards by replacing `window.SIM.referenceSpeed`; that only works because `ride.js` calls it as a property of `SIM`, and the substitute stays at 140 m/s because `ride.Validate` rejects speeds over 150 m/s.
- `rideFit` is the cockpit contract: no page scroll, the visible chart (profile or live) and map side by side, no `.page` element cut off, the route and Control panels ending on the same bottom edge unless the Bluetooth log is docked, no scrollbar inside `#control` or its visible pane, every visible `[data-metric]` inside the viewport, the visible chart SVG filling its cell and the profile `#chart-dot` round. It runs at 1440×900 and in the viewport loop at 1366×650, and with `{ map: false }` for a no-route free ride. Widening the cockpit or adding a control must keep it green.
- `deskFit` is the idle desk contract: no page scroll, route/planner/control/tray bottoms inside the viewport, tray headers at least 44px, every visible readout in view, the profile filling its cell and the map non-zero, nothing cut off outside a scrolling sheet. It runs for the empty desk, a loaded route, open suggestions and each sheet, and for 1440×900, 1366×650, 1280×600, 1024×650 and 1024×600.
- `ride.js` has no UMD wrapper but is an IIFE reading `globalThis`, so `ride.test.js` loads it with `require` after stubbing `BLE`, `localStorage`, `fetch`, `setInterval` (to capture the tick) and `Date.now` (manual clock). Each test loads a fresh engine via `delete require.cache`.

## Constraints

- Always lint and test before every commit: run `task check`, `task test`, and `task test:js`, plus `task e2e` for changes that affect browser behavior or layout. Do not commit while any check is failing.
- HTTPS only: Web Bluetooth needs a secure context. Without `--cert` and `--key`, a self-signed certificate is created in `data/tls` on first start and renewed when it is close to expiry.
- There is no login; the app is meant to stay on localhost.
- The protocol code has been run only against a simulated trainer, not a physical Van Rysel D100.
- The semantic version lives in `internal/version/version.go` and is shown in the Settings dialog footer. On every commit, check whether the version should be bumped.
