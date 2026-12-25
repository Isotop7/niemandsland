---
title: D100 verification
---

# Van Rysel D100 verification script

[Back to index](index.md)

**Status: not yet run on a physical Van Rysel D100.** The protocol code has
only run against the simulated trainer in the test suite. Results go in the
[Result](#result) section at the bottom once someone runs this script on a
real trainer; until then, treat every section as unverified on hardware.

This script verifies it against a physical Van Rysel D100. It needs a browser with Web Bluetooth (Chrome or Edge) on `https://127.0.0.1:8443`, the trainer powered on, and ideally a heart rate strap.

Keep the exported Bluetooth log local. It contains device names and full GATT traffic; do not upload it anywhere.

`GET /verify` runs this script as a guided wizard: one step per section below, a
countdown when a step's checks are all green, and a JSON report that holds every
check with its log line plus the whole Bluetooth log. It is reachable from the
**Verify** button in the topbar and works with any trainer that speaks the
standard Fitness Machine Service, not just the D100. A step the trainer cannot
take is skipped with the reason in the report, and a rejected simulation
command falls back to target resistance; the ERG targets and the resistance
level come from the trainer's reported ranges. The report is only as good as
the log capture — keep it local too.

## Before starting

1. Start the app: `task run` (or the built binary).
2. Open the *Bluetooth data* sheet in the desk tray and press **Logging off** so it reads **Logging on**. Turning it on starts capture; leave it on for the whole session.
3. Confirm the settings dialog has the expected rider weight, bike weight, maximum grade, rolling resistance and FTP (optional).

## 1. Connect and inspect features

1. Press **Connect** on the Trainer chip and pick the D100.
2. Expected: chip shows the device name and state `on`; the status line includes `control held`.
3. Pass evidence in the log:
   - `gatt connected` for the trainer, then `feature decoded` with `machine:` and `target:` lists.
   - `control point notifications on`.
   - A `control tx` for `0x00 request control` and a matching `control rx` indication `0x80 0x00 0x01`.
   - The device info reads (manufacturer, model, firmware) if the trainer offers them.
4. Record which target features the D100 lists, especially `indoor bike simulation`, `resistance target`, `power target` and `spin down`.
5. Failure case: if control is refused (`control not permitted` or similar), the trainer chip shows **Retry control** and the hint says control was not granted. Press **Retry control** once and note the response. Confirm the app does not retry in a loop by itself.

## 2. Spin down calibration

Only available when the feature list includes `spin down` and the rider is idle.

1. Open the collapsed **Calibration** section in the Control panel. Press **Start spin down**.
2. Expected command: `control tx` for `0x13 0x01` (spin down control, start).
3. Expected indication: `control rx` for `0x80 0x13 0x01` (accepted). A failure result means the trainer refused; record the result code.
4. Expected status notifications (`Fitness Machine Status` 0x14):
   - `0x14 0x01` spin down requested,
   - possibly `0x14 0x04` user intervention required (follow the trainer's prompt: pedal up, then coast),
   - terminal `0x14 0x02` success or `0x14 0x03` error.
5. After a terminal result the log should show the app neutralising the trainer (a simulation/resistance write) through the same queue.
6. Confirm the result is shown in the Control section and remembered under the trainer name after reloading the page.
7. Repeat once using **Cancel spin down** while a spin down is running: expect `0x13 0x02`, no success record, and the progress stops.
8. If the D100 does not advertise `spin down`, the button stays disabled with a reason such as “This trainer does not advertise spin down calibration.” Record that as the result for this section; nothing else is expected.
9. Disconnect the trainer (or switch it off) while a spin down is running: expect a cancellation reason, no success record, and the Start button available again after reconnect.

## 3. ERG mode

1. Select the **ERG** mode tab, set target power to 150 W, press **Start**.
2. Expected: a `control tx` for `0x05` (set target power), matching indication, and the trainer's reported power settling near 150 W.
3. Step the power control **+10 W** twice; expect two `0x05` writes with rising targets and matching indications.
4. Pause: expect stop/pause write (`0x08 0x02`) and indication; live speed stops advancing. Resume: expect start/resume write (`0x07`) and control re-established without a new request control.
5. Attempt to switch mode while paused: the mode tabs are disabled. Confirm the ride name and summary do not change.
6. Finish manually, then **Keep riding**: ride returns to paused; resume works.

## 4. Route grade simulation

1. Plan or load a route with a climb (the route card shows a climb count).
2. Start a **Route** ride with the Trainer source.
3. Expected: periodic `control tx` for `0x11` (set indoor bike simulation parameters) with wind 0, the route grade, rolling resistance and wind resistance; matching indications. The grade in the writes moves with the route profile.
4. If the trainer answers not supported, the app logs the fallback and sends `0x04` (target resistance) mapped onto the trainer's resistance range instead. Record which path the D100 takes.
5. Use the power trim −10/+10 W and confirm the grade in the writes changes; the recorded samples keep the true route grade.
6. Watch for control timeouts: a timeout appears as `no response after 4000 ms`, then the link is quarantined and reconnects. Record how often this happens and whether 4 s is long enough for the D100.

## 5. Free resistance

1. Select **Free** with **Manual** resistance, set a level (for example 2.0), press **Start**.
2. Expected: `0x04` write with the resistance value and matching indication; live resistance reflects it.
3. Stop or pause; expect the trainer to be neutralised.

## 6. Reconnect and power cycle

1. Start a trainer ride, then switch the D100 off (or walk out of range) for about 10 seconds.
2. Expected: trainer chip goes to `error` with a reconnect message; the ride pauses and records a stop event; the reconnect timers back off 2, 4, 8, 16 s then repeat every 30 s.
3. Switch the trainer back on. Expected: automatic gatt reconnect without the chooser, control requested once (`0x00`), and the ride stays paused.
4. Press **Resume**: the first target is sent again (the app clears its last acknowledged key on control transitions). If control was not granted, Resume is refused with a message instead of sending a failing write every second.
5. Check the log for duplicate GATT connections or a late `gattserverdisconnected` from the old link tearing down the new one.

## 7. Incompatible device check (if possible)

If a second Bluetooth device that is not an FTMS trainer is available, try connecting it once: expect one visible error and no repeating reconnect timer. Not required for the D100 itself.

## 8. Finish, restore and save

1. Finish a ride, and in the summary dialog test **Keep riding**, then finish again.
2. Save. Expected: `POST /api/rides` returns 201 and the rides list shows the ride.
3. To test the duplicate protection: finish a ride, block the save response (for example stop the server after the request is sent, or use a stalled network), reload the page, and choose **Restore**. The finished ride should reopen its summary with the same ID; pressing Save again must not create a second ride.
4. Open **History**: the ride appears in the totals, weekly charts and ride list; clicking it opens the saved card; the pencil renames it inline.
5. Check the FIT file downloads and the summary JSON contains the new fields (`timeZone`).

## Evidence checklist

Attach the exported Bluetooth log and a short note per section. For each claimed pass the reviewer must find in the log:

- trainer connection, `feature decoded`, control request/indication, and every control refusal;
- `tx`/`rx` pairs for each command used (0x00, 0x04, 0x05, 0x07, 0x08, 0x11, 0x13) with matching indications;
- calibration `0x13` write, accepted indication, each `0x14` status notification and the terminal result;
- reconnect attempts with delays, their outcomes, and the control re-request after reconnect;
- any `no response` timeout, the resulting link quarantine and reconnect;
- the ride save request and response, and the restored ride's ID (same as the original on retry).

A section passes only when the log shows the write and the matching indication/status, not merely when the trainer moved.

## Result

Fill this in after running the script, or say explicitly that it is still open.

| Field | Value |
|---|---|
| Date | |
| Trainer and firmware | |
| Browser and OS | |
| Sections passed | |
| Sections failed or blocked | |
| Notes | |

Keep the exported Bluetooth log and the FIT file local unless you have removed device names and addresses. Add a short note per failed section referencing the log line.

When this table is filled, update [docs/status.md](status.md) to say the protocol has been verified on a physical D100 (with the date) instead of stating that it has only run against the simulator.

