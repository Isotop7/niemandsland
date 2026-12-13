/*
 * Ride engine: the ride state machine, the route simulation that drives
 * the trainer, recording at one sample per second, and a local autosave so
 * a reload does not lose a ride in progress.
 */
(function (root) {
  'use strict';

  const BLE = root.BLE;
  const SIM = root.SIM;

  const AUTOSAVE_KEY = 'niemandsland.autosave.v1';
  const TICK_MS = 250;
  const SAMPLE_MS = 1000;
  const CONTROL_MS = 1000;
  const AUTOSAVE_MS = 10000;
  const MIN_TIMER_MS = 1000;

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

  let settings = { riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, cw: 0.374 };

  // Latest sensor values. Trainer values are cleared when it disconnects
  // so stale numbers are never shown as live.
  const live = {
    speed: null, // km/h
    power: null, // W
    cadence: null, // rpm from the trainer
    trainerHr: null, // bpm from the trainer
    energy: null, // kcal
    resistance: null,
    strapHr: null, // bpm from the heart rate strap
    sensorCadence: null, // rpm from a cadence sensor
  };

  const state = {
    status: 'idle', // idle | running | paused | saving
    mode: 'route', // route | erg | free
    route: null,
    dist: 0, // metres, odometer of the ride
    elapsedMs: 0,
    timerMs: 0,
    startedAt: 0,
    samples: [],
    events: [],
    stats: SIM.newStats(),
    lastWall: 0,
    lastSampleAt: 0,
    lastControlAt: 0,
    lastAutosaveAt: 0,
    sentGrade: null,
    ergTarget: 150,
    resistance: 2,
    simUnsupported: false,
    controlError: '',
    resumeRouteId: null,
  };

  function round(v, digits) {
    const f = Math.pow(10, digits);
    return Math.round(v * f) / f;
  }

  function currentHr() {
    return live.strapHr != null ? live.strapHr : live.trainerHr;
  }

  function currentCadence() {
    return live.cadence != null ? live.cadence : live.sensorCadence;
  }

  function currentSpeed() {
    if (live.speed != null) return live.speed / 3.6;
    if (live.power != null && live.power > 0) {
      const grade = targetGrade() || 0;
      return SIM.virtualSpeed(live.power, grade, settings.riderKg + settings.bikeKg, settings.crr, settings.cw);
    }
    return 0;
  }

  function position() {
    return state.route ? SIM.at(state.route, state.dist) : null;
  }

  function targetGrade() {
    if (state.mode !== 'route' || !state.route) return null;
    return SIM.at(state.route, state.dist).grade;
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
    }
    if (live.speed != null || live.power != null) s.speed = round(currentSpeed(), 3);
    if (live.power != null) s.power = Math.round(live.power);
    const cadence = currentCadence();
    if (cadence != null) s.cadence = Math.round(cadence);
    const hr = currentHr();
    if (hr != null) s.hr = Math.round(hr);
    if (live.energy != null) s.energy = live.energy;
    state.samples.push(s);
    SIM.addSample(state.stats, s);
    state.lastSampleAt = ts;
    return ts;
  }

  // --- trainer control -----------------------------------------------------

  function reportControlError(err) {
    state.controlError = err && err.message ? err.message : String(err);
    emit('control-error', state.controlError);
  }

  async function applyControl() {
    const cap = BLE.capabilities();
    if (!cap.connected || !cap.controlPoint) return;
    state.lastControlAt = Date.now();
    try {
      if (state.mode === 'route' && state.route) {
        const limits = SIM.gradeLimits(settings.maxGrade, cap.ranges.inclination);
        const wanted = SIM.clamp(targetGrade(), limits.lo, limits.hi);
        // Ease towards the target so the resistance never jumps.
        state.sentGrade = state.sentGrade == null ? wanted : state.sentGrade + (wanted - state.sentGrade) * 0.6;
        if (cap.simulation && !state.simUnsupported) {
          try {
            await BLE.control.setSimulation(0, round(state.sentGrade, 1), settings.crr, settings.cw);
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
          const level = SIM.resistanceForGrade(state.sentGrade, limits, 0, 10);
          await BLE.control.setResistance(round(level, 1));
        }
      } else if (state.mode === 'erg') {
        if (!cap.power) throw new Error('This trainer has no power target.');
        await BLE.control.setPower(state.ergTarget);
      } else {
        if (!cap.resistance) throw new Error('This trainer has no resistance target.');
        await BLE.control.setResistance(state.resistance);
      }
      state.controlError = '';
    } catch (err) {
      reportControlError(err);
    }
  }

  async function applyNeutral() {
    const cap = BLE.capabilities();
    if (!cap.connected || !cap.controlPoint) return;
    try {
      if (cap.simulation && !state.simUnsupported) await BLE.control.setSimulation(0, 0, settings.crr, settings.cw);
      else if (cap.resistance) await BLE.control.setResistance(0);
      state.sentGrade = null;
    } catch (err) {
      reportControlError(err);
    }
  }

  // --- tick ----------------------------------------------------------------

  function tick() {
    if (state.status !== 'running') return;
    const now = Date.now();
    // Time follows the wall clock; distance only integrates short steps so a
    // suspended tab cannot teleport the rider along the route.
    const wallDt = Math.max(0, (now - state.lastWall) / 1000);
    const dt = Math.min(wallDt, 2);
    state.lastWall = now;
    state.elapsedMs += wallDt * 1000;
    state.timerMs += wallDt * 1000;
    state.dist += currentSpeed() * dt;

    if (now - state.lastSampleAt >= SAMPLE_MS) recordSample();
    if (now - state.lastControlAt >= CONTROL_MS) applyControl();
    if (now - state.lastAutosaveAt >= AUTOSAVE_MS) autosave();

    if (state.mode === 'route' && state.route && state.dist >= state.route.length) {
      emit('route-complete', { route: state.route });
      finish();
    }
  }

  setInterval(tick, TICK_MS);

  // --- public actions ------------------------------------------------------

  function setRoute(route) {
    state.route = route || null;
    if (!state.route) state.resumeRouteId = null;
    emit('route', state.route);
  }

  function setMode(mode) {
    if (mode !== 'route' && mode !== 'erg' && mode !== 'free') return;
    state.mode = mode;
    state.sentGrade = null;
    if (state.status === 'running') applyControl();
    emit('mode', mode);
  }

  function setErgTarget(watts) {
    state.ergTarget = SIM.clamp(Math.round(watts), 0, 2000);
    if (state.status === 'running' && state.mode === 'erg') applyControl();
    emit('target', state.ergTarget);
  }

  function setResistance(level) {
    state.resistance = SIM.clamp(round(level, 1), 0, 25.5);
    if (state.status === 'running' && state.mode === 'free') applyControl();
    emit('target', state.resistance);
  }

  function setSettings(next) {
    if (!next) return;
    settings = {
      riderKg: Number(next.riderKg),
      bikeKg: Number(next.bikeKg),
      maxGrade: Number(next.maxGrade),
      crr: Number(next.crr),
      cw: Number(next.cw),
    };
    emit('settings', settings);
  }

  function resetRide() {
    state.dist = 0;
    state.elapsedMs = 0;
    state.timerMs = 0;
    state.startedAt = 0;
    state.samples = [];
    state.events = [];
    state.stats = SIM.newStats();
    state.sentGrade = null;
    state.controlError = '';
    state.lastSampleAt = 0;
    state.lastControlAt = 0;
    state.lastAutosaveAt = 0;
  }

  function start() {
    if (state.status !== 'idle') return;
    const cap = BLE.capabilities();
    if (!cap.connected) throw new Error('Connect a trainer first.');
    if (!cap.controlPoint) throw new Error('This trainer cannot be controlled.');
    if (state.mode === 'route' && !state.route) {
      state.mode = 'free';
      emit('mode', 'free');
    }
    resetRide();
    const now = Date.now();
    state.status = 'running';
    state.startedAt = now;
    state.lastWall = now;
    pushEvent('start', recordSample(now));
    BLE.control.start().catch(function () {
      // The machine may already be running; the control commands matter more.
    });
    applyControl();
    emit('change', state.status);
  }

  function pause() {
    if (state.status !== 'running') return;
    state.status = 'paused';
    pushEvent('stop', recordSample());
    BLE.control.pause().catch(reportControlError);
    if (state.mode === 'route') applyNeutral();
    autosave();
    emit('change', state.status);
  }

  function resume() {
    if (state.status !== 'paused') return;
    if (state.mode === 'route' && !state.route) {
      // The route of a restored ride could not be loaded.
      state.mode = 'free';
      emit('mode', 'free');
    }
    state.status = 'running';
    const now = Date.now();
    state.lastWall = now;
    state.lastSampleAt = now;
    state.lastControlAt = 0;
    pushEvent('start', now);
    BLE.control.start().catch(function () {});
    applyControl();
    emit('change', state.status);
  }

  function rideName() {
    if (state.route) return state.route.name;
    return state.mode === 'erg' ? 'ERG ride' : 'Free ride';
  }

  function payload() {
    return {
      name: rideName(),
      routeId: state.route ? state.route.id : '',
      routeName: state.route ? state.route.name : '',
      timerMs: Math.max(MIN_TIMER_MS, Math.round(state.timerMs)),
      timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
      samples: state.samples,
      events: state.events,
    };
  }

  async function finish() {
    if (state.status !== 'running' && state.status !== 'paused') return;
    state.status = 'saving';
    emit('change', state.status);
    // A closing sample, also after a pause, so the stop event is covered.
    pushEvent('stop', recordSample());
    BLE.control.stop().catch(function () {});
    BLE.control.reset().catch(function () {});

    try {
      const res = await fetch('/api/rides', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload()),
      });
      let data = {};
      try {
        data = await res.json();
      } catch (err) {
        data = {};
      }
      if (!res.ok) throw new Error(data.error || 'The ride could not be saved.');
      discardAutosave();
      resetRide();
      state.status = 'idle';
      emit('saved', data);
      emit('change', state.status);
    } catch (err) {
      // Keep everything so the rider can try again.
      state.status = 'paused';
      autosave();
      emit('save-error', err.message || String(err));
      emit('change', state.status);
    }
  }

  // --- autosave ------------------------------------------------------------

  function autosave() {
    state.lastAutosaveAt = Date.now();
    try {
      localStorage.setItem(AUTOSAVE_KEY, JSON.stringify({
        v: 1,
        savedAt: state.lastAutosaveAt,
        mode: state.mode,
        routeId: state.route ? state.route.id : state.resumeRouteId,
        routeName: state.route ? state.route.name : '',
        dist: state.dist,
        elapsedMs: state.elapsedMs,
        timerMs: state.timerMs,
        startedAt: state.startedAt,
        samples: state.samples,
        events: state.events,
      }));
    } catch (err) {
      // Storage may be full or disabled; the ride simply is not recoverable.
    }
  }

  function loadAutosave() {
    try {
      const raw = localStorage.getItem(AUTOSAVE_KEY);
      if (!raw) return null;
      const saved = JSON.parse(raw);
      if (!saved || saved.v !== 1 || !Array.isArray(saved.samples) || saved.samples.length === 0) return null;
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

  // Restore a ride from an autosave and wait in the paused state.
  function restore(saved) {
    if (state.status !== 'idle') return false;
    state.mode = saved.mode === 'erg' || saved.mode === 'free' ? saved.mode : 'route';
    state.route = null;
    state.resumeRouteId = saved.routeId || null;
    state.dist = Number(saved.dist) || 0;
    state.elapsedMs = Number(saved.elapsedMs) || 0;
    state.timerMs = Number(saved.timerMs) || 0;
    state.startedAt = Number(saved.startedAt) || 0;
    state.samples = saved.samples;
    state.events = Array.isArray(saved.events) ? saved.events : [];
    state.stats = SIM.newStats();
    for (let i = 0; i < state.samples.length; i++) SIM.addSample(state.stats, state.samples[i]);
    state.status = 'paused';
    state.sentGrade = null;
    state.controlError = '';
    emit('mode', state.mode);
    emit('change', state.status);
    return true;
  }

  function getState() {
    const route = state.route;
    const length = route ? route.length : 0;
    const pos = position();
    const power = SIM.stat(state.stats.power);
    const hr = SIM.stat(state.stats.hr);
    const cadence = SIM.stat(state.stats.cadence);
    const speed = SIM.stat(state.stats.speed);
    return {
      status: state.status,
      mode: state.mode,
      route: route,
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
      live: {
        power: live.power,
        hr: currentHr(),
        cadence: currentCadence(),
        speed: live.speed,
        resistance: live.resistance,
        energy: live.energy,
      },
      ergTarget: state.ergTarget,
      resistance: state.resistance,
      controlError: state.controlError,
      hasControl: BLE.control.hasControl(),
      samples: state.samples.length,
    };
  }

  // --- sensor feed ---------------------------------------------------------

  BLE.on('bike', function (e) {
    const d = e.data;
    if (d.present.speed) live.speed = d.speed;
    if (d.present.power) live.power = d.power;
    if (d.present.cadence) live.cadence = d.cadence;
    if (d.present.heartRate) live.trainerHr = d.heartRate;
    if (d.present.resistance) live.resistance = d.resistance;
    if (d.present.energy && d.energy != null) live.energy = d.energy;
  });

  BLE.on('hr', function (e) {
    live.strapHr = e.data.heartRate;
  });

  BLE.on('csc', function (e) {
    if (e.cadence != null) live.sensorCadence = e.cadence;
  });

  BLE.on('device', function (e) {
    if (e.state === 'on' || e.state === 'connecting') return;
    if (e.kind === 'trainer') {
      live.speed = live.power = live.cadence = live.trainerHr = live.energy = live.resistance = null;
      state.sentGrade = null;
      if (state.status === 'running') {
        state.status = 'paused';
        pushEvent('stop', recordSample());
        autosave();
        emit('change', state.status);
      }
    } else if (e.kind === 'hr') {
      live.strapHr = null;
    } else if (e.kind === 'csc') {
      live.sensorCadence = null;
    }
  });

  root.Ride = {
    on: on,
    getState: getState,
    setRoute: setRoute,
    setMode: setMode,
    setErgTarget: setErgTarget,
    setResistance: setResistance,
    setSettings: setSettings,
    start: start,
    pause: pause,
    resume: resume,
    finish: finish,
    loadAutosave: loadAutosave,
    restore: restore,
    discardAutosave: discardAutosave,
  };
})(typeof globalThis !== 'undefined' ? globalThis : this);
