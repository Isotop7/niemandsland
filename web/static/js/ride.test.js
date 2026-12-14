// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const SIM = require('./sim.js');
const PROFILES = require('./profiles.js');
const RIDE_FILE = require.resolve('./ride.js');
const AUTOSAVE_KEY = 'niemandsland.autosave.v1';

// A flat route of the given length in 100 m steps.
function route(lengthM, name) {
  const n = Math.round(lengthM / 100) + 1;
  return {
    id: 'r1',
    name: name || 'Test route',
    length: lengthM,
    step: 100,
    ascent: 0,
    descent: 0,
    lat: Array.from({ length: n }, (_, i) => 49 + i * 0.001),
    lon: Array.from({ length: n }, (_, i) => 8),
    ele: Array.from({ length: n }, () => 100),
    grade: Array.from({ length: n }, () => 0),
  };
}

/*
 * ride.js is an IIFE that reads BLE, SIM, PROFILES and the browser globals
 * from globalThis at load, so it loads under require with stubs. The tick
 * loop is captured instead of started and driven by a manual clock.
 */
function loadRide(options) {
  const opts = options || {};
  delete require.cache[RIDE_FILE];
  delete globalThis.Ride;

  const handlers = {};
  const writes = [];
  const controls = [];
  const requests = [];
  const trainer = { connected: !!opts.trainer };
  const store = new Map(opts.store || []);

  globalThis.SIM = SIM;
  globalThis.PROFILES = PROFILES;
  globalThis.BLE = {
    on(evt, fn) {
      (handlers[evt] = handlers[evt] || []).push(fn);
    },
    capabilities() {
      return {
        connected: trainer.connected,
        controlPoint: trainer.connected,
        simulation: true,
        resistance: true,
        power: true,
        ranges: { inclination: { min: -10, max: 10 } },
      };
    },
    control: {
      hasControl() {
        return trainer.connected;
      },
      start() { writes.push('start'); return Promise.resolve(); },
      pause() { writes.push('pause'); return Promise.resolve(); },
      stop() { writes.push('stop'); return Promise.resolve(); },
      reset() { writes.push('reset'); return Promise.resolve(); },
      setSimulation() {
        writes.push('sim');
        controls.push({ kind: 'sim', args: Array.prototype.slice.call(arguments) });
        return Promise.resolve();
      },
      setResistance() {
        writes.push('resistance');
        controls.push({ kind: 'resistance', args: Array.prototype.slice.call(arguments) });
        return Promise.resolve();
      },
      setPower() {
        writes.push('power');
        controls.push({ kind: 'power', args: Array.prototype.slice.call(arguments) });
        return Promise.resolve();
      },
    },
  };
  globalThis.localStorage = {
    getItem(k) { return store.has(k) ? store.get(k) : null; },
    setItem(k, v) { store.set(k, String(v)); },
    removeItem(k) { store.delete(k); },
  };
  globalThis.fetch = function (url, init) {
    requests.push(JSON.parse(init.body));
    return Promise.resolve({
      ok: true,
      json: function () { return Promise.resolve({ id: '20260101-120000-abcd' }); },
    });
  };

  let now = 1700000000000;
  let tick = null;
  const realSetInterval = globalThis.setInterval;
  const realNow = Date.now;
  globalThis.setInterval = function (fn) { tick = fn; return 0; };
  Date.now = function () { return now; };
  try {
    require('./ride.js');
  } finally {
    globalThis.setInterval = realSetInterval;
  }

  return {
    Ride: globalThis.Ride,
    trainer,
    writes,
    controls,
    requests,
    store,
    now: function () { return now; },
    advance(ms) {
      const target = now + ms;
      while (now < target) {
        now = Math.min(now + 250, target);
        tick();
      }
    },
    emit(evt, payload) {
      (handlers[evt] || []).forEach(function (fn) { fn(payload); });
    },
    cleanup() {
      Date.now = realNow;
      delete globalThis.Ride;
      delete globalThis.BLE;
      delete globalThis.SIM;
      delete globalThis.PROFILES;
      delete globalThis.localStorage;
      delete globalThis.fetch;
      delete require.cache[RIDE_FILE];
    },
  };
}

function flush() {
  return new Promise(function (resolve) { setImmediate(resolve); });
}

test('a trainer ride still needs a trainer', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(500));
    assert.throws(function () { h.Ride.start(); }, /Connect a trainer first/);
    assert.equal(h.Ride.getState().status, 'idle');
  } finally {
    h.cleanup();
  }
});

test('a reference ride needs a route, not a trainer', () => {
  const h = loadRide();
  try {
    assert.equal(h.Ride.setSource('reference'), true);
    assert.throws(function () { h.Ride.start(); }, /Load a route first/);
    // It never falls back to a free ride, which would need a trainer.
    assert.equal(h.Ride.getState().mode, 'route');

    h.Ride.setRoute(route(500));
    h.Ride.start();
    assert.equal(h.Ride.getState().status, 'running');
    assert.deepEqual(h.writes, []);
  } finally {
    h.cleanup();
  }
});

test('a reference ride records the simulated speed and power', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(2000));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(3000);

    const s = h.Ride.getState();
    assert.ok(s.dist > 20, 'dist ' + s.dist);
    assert.equal(s.samples, 4); // start plus one per second
    assert.ok(s.live.speed > 0, 'speed ' + s.live.speed);
    assert.equal(s.live.power, 150);
    assert.equal(s.live.energy, null);

    const engine = h.Ride.getState();
    assert.ok(engine.source === 'reference');
    // Trainer values are not consulted, even though a packet arrived.
    h.emit('bike', { data: { present: { speed: true, power: true, cadence: true }, speed: 50, power: 400, cadence: 100 } });
    assert.equal(h.Ride.getState().live.power, 150);
    assert.equal(h.Ride.getState().live.cadence, null);

    // A strap and a cadence sensor still record.
    h.emit('hr', { data: { heartRate: 140 } });
    h.emit('csc', { cadence: 88 });
    h.advance(1000);
    const last = h.Ride.getState();
    assert.equal(last.live.hr, 140);
    assert.equal(last.live.cadence, 88);
  } finally {
    h.cleanup();
  }
});

test('a trainer drop pauses a trainer ride but not a reference ride', () => {
  const trainer = loadRide({ trainer: true });
  try {
    trainer.Ride.setRoute(route(1000));
    trainer.Ride.start();
    assert.equal(trainer.Ride.getState().status, 'running');
    trainer.emit('device', { kind: 'trainer', state: 'off' });
    assert.equal(trainer.Ride.getState().status, 'paused');
  } finally {
    trainer.cleanup();
  }

  const reference = loadRide();
  try {
    reference.Ride.setRoute(route(1000));
    reference.Ride.setSource('reference');
    reference.Ride.start();
    reference.advance(1000);
    reference.emit('device', { kind: 'trainer', state: 'off' });
    assert.equal(reference.Ride.getState().status, 'running');
  } finally {
    reference.cleanup();
  }
});

test('pause and resume of a reference ride never touch the trainer', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(2000);
    h.Ride.pause();
    assert.equal(h.Ride.getState().status, 'paused');
    h.Ride.resume();
    assert.equal(h.Ride.getState().status, 'running');
    assert.deepEqual(h.writes, []);
    assert.equal(h.Ride.getState().controlError, '');
    assert.equal(h.Ride.getState().hasControl, false);
  } finally {
    h.cleanup();
  }
});

test('completing a reference ride saves it with a marker', async () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(200, 'Loop'));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(40000);
    await flush();
    await flush();

    assert.equal(h.requests.length, 1);
    const payload = h.requests[0];
    assert.deepEqual(Object.keys(payload).sort(), ['events', 'name', 'routeId', 'routeName', 'samples', 'timeZone', 'timerMs']);
    assert.equal(payload.name, 'Loop (reference power 150 W)');
    assert.equal(payload.routeId, 'r1');
    assert.ok(payload.samples.length > 1);
    const sample = payload.samples[1];
    assert.ok(sample.speed > 0);
    assert.equal(sample.power, 150);
    assert.ok(sample.lat > 49 && sample.lon === 8);
    assert.equal(sample.energy, undefined);
    // The source returns to the trainer after a save.
    assert.equal(h.Ride.getState().source, 'trainer');
    assert.equal(h.Ride.getState().status, 'idle');
  } finally {
    h.cleanup();
  }
});

test('autosave carries the source and restore keeps it', () => {
  const first = loadRide();
  let saved;
  try {
    first.Ride.setRoute(route(1000, 'Loop'));
    first.Ride.setSource('reference');
    first.Ride.start();
    first.advance(2000);
    first.Ride.pause();
    saved = JSON.parse(first.store.get(AUTOSAVE_KEY));
    assert.equal(saved.source, 'reference');
    assert.equal(saved.refPowerW, 150);
  } finally {
    first.cleanup();
  }

  const second = loadRide({ store: [[AUTOSAVE_KEY, JSON.stringify(saved)]] });
  try {
    assert.equal(second.Ride.restore(second.Ride.loadAutosave()), true);
    assert.equal(second.Ride.getState().source, 'reference');
    assert.equal(second.Ride.getState().status, 'paused');
  } finally {
    second.cleanup();
  }

  // An autosave from before the source existed restores as a trainer ride.
  const old = {
    v: 1, mode: 'route', routeId: 'r1', routeName: 'Loop',
    dist: 100, timerMs: 10000, elapsedMs: 10000, startedAt: 1700000000000,
    samples: [{ ts: 1700000000000, dist: 0 }, { ts: 1700010000000, dist: 100 }],
    events: [],
  };
  const third = loadRide({ store: [[AUTOSAVE_KEY, JSON.stringify(old)]] });
  try {
    assert.equal(third.Ride.restore(third.Ride.loadAutosave()), true);
    assert.equal(third.Ride.getState().source, 'trainer');
  } finally {
    third.cleanup();
  }
});

test('the source and the mode are locked once a reference ride runs', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.Ride.setMode('erg');
    assert.equal(h.Ride.getState().mode, 'route');
    assert.equal(h.Ride.setSource('trainer'), false);
    assert.equal(h.Ride.getState().status, 'running');
    h.Ride.pause();
    assert.equal(h.Ride.setSource('trainer'), false);
  } finally {
    h.cleanup();
  }
});

test('the reference power comes from the settings and is sanitised', () => {
  const h = loadRide();
  try {
    h.Ride.setSettings({ riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, cw: 0.374, estPowerW: 220 });
    assert.equal(h.Ride.getState().refPowerW, 220);
    assert.equal(h.Ride.getState().estPowerW, 220);
    h.Ride.setSettings({ riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, cw: 0.374 });
    assert.equal(h.Ride.getState().refPowerW, 150);
    h.Ride.setSettings({ riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, cw: 0.374, estPowerW: 5000 });
    assert.equal(h.Ride.getState().refPowerW, 1000);
    h.Ride.setSettings({ riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, cw: 0.374, estPowerW: 0 });
    assert.equal(h.Ride.getState().refPowerW, 150);
  } finally {
    h.cleanup();
  }
});

// --- power adjustment -----------------------------------------------------

const MASS = 85;
const CRR = 0.004;
const CW = 0.374;

// A route of the given length at one constant grade.
function gradedRoute(lengthM, gradePct) {
  const r = route(lengthM);
  r.grade = r.grade.map(function () { return gradePct; });
  return r;
}

function lastSim(h) {
  const list = h.controls.filter(function (c) { return c.kind === 'sim'; });
  return list.length ? list[list.length - 1].args : null;
}

// One second of a rider holding powerW: the speed follows the grade last
// sent, which is the worst case for the trim loop (no inertia).
async function rideSecond(h, powerW, sentGrade) {
  const v = SIM.virtualSpeed(powerW, sentGrade, MASS, CRR, CW);
  h.emit('bike', { data: { present: { speed: true, power: true }, speed: v * 3.6, power: powerW } });
  h.advance(1000);
  await flush();
  await flush();
}

test('power steps trim the grade of a route ride', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(gradedRoute(3000, 0));
    h.Ride.start();
    await rideSecond(h, 230, 0);
    assert.equal(h.Ride.getState().status, 'running');

    assert.equal(h.Ride.adjustPower(-10), true);
    assert.equal(h.Ride.adjustPower(-10), true);
    assert.equal(h.Ride.getState().powerTrim, -20);

    await rideSecond(h, 230, 0);
    await rideSecond(h, 230, Number(lastSim(h)[1]));
    const state = h.Ride.getState();
    const sent = Number(lastSim(h)[1]);
    assert.ok(sent < -0.2, 'sent grade ' + sent);
    // The true grade is still the profile's.
    assert.equal(state.targetGrade, 0);
    assert.ok(state.samples > 0);
    assert.ok(state.effectiveGrade < 0, 'effective ' + state.effectiveGrade);

    // Reset puts the grade back on the profile.
    h.Ride.resetPower();
    assert.equal(h.Ride.getState().powerTrim, 0);
    for (let i = 0; i < 8; i++) await rideSecond(h, 230, Number(lastSim(h)[1]));
    assert.ok(Math.abs(Number(lastSim(h)[1])) < 0.05, 'sent grade ' + lastSim(h)[1]);
  } finally {
    h.cleanup();
  }
});

test('a trim eases a profile steeper than the maximum grade', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings({ riderKg: 75, bikeKg: 10, maxGrade: 10, crr: CRR, cw: CW, estPowerW: 150 });
    h.Ride.setRoute(gradedRoute(3000, 12));
    h.Ride.start();
    await rideSecond(h, 120, 10);
    // Without the trim the cap holds at 10 %.
    for (let i = 0; i < 8; i++) await rideSecond(h, 120, Number(lastSim(h)[1]));
    assert.ok(Math.abs(Number(lastSim(h)[1]) - 10) < 0.05, 'capped ' + lastSim(h)[1]);

    assert.equal(h.Ride.adjustPower(-30), true);
    for (let i = 0; i < 10; i++) await rideSecond(h, 120, Number(lastSim(h)[1]));
    const sent = Number(lastSim(h)[1]);
    assert.ok(sent < 9.9 && sent > 0, 'trimmed under the cap: ' + sent);
  } finally {
    h.cleanup();
  }
});

test('the grade trim settles instead of pumping', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(gradedRoute(3000, 8));
    h.Ride.start();
    // A weak rider with a large trim is the unstable corner.
    await rideSecond(h, 90, 8);
    h.Ride.adjustPower(-100);
    let sent = 8;
    const tail = [];
    for (let i = 0; i < 30; i++) {
      await rideSecond(h, 90, sent);
      sent = Number(lastSim(h)[1]);
      if (i >= 20) tail.push(sent);
    }
    const spread = Math.max.apply(null, tail) - Math.min.apply(null, tail);
    assert.ok(spread < 0.3, 'grade chatters: ' + tail.join(', '));
  } finally {
    h.cleanup();
  }
});

test('ERG steps its target power and has nothing to reset', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setMode('erg');
    h.Ride.start();
    assert.equal(h.Ride.adjustPower(10), true);
    assert.equal(h.Ride.getState().ergTarget, 160);
    assert.equal(h.Ride.adjustPower(-20), true);
    assert.equal(h.Ride.getState().ergTarget, 140);
    assert.equal(h.Ride.resetPower(), false);
  } finally {
    h.cleanup();
  }
});

test('a reference ride steps its own power and never writes to a trainer', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.setSource('reference');
    h.Ride.start();
    assert.equal(h.Ride.adjustPower(-10), true);
    assert.equal(h.Ride.getState().refPowerW, 140);
    assert.equal(h.Ride.adjustPower(10), true);
    assert.equal(h.Ride.getState().refPowerW, 150);
    assert.equal(h.Ride.resetPower(), false);
    assert.deepEqual(h.writes, []);
  } finally {
    h.cleanup();
  }
});

test('manual resistance has no power to adjust', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setMode('free');
    h.Ride.start();
    assert.equal(h.Ride.adjustPower(-10), false);
    assert.equal(h.Ride.adjustPower(10), false);
  } finally {
    h.cleanup();
  }
});

test('saving blocks the power control', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.start();
    h.Ride.finish();
    assert.equal(h.Ride.getState().status, 'saving');
    assert.equal(h.Ride.adjustPower(-10), false);
  } finally {
    h.cleanup();
  }
});

test('autosave and restore keep the power trim', () => {
  const first = loadRide({ trainer: true });
  let saved;
  try {
    first.Ride.setRoute(gradedRoute(2000, 4));
    first.Ride.start();
    first.Ride.adjustPower(-30);
    first.Ride.pause();
    saved = JSON.parse(first.store.get(AUTOSAVE_KEY));
    assert.equal(saved.powerTrim, -30);
  } finally {
    first.cleanup();
  }

  const second = loadRide({ trainer: true, store: [[AUTOSAVE_KEY, JSON.stringify(saved)]] });
  try {
    assert.equal(second.Ride.restore(second.Ride.loadAutosave()), true);
    assert.equal(second.Ride.getState().powerTrim, -30);
    // Loading the restored ride's route again keeps the trim.
    second.Ride.setRoute(gradedRoute(2000, 4));
    assert.equal(second.Ride.getState().powerTrim, -30);
    // A different route starts without it.
    const other = gradedRoute(2000, 4);
    other.id = 'r2';
    second.Ride.setRoute(other);
    assert.equal(second.Ride.getState().powerTrim, 0);
  } finally {
    second.cleanup();
  }
});

test('the power trim survives Start but not a new workout', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(gradedRoute(2000, 4));
    h.Ride.adjustPower(-20);
    assert.equal(h.Ride.getState().powerTrim, -20);
    h.Ride.start();
    assert.equal(h.Ride.getState().powerTrim, -20);
  } finally {
    h.cleanup();
  }

  const idle = loadRide({ trainer: true });
  try {
    idle.Ride.setMode('free');
    idle.Ride.setProfile('hills', { duration: 600, flatGrade: 0, climbGrade: 4, flatLen: 60, climbLen: 60 });
    idle.Ride.adjustPower(-20);
    assert.equal(idle.Ride.getState().powerTrim, -20);
    idle.Ride.setProfile('intervals', { shape: 'flat', rounds: 2, on: 60, off: 60, onGrade: 4, offGrade: 0, step: 1, warmup: 0, cooldown: 0 });
    assert.equal(idle.Ride.getState().powerTrim, 0);
  } finally {
    idle.cleanup();
  }
});

test('samples keep the true profile grade while the trim is active', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(gradedRoute(3000, 6));
    h.Ride.start();
    await rideSecond(h, 200, 6);
    h.Ride.adjustPower(-50);
    for (let i = 0; i < 4; i++) await rideSecond(h, 200, Number(lastSim(h)[1]));
    h.Ride.pause();
    const samples = JSON.parse(h.store.get(AUTOSAVE_KEY)).samples;
    for (const s of samples) {
      assert.equal(s.grade, 6, 'sample grade ' + s.grade);
    }
  } finally {
    h.cleanup();
  }
});
