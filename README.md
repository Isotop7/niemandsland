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

A bike trainer controller for the browser. Plan a route, ride its gradient on a smart trainer over Web Bluetooth, and keep the ride as a FIT file for Strava. No game layer: route profile, live numbers, recording.

**[Try it in your browser](https://nl-demo.hr94.de)** — no trainer needed, a simulated trainer and sample route are built in.

- No account, no subscription. BRouter and Photon are free services and need no API key.
- Your rides, routes and settings stay in a local `data` directory on your own machine.
- Built for the Van Rysel D100, but it speaks the standard Bluetooth Fitness Machine Service, so any FTMS trainer works.

## Try the demo

No trainer at hand? Open **<https://nl-demo.hr94.de>** and press *Connect* — a simulated trainer, heart rate strap and Click plus a sample route are served inside the page. Route planning, loop suggestions and place search are on, limited per visitor to 6 route plans, 3 loop suggestions and 20 place searches a minute so the public BRouter and Photon instances stay free. The saved sample route is always there to ride.

To run the demo locally instead:

```sh
go run ./cmd/niemandsland --demo
```

Then open <https://127.0.0.1:8443> and press *Connect*. Demo mode uses its own `data-demo` directory and refuses a `--data` directory that holds real rides, routes or settings, so it never touches your data. Planning needs outbound HTTPS to BRouter and Photon (or `--photon`), like any other instance; without it the sample route still loads. A reverse proxy in front of a demo must append the client address to `X-Forwarded-For`, because the rate limits count per client address and requests from a loopback or private proxy address are attributed through that header.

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
- **Units**: Settings switches distances, elevations and speeds between metric (km, m, km/h) and imperial (mi, ft, mph); storage and FIT/GPX exports stay metric.
- **History page**: totals, weekly moving time, distance, ascent and training stress (TSS) bars when rides carry a load, and 12-week average power and heart rate lines, all server-rendered SVG from ride summaries. Ride rows open the saved summary, rename inline, download FIT and link to the ride detail page with its recorded power, heart rate, cadence, speed and grade trace. Calendar weeks follow each ride's time zone.
- **Trainer control** over Web Bluetooth (FTMS):
  - *Route*: trainer simulate gradient of route at your position.
  - *ERG*: hold target power.
  - *Free*: hold resistance level, or follow one of two time-based grade profiles: *Rolling hills* (flat and climb blocks for set duration) and *Staged intervals* (flat, rising or pyramid, with optional warm-up and cool-down). Workout end by itself and is saved.
- **Server-side Bluetooth** (optional, `--ble server`): the host's Bluetooth adapter does the GATT work instead of the browser, so a browser without Web Bluetooth — Safari on an iPad, a phone against a headless server — can still ride the trainer. The page keeps the same ride engine and talks to the server over an event stream. Needs a Linux host with BlueZ; see [Running](docs/running.md) for the setup.
- **Calibration**: spin down calibration in a collapsed Control section, only when the trainer advertises it (FTMS Spin Down Control 0x13, status 0x14). Last result is remembered per trainer in the browser.
- **Sensors**: heart rate strap (Bluetooth HRS), optional cadence sensor (CSC), optional power meter (Cycling Power Service, 0x1818): when connected it is the recorded power source while the trainer still controls resistance. Heart rate RR intervals are recorded with the samples (200–3000 ms, up to 16 per second). Every field the trainer sends is shown in the *Bluetooth data* panel, with raw packets under *Older packet views*.
- **Recording**: one sample per second. Ride end → server write FIT file; download it, upload to Strava.
- **Map**: route on OpenStreetMap tiles, with start, finish, your position. The dark theme inverts the tile pane. Zoom set in metres (100 m up to 50 km, or whole route), stay there while map follow you.
- **Time estimate**: route card show how long route take at power set in settings. Same power play the route at reference power.
- **Favourite places**: star next to From, Via or To saves place in that field; same star later fills any of the three fields with it.
- **Extras**: saved routes and rides with inline rename, full backup export and import as a ZIP (rides, routes, workouts, favourites, settings, with `skipped.txt` when unreadable files were left out), autosave in browser so reload not lose ride, screen wake lock while riding.

## Requirements

- Go 1.27.5 or newer, or Docker. The server uses only the standard library, plus `tinygo.org/x/bluetooth` (BlueZ over D-Bus) for the optional server-side Bluetooth mode (`--ble server`, issue #86); the binary itself stays self-contained.
- Chromium-based browser on a computer or an Android phone: Chrome, Edge or Opera. Web Bluetooth does not exist in Firefox or Safari. On Linux it is still experimental: enable `chrome://flags/#enable-experimental-web-platform-features`. Alternatively run the server with `--ble server` on a Linux host with BlueZ and use any browser, including Safari and iPadOS.
- Trainer with Bluetooth FTMS, plus a Bluetooth heart rate strap if you want heart rate in the recording. An optional Bluetooth power meter (Cycling Power Service) can supply the recorded power instead of the trainer.

Go development tools (Node 22, ESLint, Playwright) are only needed for tests and the browser test; see [Development](docs/development.md).

## Install

Download the binary for your platform from the [latest release](https://github.com/Isotop7/niemandsland/releases/latest):

- `niemandsland-linux-amd64` — Linux x86_64
- `niemandsland-linux-arm64` — Linux arm64 (Raspberry Pi, some NAS)
- `niemandsland-darwin-arm64` — macOS Apple Silicon
- `niemandsland-windows-amd64.exe` — Windows x86_64

```sh
chmod +x niemandsland-linux-amd64
./niemandsland-linux-amd64 --addr 127.0.0.1:8443 --data data
```

With Docker (image supports `linux/amd64` and `linux/arm64`):

```sh
docker pull ghcr.io/isotop7/niemandsland:latest
docker run --rm -p 8443:8443 -v "$PWD/data:/data" ghcr.io/isotop7/niemandsland:latest
```

The image is public, so the pull needs no login.

## Quick start

With Go and go-task installed:

```sh
task run
```

Same as `go run ./cmd/niemandsland`. Then open <https://127.0.0.1:8443>.

The first start creates a self-signed certificate in `data/tls`, so the browser shows a warning once: choose *Advanced*, then *Proceed*. The app serves HTTPS only, because Web Bluetooth needs a secure page.

## Documentation

- [Running](docs/running.md): startup flags, trusted certificate, network access, Taskfile and git hooks, Docker.
- [Using Niemandsland](docs/usage.md): using the app, suggested loops, favourite places, how the gradient is applied, settings and map tiles.
- [Development](docs/development.md): files on disk, project layout, tests.
- [Status and limits](docs/status.md): protocol status, known limits and upstream services.
- [Van Rysel D100 verification](docs/d100-verification.md): the script and Bluetooth-log evidence for checking a real trainer.

## Credits

- Routing and elevation: [BRouter](https://brouter.de), © Arndt Brenschede.
- Address search: [Photon](https://photon.komoot.io) by Komoot.
- Both use OpenStreetMap data, © OpenStreetMap contributors (ODbL).
- Map: [Leaflet](https://leafletjs.com) (BSD-2-Clause); tiles © [OpenStreetMap contributors](https://www.openstreetmap.org/copyright) (ODbL).
- [Bulma](https://bulma.io) (MIT), [htmx](https://htmx.org) (0BSD), Fira Sans and Fira Code (SIL OFL). Licences in `web/static/vendor/licenses`.
