---
title: Usage
---

# Using Niemandsland

[Back to index](index.md)

## Use

1. **Connect** trainer, and heart rate strap, cadence sensor or power meter if have one. Open **Devices** in the header to see every device row, its state and battery, and **Trainer details** for manufacturer, model, firmware, the ranges the trainer reports, the control state and the last spin-down result. Trainer not show up? Use *Scan all* next to it. A connected power meter is what the recording, live power tile and averages use; the trainer still controls resistance. If the power meter drops, the trainer's reading takes over again.
2. **Plan a route**: type start and destination, pick suggestions, choose bike profile, *Plan route*. Star next to a field opens favourite places: pick one to fill the field, or give it a name and *Save* to keep what is in the field. Saved places stay on the server, usable in From, Via and To. Or load saved route. Only want a loop? Set the From field, choose length and intensity, press *Suggest loops*. The crosshair button next to From fills it with your current position.
3. Pick mode, press **Start**. Trainer follow route. **Pause** and **Resume** hold ride; **Finish** ends it and opens a summary with **Save** and **Discard**.
4. Press **Download FIT file**, upload in Strava under *My Activities, Upload*. Or set up **Dreeve** (see below) to upload directly from Niemandsland.

Map under elevation profile follow rider and light/dark theme. **−** and **+** change zoom step (100 m, 200 m, 500 m, 1 km, 2 km, 5 km, 10 km, 20 km, 50 km, or whole route); **Route** go straight back to whole route from any step. Dragging map look around; **Recentre** on map follow rider again. Point at map put circle on route line and move circle on height profile; point at profile move circle on map too. Profile colour climbs, flat stretches, descents.

*Bluetooth data* panel show last trainer packet as hex with its flags and parsed fields, plus log of every command sent to trainer. Press **Logging off** to record everything the app sees over Bluetooth — every notification, control point write and reply with timings, connection reads, reconnects and swallowed errors — then **Copy** or **Download** it as a text file. Recording stays on across reloads; during a ride it opens as a panel under the elevation profile, from the **Logging** button in the Control panel head. First place look if device behave differently.

While a ride runs on a wide screen the page becomes a cockpit that fits the screen without scrolling: the live numbers in one strip, each tile only shown while it has a value and the shown tiles filling the width, the elevation profile beside the map, and the controls in a column that keeps Pause and Finish in reach. The planning view fits the same way: the planner sits under the profile and map, and **Saved routes**, **Rides** and **Bluetooth data** wait in a tray at the bottom; click one to open its list over the workspace, Escape to close. On a phone or tablet the numbers stick to the top and Pause and Finish stay pinned to the bottom.

While a ride is running or paused: **Space** pause or resume; **↑** and **↓** adjust power by 10 W (the same as −10 / +10); **F** toggle fullscreen; **L** start a new lap; **E** finish the ride and open the summary, Escape back to paused; **?** or **H** open the shortcut help dialog. The **?** button in the Control panel head opens the same dialog on a touch screen, and says when the keys apply. The shortcut line sits under the Control panel head in the cockpit and hides in short windows. Keys are ignored while typing, with Ctrl, Alt, Meta or Shift (except ? and H), and while Settings, the trainer details, the summary or the shortcut dialog or the ride tools drawer is open; a focused button keeps Space for itself.

## Suggested loops

The planner has two tabs: *Plan a route* and *Suggest a route*. From is shared; each tab has its own fields. Start point comes from the From field (typed, picked, a favourite, or *current position*). Length: a stepper from 5 to 100 km in 5 km steps, starting at 20 km. Intensity: easy, moderate, hard.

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

## Dreeve upload

Niemandsland can upload saved ride FIT files to a self-hosted [Dreeve](https://docs.dreeve.app) instance, either on demand or automatically.

- Set the Dreeve address and upload mode in *Settings*. The API key comes from the environment only: `NL_DREEVE_API_KEY` (or `--dreeve-api-key`). It is never stored in `settings.json`, never shown in the UI, and never logged.
- Upload modes: **Off** (default), **On demand** (an *Upload to Dreeve* button on each ride), or **Automatic** (every saved ride is uploaded in the background; a Dreeve failure never affects the save).
- A *Check Dreeve import* button queries the import status of a previously uploaded ride. Nothing polls; the status is fetched on demand.
- Saving settings validates the URL and key against the instance's `GET /api/v1/status` and refuses an instance that answers `canUpload: false`.
- A Dreeve on localhost or a private network needs `--allow-private-dreeve` or `NL_ALLOW_PRIVATE_DREEVE=true`, independent of the BRouter flag.
- Rides left pending a upload (process exit, Dreeve unreachable) are retried at startup when the mode is *Automatic*.

## How the gradient is applied

- Profile resampled to 20 m steps. Elevation averaged over 60 m either side, extended by point reflection at ends so steady slope stay unbiased. Grade from central differences.
- Once per second grade at current distance clamped to maximum in settings and to trainer's own inclination range, eased towards (60 % of difference per step), sent with *Set Indoor Bike Simulation Parameters*: wind 0, grade, rolling resistance, wind resistance coefficient of 0.0044 kg/m per kilogram of rider and bike.
- Trainer refuse that command → app switch to *Set Target Resistance Level* with grade mapped linearly to range.
- Distance follow speed trainer report. Report none? Speed calculated from power.
- Reach end of route save ride.

Settings in *Settings* dialog: rider and bike weight, maximum simulated grade, rolling resistance, power for time estimates, optional FTP, units, BRouter address, Dreeve address and upload mode, auto-pause, live power average, sound cues. Auto-pause is off by default: when on, a ride pauses itself after 3 s below 1 km/h (or a missing speed reading with cadence 0) and resumes when you pedal again; rides played at reference power never pause themselves. Live power average is off by default too: when on, the Power tile, its zone and the live chart tip show the mean of the last three 1 s samples, while recorded rides, the FIT file and the summary averages stay raw. Sound cues are off by default: when on, free profiles and workouts play one beep 3 s before a step ends, countdown beeps at 3, 2 and 1 s left on hard steps (an interval's on or climb segment, or a workout watt step at or above the FTP setting; without an FTP no workout step is hard), two beeps at a change and three at the end; nothing is played while off. Units switches the display between metric (km, m, km/h) and imperial (mi, ft, mph); stored routes, rides, settings and the FIT and GPX files stay metric. BRouter address can point at a public instance; a private or localhost instance (e.g. `http://localhost:17777/brouter`) needs `--allow-private-brouter` or `NL_ALLOW_PRIVATE_BROUTER=true`, and the dialer refuses private addresses resolved from a public hostname. Saved settings that become unreadable show a warning and must be reset explicitly from Settings; a normal save never overwrites them.

Map use the standard [OpenStreetMap](https://www.openstreetmap.org/copyright) tiles. Need no key and work from any address, local computer or reverse proxy. There is one style; the dark theme inverts the tiles in CSS. App fetch tiles itself and cache them in `data/tiles/osm`, so a tile seen once is served from cache, also without network. The old Stadia cache in `data/tiles/light` and `data/tiles/dark` is no longer used and can be deleted.

Cache what you look at fine with public tile services; bulk download area not (see [OSM tile usage policy](https://operations.osmfoundation.org/policies/tiles/)).
