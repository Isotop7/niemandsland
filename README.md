<p align="center">
  <img src="docs/icon.png" alt="Niemandsland icon" width="128" height="128">
</p>

# Niemandsland

<p align="center">
  <a href="https://github.com/Isotop7/niemandsland/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/Isotop7/niemandsland/ci.yml?branch=main" alt="CI status"></a>
  <a href="https://github.com/Isotop7/niemandsland/blob/main/go.mod"><img src="https://img.shields.io/github/go-mod/go-version/Isotop7/niemandsland" alt="Go version"></a>
  <a href="https://github.com/Isotop7/niemandsland/releases"><img src="https://img.shields.io/github/v/release/Isotop7/niemandsland" alt="Latest release"></a>
  <a href="https://github.com/Isotop7/niemandsland/blob/main/LICENSE"><img src="https://img.shields.io/github/license/Isotop7/niemandsland" alt="License: MIT"></a>
</p>

Bike home trainer controller for browser. Plan route, ride it on smart trainer that follow route gradient, keep ride as FIT file for Strava. No game layer: route profile, live numbers, recording.

Built for Van Rysel D100, but speaks standard Bluetooth Fitness Machine Service, so any FTMS trainer work.

## Screenshots

[![Niemandsland cockpit in the dark and light themes, blended diagonally](docs/screenshots/hero.png)](docs/screenshots/hero.png)

Dark left to light right: the desktop ride view in both themes.

<table>
  <tr>
    <th></th>
    <th>Dark</th>
    <th>Light</th>
  </tr>
  <tr>
    <th>Desktop planning</th>
    <td><a href="docs/screenshots/desktop-planning-dark.png"><img src="docs/screenshots/desktop-planning-dark.png" width="410" alt="Desktop planning view in the dark theme"></a></td>
    <td><a href="docs/screenshots/desktop-planning-light.png"><img src="docs/screenshots/desktop-planning-light.png" width="410" alt="Desktop planning view in the light theme"></a></td>
  </tr>
  <tr>
    <th>Desktop riding</th>
    <td><a href="docs/screenshots/desktop-riding-dark.png"><img src="docs/screenshots/desktop-riding-dark.png" width="410" alt="Desktop ride cockpit in the dark theme"></a></td>
    <td><a href="docs/screenshots/desktop-riding-light.png"><img src="docs/screenshots/desktop-riding-light.png" width="410" alt="Desktop ride cockpit in the light theme"></a></td>
  </tr>
  <tr>
    <th>Phone planning</th>
    <td><a href="docs/screenshots/mobile-planning-dark.png"><img src="docs/screenshots/mobile-planning-dark.png" width="180" alt="Phone planning view in the dark theme"></a></td>
    <td><a href="docs/screenshots/mobile-planning-light.png"><img src="docs/screenshots/mobile-planning-light.png" width="180" alt="Phone planning view in the light theme"></a></td>
  </tr>
  <tr>
    <th>Phone riding</th>
    <td><a href="docs/screenshots/mobile-riding-dark.png"><img src="docs/screenshots/mobile-riding-dark.png" width="180" alt="Phone ride view in the dark theme"></a></td>
    <td><a href="docs/screenshots/mobile-riding-light.png"><img src="docs/screenshots/mobile-riding-light.png" width="180" alt="Phone ride view in the light theme"></a></td>
  </tr>
</table>

## What it does

- **Routes**: address search (Photon), bike routing with elevation (BRouter). Both free, no API key. Profile resampled to equal 20 m steps and smoothed, so resistance change gradual. The card shades detected climbs and lists them in a *climbs* disclosure (start, length, average and maximum grade); the list hides while riding. Route GPX download is on the card and on every saved route.
- **Suggested loops**: pick a length and easy, moderate or hard. App asks BRouter for loops from the start point, measures how much each one climbs, and shows the three closest. Pick one → normal route card.
- **Reference power**: ride a route with no trainer. The Route pane offers *Trainer* or *Reference power*; the second plays the route at the power set in settings, and the saved ride is marked `(reference power N W)`.
- **Power zones**: optional FTP in Settings tints the live Power tile with one of seven fixed zones (55/75/90/105/120/150 % FTP) and puts the zone name in its sub-line. Display only.
- **History page**: totals, weekly moving time, distance and ascent bars, and 12-week average power and heart rate lines, all server-rendered SVG from ride summaries. Ride rows open the saved summary, rename inline and download FIT. Calendar weeks follow each ride's time zone.
- **Trainer control** over Web Bluetooth (FTMS):
  - *Route*: trainer simulate gradient of route at your position.
  - *ERG*: hold target power.
  - *Free*: hold resistance level, or follow one of two time-based grade profiles: *Rolling hills* (flat and climb blocks for set duration) and *Staged intervals* (flat, rising or pyramid, with optional warm-up and cool-down). Workout end by itself and is saved.
- **Calibration**: spin down calibration in a collapsed Control section, only when the trainer advertises it (FTMS Spin Down Control 0x13, status 0x14). Last result is remembered per trainer in the browser.
- **Sensors**: heart rate strap (Bluetooth HRS), optional cadence sensor (CSC). Every field the trainer sends is shown in the *Bluetooth data* panel, with raw packets under *Older packet views*.
- **Recording**: one sample per second. Ride end → server write FIT file; download it, upload to Strava.
- **Map**: route on OpenStreetMap tiles, with start, finish, your position. The dark theme inverts the tile pane. Zoom set in metres (100 m up to 50 km, or whole route), stay there while map follow you.
- **Time estimate**: route card show how long route take at power set in settings. Same power play the route at reference power.
- **Favourite places**: star next to From, Via or To saves place in that field; same star later fills any of the three fields with it.
- **Extras**: saved routes and rides with inline rename, full ride list with a ZIP export of every FIT and summary (with `skipped.txt` when unreadable files were left out), autosave in browser so reload not lose ride, screen wake lock while riding.

## Requirements

- Go 1.27.5 or newer. Server uses only standard library.
- Node 22 or newer, only for the JavaScript tests and E2E tooling.
- Chromium-based browser: Chrome, Edge or Opera on computer or Android phone. Web Bluetooth not exist in Firefox or Safari. On Linux still experimental: enable `chrome://flags/#enable-experimental-web-platform-features`.
- Trainer with Bluetooth FTMS, plus Bluetooth heart rate strap if want heart rate in recording.

## Run

```sh
task run
```

Same as `go run ./cmd/niemandsland`. Then open <https://127.0.0.1:8443>.

First start create self-signed certificate in `data/tls`, so browser show warning once: choose *Advanced*, then *Proceed*. App serve HTTPS only, because Web Bluetooth need secure page.

Rather not click through warning? `task trust` add certificate to certificate stores of Chromium-based browsers it find (need `certutil` from nss-tools). Restart browser afterwards; `task untrust` remove it again. Handshake errors such browser log before that normal for certificate it not trust yet.

Build binary instead:

```sh
task build
./niemandsland --addr 127.0.0.1:8443 --data data
```

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--addr` | `NL_ADDR` | `127.0.0.1:8443` | Address to listen on |
| `--data` | `NL_DATA` | `data` | Directory for routes, rides and settings |
| `--photon` | `NL_PHOTON` | public Photon | Geocoder base URL |
| `--cert` | `NL_CERT` | empty | TLS certificate file; default is self-signed in the data directory |
| `--key` | `NL_KEY` | empty | TLS private key file; default is next to the certificate |
| `--cert-info` | `NL_CERT_INFO` | off | Ensure the certificate, print its fingerprint and exit |
| `--allowed-hosts` | `NL_ALLOWED_HOSTS` | loopback only | Comma-separated Host names (optionally `host:port`) the app answers |
| `--allow-private-brouter` | `NL_ALLOW_PRIVATE_BROUTER` | off | Allow BRouter URLs on localhost or private networks |

A flag wins over an environment variable, which wins over the default. An empty variable counts as unset. Booleans accept `true/false`, `1/0`, `yes/no` and `on/off`; lists are comma-separated. Flags use two dashes and accept `--name value` or `--name=value`; single-dash flags are rejected. `--help` prints the same reference. `NIEMANDSLAND_ALLOW_PRIVATE_BROUTER` still works as a deprecated fallback when `NL_ALLOW_PRIVATE_BROUTER` is unset.

App has no login. Anyone who can reach its address can read, delete and change everything: rides, routes, settings, and the BRouter address the server fetches from. Keep it on localhost or a network you trust. Every request must carry an allowed Host header, and state-changing requests must be same-origin, which blocks DNS rebinding from another web page. Reach from phone on same network: start with `--addr 0.0.0.0:8443`, open `https://<ip>:8443`, and add that name or IP with `--allowed-hosts`; generated certificate cover the addresses of the machine running the app, phone warn about it. Use certificate browser already trust? Pass own with `--cert` and `--key`, or put reverse proxy in front and let it end TLS.

`task` list everything else: `build`, `test`, `test:js`, `lint`, `vuln`, `check`, `e2e`, `screenshots`, `trust`, `untrust`, `hooks`, `clean`. Run tasks take `ADDR` and `DATA` variables, e.g. `task run ADDR=0.0.0.0:8443`. Without go-task installed, use `go` commands shown here.

After cloning, enable the checked-in git hooks once:

```sh
task hooks
```

The `commit-msg` hook checks semantic version bumps: `feat` needs a minor or major bump, `fix` and `perf` need a patch or higher bump, and a breaking change (`!` or `BREAKING CHANGE:`) needs a major bump. Any change to `internal/version/version.go` must increase the version. CI validates the version format and that it did not decrease from the base branch. When a version bump lands on `main`, CI tags that commit `v<version>` and creates a GitHub release with generated notes after the tests pass. Use `git commit --no-verify` only when deliberately bypassing the hook.

## Docker

```sh
docker build -t niemandsland .
docker run --rm -p 8443:8443 -v "$PWD/data:/data" niemandsland
```

Image build static binary, serve on `0.0.0.0:8443` and keep rides, routes, settings and certificate in `/data`. Mount that directory, or loses everything with the container.

App still serve HTTPS only: from another machine browser warn about the self-signed certificate. In Docker the generated certificate cover the container's addresses, not the host name you open, so expect a name mismatch too. Web Bluetooth need secure context, so accept the warning (or pass own certificate with `--cert` and `--key`, or put reverse proxy in front):

```sh
docker run --rm -p 8443:8443 -v "$PWD/data:/data" \
  -v "$PWD/tls:/tls:ro" niemandsland \
  --cert /tls/cert.pem --key /tls/key.pem
```

The image sets `NL_ADDR=0.0.0.0:8443` and `NL_DATA=/data` as defaults. Override any startup option with `-e`, for example a different listen port:

```sh
docker run --rm -p 9443:9443 -v "$PWD/data:/data" \
  -e NL_ADDR=0.0.0.0:9443 niemandsland
```

Every push to `main` publish image to GitHub Container Registry as `ghcr.io/isotop7/niemandsland`, tagged `latest` and `sha-<short commit>`:

```sh
docker pull ghcr.io/isotop7/niemandsland:latest
docker run --rm -p 8443:8443 -v "$PWD/data:/data" ghcr.io/isotop7/niemandsland:latest
```

Package start private. To pull without login, open package page on GitHub, *Package settings*, *Danger Zone*, *Change visibility*, and pick *Public*. Private package need `echo $CR_PAT | docker login ghcr.io -u USERNAME --password-stdin` first.

Pull requests to `main` build the image and start it once, but not publish it. Tests, static analysis and the browser test run first; the image is built only when they all pass, and a push to `main` is published only after the smoke test of that exact image succeeds.

## Use

1. **Connect** trainer, and heart rate strap if have one. Trainer not show up? Use *Scan all* next to it.
2. **Plan a route**: type start and destination, pick suggestions, choose bike profile, *Plan route*. Star next to a field opens favourite places: pick one to fill the field, or give it a name and *Save* to keep what is in the field. Saved places stay on the server, usable in From, Via and To. Or load saved route. Only want a loop? Set the From field, choose length and intensity, press *Suggest loops*. The crosshair button next to From fills it with your current position.
3. Pick mode, press **Start**. Trainer follow route. **Pause** and **Resume** hold ride; **Finish** ends it and opens a summary with **Save** and **Discard**.
4. Press **Download FIT file**, upload in Strava under *My Activities, Upload*.

Map under elevation profile follow rider and light/dark theme. **−** and **+** change zoom step (100 m, 200 m, 500 m, 1 km, 2 km, 5 km, 10 km, 20 km, 50 km, or whole route); **Route** go straight back to whole route from any step. Dragging map look around; **Recentre** on map follow rider again. Point at map put circle on route line and move circle on height profile; point at profile move circle on map too. Profile colour climbs, flat stretches, descents.

*Bluetooth data* panel show last trainer packet as hex with its flags and parsed fields, plus log of every command sent to trainer. Press **Logging off** to record everything the app sees over Bluetooth — every notification, control point write and reply with timings, connection reads, reconnects and swallowed errors — then **Copy** or **Download** it as a text file. Recording stays on across reloads; during a ride it opens as a panel under the elevation profile, from the **Logging** button in the Control panel head. First place look if device behave differently.

While a ride runs on a wide screen the page becomes a cockpit that fits the screen without scrolling: eight live numbers in one strip, the elevation profile beside the map, and the controls in a column that keeps Pause and Finish in reach. The planning view fits the same way: the planner sits under the profile and map, and **Saved routes**, **Rides** and **Bluetooth data** wait in a tray at the bottom; click one to open its list over the workspace, Escape to close. On a phone or tablet the numbers stick to the top and Pause and Finish stay pinned to the bottom.

## Suggested loops

The planner has two tabs: *Plan a route* and *Suggest a route*. From is shared; each tab has its own fields. Start point comes from the From field (typed, picked, a favourite, or *current position*). Length presets: 10, 20, 40, 60 km. Intensity: easy, moderate, hard.

- App asks BRouter for up to six loops, one at a time, evenly spread around the compass. BRouter's round-trip engine takes a radius, not a length; radius is target length divided by 6.1, measured in flat terrain.
- Each loop turns into a normal profile. Loops shorter than 3 km or outside half to twice the target length are dropped.
- Intensity comes from the profile, not the request: hard if climbing above 25 m/km or more than 15 % of the route steeper than 6 %; easy if below 10 m/km and under 5 % steep; moderate otherwise.
- Candidates are ranked by how close their level is to the request, then by distance from that level's climbing band, then by length. Loops sharing more than 60 % of their roads with one already kept are dropped.
- Three cards below the map, each with its real level, length, ascent, steepest grade, a time estimate and a small height profile. Card accent and sparkline colour match the loop's line on the map (blue, orange, cyan); the intensity badge keeps its own green, amber or red. Hover a card to bring its loop forward on the map; the map shows all candidates together. Pick one to load it as the active route; *Dismiss*, or switching back to *Plan a route*, returns the map to the active route.
- Suggestions are not saved. The picked one is saved exactly like a planned route. Candidate sets live in server memory for 30 minutes, at most 20 sets.

Loop length is a target, not a promise: BRouter places via points on a circle and the roads decide the rest. Cards show the true length. Flat ground cannot produce a hard loop and hills cannot produce an easy one; the label stays honest and the request only sets the order.

## Favourite places

Each of the three place fields has a star button. It opens a list under that field: click an entry to fill the field with its address and coordinates, or use the row at the bottom to save what the field holds right now. A picked suggestion is saved with its coordinates; typed text is looked up with Photon first.

- The name is optional. Without one the place name is used, the part of the address before the first comma.
- The star is filled while the field holds a saved place. Typing in the field clears the coordinates and the star, so a route is never planned from a place that is no longer meant.
- The same place is stored once; saving it again under another name keeps the first name. The list holds 50 places, sorted by name, and is kept in `data/favourites.json`.
- A place saved from one field can be picked in any of the three. Trash icon next to an entry deletes it.

## How the gradient is applied

- Profile resampled to 20 m steps. Elevation averaged over 60 m either side, extended by point reflection at ends so steady slope stay unbiased. Grade from central differences.
- Once per second grade at current distance clamped to maximum in settings and to trainer's own inclination range, eased towards (60 % of difference per step), sent with *Set Indoor Bike Simulation Parameters*: wind 0, grade, rolling resistance, wind resistance coefficient of 0.0044 kg/m per kilogram of rider and bike.
- Trainer refuse that command → app switch to *Set Target Resistance Level* with grade mapped linearly to range.
- Distance follow speed trainer report. Report none? Speed calculated from power.
- Reach end of route save ride.

Settings in *Settings* dialog: rider and bike weight, maximum simulated grade, rolling resistance, power for time estimates, optional FTP, BRouter address. BRouter address can point at a public instance; a private or localhost instance (e.g. `http://localhost:17777/brouter`) needs `--allow-private-brouter` or `NL_ALLOW_PRIVATE_BROUTER=true`, and the dialer refuses private addresses resolved from a public hostname. Saved settings that become unreadable show a warning and must be reset explicitly from Settings; a normal save never overwrites them.

Map use the standard [OpenStreetMap](https://www.openstreetmap.org/copyright) tiles. Need no key and work from any address, local computer or reverse proxy. There is one style; the dark theme inverts the tiles in CSS. App fetch tiles itself and cache them in `data/tiles/osm`, so a tile seen once is served from cache, also without network. The old Stadia cache in `data/tiles/light` and `data/tiles/dark` is no longer used and can be deleted.

Cache what you look at fine with public tile services; bulk download area not (see [OSM tile usage policy](https://operations.osmfoundation.org/policies/tiles/)).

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
```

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

## Status and limits

- Protocol code follow Bluetooth SIG Fitness Machine Service 1.0 specification and GATT characteristic definitions. Run against simulated trainer in Chromium; physical D100 verification follows [docs/d100-verification.md](docs/d100-verification.md), which lists the script and the Bluetooth-log evidence to review. Trainer behave differently? Turn on logging in the *Bluetooth data* panel and download the full traffic.
- FIT files checked with independent decoder (Python `fitparse`, with CRC validation). Route rides are written as virtual rides (`sub_sport` 58) so Strava has the track and the right type; free and ERG rides stay indoor cycling. How Strava classifies a hand-uploaded file is not documented by Strava and was not verified here.
- Route position comes from the route profile, not from a GPS receiver, so the track is the planned line at the rider's speed. The ride mode is fixed once a ride starts, including while paused, and a restored ride whose route has not reloaded waits for it or is discarded rather than changing mode.
- Page is secure context over self-signed certificate, which is what Web Bluetooth require. Headless Linux browser used for tests has no Bluetooth API, so real devices untested.
- Keep tab in foreground while riding. Browsers throttle timers in background tabs.
- Map need internet access first time area shown; app cache tiles in `data/tiles`, so seen area work offline. Without cached tile route line and your position still drawn. Tiles come from OpenStreetMap, need no key.
- No ANT+ support.
- Public BRouter and Photon instances meant for fair use. Plan routes at human pace, or run own. One *Suggest loops* press sends up to six rounds of routing, one at a time.

## Credits

- Routing and elevation: [BRouter](https://brouter.de), © Arndt Brenschede.
- Address search: [Photon](https://photon.komoot.io) by Komoot.
- Both use OpenStreetMap data, © OpenStreetMap contributors (ODbL).
- Map: [Leaflet](https://leafletjs.com) (BSD-2-Clause); tiles © [OpenStreetMap contributors](https://www.openstreetmap.org/copyright) (ODbL).
- [Bulma](https://bulma.io) (MIT), [htmx](https://htmx.org) (0BSD), Fira Sans and Fira Code (SIL OFL). Licences in `web/static/vendor/licenses`.