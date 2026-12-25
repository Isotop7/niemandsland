---
title: Status and limits
---

# Status and limits

[Back to index](index.md)

- Protocol code follow Bluetooth SIG Fitness Machine Service 1.0 specification and GATT characteristic definitions. Run against simulated trainer in Chromium only; a physical Van Rysel D100 has **not** been verified yet. The script and the Bluetooth-log evidence to review are in [docs/d100-verification.md](d100-verification.md); the result table there is empty until someone runs it. Trainer behave differently? Turn on logging in the *Bluetooth data* panel and download the full traffic.
- FIT files checked with independent decoder (Python `fitparse`, with CRC validation). Route rides are written as virtual rides (`sub_sport` 58) so Strava has the track and the right type; free and ERG rides stay indoor cycling. How Strava classifies a hand-uploaded file is not documented by Strava and was not verified here.
- Route position comes from the route profile, not from a GPS receiver, so the track is the planned line at the rider's speed. The ride mode is fixed once a ride starts, including while paused, and a restored ride whose route has not reloaded waits for it or is discarded rather than changing mode.
- Page is secure context over self-signed certificate, which is what Web Bluetooth require. Headless Linux browser used for tests has no Bluetooth API, so real devices untested.
- Server-side Bluetooth (`--ble server`, issue #86) move the GATT links to the host's BlueZ adapter so browsers without Web Bluetooth can ride. Linux only, one rider per adapter, and untested against real hardware like the browser path; the unit tests drive a fake central, not a D-Bus stub of BlueZ.
- Keep tab in foreground while riding. Browsers throttle timers in background tabs.
- Map need internet access first time area shown; app cache tiles in `data/tiles`, so seen area work offline. Without cached tile route line and your position still drawn. Tiles come from OpenStreetMap, need no key.
- No ANT+ support.
- Public BRouter and Photon instances meant for fair use. Plan routes at human pace, or run own. One *Suggest loops* press sends up to six rounds of routing, one at a time.
