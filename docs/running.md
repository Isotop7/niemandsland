---
title: Running
---

# Running

[Back to index](index.md)

## Run

Prebuilt binaries for Linux (amd64, arm64), macOS (arm64) and Windows (amd64) are attached to each [GitHub release](https://github.com/Isotop7/niemandsland/releases/latest). Download one, `chmod +x` it, and run it directly — no Go needed.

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
| `--demo` | `NL_DEMO` | off | Serve the demo: simulated trainer, sample route and route planning limited per client address (6 route plans, 3 loop suggestions and 20 place searches a minute), no hardware. Planning needs outbound HTTPS to BRouter and Photon. Uses `data-demo` unless `--data` is given, and refuses a directory that is not empty and not a demo directory |
| `--ble` | `NL_BLE` | `browser` | Bluetooth mode: `browser` (Web Bluetooth in the page), `server` (the host's BlueZ adapter) or `auto` (server when the adapter answers and is powered, else browser) |
| `--ble-adapter` | `NL_BLE_ADAPTER` | `hci0` | BlueZ adapter name for `--ble server` mode; list adapters with `bluetoothctl list` |
| `--auth-token` | `NL_AUTH_TOKEN` | empty | Shared secret required on every request: a bearer token (`Authorization: Bearer <token>`) or the session cookie from `/login`; empty disables authentication |

A flag wins over an environment variable, which wins over the default. An empty variable counts as unset. Booleans accept `true/false`, `1/0`, `yes/no` and `on/off`; lists are comma-separated. Flags use two dashes and accept `--name value` or `--name=value`; single-dash flags are rejected. `--help` prints the same reference. `NIEMANDSLAND_ALLOW_PRIVATE_BROUTER` still works as a deprecated fallback when `NL_ALLOW_PRIVATE_BROUTER` is unset.

App has no login by default. Anyone who can reach its address can read, delete and change everything: rides, routes, settings, and the BRouter address the server fetches from. Keep it on localhost or a network you trust. Every request must carry an allowed Host header, and state-changing requests must be same-origin, which blocks DNS rebinding from another web page. Reach from phone on same network: start with `--addr 0.0.0.0:8443`, open `https://<ip>:8443`, and add that name or IP with `--allowed-hosts`; generated certificate cover the addresses of the machine running the app, phone warn about it. Use certificate browser already trust? Pass own with `--cert` and `--key`, or put reverse proxy in front and let it end TLS.

To require a secret on a shared network, start with `--auth-token <token>` (or `NL_AUTH_TOKEN`). Every request except `/healthz`, `/login`, `/manifest.webmanifest`, `/sw.js`, `/offline` and the PWA icons and screenshots under `/static/icons/` and `/static/screenshots/` then answers 401 without the bearer token or a session cookie, other static files and `/tiles/` included. An htmx request gets `HX-Redirect: /login` so a lapsed tab lands on the sign-in page. The browser signs in once at `https://<ip>:8443/login` and gets an HttpOnly, Secure, SameSite=Strict cookie valid 30 days; `POST /logout` clears it and drops cached pages. Sign-in attempts are limited to 10 a minute per client address. The token is never logged and never appears in the page. The Host and same-origin guard runs before the auth check.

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

Every push to `main` publishes an image to GitHub Container Registry as `ghcr.io/isotop7/niemandsland`, tagged `latest` and `sha-<short commit>`. The package is public, so the commands below work without a login:

```sh
docker pull ghcr.io/isotop7/niemandsland:latest
docker run --rm -p 8443:8443 -v "$PWD/data:/data" ghcr.io/isotop7/niemandsland:latest
```

The image is built for `linux/amd64` and `linux/arm64`, so it runs on Raspberry Pi and arm64 NAS devices too.

Pull requests to `main` build the image and start it once, but not publish it. Tests, static analysis and the browser test run first; the image is built only when they all pass, and a push to `main` is published only after the smoke test of that exact image succeeds.

## Server-side Bluetooth

With `--ble server` the host's Bluetooth adapter does the GATT work and the page drives it over an event stream, so browsers without Web Bluetooth — Safari, iPadOS, a phone against a headless machine — can ride the trainer. The ride engine, the FTMS and Click protocols and the Bluetooth data panel are the same; only the link lives on the server. `--ble auto` probes the adapter at startup and falls back to browser mode with the reason in the log and the page's boot data. Demo mode always stays on browser mode. Hosts with several adapters pick one with `--ble-adapter` (default `hci0`).

The host needs:

1. **BlueZ running**: `bluetoothd` active, the adapter not blocked by rfkill (`rfkill list`), usually `systemctl enable --now bluetooth`.
2. **BlueZ ≥ 5.64** (Debian 12, Ubuntu 24.04, Alpine 3.20+): the packaged D-Bus policy already allows sending to `org.bluez`. On older BlueZ add `/etc/dbus-1/system.d/niemandsland.conf`:

   ```xml
   <busconfig>
     <policy group="bluetooth">
       <allow send_destination="org.bluez"/>
     </policy>
   </busconfig>
   ```

3. **A D-Bus user matching the process uid**: the bus resolves the peer's uid through the host's `/etc/passwd`; a uid with no entry there is refused and the app only sees a timeout. Run as an existing host user, or create the uid the process uses.

With Docker, mount only the system bus socket and run as a uid that exists on the host:

```sh
docker run --rm -p 8443:8443 \
  -v "$PWD/data:/data" \
  -v /run/dbus/system_bus_socket:/run/dbus/system_bus_socket \
  --user 1000:1000 \
  ghcr.io/isotop7/niemandsland:latest --ble server
```

No `--network host`, no `--privileged`, no device mounts: the app talks to `bluetoothd` over the socket, and `bluetoothd` on the host touches the adapter. The container does not need the `bluez` package. `--group-add <gid of bluetooth>` is only needed for the older-BlueZ policy above.

One adapter serves one rider at a time, and the Click and the trainer still cannot share one host BLE session — the same limits as in the browser. Server mode is Linux only; other platforms report the mode as unavailable and stay on browser mode. Like the browser path, it has been run against simulated trainers only, not a physical D100.
