# Niemandsland

A bike home trainer controller for the browser. Plan a route, ride it on a
smart trainer that follows the route's gradient, and keep the ride as a FIT
file for Strava. No game layer: route profile, live numbers, recording.

Built for the Van Rysel D100, but it speaks the standard Bluetooth Fitness
Machine Service, so any FTMS trainer should work.

## What it does

- **Routes**: address search (Photon) and bike routing with elevation
  (BRouter). Both are free and need no API key. The profile is resampled to
  equal 20 m steps and smoothed, so the resistance changes gradually.
- **Trainer control** over Web Bluetooth (FTMS):
  - *Route*: the trainer simulates the gradient of the route at your
    position.
  - *ERG*: hold a target power.
  - *Free*: hold a resistance level, or follow one of two time-based grade
    profiles: *Rolling hills* (flat and climb blocks for a set duration) and
    *Staged intervals* (flat, rising or pyramid, with optional warm-up and
    cool-down). A workout ends by itself and is saved.
- **Sensors**: heart rate strap (Bluetooth HRS) and an optional cadence
  sensor (CSC). Every field the trainer sends is shown, and the raw packets
  are one click away.
- **Recording**: one sample per second. When the ride ends, the server
  writes a FIT file; download it and upload it to Strava.
- **Map**: the route on a dark map, with start, finish and your position.
  The zoom is set in metres (100 m up to 50 km, or the whole route) and
  stays there while the map follows you.
- **Time estimate**: the route card shows how long the route takes at the
  power set in the settings.
- **Extras**: saved routes, ride list, an autosave in the browser so a
  reload does not lose a ride, and a screen wake lock while riding.

## Requirements

- Go 1.22 or newer. The server uses only the standard library.
- A Chromium-based browser: Chrome, Edge or Opera on a computer or Android
  phone. Web Bluetooth does not exist in Firefox or Safari. On Linux it is
  still experimental: enable `chrome://flags/#enable-experimental-web-platform-features`.
- A trainer with Bluetooth FTMS, and a Bluetooth heart rate strap if you
  want heart rate in the recording.

## Run

```sh
task run
```

That is the same as `go run ./cmd/niemandsland`. Then open
<https://127.0.0.1:8443>.

The first start creates a self-signed certificate in `data/tls`, so the
browser shows a warning once: choose *Advanced*, then *Proceed*. The app
serves HTTPS only, because Web Bluetooth needs a secure page.

If you would rather not click through the warning, `task trust` adds the
certificate to the certificate stores of the Chromium-based browsers it
finds (it needs `certutil` from nss-tools). Restart the browser afterwards;
`task untrust` removes it again. The handshake errors such a browser logs
before that are normal for a certificate it does not trust yet.

To build a binary instead:

```sh
task build
./niemandsland -addr 127.0.0.1:8443 -data data
```

| Flag | Default | Meaning |
|---|---|---|
| `-addr` | `127.0.0.1:8443` | Address to listen on |
| `-data` | `data` | Directory for routes, rides and settings |
| `-photon` | public Photon | Geocoder base URL |
| `-cert` | `data/tls/cert.pem` | TLS certificate file |
| `-key` | `data/tls/key.pem` | TLS private key file |

The app has no login, so keep it on localhost. To reach it from a phone on
the same network, start it with `-addr 0.0.0.0:8443` and open
`https://<ip>:8443`; the generated certificate covers this machine's
addresses, and the phone will warn about it. To use a certificate the
browser already trusts, pass your own with `-cert` and `-key`.

`task` lists everything else: `build`, `test`, `test:js`, `check`, `e2e`,
`trust`, `untrust`, `clean`. The run tasks take `ADDR` and `DATA`
variables, for example `task run ADDR=0.0.0.0:8443`. Without go-task
installed, use the `go` commands shown here.

## Use

1. **Connect** the trainer, and the heart rate strap if you have one. If the
   trainer does not show up, use *Scan all* next to it.
2. **Plan a route**: type a start and a destination, pick the suggestions,
   choose a bike profile, *Plan route*. Or load a saved route.
3. Pick the mode, press **Start**. The trainer follows the route. **Pause**
   and **Resume** hold the ride; **Finish** saves it.
4. Press **Download FIT file** and upload it in Strava under *My
   Activities, Upload*.

The map under the elevation profile follows the rider. **−** and **+**
change the zoom step (100 m, 200 m, 500 m, 1 km, 2 km, 5 km, 10 km,
20 km, 50 km, or the whole route); **Route** goes straight back to the
whole route from any step. Dragging the map looks around; **Recentre**
on the map follows the rider again. Pointing at the map puts a circle
on the route line and moves the circle on the height profile; pointing
at the profile moves the circle on the map too. The profile colours
climbs, flat stretches and descents.

The *Bluetooth data* panel shows the last trainer packet as hex with its
flags and parsed fields, plus a log of every command sent to the trainer.
It is the first place to look if a device behaves differently.

## How the gradient is applied

- The profile is resampled to 20 m steps. Elevation is averaged over 60 m
  either side, extended by point reflection at the ends so a steady slope
  stays unbiased. Grade comes from central differences.
- Once per second the grade at the current distance is clamped to the
  maximum in the settings and to the trainer's own inclination range, eased
  towards (60 % of the difference per step), and sent with *Set Indoor Bike
  Simulation Parameters*: wind 0, grade, rolling resistance, and a wind
  resistance coefficient of 0.0044 kg/m per kilogram of rider and bike.
- If the trainer refuses that command, the app switches to *Set Target
  Resistance Level* with the grade mapped linearly to the range.
- Distance follows the speed the trainer reports. If it reports none, speed
  is calculated from power.
- Reaching the end of the route saves the ride.

Settings are in the *Settings* dialog: rider and bike weight, maximum
simulated grade, rolling resistance, the power for time estimates, the
BRouter address, and the map tiles. The BRouter address can point at your
own instance, for example `http://localhost:17777/brouter`.

The default map needs no key: the dark Stadia map, which is served without
one as long as the app runs on this computer. Reaching the app from
another computer makes the provider ask for a key. Open *How to* next to
*Map* in the settings to see how to add one: paste the tile URL with
`{key}` where the key belongs, add the key and the attribution the
provider asks for. For example:

```
https://api.maptiler.com/maps/darkmatter/256/{z}/{x}/{y}.png?key={key}
https://tiles.stadiamaps.com/tiles/alidade_smooth_dark/{z}/{x}/{y}{r}.png?api_key={key}
```

The app fetches the tiles itself and caches them in `data/tiles`, so the
key stays in `data/settings.json` and never reaches the browser. A tile
seen once is served from the cache, also without a network. Tile URLs
must use HTTPS.

Caching what you look at is fine with the public tile services; bulk
downloading an area is not (see the [OSM tile usage policy](https://operations.osmfoundation.org/policies/tiles/)).

## Files on disk

```
data/
  settings.json          rider, bike, limits, BRouter address, map tiles
  tls/cert.pem           self-signed certificate (created on first start)
  tls/key.pem            its private key, readable by the owner only
  tiles/                 cached map tiles, one directory per tile provider
  routes/<id>.json       saved routes with their profile
  rides/<id>.json        ride summary
  rides/<id>.fit         FIT file
```

A certificate that is about to expire is replaced on the next start.

## Project layout

```
cmd/niemandsland/    entry point
internal/fit/        FIT file encoder
internal/geo/        profile builder, BRouter and Photon clients
internal/routes/     route model and store
internal/ride/       ride model, summary, FIT export, store
internal/settings/   settings model and store
internal/chart/      geometry of the elevation chart
internal/tlscert/    self-signed certificate
internal/tiles/      map tile proxy and disk cache
internal/server/     HTTP handlers, templates, middleware
web/                 templates, CSS, JavaScript, vendored assets
                     (map.js holds the map and its zoom steps)
e2e/                 browser test with simulated Bluetooth devices
Taskfile.yml         task run, build, test, check, e2e, clean
```

The server renders HTML and htmx swaps fragments (routes, suggestions,
rides, settings). JavaScript is only used for what the server cannot do:
Web Bluetooth, the live readouts, the ride loop, the chart cursor and the
map.

## Tests

```sh
task test       # go test ./...
task test:js    # node --test web/static/js/{ftms,sim,map}.test.js
```

The Go tests cover the FIT encoder (including a round trip through a small
reader), the profile builder, both upstream clients against fake servers,
the stores, the certificate and every HTTP handler. The JavaScript tests
cover the FTMS packet parser, the control point commands, the simulation
helpers and the map zoom maths; they need Node 18 or newer and are not
required to run the app.

The browser test drives the real app in Chromium with a simulated FTMS
trainer and heart rate strap. It plans a route against the public services,
rides, saves, downloads the FIT file and checks the map, the time
estimate, layout, touch targets and icon placement at four screen sizes.
It needs Playwright, which is not a dependency of the app:

```sh
npm i --no-save playwright && npx playwright install chromium
task e2e
```

`task e2e` starts the app on port 8444 with its own data directory, runs
`e2e/e2e.js` and stops the app again. Screenshots go to `e2e/screenshots`.

## Status and limits

- The protocol code follows the Bluetooth SIG Fitness Machine Service 1.0
  specification and the GATT characteristic definitions. It has been run
  against a simulated trainer in Chromium, **not yet against a physical
  D100**. If the trainer behaves differently, the *Bluetooth data* panel
  shows what it sends and what it answers.
- FIT files were checked with an independent decoder (Python `fitparse`,
  with CRC validation). They have not been uploaded to Strava from here.
- The page is a secure context over the self-signed certificate, which is
  what Web Bluetooth requires. The headless Linux browser used for the
  tests has no Bluetooth API, so real devices are untested.
- Keep the tab in the foreground while riding. Browsers throttle timers in
  background tabs.
- The map needs internet access the first time an area is shown; the app
  caches tiles in `data/tiles`, so seen areas work offline. Without a
  cached tile the route line and your position are still drawn. The
  default tiles come from CARTO (OpenStreetMap data); a keyed provider can
  be set in the settings.
- There is no ANT+ support.
- The public BRouter and Photon instances are meant for fair use. Plan
  routes at a human pace, or run your own.

## Credits

- Routing and elevation: [BRouter](https://brouter.de), © Arndt Brenschede.
- Address search: [Photon](https://photon.komoot.io) by Komoot.
- Both use OpenStreetMap data, © OpenStreetMap contributors (ODbL).
- Map: [Leaflet](https://leafletjs.com) (BSD-2-Clause); tiles from
  [Stadia Maps](https://stadiamaps.com/) on OpenStreetMap data.
- [Bulma](https://bulma.io) (MIT), [htmx](https://htmx.org) (0BSD), Fira Sans
  and Fira Code (SIL OFL). Licences are in `web/static/vendor/licenses`.
