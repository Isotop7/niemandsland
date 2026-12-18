# Security Policy

## Supported versions

Niemandsland has no server component exposed to the internet by design; it
is meant to run on localhost or a trusted network. Fixes go to the latest
release and to `main`.

## Reporting a vulnerability

Do not open a public issue for a vulnerability.

Use GitHub's private vulnerability reporting on this repository:
**Security → Report a vulnerability**. If that is not available, open a
draft security advisory or contact the maintainer listed on the repository
profile.

Please include:

- the version or commit you tested;
- the browser and operating system;
- the steps to reproduce;
- what you expect to happen and what happens instead;
- any log or screenshot, with device names and addresses removed if you
  would rather keep them private.

## Scope

In scope:

- the HTTP server, its guards and headers (`internal/server`), path and ID
  handling, the stores under `internal/`, the BRouter/Photon clients and the
  private-address dialer (`internal/geo`), TLS certificate handling, the FIT
  encoder, and the Web Bluetooth code in `web/static/js/`.
- the CSP, the same-origin guard and the allowed-hosts check.

Out of scope:

- the fact that there is no login: the app is documented to be reachable
  only from localhost or a network you trust;
- public BRouter, Photon and OpenStreetMap tile services, which are used at
  fair-use pace;
- issues in vendored libraries (`web/static/vendor`), unless the app exposes
  them through a change in its own code.

## Disclosure

Please give time to fix the issue before you publish it. A fix will be
released and the report credited unless you prefer otherwise.
