/*
 * Ride engine: the ride state machine, the route simulation that drives
 * the trainer, recording at one sample per second, and a local autosave so
 * a reload does not lose a ride in progress.
 */
(function (root) {
  'use strict';

  const BLE = root.BLE;
  const SIM = root.SIM;
  const PROFILES = root.PROFILES;
  const WORKOUTS = root.WORKOUTS;

  const AUTOSAVE_KEY = 'niemandsland.autosave.v1';
  const TICK_MS = 250;
  const SAMPLE_MS = 1000;
  const CONTROL_MS = 1000;
  const AUTOSAVE_MS = 10000;
  const MIN_TIMER_MS = 1000;
  // A save that never answers must not trap the cockpit in "Saving…".
  const SAVE_TIMEOUT_MS = 15000;
  // A trainer that stops notifying without dropping the link must not keep
  // integrating its last speed into the distance.
  const SENSOR_STALE_MS = 3000;
  // The settings' power for time estimates doubles as the reference power of
  // a ride without a trainer.
  const DEFAULT_REF_POWER = 150;
  const MIN_REF_POWER = 20;
  const MAX_REF_POWER = 1000;
  // The rider's power adjustment: ±300 W covers any route, and a damped speed
  // reference keeps the grade trim from oscillating between control steps.
  const TRIM_MAX_W = 300;
  const TRIM_SPEED_ALPHA = 0.3;
  const TRIM_SPEED_MS = 1000;
  // Auto-pause: the rider has stopped when the speed sits below this, or on
  // a speed dropout when the cadence reads 0. The delay absorbs a short
  // trainer dropout instead of pausing on one missing notification.
  const AUTO_PAUSE_SPEED_KMH = 1;
  const AUTO_PAUSE_MS = 3000;
  // Audio cues lead a step change by this many seconds: a soft step gets one
  // warning beep at the lead, a hard step one beep per remaining second.
  const CUE_LEAD_S = 3;
  // The 3 s power average spans one recorded sample per second; a wider gap
  // between samples (a pause, a stalled tab) starts a fresh window.
  const AVG_SAMPLE_GAP_MS = 1500;

  const listeners = {};
  function on(evt, fn) {
    (listeners[evt] = listeners[evt] || []).push(fn);
  }
  function emit(evt, payload) {
    const list = listeners[evt] || [];
    for (let i = 0; i < list.length; i++) {
      try {
        list[i](payload);
      } catch (err) {
        console.error('listener for "' + evt + '" failed', err);
      }
    }
  }

  let settings = {
    riderKg: 75,
    bikeKg: 10,
    maxGrade: 10,
    crr: 0.004,
    cw: 0.374,
    estPowerW: DEFAULT_REF_POWER,
    units: 'metric',
    autoPause: false,
    powerAvg3s: false,
    ftpW: 0,
    soundCues: false,
  };

  // Latest sensor values. Trainer values are cleared when it disconnects
  // so stale numbers are never shown as live.
  const live = {
    speed: null, // km/h
    speedAt: null, // when the speed was reported
    power: null, // W
    powerAt: null, // when the power was reported
    cadence: null, // rpm from the trainer
    cadenceAt: null, // when the trainer cadence was reported
    trainerHr: null, // bpm from the trainer
    energy: null, // kcal
    resistance: null,
    strapHr: null, // bpm from the heart rate strap
    sensorCadence: null, // rpm from a cadence sensor
    sensorCadenceAt: null, // when the cadence sensor reported
    sensorPower: null, // W from a power meter
    sensorPowerAt: null, // when the power meter reported
  };

  // RR intervals (ms) from the heart rate strap since the last sample.
  const RR_MIN_MS = 200;
  const RR_MAX_MS = 3000;
  const RR_MAX = 16;
  let rrPending = [];

  function fresh(at, now) {
    return at != null && (now == null ? Date.now() : now) - at <= SENSOR_STALE_MS;
  }

  // Cadence with its age: a sensor that stopped notifying has no reading.
  function cadenceReading(now) {
    if (live.cadence != null && fresh(live.cadenceAt, now)) return live.cadence;
    if (live.sensorCadence != null && fresh(live.sensorCadenceAt, now)) return live.sensorCadence;
    return null;
  }

  // Auto-pause needs evidence from the bike: a fresh speed below the
  // threshold, or a speed dropout with cadence 0. A ride that never got a
  // real speed reading (a reference playback) never pauses itself.
  function looksStopped(now) {
    if (!state.hasSpeedReading) return false;
    if (live.speed != null && fresh(live.speedAt, now)) return live.speed < AUTO_PAUSE_SPEED_KMH;
    return cadenceReading(now) === 0;
  }

  // The rider is pedalling again: a fresh speed at or above the threshold,
  // or a cadence reading above 0.
  function looksMoving(now) {
    if (live.speed != null && fresh(live.speedAt, now) && live.speed >= AUTO_PAUSE_SPEED_KMH) return true;
    const cadence = cadenceReading(now);
    return cadence != null && cadence > 0;
  }

  // Reported once per failure streak, so a ride nothing can save does not
  // hide the fact that it is no longer recoverable.
  let autosaveFailed = false;

  const state = {
    // finished waits for the rider to save or discard the ride.
    status: 'idle', // idle | running | paused | finished | saving
    // Why the ride is paused: 'manual' or 'auto'. Only an automatic pause
    // resumes by itself when the rider pedals again.
    pauseReason: null, // manual | auto | null
    // When the ride first looked stopped; cleared whenever it moves again.
    autoPauseSince: null,
    // Set once a real speed reading arrives. A ride that never gets one (a
    // reference playback) has simulated speed and never auto-pauses.
    hasSpeedReading: false,
    mode: 'route', // route | erg | free
    // What drives a route ride: the trainer, or a fixed reference power when
    // no trainer is used. Fixed at the start of a ride.
    source: 'trainer', // trainer | reference
    refPowerW: DEFAULT_REF_POWER, // set on the plan screen, frozen by the ride
    route: null,
    dist: 0, // metres, odometer of the ride
    elapsedMs: 0,
    timerMs: 0,
    startedAt: 0,
    samples: [],
    events: [],
    // The rider's lap marks, one per lap() press: the timestamp of the
    // closing sample of each finished lap. The lap in progress starts at
    // startedAt or the last mark and uses the stats recorded since then.
    laps: [],
    lapStats: SIM.newStats(),
    stats: SIM.newStats(),
    lastWall: 0,
    lastSampleAt: 0,
    lastControlAt: 0,
    lastAutosaveAt: 0,
    sentGrade: null,
    // A grade ride (route or profile) is eased by the rider's power
    // adjustment: trimSpeed is the damped speed the trim is converted at.
    powerTrim: 0,
    trimSpeed: null,
    lastTrimSpeedAt: 0,
    ergTarget: 150,
    resistance: 2,
    // The free-mode profile: its preset, the rider's parameters and the
    // built segment list. The segment clock only runs while riding in free
    // mode, so a pause or another mode suspends the workout.
    profilePreset: null, // 'hills' | 'intervals' | null
    profileParams: null,
    profile: null,
    profileSeconds: 0,
    // A structured workout from the library, free-mode only. Its steps
    // drive the trainer: a watt step steers the ERG target, a grade step
    // the simulation. The clock runs with moving time, like the profile's.
    workout: null,
    workoutSource: null,
    workoutSeconds: 0,
    // The rider's ±10 W offset against the current step's watt target.
    workoutOffsetW: 0,
    simUnsupported: false,
    controlError: '',
    controlMissing: false,
    // One control exchange at a time; the trainer is polled once a second and
    // a slow answer must not stack a queue behind it.
    controlInFlight: false,
    // The last command actually acknowledged, so an unchanged target is not
    // re-sent and does not need an indication.
    lastControlKey: null,
    resumeRouteId: null,
    // Why the ride ended and what it recorded: frozen when finish() runs, so
    // the summary in the dialog is what gets saved even minutes later.
    finishReason: null,
    summary: null,
  };

  function round(v, digits) {
    const f = Math.pow(10, digits);
    return Math.round(v * f) / f;
  }

  // The server's ID shape (YYYYMMDD-HHMMSS-xxxx, UTC). Choosing it here once
  // per ride makes a retried save idempotent instead of a second ride.
  function newRideID(ms) {
    const d = new Date(ms || Date.now());
    function pad(n) {
      return (n < 10 ? '0' : '') + n;
    }
    const stamp = String(d.getUTCFullYear()) + pad(d.getUTCMonth() + 1) + pad(d.getUTCDate())
      + '-' + pad(d.getUTCHours()) + pad(d.getUTCMinutes()) + pad(d.getUTCSeconds());
    const bytes = [0, 0];
    if (root.crypto && typeof root.crypto.getRandomValues === 'function') {
      bytes[0] = root.crypto.getRandomValues(new Uint8Array(1))[0];
      bytes[1] = root.crypto.getRandomValues(new Uint8Array(1))[0];
    } else {
      bytes[0] = Math.floor(Math.random() * 256);
      bytes[1] = Math.floor(Math.random() * 256);
    }
    return stamp + '-' + bytes.map(function (b) {
      return (b < 16 ? '0' : '') + b.toString(16);
    }).join('');
  }

  function isReference() {
    return state.source === 'reference' && state.mode === 'route';
  }

  // A ride that has ended cannot be changed any more.
  function locked() {
    return state.status === 'saving' || state.status === 'finished';
  }

  // The trainer is not consulted on a reference ride: only the strap and the
  // cadence sensor can contribute.
  function currentHr() {
    if (isReference()) return live.strapHr;
    return live.strapHr != null ? live.strapHr : live.trainerHr;
  }

  function currentCadence() {
    if (isReference()) return live.sensorCadence;
    return live.cadence != null ? live.cadence : live.sensorCadence;
  }

  // A connected power meter is the recorded power source; the trainer's
  // reading is the fallback when it is absent or has gone quiet.
  function currentPower(now) {
    if (live.sensorPower != null && fresh(live.sensorPowerAt, now)) return live.sensorPower;
    if (live.power != null && fresh(live.powerAt, now)) return live.power;
    return null;
  }

  // The optional 3 s average for the live Power readout: the mean of the last
  // three recorded 1 s samples. A sample without a power reading, or a pause
  // gap between samples, ends the window, so a dropped trainer or a paused
  // ride never keeps an old number on screen.
  function avgPower3() {
    const samples = state.samples;
    let sum = 0;
    let n = 0;
    for (let i = samples.length - 1; i >= 0 && n < 3; i--) {
      const p = samples[i].power;
      if (typeof p !== 'number' || !Number.isFinite(p)) break;
      if (n > 0 && samples[i + 1].ts - samples[i].ts > AVG_SAMPLE_GAP_MS) break;
      sum += p;
      n++;
    }
    return n > 0 ? sum / n : null;
  }

  // The power shown live on the tile, the power zone and the chart tip. With
  // the setting off, or before a sample exists, it is the raw reading. The
  // mean is rounded once so the number on the tile and the zone it tints
  // never disagree.
  function shownPower(now) {
    const raw = currentPower(now);
    if (!settings.powerAvg3s || raw == null) return raw;
    const avg = avgPower3();
    return avg == null ? raw : Math.round(avg);
  }

  // Speed of the reference playback: the grade at the current position and a
  // fixed power, with the same clamp as the route estimate.
  function referenceSpeed() {
    const grade = state.route ? SIM.at(state.route, state.dist).grade : 0;
    return SIM.referenceSpeed(
      state.refPowerW,
      grade,
      settings.riderKg + settings.bikeKg,
      settings.crr,
      settings.cw
    );
  }

  function currentSpeed() {
    if (isReference()) return referenceSpeed();
    // A stale reading is absent: the trainer stopped notifying, so the
    // distance must not keep growing at the last speed.
    if (live.speed != null && fresh(live.speedAt)) return live.speed / 3.6;
    const power = currentPower();
    if (power != null && power > 0) {
      const grade = targetGrade() || 0;
      return SIM.virtualSpeed(power, grade, settings.riderKg + settings.bikeKg, settings.crr, settings.cw);
    }
    return 0;
  }

  // The route position, only while the route is the thing being ridden.
  function position() {
    if (state.mode !== 'route' || !state.route) return null;
    return SIM.at(state.route, state.dist);
  }

  // Target grade of a free-mode profile while it is driving the trainer.
  function profileTarget() {
    if (state.mode !== 'free') return null;
    if (state.workout) {
      const wt = workoutTarget();
      return wt && wt.target.target === 'grade' ? wt.target.value : null;
    }
    if (!state.profile) return null;
    const at = PROFILES.at(state.profile, state.profileSeconds);
    return at ? at.segment.grade : null;
  }

  function workoutActive() {
    return state.mode === 'free' && !!state.workout;
  }

  // The current step of the active workout and its interpolated target.
  function workoutTarget() {
    if (!workoutActive()) return null;
    const at = WORKOUTS.at(state.workout, state.workoutSeconds);
    if (!at) return null;
    return { at: at, target: WORKOUTS.targetAt(at.segment, at.offset) };
  }

  // Whether the trainer is steered by a watt target right now: ERG mode, or
  // a workout step with a watt target.
  function ergMode() {
    if (state.mode === 'erg') return true;
    const wt = workoutTarget();
    return !!(wt && wt.target.target === 'watt');
  }

  // The ERG target the current workout step asks for, or null.
  function workoutWatt() {
    const wt = workoutTarget();
    if (!wt || wt.target.target !== 'watt') return null;
    const range = powerRange(BLE.capabilities());
    return SIM.clamp(Math.round(wt.target.value + state.workoutOffsetW), range.lo, range.hi);
  }

  // Keep the live ERG target on the step's watt target as a ramp moves it.
  function syncWorkoutWatts() {
    const watts = workoutWatt();
    if (watts == null) return;
    if (state.ergTarget !== watts) {
      state.ergTarget = watts;
      emit('target', watts);
    }
  }

  function targetGrade() {
    if (state.mode === 'route' && state.route) {
      return SIM.at(state.route, state.dist).grade;
    }
    return profileTarget();
  }

  /*
   * The speed the power trim is converted at: a running mean, updated once a
   * second. The measured speed follows every grade change, so feeding it raw
   * lets the trim and the trainer pump each other; the damping does not.
   */
  function updateTrimSpeed() {
    const now = Date.now();
    if (now - state.lastTrimSpeedAt < TRIM_SPEED_MS) return;
    state.lastTrimSpeedAt = now;
    const v = currentSpeed();
    if (!(v > 0)) return;
    state.trimSpeed = state.trimSpeed == null ? v : state.trimSpeed + (v - state.trimSpeed) * TRIM_SPEED_ALPHA;
  }

  /*
   * The grade the trainer is asked for: the profile grade clamped to the
   * limits, moved by the power trim, then clamped again. Trimming before the
   * final clamp lets a negative trim ease a route that is steeper than the
   * maximum grade; with the other order that case would do nothing.
   */
  function wantedGrade() {
    const grade = targetGrade();
    if (grade == null) return null;
    const cap = BLE.capabilities();
    const limits = SIM.gradeLimits(settings.maxGrade, cap.ranges ? cap.ranges.inclination : null);
    const base = SIM.clamp(grade, limits.lo, limits.hi);
    if (!state.powerTrim) return base;
    const trimmed = SIM.trimmedGrade(
      base,
      state.powerTrim,
      state.trimSpeed,
      settings.riderKg + settings.bikeKg,
      settings.crr
    );
    return SIM.clamp(trimmed, limits.lo, limits.hi);
  }

  // Timer events must fall inside the recorded span, so they share the
  // timestamp of the sample they accompany.
  function pushEvent(type, ts) {
    state.events.push({ ts: ts, type: type });
  }

  function recordSample(when) {
    const ts = when == null ? Date.now() : when;
    const s = { ts: ts, dist: round(state.dist, 2) };
    const pos = position();
    if (pos) {
      s.lat = round(pos.lat, 6);
      s.lon = round(pos.lon, 6);
      s.ele = round(pos.ele, 1);
      s.grade = round(pos.grade, 2);
    } else {
      // A profile has no geography; the grade it asked for is the record.
      const grade = profileTarget();
      if (grade != null) s.grade = round(grade, 2);
      // A workout watt step keeps its prescribed target beside the reading.
      const wt = workoutTarget();
      if (wt && wt.target.target === 'watt') s.targetW = Math.round(wt.target.value);
    }
    if (isReference()) {
      // The simulation is the record: one fixed power, the speed it allows.
      s.speed = round(referenceSpeed(), 3);
      s.power = Math.round(state.refPowerW);
    } else {
      const speedFresh = live.speed != null && fresh(live.speedAt, ts);
      const power = currentPower(ts);
      if (speedFresh || power != null) s.speed = round(currentSpeed(), 3);
      if (power != null) s.power = Math.round(power);
    }
    const cadence = currentCadence();
    if (cadence != null) s.cadence = Math.round(cadence);
    const hr = currentHr();
    if (hr != null) s.hr = Math.round(hr);
    if (rrPending.length) s.rr = rrPending.splice(0, rrPending.length);
    if (!isReference() && live.energy != null) s.energy = live.energy;
    state.samples.push(s);
    SIM.addSample(state.stats, s);
    SIM.addSample(state.lapStats, s);
    state.lastSampleAt = ts;
    return ts;
  }

  // --- trainer control -----------------------------------------------------

  function reportControlError(err) {
    state.controlError = err && err.message ? err.message : String(err);
    emit('control-error', state.controlError);
  }

  // Skip a command whose target has not changed since the last acknowledged
  // one: fewer writes, fewer indications to lose, quieter debug log.
  async function sendControl(key, write) {
    if (state.lastControlKey === key) return;
    await write();
    state.lastControlKey = key;
  }

  async function applyControl() {
    // A reference ride never drives a trainer, even if one connects mid-ride.
    if (isReference()) return;
    const cap = BLE.capabilities();
    if (!cap.connected || !cap.controlPoint) return;
    if (!BLE.control.hasControl()) {
      state.lastControlKey = null;
      if (!state.controlMissing) {
        state.controlMissing = true;
        reportControlError(new Error('The trainer has not granted control. Reconnect it or retry control.'));
      }
      return;
    }
    state.controlMissing = false;
    // A write that is still waiting for its indication must not collect a
    // second one; the next tick tries again.
    if (state.controlInFlight) return;
    state.controlInFlight = true;
    state.lastControlAt = Date.now();
    try {
      const wanted = wantedGrade();
      if (wanted != null) {
        // A route and a free-mode profile both drive the trainer by grade.
        updateTrimSpeed();
        const limits = SIM.gradeLimits(settings.maxGrade, cap.ranges ? cap.ranges.inclination : null);
        // Ease towards the target so the resistance never jumps.
        state.sentGrade = state.sentGrade == null ? wanted : state.sentGrade + (wanted - state.sentGrade) * 0.6;
        if (cap.simulation && !state.simUnsupported) {
          // 0.01 % is the protocol resolution; a coarser write loses part
          // of a 10 W step at speed.
          const grade = round(state.sentGrade, 2);
          try {
            await sendControl('sim:' + grade + ':' + settings.crr + ':' + settings.cw, function () {
              return BLE.control.setSimulation(0, grade, settings.crr, settings.cw);
            });
          } catch (err) {
            if (/not supported/i.test(err.message)) {
              // Remember the refusal and fall back to resistance below.
              state.simUnsupported = true;
            } else {
              throw err;
            }
          }
        }
        if (!cap.simulation || state.simUnsupported) {
          if (!cap.resistance) throw new Error('This trainer accepts no resistance commands.');
          const level = round(resistanceLevel(state.sentGrade, limits, cap), 1);
          await sendControl('res:' + level, function () {
            return BLE.control.setResistance(level);
          });
        }
      } else if (ergMode()) {
        if (!cap.power) throw new Error('This trainer has no power target.');
        const range = powerRange(cap);
        const watts = SIM.clamp(state.ergTarget, range.lo, range.hi);
        await sendControl('erg:' + watts, function () {
          return BLE.control.setPower(watts);
        });
      } else {
        if (!cap.resistance) throw new Error('This trainer has no resistance target.');
        await sendControl('res:' + state.resistance, function () {
          return BLE.control.setResistance(state.resistance);
        });
      }
      state.controlError = '';
    } catch (err) {
      reportControlError(err);
    } finally {
      state.controlInFlight = false;
    }
  }

  // The resistance range the trainer reports, or the FTMS default when it
  // reports none. A 0-100 trainer must not be driven on 0-10.
  function resistanceRange(cap) {
    const r = cap.ranges && cap.ranges.resistance;
    if (r && r.max > r.min) return { lo: r.min, hi: r.max };
    return { lo: 0, hi: 25.5 };
  }

  function powerRange(cap) {
    const r = cap.ranges && cap.ranges.power;
    if (r && r.max > r.min) return { lo: Math.max(0, r.min), hi: r.max };
    return { lo: 0, hi: 2000 };
  }

  function resistanceLevel(grade, limits, cap) {
    const range = resistanceRange(cap);
    return SIM.resistanceForGrade(grade, limits, range.lo, range.hi);
  }

  // Flat and free: 0 % grade and no wind, or no resistance on a trainer
  // without simulation.
  async function sendNeutral() {
    const cap = BLE.capabilities();
    if (cap.simulation && !state.simUnsupported) await BLE.control.setSimulation(0, 0, settings.crr, settings.cw);
    else if (cap.resistance) await BLE.control.setResistance(0);
    state.sentGrade = null;
    // The trainer is somewhere else now, so the next target is never a
    // duplicate of the last acknowledged one.
    state.lastControlKey = null;
  }

  async function applyNeutral() {
    if (isReference()) return;
    const cap = BLE.capabilities();
    if (!cap.connected || !cap.controlPoint) return;
    try {
      await sendNeutral();
    } catch (err) {
      reportControlError(err);
    }
  }

  /*
   * Back to the bike's defaults when a ride ends. Flat and free first, while
   * the trainer still takes targets, then stop and the FTMS reset. Every step
   * is best effort, so one refusal never keeps the next one from going out,
   * and a refusal here is not shown: the ride is over either way.
   */
  async function resetTrainer() {
    if (isReference()) return;
    const cap = BLE.capabilities();
    if (!cap.connected || !cap.controlPoint) return;
    try {
      await sendNeutral();
    } catch (err) {
      // The stop and the reset below still apply.
    }
    try {
      await BLE.control.stop();
    } catch (err) {
      // Already stopped, or the trainer dropped the control.
    }
    try {
      await BLE.control.reset();
    } catch (err) {
      // Nothing left to try.
    }
  }

  // --- tick ----------------------------------------------------------------

  /*
   * Whether the ride has looked stopped for long enough to pause. Only the
   * evidence in looksStopped counts; anything else clears the clock, so a
   * single missing notification never pauses a ride.
   */
  function autoPauseDue(now) {
    if (!settings.autoPause || isReference()) {
      state.autoPauseSince = null;
      return false;
    }
    if (!looksStopped(now)) {
      state.autoPauseSince = null;
      return false;
    }
    if (state.autoPauseSince == null) state.autoPauseSince = now;
    if (now - state.autoPauseSince < AUTO_PAUSE_MS) return false;
    state.autoPauseSince = null;
    return true;
  }

  /*
   * Pause the ride because the rider stopped pedalling. The engine state and
   * the neutral trainer command match a manual pause, but the FTMS stop or
   * pause opcode is not sent: a trainer that honours it stops streaming, and
   * the automatic resume watches the pedals through that stream.
   */
  function autoPause() {
    if (state.status !== 'running') return;
    state.status = 'paused';
    state.pauseReason = 'auto';
    pushEvent('stop', recordSample());
    if (!isReference()) {
      if (state.mode === 'route' || (state.mode === 'free' && (state.profile || state.workout))) applyNeutral();
    }
    autosave();
    emit('change', state.status);
  }

  // Pedalling again resumes an automatic pause. A manual pause stays until
  // the rider resumes it.
  function autoResume() {
    if (state.status !== 'paused' || state.pauseReason !== 'auto') return;
    if (!settings.autoPause || !looksMoving(Date.now())) return;
    try {
      resume();
    } catch (err) {
      // The trainer has not granted control again; the next tick retries and
      // the cockpit already shows the manual hint.
    }
  }

  // Audio cues are pure crossings of the moving segment clock: a pause
  // freezes the clock, so resuming cannot replay a cue. Only free profiles
  // and workouts emit; route and ERG rides stay silent.
  function emitThresholdCue(prevLeft, newLeft, hard) {
    if (hard) {
      // The smallest crossed threshold only: a stalled tab cannot stack tones.
      for (let k = 1; k <= CUE_LEAD_S; k++) {
        if (prevLeft > k && newLeft <= k) {
          emit('cue', 'count');
          return;
        }
      }
      return;
    }
    if (prevLeft > CUE_LEAD_S && newLeft <= CUE_LEAD_S) emit('cue', 'warn');
  }

  function emitProfileCues(prev, next) {
    if (!settings.soundCues || !state.profile) return;
    const total = state.profile.total;
    if (next >= total) {
      if (prev < total) emit('cue', 'end');
      return;
    }
    const a = PROFILES.at(state.profile, prev);
    const b = PROFILES.at(state.profile, next);
    if (!a || !b) return;
    if (b.index > a.index) {
      emit('cue', 'change');
      return;
    }
    const hard = b.segment.kind === 'on' || b.segment.kind === 'climb';
    emitThresholdCue(a.left, b.left, hard);
  }

  function emitWorkoutCues(prev, next) {
    if (!settings.soundCues || !state.workout) return;
    const total = state.workout.total;
    if (next >= total) {
      if (prev < total) emit('cue', 'end');
      return;
    }
    const a = WORKOUTS.at(state.workout, prev);
    const b = WORKOUTS.at(state.workout, next);
    if (!a || !b) return;
    if (b.index > a.index) {
      emit('cue', 'change');
      return;
    }
    let hard = false;
    if (b.segment.target === 'watt' && settings.ftpW > 0) {
      // Decide once per step from the target at the start of the countdown
      // window, so a ramp crossing FTP inside the last 3 s cannot warn first
      // and count second.
      const at = Math.max(0, b.segment.seconds - CUE_LEAD_S);
      const target = WORKOUTS.targetAt(b.segment, at);
      hard = !!target && target.value >= settings.ftpW;
    }
    emitThresholdCue(a.left, b.left, hard);
  }

  function tick() {
    const now = Date.now();
    if (state.status === 'paused') {
      autoResume();
      return;
    }
    if (state.status !== 'running') return;
    if (autoPauseDue(now)) {
      autoPause();
      return;
    }
    // Time follows the wall clock; distance only integrates short steps so a
    // suspended tab cannot teleport the rider along the route.
    const wallDt = Math.max(0, (now - state.lastWall) / 1000);
    const dt = Math.min(wallDt, 2);
    state.lastWall = now;
    // Elapsed follows the wall clock; moving time uses the same capped step
    // as the distance, so a stalled tick cannot make average speed wrong.
    state.elapsedMs += wallDt * 1000;
    state.timerMs += dt * 1000;
    state.dist += currentSpeed() * dt;
    // The workout clock is moving time in free mode: a pause freezes it and
    // another mode suspends it.
    const prevProfile = state.profileSeconds;
    const prevWorkout = state.workoutSeconds;
    if (state.mode === 'free' && state.profile) state.profileSeconds += dt;
    if (workoutActive()) {
      state.workoutSeconds += dt;
      syncWorkoutWatts();
    }
    if (state.mode === 'free' && state.profile) emitProfileCues(prevProfile, state.profileSeconds);
    if (workoutActive()) emitWorkoutCues(prevWorkout, state.workoutSeconds);

    if (now - state.lastSampleAt >= SAMPLE_MS) recordSample();
    if (!isReference() && now - state.lastControlAt >= CONTROL_MS) applyControl();
    if (now - state.lastAutosaveAt >= AUTOSAVE_MS) autosave();

    if (state.mode === 'route' && state.route && state.dist >= state.route.length) {
      emit('route-complete', { route: state.route });
      finish('route');
      return;
    }
    if (state.mode === 'free' && state.profile && state.profileSeconds >= state.profile.total) {
      emit('profile-complete', { profile: state.profile });
      finish('profile');
      return;
    }
    if (workoutActive() && state.workoutSeconds >= state.workout.total) {
      emit('workout-complete', { workout: state.workout });
      finish('workout');
    }
  }

  setInterval(tick, TICK_MS);

  // --- public actions ------------------------------------------------------

  function setRoute(route) {
    const next = route || null;
    // A running or paused ride keeps the route it started on. The one
    // exception is the restored ride asking for its own route: that fills in
    // the route it was paused without and must not undo its trim.
    const paused = state.status === 'paused';
    const resume = paused && state.route == null && next && next.id && next.id === state.resumeRouteId;
    // The same route, or the restored ride's own route coming back: neither
    // is a route swap, so neither resets the trim.
    const same = next && next.id && ((state.route && next.id === state.route.id)
      || (state.route == null && next.id === state.resumeRouteId));
    if (state.status !== 'idle' && !resume && !(paused && same)) return false;
    state.route = next;
    if (!state.route) state.resumeRouteId = null;
    if (!same) resetTrim();
    emit('route', state.route);
    return true;
  }

  function setMode(mode) {
    if (mode !== 'route' && mode !== 'erg' && mode !== 'free') return false;
    // The mode is fixed once a ride starts, including while paused: switching
    // would change the ride name and the meaning of its recorded samples.
    if (state.status !== 'idle') return false;
    state.mode = mode;
    // A profile ramps up from the flat once it starts driving.
    state.sentGrade = mode === 'free' && state.profile ? 0 : null;
    // A workout only belongs to free mode; leaving it returns to manual
    // resistance, so the chosen library entry no longer applies.
    if (mode !== 'free') clearWorkout();
    emit('mode', mode);
    return true;
  }

  /*
   * Choose what drives a route ride. Only while idle, so a ride cannot change
   * under the rider, and the choice is not kept: a saved ride returns to the
   * trainer, so playing a route without one is always deliberate.
   */
  function setSource(source) {
    if (source !== 'trainer' && source !== 'reference') return false;
    if (state.status !== 'idle') return false;
    if (source === state.source) return true;
    state.source = source;
    emit('source', source);
    return true;
  }

  /*
   * Choose the free-mode profile: a preset with the rider's parameters, or
   * null for manual resistance. Only while idle, so a workout cannot change
   * under the rider.
   */
  function setProfile(preset, params) {
    if (state.status !== 'idle') return false;
    if (preset !== 'hills' && preset !== 'intervals') preset = null;
    state.profilePreset = preset;
    state.profileParams = preset ? Object.assign({}, params || {}) : null;
    state.profile = preset ? PROFILES.build(preset, params, settings.maxGrade) : null;
    state.profileSeconds = 0;
    state.sentGrade = null;
    // A profile and a workout are both free-mode programmes: choosing a
    // profile drops the workout, including the return to manual resistance.
    clearWorkout();
    resetTrim();
    emit('profile', state.profile);
    return true;
  }

  function clearWorkout() {
    state.workout = null;
    state.workoutSource = null;
    state.workoutSeconds = 0;
    state.workoutOffsetW = 0;
    emit('workout', null);
  }

  /*
   * Choose a structured workout from the library for a free-mode ride. Only
   * while idle, so a workout cannot change under the rider. The workout
   * replaces a free-mode profile; manual resistance goes too, because the
   * steps drive the trainer. A watt target starts in ERG at its first step.
   */
  function setWorkout(raw) {
    if (state.status !== 'idle') return false;
    const built = raw && WORKOUTS ? WORKOUTS.build(raw) : null;
    if (!built) {
      if (state.workout) {
        clearWorkout();
        state.sentGrade = null;
        emit('profile', state.profile);
      }
      return !raw;
    }
    // A workout is a free-mode programme; picking one moves the ride there.
    if (state.mode !== 'free') setMode('free');
    state.workout = built;
    state.workoutSource = raw;
    state.workoutSeconds = 0;
    state.workoutOffsetW = 0;
    state.profilePreset = null;
    state.profileParams = null;
    state.profile = null;
    state.sentGrade = null;
    resetTrim();
    // The first step sets the initial target right away, so the cockpit
    // shows it before the ride starts.
    const wTarget = workoutTarget();
    if (wTarget && wTarget.target.target === 'watt') {
      const range = powerRange(BLE.capabilities());
      const watts = SIM.clamp(Math.round(wTarget.target.value), range.lo, range.hi);
      if (state.ergTarget !== watts) {
        state.ergTarget = watts;
        emit('target', state.ergTarget);
      }
    }
    emit('profile', state.profile);
    emit('workout', state.workout);
    return true;
  }

  function setErgTarget(watts) {
    // The trainer's own range decides what is accepted; a target above its
    // maximum would be refused every second.
    const range = powerRange(BLE.capabilities());
    if (workoutActive() && workoutWatt() != null) {
      // A workout step owns the ERG target; the rider's ±10 W steps move an
      // offset against the step, which later steps keep until Reset or a new
      // ride.
      const step = Math.round(watts) - (workoutWatt() - state.workoutOffsetW);
      state.workoutOffsetW = SIM.clamp(step, -TRIM_MAX_W, TRIM_MAX_W);
      syncWorkoutWatts();
      emit('target', state.ergTarget);
      return;
    }
    state.ergTarget = SIM.clamp(Math.round(watts), range.lo, range.hi);
    if (state.status === 'running' && state.mode === 'erg') applyControl();
    emit('target', state.ergTarget);
  }

  function setResistance(level) {
    const range = resistanceRange(BLE.capabilities());
    state.resistance = SIM.clamp(round(level, 1), range.lo, range.hi);
    if (state.status === 'running' && state.mode === 'free') applyControl();
    emit('target', state.resistance);
  }

  function resetTrim() {
    state.powerTrim = 0;
    state.trimSpeed = null;
    state.lastTrimSpeedAt = 0;
  }

  /*
   * The rider's -10 / +10 W control. ERG steps its target power, a reference
   * ride steps the power it plays at, and a grade ride (route or profile)
   * trims the grade so the trainer asks for that many watts more or less at
   * the current speed. Manual resistance has no grade to trim, so it is left
   * alone and returns false.
   *
   * In a workout the ERG step moves the rider's offset against the step, so
   * Reset returns the prescribed target and the offset carries into later
   * steps until a new ride starts.
   */
  function adjustPower(deltaW) {
    const step = Math.round(Number(deltaW));
    if (!Number.isFinite(step) || step === 0 || locked()) return false;
    if (workoutActive() && workoutWatt() != null) {
      state.workoutOffsetW = SIM.clamp(state.workoutOffsetW + step, -TRIM_MAX_W, TRIM_MAX_W);
      syncWorkoutWatts();
      if (state.status === 'running') applyControl();
      emit('target', state.ergTarget);
      return true;
    }
    if (state.mode === 'erg') {
      setErgTarget(state.ergTarget + step);
      return true;
    }
    if (isReference()) {
      state.refPowerW = refPower(state.refPowerW + step);
      emit('target', state.refPowerW);
      return true;
    }
    if (targetGrade() == null) return false;
    state.powerTrim = SIM.clamp(state.powerTrim + step, -TRIM_MAX_W, TRIM_MAX_W);
    if (state.status === 'running') applyControl();
    emit('target', state.powerTrim);
    return true;
  }

  function resetPower() {
    if (locked()) return false;
    if (workoutActive() && workoutWatt() != null) {
      if (!state.workoutOffsetW) return false;
      state.workoutOffsetW = 0;
      syncWorkoutWatts();
      if (state.status === 'running') applyControl();
      emit('target', state.ergTarget);
      return true;
    }
    if (state.mode === 'erg') return false;
    if (isReference()) {
      if (state.refPowerW === settings.estPowerW) return false;
      state.refPowerW = settings.estPowerW;
      emit('target', state.refPowerW);
      return true;
    }
    if (!state.powerTrim) return false;
    resetTrim();
    if (state.status === 'running') applyControl();
    emit('target', 0);
    return true;
  }

  // The settings field may be missing, zero or out of range; the engine keeps
  // a usable reference power without asking the rider again.
  function refPower(v) {
    const n = Number(v);
    return Number.isFinite(n) && n > 0 ? SIM.clamp(n, MIN_REF_POWER, MAX_REF_POWER) : DEFAULT_REF_POWER;
  }

  function setSettings(next) {
    if (!next) return;
    // How the reference power sits relative to the settings decides whether a
    // new estimate applies: an untouched value follows Settings, a rider's
    // adjustment on the plan screen survives an unrelated settings change.
    const wasEst = state.refPowerW === settings.estPowerW;
    settings = {
      riderKg: Number(next.riderKg),
      bikeKg: Number(next.bikeKg),
      maxGrade: Number(next.maxGrade),
      crr: Number(next.crr),
      cw: Number(next.cw),
      estPowerW: refPower(next.estPowerW),
      units: next.units === 'imperial' ? 'imperial' : 'metric',
      autoPause: !!next.autoPause,
      powerAvg3s: !!next.powerAvg3s,
      ftpW: Number(next.ftpW) > 0 ? Number(next.ftpW) : 0,
      soundCues: !!next.soundCues,
    };
    if (state.status === 'idle' && wasEst) state.refPowerW = settings.estPowerW;
    // A lower maximum grade narrows the profile; the clock keeps its place.
    if (state.profilePreset) {
      state.profile = PROFILES.build(state.profilePreset, state.profileParams, settings.maxGrade);
    }
    emit('settings', settings);
  }

  function resetRide() {
    state.dist = 0;
    state.profileSeconds = 0;
    state.workoutSeconds = 0;
    state.workoutOffsetW = 0;
    state.elapsedMs = 0;
    state.timerMs = 0;
    state.startedAt = 0;
    state.samples = [];
    state.events = [];
    state.laps = [];
    state.lapStats = SIM.newStats();
    state.stats = SIM.newStats();
    state.sentGrade = null;
    state.controlError = '';
    state.controlMissing = false;
    state.controlInFlight = false;
    state.lastControlKey = null;
    state.lastSampleAt = 0;
    state.lastControlAt = 0;
    state.lastAutosaveAt = 0;
    rrPending = [];
    state.finishReason = null;
    state.summary = null;
    state.pauseReason = null;
    state.autoPauseSince = null;
    state.hasSpeedReading = false;
  }

  function start() {
    if (state.status !== 'idle') return;
    const reference = isReference();
    if (reference) {
      // Without a trainer the route is the only thing to play; falling back
      // to a free ride would need one.
      if (!state.route) throw new Error('Load a route first.');
    } else {
      const cap = BLE.capabilities();
      if (!cap.connected) throw new Error('Connect a trainer first.');
      if (!cap.controlPoint) throw new Error('This trainer cannot be controlled.');
      if (!BLE.control.hasControl()) {
        throw new Error('The trainer has not granted control. Reconnect it or retry control.');
      }
      if (state.mode === 'route' && !state.route) {
        state.mode = 'free';
        emit('mode', 'free');
      }
    }
    resetRide();
    // A workout starts on its first step's target, whatever the rider last
    // set by hand.
    if (workoutActive()) syncWorkoutWatts();
    // The reference power is whatever the plan screen shows; setSettings()
    // leaves it alone once the ride is no longer idle, so a later settings
    // change cannot rewrite the recorded watts.
    // The first block of a profile or grade step starts gently: the easing
    // ramps from 0 %.
    if (state.mode === 'free' && (state.profile || state.workout)) state.sentGrade = 0;
    const now = Date.now();
    state.status = 'running';
    state.startedAt = now;
    state.lastWall = now;
    pushEvent('start', recordSample(now));
    if (!reference) {
      BLE.control.start().catch(function () {
        // The machine may already be running; the control commands matter more.
      });
      applyControl();
    }
    emit('change', state.status);
  }

  function pause() {
    if (state.status !== 'running') return;
    state.status = 'paused';
    state.pauseReason = 'manual';
    state.autoPauseSince = null;
    pushEvent('stop', recordSample());
    if (!isReference()) {
      BLE.control.pause().catch(reportControlError);
      if (state.mode === 'route' || (state.mode === 'free' && (state.profile || state.workout))) applyNeutral();
    }
    autosave();
    emit('change', state.status);
  }

  function resume() {
    if (state.status !== 'paused') return;
    if (state.mode === 'route' && !state.route) {
      // The route of a restored ride could not be loaded. Falling back to a
      // free ride would save the same samples under another name, so the
      // ride waits until its route is back or it is discarded.
      throw new Error('The route of this ride is not loaded. Load it again or discard the ride.');
    }
    if (!isReference() && !BLE.control.hasControl()) {
      throw new Error('The trainer has not granted control. Reconnect it or retry control.');
    }
    state.status = 'running';
    state.pauseReason = null;
    state.autoPauseSince = null;
    // After a pause the trainer is at the flat again, so ramp back up.
    if (state.mode === 'free' && state.profile) state.sentGrade = 0;
    if (state.mode === 'free' && state.workout) state.sentGrade = 0;
    const now = Date.now();
    state.lastWall = now;
    state.lastSampleAt = now;
    state.lastControlAt = 0;
    // The trainer was neutralised for the pause; the first target after the
    // resume must go out even if it matches the pre-pause one.
    state.lastControlKey = null;
    syncWorkoutWatts();
    pushEvent('start', now);
    if (!isReference()) {
      BLE.control.start().catch(function () {});
      applyControl();
    }
    emit('change', state.status);
  }

  // Close the current lap: remember its start and averages, then reset the
  // per-lap counters for the next one. Only a running ride has a lap to
  // close; the mark shares the timestamp of the sample it accompanies, so
  // it falls inside the recorded span like a timer event.
  function lap() {
    if (state.status !== 'running') return false;
    const prev = state.laps.length ? state.laps[state.laps.length - 1] : null;
    // The closing sample belongs to the lap that ends here, as the FIT lap
    // includes every sample up to its mark.
    const ts = recordSample();
    const power = SIM.stat(state.lapStats.power);
    const hr = SIM.stat(state.lapStats.hr);
    const cadence = SIM.stat(state.lapStats.cadence);
    const speed = SIM.stat(state.lapStats.speed);
    const totalTimer = Math.max(0, Math.round(state.timerMs));
    const totalElapsed = Math.max(0, Math.round(state.elapsedMs));
    state.laps.push({
      // The lap's own moving and elapsed time, not the ride totals.
      startedAt: prev ? prev.endMs : state.startedAt,
      endMs: ts,
      timerMs: Math.max(0, totalTimer - (prev ? prev.totalTimerMs : 0)),
      elapsedMs: Math.max(0, totalElapsed - (prev ? prev.totalElapsedMs : 0)),
      totalTimerMs: totalTimer,
      totalElapsedMs: totalElapsed,
      avgPower: power.avg,
      avgHr: hr.avg,
      avgCadence: cadence.avg,
      avgSpeed: speed.avg,
    });
    pushEvent('lap', ts);
    state.lapStats = SIM.newStats();
    return true;
  }

  function rideName() {
    let name;
    if (state.mode === 'route' && state.route) name = state.route.name;
    else if (state.mode === 'free' && state.workout) name = state.workout.name;
    else if (state.mode === 'free' && state.profile) name = state.profile.name;
    else if (isReference()) name = 'Reference power ride';
    else name = state.mode === 'erg' ? 'ERG ride' : 'Free ride';
    // The marker keeps a simulated ride apart from a real one in the list.
    return isReference() ? name + ' (reference power ' + Math.round(state.refPowerW) + ' W)' : name;
  }

  function payload() {
    // The identity comes from the summary, not from the live state: the
    // dialog can stay open while a route swaps or the settings change.
    const sum = state.summary || {};
    return {
      id: sum.id || '',
      name: sum.name || rideName(),
      routeId: sum.routeId || '',
      routeName: sum.routeName || '',
      source: sum.source || '',
      timerMs: Math.max(MIN_TIMER_MS, Math.round(sum.timerMs == null ? state.timerMs : sum.timerMs)),
      timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
      samples: state.samples,
      events: state.events,
    };
  }

  // What the dialog shows and what payload() freezes. Taken after the
  // closing sample, so a pause at the end is already part of it.
  function summarize(reason) {
    const power = SIM.stat(state.stats.power);
    const hr = SIM.stat(state.stats.hr);
    const cadence = SIM.stat(state.stats.cadence);
    const speed = SIM.stat(state.stats.speed);
    const climb = SIM.climb(state.samples);
    const route = state.mode === 'route' && state.route ? state.route : null;
    return {
      name: rideName(),
      reason: reason,
      routeId: route ? route.id : '',
      routeName: route ? route.name : '',
      // Only a route ride can be driven by the reference simulation; a free
      // or ERG ride started after that choice is still a trainer ride.
      source: isReference() ? 'reference' : 'trainer',
      timerMs: Math.round(state.timerMs),
      dist: state.dist,
      avgPower: power.avg,
      maxPower: power.max,
      avgHr: hr.avg,
      maxHr: hr.max,
      avgCadence: cadence.avg,
      maxCadence: cadence.max,
      avgSpeed: state.timerMs > 0 ? state.dist / (state.timerMs / 1000) : null,
      maxSpeed: speed.max,
      ascent: climb.ascent,
      descent: climb.descent,
      hasElevation: climb.hasElevation,
      samples: state.samples.length,
      laps: state.laps.length,
    };
  }

  /*
   * End the ride and wait for the rider: nothing is saved until save().
   * A closing sample is taken first, also after a pause, so the stop event
   * is covered; the trainer is paused and neutralised exactly like a pause.
   * reason is manual, route or profile; only a manual finish can be undone.
   */
  function finish(reason) {
    if (state.status !== 'running' && state.status !== 'paused') return false;
    state.status = 'finished';
    pushEvent('stop', recordSample());
    if (!isReference()) {
      BLE.control.pause().catch(reportControlError);
      if (state.mode === 'route' || (state.mode === 'free' && (state.profile || state.workout))) applyNeutral();
    }
    state.finishReason = reason === 'route' || reason === 'profile' || reason === 'workout' ? reason : 'manual';
    state.summary = summarize(state.finishReason);
    // One ID per ride, kept across retries of the save.
    state.summary.id = newRideID(state.startedAt || Date.now());
    autosave();
    emit('finished', state.summary);
    emit('change', state.status);
    return true;
  }

  // Back to the paused ride after a manual finish. A completed route or
  // workout has nowhere to go back to: the tick would end it again at once.
  function keepRiding() {
    if (state.status !== 'finished' || state.finishReason !== 'manual') return false;
    state.status = 'paused';
    state.pauseReason = 'manual';
    state.autoPauseSince = null;
    state.finishReason = null;
    state.summary = null;
    autosave();
    emit('change', state.status);
    return true;
  }

  async function save() {
    if (state.status !== 'finished' || !state.summary) return false;
    state.status = 'saving';
    emit('change', state.status);
    // Not awaited: the write queue keeps the order flat, stop, reset while
    // the ride is being saved. A reference ride never touched the trainer.
    if (!isReference()) resetTrainer();

    // A server or network that never answers must not leave the cockpit in
    // "Saving…": one deadline covers both the request and reading the body,
    // so a server that sends headers and then stalls cannot trap the dialog.
    const controller = typeof root.AbortController === 'function' ? new root.AbortController() : null;
    let timedOut = false;
    let timer = null;
    const deadline = new Promise(function (_, reject) {
      timer = setTimeout(function () {
        timedOut = true;
        if (controller) controller.abort();
        const err = new Error('The save timed out.');
        err.name = 'AbortError';
        reject(err);
      }, SAVE_TIMEOUT_MS);
    });
    const request = (async function () {
      const res = await fetch('/api/rides', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload()),
        signal: controller ? controller.signal : undefined,
      });
      let data;
      try {
        data = await res.json();
      } catch (err) {
        if (res.ok) throw new Error('The server sent an unreadable answer. The ride is still here.', { cause: err });
        data = {};
      }
      if (!res.ok) throw new Error(data.error || 'The ride could not be saved.');
      return data;
    })();
    try {
      const data = await Promise.race([request, deadline]);
      discardAutosave();
      resetRide();
      resetTrim();
      if (workoutActive()) syncWorkoutWatts();
      state.status = 'idle';
      emit('saved', data);
      // Back to the trainer: the next simulated ride is picked deliberately.
      if (state.source !== 'trainer') {
        state.source = 'trainer';
        emit('source', state.source);
      }
      emit('change', state.status);
      return true;
    } catch (err) {
      // Keep everything so the rider can try again (same ride ID, so the
      // server stores it once) or download it.
      state.status = 'finished';
      autosave();
      const aborted = timedOut || (err && err.name === 'AbortError');
      const message = aborted
        ? 'The save timed out. The ride is still here: try again or download it.'
        : (err && err.message ? err.message : String(err));
      emit('save-error', message);
      emit('change', state.status);
      return false;
    } finally {
      clearTimeout(timer);
    }
  }

  // The ride exactly as save() posts it, for download when the server cannot
  // be reached.
  function saveJSON() {
    return JSON.stringify(payload(), null, 2);
  }

  function discard() {
    if (state.status !== 'finished') return false;
    if (!isReference()) resetTrainer();
    discardAutosave();
    resetRide();
    resetTrim();
    if (workoutActive()) syncWorkoutWatts();
    state.status = 'idle';
    emit('discarded');
    if (state.source !== 'trainer') {
      state.source = 'trainer';
      emit('source', state.source);
    }
    emit('change', state.status);
    return true;
  }

  // --- autosave ------------------------------------------------------------

  function autosave() {
    state.lastAutosaveAt = Date.now();
    // "saving" is never stored: after a reload the request is gone, so the
    // ride waits as finished and the server's ID retry handles a duplicate.
    const status = state.status === 'running' || state.status === 'paused' || state.status === 'finished'
      ? state.status : (state.status === 'saving' ? 'finished' : 'paused');
    try {
      localStorage.setItem(AUTOSAVE_KEY, JSON.stringify({
        v: 2,
        savedAt: state.lastAutosaveAt,
        status: status,
        id: state.summary && state.summary.id ? state.summary.id : '',
        summary: state.summary,
        finishReason: state.finishReason,
        mode: state.mode,
        source: state.source,
        refPowerW: state.refPowerW,
        routeId: state.route ? state.route.id : state.resumeRouteId,
        routeName: state.route ? state.route.name : (state.summary && state.summary.routeName) || '',
        profilePreset: state.profilePreset,
        profileParams: state.profileParams,
        profileSeconds: state.profileSeconds,
        workout: state.workoutSource,
        workoutSeconds: state.workoutSeconds,
        workoutOffsetW: state.workoutOffsetW,
        powerTrim: state.powerTrim,
        ergTarget: state.ergTarget,
        resistance: state.resistance,
        dist: state.dist,
        elapsedMs: state.elapsedMs,
        timerMs: state.timerMs,
        startedAt: state.startedAt,
        samples: state.samples,
        events: state.events,
        laps: state.laps,
      }));
      autosaveFailed = false;
    } catch (err) {
      // Storage may be full or disabled. The ride is still in memory, but a
      // reload would lose it; say so instead of failing silently.
      if (!autosaveFailed) {
        autosaveFailed = true;
        emit('autosave-error', err);
      }
    }
  }

  function loadAutosave() {
    try {
      const raw = localStorage.getItem(AUTOSAVE_KEY);
      if (!raw) return null;
      const saved = JSON.parse(raw);
      if (!saved || (saved.v !== 1 && saved.v !== 2)
        || !Array.isArray(saved.samples) || saved.samples.length === 0) return null;
      return saved;
    } catch (err) {
      return null;
    }
  }

  function discardAutosave() {
    try {
      localStorage.removeItem(AUTOSAVE_KEY);
    } catch (err) {
      // Nothing to clear.
    }
  }

  // Restore a ride from an autosave. An active ride waits paused; a finished
  // ride reopens its summary with the original ID, so retrying Save cannot
  // create a second ride.
  function restore(saved) {
    if (state.status !== 'idle') return false;
    if (!saved || (saved.v !== 1 && saved.v !== 2)) return false;
    state.mode = saved.mode === 'erg' || saved.mode === 'free' ? saved.mode : 'route';
    // Older autosaves carry no source; they were trainer rides.
    state.source = state.mode === 'route' && saved.source === 'reference' ? 'reference' : 'trainer';
    state.refPowerW = refPower(saved.refPowerW);
    state.route = null;
    state.resumeRouteId = saved.routeId || null;
    // The workout continues at the step it had reached.
    state.profilePreset = saved.profilePreset === 'hills' || saved.profilePreset === 'intervals'
      ? saved.profilePreset : null;
    state.profileParams = state.profilePreset ? saved.profileParams || {} : null;
    state.profile = state.profilePreset
      ? PROFILES.build(state.profilePreset, state.profileParams, settings.maxGrade) : null;
    state.profileSeconds = Number(saved.profileSeconds) || 0;
    state.workout = null;
    state.workoutSource = null;
    state.workoutSeconds = 0;
    state.workoutOffsetW = 0;
    if (state.mode === 'free' && saved.workout && WORKOUTS) {
      state.workout = WORKOUTS.build(saved.workout);
      if (state.workout) {
        state.workoutSource = saved.workout;
        state.workoutSeconds = Number(saved.workoutSeconds) || 0;
        state.workoutOffsetW = SIM.clamp(Math.round(Number(saved.workoutOffsetW) || 0), -TRIM_MAX_W, TRIM_MAX_W);
      }
    }
    // Older autosaves carry no trim; the speed reference starts afresh.
    state.powerTrim = SIM.clamp(Math.round(Number(saved.powerTrim) || 0), -TRIM_MAX_W, TRIM_MAX_W);
    state.trimSpeed = null;
    state.lastTrimSpeedAt = 0;
    state.dist = Number(saved.dist) || 0;
    state.elapsedMs = Number(saved.elapsedMs) || 0;
    state.timerMs = Number(saved.timerMs) || 0;
    state.startedAt = Number(saved.startedAt) || 0;
    state.samples = saved.samples;
    state.events = Array.isArray(saved.events) ? saved.events : [];
    state.laps = Array.isArray(saved.laps) ? saved.laps : [];
    state.stats = SIM.newStats();
    for (let i = 0; i < state.samples.length; i++) SIM.addSample(state.stats, state.samples[i]);
    // The lap in progress continues from the last closed lap's closing
    // sample; a ride without closed laps counts from the start.
    state.lapStats = SIM.newStats();
    const lapStart = state.laps.length ? Number(state.laps[state.laps.length - 1].endMs) : 0;
    for (let i = 0; i < state.samples.length; i++) {
      if (state.samples[i].ts > lapStart) SIM.addSample(state.lapStats, state.samples[i]);
    }
    state.finishReason = null;
    state.summary = null;
    if (saved.v === 2) {
      if (Number.isFinite(Number(saved.ergTarget))) state.ergTarget = Number(saved.ergTarget);
      if (Number.isFinite(Number(saved.resistance))) state.resistance = Number(saved.resistance);
      if ((saved.status === 'finished' || saved.status === 'saving') && saved.summary) {
        state.finishReason = saved.finishReason || saved.summary.reason || 'manual';
        state.summary = saved.summary;
        // Older autosaves carry no source in the summary; derive it from the
        // restored ride, which already defaults to trainer when absent.
        if (!state.summary.source) state.summary.source = state.source;
        if (!state.summary.id && saved.id) state.summary.id = saved.id;
        state.status = 'finished';
      } else {
        state.status = 'paused';
      }
    } else {
      state.status = 'paused';
    }
    state.sentGrade = null;
    state.controlError = '';
    state.controlMissing = false;
    state.controlInFlight = false;
    state.lastControlKey = null;
    state.pauseReason = null;
    state.autoPauseSince = null;
    state.hasSpeedReading = false;
    emit('mode', state.mode);
    emit('source', state.source);
    emit('change', state.status);
    return true;
  }

  // What the UI needs of the running free-mode workout.
  function workoutView() {
    if (!workoutActive()) return null;
    const w = state.workout;
    const at = WORKOUTS.at(w, state.workoutSeconds);
    if (!at) return null;
    const target = WORKOUTS.targetAt(at.segment, at.offset);
    return {
      id: w.id,
      name: w.name,
      workoutName: w.name,
      total: w.total,
      steps: w.steps,
      seconds: Math.min(state.workoutSeconds, w.total),
      index: at.index,
      stepName: at.segment.name,
      label: WORKOUTS.label(at.segment),
      target: target.target,
      value: target.value,
      from: at.segment.from,
      to: at.segment.to,
      ramp: at.segment.from !== at.segment.to,
      grade: target.target === 'grade' ? target.value : null,
      left: at.left,
      round: at.segment.round,
      rounds: at.segment.rounds,
      offsetW: state.workoutOffsetW,
      finished: state.workoutSeconds >= w.total,
    };
  }

  // What the UI needs of the running free-mode profile.
  function profileView() {
    const p = state.profile;
    if (!p || state.mode !== 'free') return null;
    const at = PROFILES.at(p, state.profileSeconds);
    if (!at) return null;
    return {
      preset: state.profilePreset,
      name: p.name,
      total: p.total,
      count: p.segments.length,
      seconds: Math.min(state.profileSeconds, p.total),
      index: at.index,
      kind: at.segment.kind,
      label: PROFILES.label(at.segment),
      grade: at.segment.grade,
      left: at.left,
      round: at.segment.round || 0,
      rounds: p.params.rounds || 0,
      finished: state.profileSeconds >= p.total,
    };
  }

  function getState() {
    const route = state.route;
    const length = route ? route.length : 0;
    const pos = position();
    const reference = isReference();
    const riding = state.status !== 'idle';
    const power = SIM.stat(state.stats.power);
    const hr = SIM.stat(state.stats.hr);
    const cadence = SIM.stat(state.stats.cadence);
    const speed = SIM.stat(state.stats.speed);
    const lapPower = SIM.stat(state.lapStats.power);
    const lapHr = SIM.stat(state.lapStats.hr);
    const lapCadence = SIM.stat(state.lapStats.cadence);
    const lapSpeed = SIM.stat(state.lapStats.speed);
    const last = state.laps.length ? state.laps[state.laps.length - 1] : null;
    return {
      status: state.status,
      mode: state.mode,
      source: state.source,
      refPowerW: state.refPowerW,
      estPowerW: settings.estPowerW,
      units: settings.units,
      route: route,
      // The route a restored ride is waiting for; app.js lets exactly that
      // card through while the ride is paused without a route.
      resumeRouteId: state.resumeRouteId,
      dist: state.dist,
      length: length,
      remaining: route ? Math.max(0, length - state.dist) : 0,
      climbLeft: route ? SIM.climbLeft(route, state.dist) : 0,
      ele: pos ? pos.ele : null,
      grade: pos ? pos.grade : null,
      targetGrade: targetGrade(),
      elapsedMs: state.elapsedMs,
      timerMs: state.timerMs,
      avgPower: power.avg,
      maxPower: power.max,
      avgHr: hr.avg,
      maxHr: hr.max,
      avgCadence: cadence.avg,
      maxCadence: cadence.max,
      avgSpeed: state.timerMs > 0 ? state.dist / (state.timerMs / 1000) : null,
      maxSpeed: speed.max,
      // Laps: the closed ones, the lap in progress and, once one exists,
      // the previous lap's averages for comparison.
      laps: state.laps.length,
      lap: {
        timerMs: state.laps.length ? Math.max(0, Math.round(state.timerMs) - last.totalTimerMs) : Math.round(state.timerMs),
        elapsedMs: state.laps.length ? Math.max(0, Math.round(state.elapsedMs) - last.totalElapsedMs) : Math.round(state.elapsedMs),
        avgPower: lapPower.avg,
        avgHr: lapHr.avg,
        avgCadence: lapCadence.avg,
        avgSpeed: lapSpeed.avg,
      },
      lastLap: last ? {
        timerMs: last.timerMs,
        avgPower: last.avgPower,
        avgHr: last.avgHr,
        avgCadence: last.avgCadence,
        avgSpeed: last.avgSpeed,
      } : null,
      live: {
        // A reference ride shows what the simulation produces, not a trainer
        // reading, and nothing before it starts. A stale trainer reading is
        // shown as absent, like the distance treats it.
        power: reference ? (riding ? state.refPowerW : null) : shownPower(),
        hr: currentHr(),
        cadence: currentCadence(),
        speed: reference
          ? (state.status === 'running' ? round(referenceSpeed() * 3.6, 1) : null)
          : (live.speed != null && fresh(live.speedAt) ? live.speed : null),
        resistance: reference ? null : live.resistance,
        energy: reference ? null : live.energy,
      },
      ergTarget: state.ergTarget,
      powerTrim: state.powerTrim,
      effectiveGrade: wantedGrade(),
      sentGrade: state.sentGrade,
      resistance: state.resistance,
      profile: profileView(),
      workout: workoutView(),
      workoutOffsetW: state.workoutOffsetW,
      controlError: state.controlError,
      hasControl: BLE.control.hasControl(),
      samples: state.samples.length,
      finishReason: state.finishReason,
      pauseReason: state.pauseReason,
      autoPause: settings.autoPause,
      powerAvg3s: settings.powerAvg3s,
      soundCues: settings.soundCues,
      summary: state.summary,
    };
  }

  // --- sensor feed ---------------------------------------------------------

  BLE.on('bike', function (e) {
    const d = e.data;
    if (d.present.speed) {
      live.speed = d.speed;
      live.speedAt = Date.now();
      state.hasSpeedReading = true;
    }
    if (d.present.power) {
      live.power = d.power;
      live.powerAt = Date.now();
    }
    if (d.present.cadence) {
      live.cadence = d.cadence;
      live.cadenceAt = Date.now();
    }
    if (d.present.heartRate) live.trainerHr = d.heartRate;
    if (d.present.resistance) live.resistance = d.resistance;
    if (d.present.energy && d.energy != null) live.energy = d.energy;
  });

  BLE.on('hr', function (e) {
    live.strapHr = e.data.heartRate;
    // RR intervals are recorded with the next sample, so beats from a pause
    // do not leak into a resumed ride.
    if (state.status !== 'running' || !Array.isArray(e.data.rr)) return;
    for (let i = 0; i < e.data.rr.length; i++) {
      const ms = Math.round(e.data.rr[i] * 1000);
      if (ms >= RR_MIN_MS && ms <= RR_MAX_MS && rrPending.length < RR_MAX) rrPending.push(ms);
    }
  });

  BLE.on('csc', function (e) {
    if (e.cadence != null) {
      live.sensorCadence = e.cadence;
      live.sensorCadenceAt = Date.now();
    }
  });

  BLE.on('power', function (e) {
    if (e.power != null) {
      live.sensorPower = e.power;
      live.sensorPowerAt = Date.now();
    }
  });

  BLE.on('control', function (e) {
    state.lastControlKey = null;
    state.controlInFlight = false;
    if (!e.hasControl) {
      state.sentGrade = null;
      return;
    }
    state.controlMissing = false;
    state.controlError = '';
    if (state.status === 'running' && !isReference()) applyControl();
  });

  BLE.on('device', function (e) {
    if (e.state === 'on' || e.state === 'connecting') return;
    if (e.kind === 'trainer') {
      live.speed = live.power = live.cadence = live.trainerHr = live.energy = live.resistance = null;
      live.speedAt = live.powerAt = live.cadenceAt = null;
      state.sentGrade = null;
      // A reconnected trainer lost its targets with the link.
      state.lastControlKey = null;
      // A reference ride does not depend on the trainer; only a trainer ride
      // has to stop when it drops.
      if (state.status === 'running' && !isReference()) {
        state.status = 'paused';
        state.pauseReason = null;
        state.autoPauseSince = null;
        pushEvent('stop', recordSample());
        autosave();
        emit('change', state.status);
      }
    } else if (e.kind === 'hr') {
      live.strapHr = null;
      rrPending = [];
    } else if (e.kind === 'csc') {
      live.sensorCadence = null;
      live.sensorCadenceAt = null;
    } else if (e.kind === 'power') {
      live.sensorPower = null;
      live.sensorPowerAt = null;
    }
  });

  // The live chart reads the recorded samples. The array belongs to the
  // engine: callers must not keep it or mutate it.
  function getSamples() {
    return state.samples;
  }

  // The closed laps of the ride, each with the closing sample's timestamp
  // in endMs. Callers must not keep or mutate the array.
  function getLaps() {
    return state.laps;
  }

  root.Ride = {
    on: on,
    getState: getState,
    getSamples: getSamples,
    getLaps: getLaps,
    setRoute: setRoute,
    setMode: setMode,
    setSource: setSource,
    setErgTarget: setErgTarget,
    setResistance: setResistance,
    adjustPower: adjustPower,
    resetPower: resetPower,
    setProfile: setProfile,
    setWorkout: setWorkout,
    setSettings: setSettings,
    start: start,
    pause: pause,
    resume: resume,
    lap: lap,
    finish: finish,
    keepRiding: keepRiding,
    save: save,
    saveJSON: saveJSON,
    discard: discard,
    loadAutosave: loadAutosave,
    restore: restore,
    discardAutosave: discardAutosave,
  };
})(typeof globalThis !== 'undefined' ? globalThis : this);
