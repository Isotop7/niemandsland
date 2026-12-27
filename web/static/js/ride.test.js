// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const SIM = require('./sim.js');
const PROFILES = require('./profiles.js');
const WORKOUTS = require('./workouts.js');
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
    lon: Array.from({ length: n }, () => 8),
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
  const held = [];
  const trainer = { connected: !!opts.trainer };
  let controlHeld = opts.control !== false;
  const store = new Map(opts.store || []);
  const ranges = Object.assign({ inclination: { min: -10, max: 10 } }, opts.ranges || {});
  // A control command that only settles when the test releases it.
  function command(kind, args) {
    writes.push(kind === 'sim' ? 'sim' : kind);
    controls.push({ kind: kind, args: Array.prototype.slice.call(args) });
    if (opts.holdControl) {
      return new Promise(function (resolve) { held.push(resolve); });
    }
    return Promise.resolve();
  }

  globalThis.SIM = SIM;
  globalThis.PROFILES = PROFILES;
  globalThis.WORKOUTS = WORKOUTS;
  globalThis.BLE = {
    on(evt, fn) {
      (handlers[evt] = handlers[evt] || []).push(fn);
    },
    capabilities() {
      return {
        connected: trainer.connected,
        controlPoint: trainer.connected,
        simulation: opts.simulation !== false,
        resistance: opts.resistance !== false,
        power: true,
        ranges: ranges,
      };
    },
    control: {
      hasControl() {
        return trainer.connected && controlHeld;
      },
      start() { writes.push('start'); return Promise.resolve(); },
      pause() { writes.push('pause'); return Promise.resolve(); },
      stop() { writes.push('stop'); return Promise.resolve(); },
      reset() { writes.push('reset'); return Promise.resolve(); },
      setSimulation() { return command('sim', arguments); },
      setResistance() { return command('resistance', arguments); },
      setPower() { return command('power', arguments); },
    },
  };
  globalThis.localStorage = {
    getItem(k) { return store.has(k) ? store.get(k) : null; },
    setItem(k, v) {
      if (opts.fullStore) throw new Error('quota exceeded');
      store.set(k, String(v));
    },
    removeItem(k) { store.delete(k); },
  };
  const server = { fail: !!opts.failSave, hang: !!opts.hangSave, bodyHang: !!opts.bodyHang };
  globalThis.fetch = function (url, init) {
    requests.push(JSON.parse(init.body));
    if (server.hang) {
      return new Promise(function (resolve, reject) {
        const signal = init && init.signal;
        if (signal) {
          signal.addEventListener('abort', function () {
            const err = new Error('The operation was aborted.');
            err.name = 'AbortError';
            reject(err);
          });
        }
      });
    }
    if (server.bodyHang) {
      return Promise.resolve({
        ok: true,
        json: function () { return new Promise(function () {}); },
      });
    }
    if (server.fail) {
      return Promise.resolve({
        ok: false,
        json: function () { return Promise.resolve({ error: 'boom' }); },
      });
    }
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
    setFail(fail) { server.fail = !!fail; },
    setHang(hang) { server.hang = !!hang; },
    setBodyHang(hang) { server.bodyHang = !!hang; },
    setControlHeld(held) { controlHeld = !!held; },
    advance(ms) {
      const target = now + ms;
      while (now < target) {
        now = Math.min(now + 250, target);
        tick();
      }
    },
    // One tick after a long real-world stall, as a throttled tab or a
    // blocked main thread produces.
    jump(ms) {
      now += ms;
      tick();
    },
    emit(evt, payload) {
      (handlers[evt] || []).forEach(function (fn) { fn(payload); });
    },
    release() {
      const list = held.splice(0, held.length);
      list.forEach(function (resolve) { resolve(); });
    },
    cleanup() {
      Date.now = realNow;
      delete globalThis.Ride;
      delete globalThis.BLE;
      delete globalThis.SIM;
      delete globalThis.PROFILES;
      delete globalThis.WORKOUTS;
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

test('completing a reference ride waits for the rider, then saves with a marker', async () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(200, 'Loop'));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(40000);

    // The end of the route stops the ride; nothing is posted until Save.
    assert.equal(h.Ride.getState().status, 'finished');
    assert.equal(h.Ride.getState().finishReason, 'route');
    assert.equal(h.requests.length, 0);

    assert.equal(await h.Ride.save(), true);
    await flush();

    assert.equal(h.requests.length, 1);
    const payload = h.requests[0];
    assert.deepEqual(Object.keys(payload).sort(), ['events', 'id', 'name', 'routeId', 'routeName', 'samples', 'source', 'timeZone', 'timerMs']);
    // The browser chooses the ride ID, so a retried save is not a second ride.
    assert.match(payload.id, /^\d{8}-\d{6}-[0-9a-f]{4}$/);
    assert.equal(payload.name, 'Loop (reference power 150 W)');
    assert.equal(payload.routeId, 'r1');
    assert.equal(payload.source, 'reference');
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

test('a trainer ride saves with source trainer', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(200, 'Loop'));
    h.Ride.start();
    h.Ride.finish();
    assert.equal(h.Ride.getState().status, 'finished');
    assert.equal(h.Ride.getState().summary.source, 'trainer');
    assert.equal(await h.Ride.save(), true);
    assert.equal(h.requests.length, 1);
    assert.equal(h.requests[0].source, 'trainer');
    assert.equal(h.requests[0].name, 'Loop');
  } finally {
    h.cleanup();
  }
});

test('a free ride started after picking reference source still saves trainer', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSource('reference');
    h.Ride.setMode('free');
    h.Ride.start();
    h.Ride.finish();
    assert.equal(h.Ride.getState().summary.source, 'trainer');
    assert.equal(await h.Ride.save(), true);
    assert.equal(h.requests.length, 1);
    assert.equal(h.requests[0].source, 'trainer');
    assert.equal(h.requests[0].name, 'Free ride');
  } finally {
    h.cleanup();
  }
});

test('renaming a finished reference ride keeps source reference in the payload', async () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(200, 'Loop'));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(40000);
    assert.equal(h.Ride.getState().status, 'finished');
    const summary = h.Ride.getState().summary;
    assert.equal(summary.source, 'reference');
    // Renaming the finished ride must not strip or alter the frozen source.
    summary.name = 'Renamed loop without marker';
    const downloaded = JSON.parse(h.Ride.saveJSON());
    assert.equal(downloaded.name, 'Renamed loop without marker');
    assert.equal(downloaded.source, 'reference');

    assert.equal(await h.Ride.save(), true);
    assert.equal(h.requests.length, 1);
    assert.equal(h.requests[0].name, 'Renamed loop without marker');
    assert.equal(h.requests[0].source, 'reference');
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

test('the plan screen sets the reference power the ride starts at', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.setSource('reference');
    assert.equal(h.Ride.getState().refPowerW, 150);
    assert.equal(h.Ride.adjustPower(10), true);
    assert.equal(h.Ride.getState().refPowerW, 160);
    h.Ride.start();
    assert.equal(h.Ride.getState().refPowerW, 160);
  } finally {
    h.cleanup();
  }
});

test('a settings change keeps an adjusted reference power while idle', () => {
  const h = loadRide();
  try {
    h.Ride.setSettings({ riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, cw: 0.374, estPowerW: 200 });
    h.Ride.setSource('reference');
    assert.equal(h.Ride.getState().refPowerW, 200);
    assert.equal(h.Ride.adjustPower(10), true);
    assert.equal(h.Ride.getState().refPowerW, 210);
    h.Ride.setSettings({ riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, cw: 0.374, estPowerW: 220 });
    assert.equal(h.Ride.getState().refPowerW, 210);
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
    // Let the control write started by the step settle: a second write while
    // one is in flight is dropped, by design.
    await flush();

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

test('an unchanged grade is not re-sent every second', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(gradedRoute(3000, 0));
    h.Ride.start();
    await flush();
    const sent = function () {
      return h.controls.filter(function (c) { return c.kind === 'sim'; }).length;
    };
    assert.equal(sent(), 1);
    h.emit('bike', { data: { present: { speed: true, power: true }, speed: 30, power: 200 } });
    h.advance(4000);
    await flush();
    assert.equal(sent(), 1, 'the same grade was written again');
  } finally {
    h.cleanup();
  }
});

test('a control write still in flight is not stacked', async () => {
  const h = loadRide({ trainer: true, holdControl: true });
  try {
    h.Ride.setRoute(gradedRoute(3000, 0));
    h.Ride.start();
    await flush();
    assert.equal(h.controls.length, 1);
    // Seconds pass while the trainer has not answered: one write only.
    h.advance(3000);
    await flush();
    assert.equal(h.controls.length, 1);
    h.release();
    await flush();
    h.advance(1000);
    await flush();
    assert.equal(h.controls.length, 1, 'an unchanged grade is still skipped');
  } finally {
    h.cleanup();
  }
});

test('trainer ranges decide the targets it is sent', async () => {
  // No simulation: grade maps onto the resistance range the trainer reports.
  const res = loadRide({ trainer: true, simulation: false, ranges: { resistance: { min: 0, max: 100 } } });
  try {
    res.Ride.setRoute(gradedRoute(3000, 10));
    res.Ride.start();
    await flush();
    const levels = res.controls.filter(function (c) { return c.kind === 'resistance'; });
    assert.equal(levels.length, 1);
    assert.equal(levels[0].args[0], 100, 'a 0-100 trainer is not driven on 0-10');
  } finally {
    res.cleanup();
  }

  const erg = loadRide({ trainer: true, ranges: { power: { min: 50, max: 300 } } });
  try {
    erg.Ride.setMode('erg');
    erg.Ride.setErgTarget(500);
    assert.equal(erg.Ride.getState().ergTarget, 300);
    erg.Ride.setErgTarget(10);
    assert.equal(erg.Ride.getState().ergTarget, 50);
  } finally {
    erg.cleanup();
  }

  const manual = loadRide({ trainer: true, ranges: { resistance: { min: 0, max: 100 } } });
  try {
    manual.Ride.setMode('free');
    manual.Ride.setResistance(50);
    assert.equal(manual.Ride.getState().resistance, 50);
    manual.Ride.setResistance(200);
    assert.equal(manual.Ride.getState().resistance, 100);
  } finally {
    manual.cleanup();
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

test('an ended or saving ride blocks the power control', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.start();
    h.Ride.finish();
    assert.equal(h.Ride.getState().status, 'finished');
    assert.equal(h.Ride.adjustPower(-10), false);
    const pending = h.Ride.save();
    assert.equal(h.Ride.getState().status, 'saving');
    assert.equal(h.Ride.adjustPower(-10), false);
    assert.equal(await pending, true);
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
    // A different route cannot replace the one a paused ride started on.
    const other = gradedRoute(2000, 4);
    other.id = 'r2';
    assert.equal(second.Ride.setRoute(other), false);
    assert.equal(second.Ride.getState().route.id, 'r1');
    assert.equal(second.Ride.getState().powerTrim, -30);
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

// --- ending a ride --------------------------------------------------------

test('the summary mirrors the ride and what is saved', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(200, 'Loop'));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(40000);

    const s = h.Ride.getState();
    const sum = s.summary;
    assert.equal(s.finishReason, 'route');
    assert.equal(sum.name, 'Loop (reference power 150 W)');
    assert.equal(sum.reason, 'route');
    assert.equal(sum.routeId, 'r1');
    assert.equal(sum.routeName, 'Loop');
    assert.ok(sum.dist >= 200, 'dist ' + sum.dist);
    assert.ok(sum.timerMs > 0);
    assert.equal(sum.avgPower, 150);
    assert.equal(sum.maxPower, 150);
    assert.equal(sum.hasElevation, true);
    assert.equal(sum.ascent, 0);
    assert.equal(sum.descent, 0);
    assert.ok(sum.samples > 1);
    assert.ok(sum.avgSpeed > 0 && sum.maxSpeed > 0);
  } finally {
    h.cleanup();
  }
});

test('a climb in the route reaches the summary', () => {
  const h = loadRide();
  try {
    const r = route(400, 'Hill');
    r.ele = r.ele.map(function (_, i) { return 100 + i * 20; });
    h.Ride.setRoute(r);
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(60000);

    const sum = h.Ride.getState().summary;
    assert.equal(h.Ride.getState().status, 'finished');
    // 100 m to 180 m over the whole route.
    assert.ok(sum.ascent > 70 && sum.ascent <= 80.1, 'ascent ' + sum.ascent);
    assert.equal(sum.descent, 0);
  } finally {
    h.cleanup();
  }
});

test('keep riding returns a manually ended ride to the paused state', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(2000));
    h.Ride.start();
    h.advance(2000);
    const samples = h.Ride.getState().samples;
    assert.equal(h.Ride.finish(), true);
    assert.equal(h.Ride.getState().status, 'finished');
    assert.equal(h.Ride.getState().finishReason, 'manual');

    assert.equal(h.Ride.keepRiding(), true);
    assert.equal(h.Ride.getState().status, 'paused');
    // The closing sample stays; nothing was posted.
    assert.equal(h.Ride.getState().samples, samples + 1);
    assert.equal(h.requests.length, 0);

    h.Ride.resume();
    assert.equal(h.Ride.getState().status, 'running');
    h.advance(1000);
    h.Ride.finish();
    assert.equal(h.Ride.getState().finishReason, 'manual');
  } finally {
    h.cleanup();
  }
});

test('keep riding is refused after a completed route or workout', () => {
  const routeH = loadRide();
  try {
    routeH.Ride.setRoute(route(200));
    routeH.Ride.setSource('reference');
    routeH.Ride.start();
    routeH.advance(40000);
    assert.equal(routeH.Ride.getState().finishReason, 'route');
    assert.equal(routeH.Ride.keepRiding(), false);
    assert.equal(routeH.Ride.getState().status, 'finished');
  } finally {
    routeH.cleanup();
  }

  const workout = loadRide({ trainer: true });
  try {
    workout.Ride.setMode('free');
    workout.Ride.setProfile('hills', { duration: 300 });
    workout.Ride.start();
    workout.advance(305000);
    assert.equal(workout.Ride.getState().status, 'finished');
    assert.equal(workout.Ride.getState().finishReason, 'profile');
    assert.equal(workout.Ride.keepRiding(), false);
    assert.equal(workout.Ride.getState().status, 'finished');
  } finally {
    workout.cleanup();
  }
});

test('discarding an ended ride resets the trainer and forgets the ride', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.start();
    h.advance(2000);
    assert.ok(h.Ride.getState().samples > 0);
    assert.equal(h.Ride.finish(), true);

    assert.equal(h.Ride.discard(), true);
    // The reset is queued behind the neutral write, so let the promises run.
    await flush();
    const s = h.Ride.getState();
    assert.equal(s.status, 'idle');
    assert.equal(s.dist, 0);
    assert.equal(s.timerMs, 0);
    assert.equal(s.samples, 0);
    assert.equal(s.summary, null);
    assert.equal(h.requests.length, 0);
    assert.equal(h.store.has(AUTOSAVE_KEY), false);
    // The ride end still resets the trainer.
    assert.deepEqual(h.writes.slice(-2), ['stop', 'reset']);
  } finally {
    h.cleanup();
  }
});

test('a failed save keeps the ended ride and can be retried', async () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(200, 'Loop'));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(40000);
    const samples = h.Ride.getState().samples;

    const errors = [];
    h.Ride.on('save-error', function (message) { errors.push(message); });
    h.setFail(true);
    assert.equal(await h.Ride.save(), false);
    assert.equal(h.Ride.getState().status, 'finished');
    assert.equal(errors.length, 1);
    assert.match(errors[0], /boom/);
    assert.equal(h.Ride.getState().samples, samples);
    assert.ok(h.store.has(AUTOSAVE_KEY));

    // The retry sends exactly what the first attempt did.
    h.setFail(false);
    assert.equal(await h.Ride.save(), true);
    assert.equal(h.requests.length, 2);
    assert.deepEqual(h.requests[0], h.requests[1]);
    assert.equal(h.Ride.getState().status, 'idle');
    assert.equal(h.store.has(AUTOSAVE_KEY), false);
  } finally {
    h.cleanup();
  }
});

test('a save that never answers times out and keeps the ride', async () => {
  const h = loadRide({ hangSave: true });
  try {
    h.Ride.setRoute(route(200, 'Loop'));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(40000);
    assert.equal(h.Ride.getState().status, 'finished');

    const errors = [];
    h.Ride.on('save-error', function (message) { errors.push(message); });

    // Capture the save's own timeout instead of waiting 15 seconds for it.
    const timers = [];
    const realSetTimeout = globalThis.setTimeout;
    globalThis.setTimeout = function (fn, ms) {
      timers.push({ fn: fn, ms: ms });
      return timers.length;
    };
    let saving;
    try {
      saving = h.Ride.save();
      await flush();
      assert.equal(h.Ride.getState().status, 'saving');
      const timeout = timers.find(function (t) { return t.ms === 15000; });
      assert.ok(timeout, 'save timeout was not scheduled');
      timeout.fn();
      assert.equal(await saving, false);
    } finally {
      globalThis.setTimeout = realSetTimeout;
    }
    const s = h.Ride.getState();
    assert.equal(s.status, 'finished');
    assert.equal(s.samples > 0, true);
    assert.equal(h.store.has(AUTOSAVE_KEY), true);
    assert.match(errors[0], /timed out/);
  } finally {
    h.cleanup();
  }
});

test('a retried save posts the same ride ID, and the ride can be downloaded', async () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(200, 'Loop'));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(40000);

    h.setFail(true);
    assert.equal(await h.Ride.save(), false);
    const first = h.requests[0];
    assert.match(first.id, /^\d{8}-\d{6}-[0-9a-f]{4}$/);

    // The downloaded payload is exactly what the next attempt posts.
    const downloaded = JSON.parse(h.Ride.saveJSON());
    assert.deepEqual(downloaded, first);

    h.setFail(false);
    assert.equal(await h.Ride.save(), true);
    assert.equal(h.requests.length, 2);
    assert.equal(h.requests[1].id, first.id);
    assert.deepEqual(h.requests[1], first);
  } finally {
    h.cleanup();
  }
});

test('a stalled tick does not inflate the moving time', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(5000));
    h.Ride.setSource('reference');
    h.Ride.start();
    const before = h.Ride.getState();
    // A hidden tab or a blocked main thread: the wall clock moved a minute.
    h.jump(60000);
    const after = h.Ride.getState();
    // Distance is capped at two seconds per tick; moving time must match it,
    // or the saved average speed is wrong.
    assert.ok(after.timerMs - before.timerMs <= 2100, 'timer jumped to ' + after.timerMs);
    assert.ok(after.elapsedMs - before.elapsedMs >= 60000);
  } finally {
    h.cleanup();
  }
});

test('stale trainer values stop counting as speed', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(5000));
    h.Ride.start();
    h.emit('bike', { data: { present: { speed: true, power: true }, speed: 36, power: 200 } });
    h.advance(4000);
    const settled = h.Ride.getState();
    assert.equal(settled.live.speed, null, 'a stale speed is shown as absent');
    const dist = settled.dist;
    h.advance(4000);
    assert.equal(h.Ride.getState().dist, dist, 'distance kept growing without new readings');
  } finally {
    h.cleanup();
  }
});

test('a route cannot be swapped or cleared under a running ride', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.start();
    h.advance(2000);

    const other = route(500);
    other.id = 'r2';
    assert.equal(h.Ride.setRoute(other), false);
    assert.equal(h.Ride.getState().route.id, 'r1');
    assert.equal(h.Ride.setRoute(null), false);
    assert.equal(h.Ride.getState().route.id, 'r1');
    assert.equal(h.Ride.getState().status, 'running');
  } finally {
    h.cleanup();
  }
});

test('a full browser storage is reported once, not swallowed', () => {
  const h = loadRide({ trainer: true, fullStore: true });
  try {
    const warnings = [];
    h.Ride.on('autosave-error', function () { warnings.push(1); });
    h.Ride.setRoute(route(1000));
    h.Ride.start();
    h.advance(25000); // two autosave attempts
    assert.equal(warnings.length, 1);
  } finally {
    h.cleanup();
  }
});

test('a restored ride whose route is gone cannot resume as a free ride', () => {
  const first = loadRide({ trainer: true });
  let saved;
  try {
    first.Ride.setRoute(route(1000, 'Loop'));
    first.Ride.start();
    first.Ride.pause();
    saved = JSON.parse(first.store.get(AUTOSAVE_KEY));
  } finally {
    first.cleanup();
  }

  const second = loadRide({ trainer: true, store: [[AUTOSAVE_KEY, JSON.stringify(saved)]] });
  try {
    assert.equal(second.Ride.restore(second.Ride.loadAutosave()), true);
    assert.equal(second.Ride.getState().status, 'paused');
    assert.throws(function () { second.Ride.resume(); }, /route of this ride is not loaded/);
    const s = second.Ride.getState();
    assert.equal(s.status, 'paused');
    assert.equal(s.mode, 'route');
  } finally {
    second.cleanup();
  }
});

test('save and discard only work on an ended ride', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.start();
    assert.equal(await h.Ride.save(), false);
    assert.equal(h.Ride.discard(), false);
    assert.equal(h.Ride.keepRiding(), false);
    h.Ride.finish();
    // A finished ride cannot be finished again.
    assert.equal(h.Ride.finish(), false);
    assert.equal(await h.Ride.save(), true);
  } finally {
    h.cleanup();
  }
});

test('a finished ride restored from autosave keeps its ID and saves once', async () => {
  const first = loadRide();
  let saved;
  try {
    first.Ride.setRoute(route(200, 'Loop'));
    first.Ride.setSource('reference');
    first.Ride.start();
    first.advance(40000);
    assert.equal(first.Ride.getState().status, 'finished');
    const id = first.Ride.getState().summary.id;
    saved = JSON.parse(first.store.get(AUTOSAVE_KEY));
    assert.equal(saved.v, 2);
    assert.equal(saved.status, 'finished');
    assert.equal(saved.id, id);
    assert.equal(saved.summary.id, id);
    assert.equal(saved.summary.source, 'reference');
  } finally {
    first.cleanup();
  }

  const second = loadRide({ store: [[AUTOSAVE_KEY, JSON.stringify(saved)]] });
  try {
    assert.equal(second.Ride.restore(second.Ride.loadAutosave()), true);
    assert.equal(second.Ride.getState().status, 'finished');
    assert.equal(second.Ride.getState().summary.id, saved.id);
    assert.equal(second.Ride.getState().summary.source, 'reference');
    assert.equal(await second.Ride.save(), true);
    assert.equal(second.requests.length, 1);
    assert.equal(second.requests[0].id, saved.id);
    assert.equal(second.requests[0].source, 'reference');
  } finally {
    second.cleanup();
  }

  // An older finished autosave lacks source in its summary; it still saves
  // as the reference ride it was.
  const old = JSON.parse(JSON.stringify(saved));
  delete old.summary.source;
  const third = loadRide({ store: [[AUTOSAVE_KEY, JSON.stringify(old)]] });
  try {
    assert.equal(third.Ride.restore(third.Ride.loadAutosave()), true);
    assert.equal(await third.Ride.save(), true);
    assert.equal(third.requests.length, 1);
    assert.equal(third.requests[0].source, 'reference');
  } finally {
    third.cleanup();
  }
});

test('autosave keeps the ERG target and manual resistance', () => {
  const erg = loadRide({ trainer: true });
  let saved;
  try {
    erg.Ride.setMode('erg');
    erg.Ride.setErgTarget(220);
    erg.Ride.start();
    erg.advance(2000);
    erg.Ride.pause();
    saved = JSON.parse(erg.store.get(AUTOSAVE_KEY));
    assert.equal(saved.ergTarget, 220);
  } finally {
    erg.cleanup();
  }
  const restored = loadRide({ store: [[AUTOSAVE_KEY, JSON.stringify(saved)]] });
  try {
    // A v2 save restores into a trainer ride through the public API.
    assert.equal(restored.Ride.restore(restored.Ride.loadAutosave()), true);
    assert.equal(restored.Ride.getState().ergTarget, 220);
  } finally {
    restored.cleanup();
  }

  const free = loadRide({ trainer: true });
  let freeSaved;
  try {
    free.Ride.setMode('free');
    free.Ride.setResistance(4.5);
    free.Ride.start();
    free.advance(2000);
    free.Ride.pause();
    freeSaved = JSON.parse(free.store.get(AUTOSAVE_KEY));
    assert.equal(freeSaved.resistance, 4.5);
  } finally {
    free.cleanup();
  }
  const freeRestored = loadRide({ store: [[AUTOSAVE_KEY, JSON.stringify(freeSaved)]] });
  try {
    assert.equal(freeRestored.Ride.restore(freeRestored.Ride.loadAutosave()), true);
    assert.equal(freeRestored.Ride.getState().resistance, 4.5);
  } finally {
    freeRestored.cleanup();
  }
});

test('laps close on demand and count power, heart rate and time per lap', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(10000));
    h.Ride.start();
    // Lap 1: 200 W for three seconds.
    h.emit('bike', { data: { present: { speed: true, power: true, heartRate: true }, speed: 30, power: 200, heartRate: 140 } });
    h.advance(3000);
    assert.equal(h.Ride.getState().lap.avgPower, 200);
    assert.equal(h.Ride.getState().lap.avgHr, 140);
    assert.equal(h.Ride.getState().laps, 0);
    assert.equal(h.Ride.lap(), true);
    let s = h.Ride.getState();
    assert.equal(s.laps, 1);
    assert.equal(s.lastLap.avgPower, 200);
    assert.equal(s.lastLap.avgHr, 140);
    assert.ok(s.lastLap.timerMs > 0 && s.lastLap.timerMs <= 3000, 'last lap time ' + s.lastLap.timerMs);
    // The closing sample belongs to the lap that just ended (the FIT lap
    // includes the sample at its mark), so the new lap starts empty.
    assert.equal(s.lap.avgPower, null);
    assert.equal(s.lap.timerMs, 0);

    // Lap 2: 300 W for two seconds.
    h.emit('bike', { data: { present: { power: true, heartRate: true }, power: 300, heartRate: 160 } });
    h.advance(2000);
    s = h.Ride.getState();
    assert.equal(s.lap.avgPower, 300);
    assert.equal(s.lap.avgHr, 160);
    assert.ok(s.lap.timerMs >= 1000, 'this lap time ' + s.lap.timerMs);
    assert.equal(s.lastLap.avgPower, 200, 'the last lap stays the previous one until the next mark');

    assert.equal(h.Ride.lap(), true);
    s = h.Ride.getState();
    assert.equal(s.laps, 2);
    assert.equal(s.lastLap.avgPower, 300);
    assert.equal(s.lastLap.avgHr, 160);

    // The marks reach the payload as lap events, inside the recorded span.
    h.Ride.pause();
    assert.equal(h.Ride.lap(), false, 'a paused ride cannot start a lap');
    h.Ride.resume();
    h.Ride.lap();
    h.Ride.finish();
    const payload = JSON.parse(h.Ride.saveJSON());
    const marks = payload.events.filter(function (e) { return e.type === 'lap'; });
    assert.equal(marks.length, 3);
    const first = payload.samples[0].ts;
    const last = payload.samples[payload.samples.length - 1].ts;
    for (const mark of marks) {
      assert.ok(mark.ts >= first && mark.ts <= last, 'lap mark outside the ride: ' + mark.ts);
      assert.ok(payload.samples.some(function (smp) { return smp.ts === mark.ts; }), 'lap mark has no sample');
    }
    // Laps survive in the summary for the dialog.
    assert.equal(h.Ride.getState().summary.laps, 3);
  } finally {
    h.cleanup();
  }
});

test('a lap needs a running ride and autosave keeps laps across restore', () => {
  const first = loadRide({ trainer: true });
  let saved;
  try {
    first.Ride.setRoute(route(10000));
    assert.equal(first.Ride.lap(), false, 'idle ride has no lap');
    first.Ride.start();
    first.emit('bike', { data: { present: { power: true }, power: 250 } });
    first.advance(3000);
    first.Ride.lap();
    first.emit('bike', { data: { present: { power: true }, power: 100 } });
    first.advance(2000);
    first.Ride.pause();
    assert.equal(first.Ride.lap(), false, 'paused ride has no lap');
    saved = JSON.parse(first.store.get(AUTOSAVE_KEY));
    assert.equal(saved.laps.length, 1);
  } finally {
    first.cleanup();
  }

  const second = loadRide({ trainer: true, store: [[AUTOSAVE_KEY, JSON.stringify(saved)]] });
  try {
    assert.equal(second.Ride.restore(second.Ride.loadAutosave()), true);
    const s = second.Ride.getState();
    assert.equal(s.laps, 1);
    assert.equal(s.lastLap.avgPower, 250);
    // The lap in progress is the second one, counted from the closing sample.
    assert.equal(s.lap.avgPower, 100);
    second.Ride.setRoute(route(10000));
    second.Ride.resume();
    second.emit('bike', { data: { present: { power: true }, power: 100 } });
    second.advance(1000);
    second.Ride.lap();
    assert.equal(second.Ride.getState().laps, 2);
    const payload = JSON.parse(second.Ride.saveJSON());
    assert.equal(payload.events.filter(function (e) { return e.type === 'lap'; }).length, 2);
  } finally {
    second.cleanup();
  }
});

test('the mode is locked while paused', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.Ride.pause();
    assert.equal(h.Ride.setMode('erg'), false);
    assert.equal(h.Ride.getState().mode, 'route');
  } finally {
    h.cleanup();
  }
});

test('start and resume need trainer control and report its loss once', () => {
  const h = loadRide({ trainer: true, control: false });
  const errors = [];
  h.Ride.on('control-error', function (msg) { errors.push(msg); });
  try {
    h.Ride.setRoute(route(1000));
    assert.throws(function () { h.Ride.start(); }, /not granted control/i);
    h.setControlHeld(true);
    h.Ride.start();
    h.advance(2000);
    h.setControlHeld(false);
    h.advance(4000);
    assert.match(h.Ride.getState().controlError, /not granted control/i);
    assert.equal(errors.length, 1, 'the missing control is reported once');
    h.Ride.pause();
    assert.throws(function () { h.Ride.resume(); }, /not granted control/i);
  } finally {
    h.cleanup();
  }
});

test('a connected power meter is the recorded power source and the trainer stays in control', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setRoute(route(3000));
    h.Ride.start();
    h.emit('bike', { data: { present: { speed: true, power: true }, speed: 36, power: 200 } });
    h.emit('power', { power: 260 });
    h.advance(1000);
    let last = h.Ride.getState();
    assert.equal(last.live.power, 260);
    assert.equal(h.Ride.getSamples()[1].power, 260);
    // The grade is still driven by the trainer.
    assert.ok(h.controls.some(function (c) { return c.kind === 'sim'; }), 'the trainer still receives the grade');

    // A power meter drop falls back to the trainer reading.
    h.emit('device', { kind: 'power', state: 'off' });
    assert.equal(h.Ride.getState().live.power, 200);
    h.advance(1000);
    last = h.Ride.getState();
    assert.equal(h.Ride.getSamples()[2].power, 200);

    // A power meter that goes quiet is stale too: the trainer wins again.
    h.emit('power', { power: 300 });
    h.advance(1000);
    assert.equal(h.Ride.getSamples()[3].power, 300);
    for (let i = 0; i < 5; i++) {
      h.emit('bike', { data: { present: { speed: true, power: true }, speed: 36, power: 210 } });
      h.advance(1000);
    }
    assert.equal(h.Ride.getSamples()[h.Ride.getSamples().length - 1].power, 210);
  } finally {
    h.cleanup();
  }
});

test('a power meter does not change a reference ride', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.emit('power', { power: 400 });
    h.advance(2000);
    const s = h.Ride.getState();
    assert.equal(s.live.power, 150);
    assert.equal(h.Ride.getSamples()[1].power, 150);
  } finally {
    h.cleanup();
  }
});

test('the optional 3 s power average smooths the live readout only', () => {
  const h = loadRide({ trainer: true });
  const settings = {
    riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, estPowerW: 150,
    units: 'metric', powerAvg3s: true,
  };
  const feed = function (w) {
    h.emit('bike', { data: { present: { speed: true, power: true }, speed: 36, power: w } });
    h.advance(1000);
  };
  try {
    h.Ride.setRoute(route(6000));
    h.Ride.start();
    // Off by default: the tile shows the last trainer packet.
    feed(100); feed(120); feed(140);
    assert.equal(h.Ride.getState().live.power, 140);
    assert.equal(h.Ride.getState().powerAvg3s, false);

    // On: the mean of the last three recorded 1 s samples, rounded once so
    // the tile and the zone it tints read the same watt.
    h.Ride.setSettings(settings);
    assert.equal(h.Ride.getState().live.power, 120);
    feed(300);
    const s = h.Ride.getState();
    assert.equal(s.live.power, 187);
    // Recorded samples, the average and the maximum stay raw.
    const samples = h.Ride.getSamples();
    assert.equal(samples[samples.length - 1].power, 300);
    assert.equal(s.avgPower, 165);
    assert.equal(s.maxPower, 300);

    // Off again: back to the last reading.
    h.Ride.setSettings(Object.assign({}, settings, { powerAvg3s: false }));
    assert.equal(h.Ride.getState().live.power, 300);

    // A pause gap starts a new window; the mean does not reach across it.
    h.Ride.setSettings(settings);
    h.Ride.pause();
    h.advance(5000);
    h.Ride.resume();
    feed(240);
    assert.equal(h.Ride.getState().live.power, 240);

    // A sample without a power reading ends the window too, and a stale
    // reading shows nothing instead of an old mean.
    h.advance(4000);
    assert.equal(h.Ride.getState().live.power, null);
    feed(200);
    assert.equal(h.Ride.getState().live.power, 200);
  } finally {
    h.cleanup();
  }
});

test('RR intervals from the HR strap are carried into the recorded sample', () => {
  const h = loadRide();
  try {
    h.Ride.setRoute(route(1000));
    h.Ride.setSource('reference');
    // Beats before the ride is running are not recorded.
    h.emit('hr', { data: { heartRate: 120, rr: [0.5] } });
    h.Ride.start();
    h.advance(1000);
    assert.equal(h.Ride.getSamples()[1].rr, undefined);

    // 0.8 s and 0.859375 s become 800 ms and 859 ms; an implausible beat is
    // dropped and a burst is bounded to sixteen intervals.
    h.emit('hr', { data: { heartRate: 140, rr: [0.8, 0.859375, 0.05, 4] } });
    h.advance(1000);
    assert.deepEqual(h.Ride.getSamples()[2].rr, [800, 859]);

    const burst = [];
    for (let i = 0; i < 20; i++) burst.push(0.85);
    h.emit('hr', { data: { heartRate: 141, rr: burst } });
    h.advance(1000);
    assert.equal(h.Ride.getSamples()[3].rr.length, 16);

    // The next sample without a beat carries no rr field; the autosave keeps
    // the recorded intervals.
    h.advance(1000);
    assert.equal(h.Ride.getSamples()[4].rr, undefined);
    h.Ride.pause();
    const saved = JSON.parse(h.store.get(AUTOSAVE_KEY));
    assert.deepEqual(saved.samples[2].rr, [800, 859]);
  } finally {
    h.cleanup();
  }
});

test('a response body that never arrives times out', async () => {
  const h = loadRide({ bodyHang: true });
  try {
    h.Ride.setRoute(route(200, 'Loop'));
    h.Ride.setSource('reference');
    h.Ride.start();
    h.advance(40000);
    assert.equal(h.Ride.getState().status, 'finished');

    const errors = [];
    h.Ride.on('save-error', function (message) { errors.push(message); });
    const timers = [];
    const realSetTimeout = globalThis.setTimeout;
    globalThis.setTimeout = function (fn, ms) {
      timers.push({ fn: fn, ms: ms });
      return timers.length;
    };
    let saving;
    try {
      saving = h.Ride.save();
      const timeout = timers.find(function (t) { return t.ms === 15000; });
      assert.ok(timeout, 'save timeout was not scheduled');
      timeout.fn();
      assert.equal(await saving, false);
    } finally {
      globalThis.setTimeout = realSetTimeout;
    }
    assert.equal(h.Ride.getState().status, 'finished');
    assert.match(errors[0], /timed out/);
  } finally {
    h.cleanup();
  }
});

// --- structured workouts --------------------------------------------------

// A small library workout: a 60 s ramp 100 -> 150 W, then a 60 s 200 W step
// and a 60 s flat FreeRide grade step.
function workout() {
  return {
    id: '20260101-120000-abcd',
    name: 'Test workout',
    ftpW: 200,
    blocks: [
      { repeat: 1, steps: [{ name: 'Warm-up', seconds: 60, target: 'watt', from: 100, to: 150 }] },
      { repeat: 2, steps: [
        { name: 'On', seconds: 60, target: 'watt', from: 200, to: 200 },
        { name: 'Off', seconds: 30, target: 'watt', from: 100, to: 100 },
      ] },
      { repeat: 1, steps: [{ name: 'Free ride', seconds: 60, target: 'grade', from: 0, to: 0 }] },
    ],
  };
}

function lastPower(h) {
  const list = h.controls.filter(function (c) { return c.kind === 'power'; });
  return list.length ? list[list.length - 1].args[0] : null;
}

// Advance in one-second steps with the microtask queue drained after each,
// so the control queue can answer between trainer writes.
async function settle(h, ms) {
  const end = h.now() + ms;
  while (h.now() < end) {
    h.advance(Math.min(1000, end - h.now()));
    await flush();
  }
}

test('a workout runs in free mode and steps its ERG target', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setMode('free');
    assert.equal(h.Ride.setWorkout(workout()), true);
    let s = h.Ride.getState();
    assert.equal(s.workout.name, 'Test workout');
    assert.equal(s.workout.stepName, 'Warm-up');
    assert.equal(s.workout.left, 60);
    // The first step's target is ready before Start.
    assert.equal(s.ergTarget, 100);

    h.Ride.start();
    await flush();
    assert.equal(lastPower(h), 100);
    assert.equal(h.Ride.getState().workout.stepName, 'Warm-up');

    // Halfway through the ramp the target is 125 W.
    await settle(h, 30000);
    s = h.Ride.getState();
    assert.equal(s.ergTarget, 125);
    assert.equal(s.workout.target, 'watt');
    assert.equal(Math.round(s.workout.value), 125);
    assert.ok(lastPower(h) >= 123 && lastPower(h) <= 127, 'ramp power ' + lastPower(h));

    // The next step is 200 W over two rounds of On/Off.
    await settle(h, 31000);
    s = h.Ride.getState();
    assert.equal(s.workout.stepName, 'On');
    assert.equal(s.workout.round, 1);
    assert.equal(s.workout.rounds, 2);
    assert.equal(s.ergTarget, 200);
    await settle(h, 1000);
    assert.equal(lastPower(h), 200);

    // The Off step drops to 100 W, and round 2 returns to 200 W.
    await settle(h, 59000);
    assert.equal(h.Ride.getState().workout.stepName, 'Off');
    assert.equal(h.Ride.getState().ergTarget, 100);
    await settle(h, 1000);
    assert.equal(lastPower(h), 100);
    await settle(h, 30000);
    assert.equal(h.Ride.getState().workout.stepName, 'On');
    assert.equal(h.Ride.getState().workout.round, 2);
    assert.equal(h.Ride.getState().ergTarget, 200);

    // A watt step in the samples keeps its prescribed target.
    const samples = h.Ride.getSamples();
    const onSample = samples.find(function (x) { return x.targetW != null; });
    assert.ok(onSample && onSample.targetW >= 100 && onSample.targetW <= 200, 'sample targetW ' + (onSample && onSample.targetW));
  } finally {
    h.cleanup();
  }
});

test('a free-ride grade step in a workout drives the simulation', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setMode('free');
    h.Ride.setWorkout({ id: 'w', name: 'Mixed', blocks: [
      { repeat: 1, steps: [
        { name: 'Climb', seconds: 30, target: 'grade', from: 6, to: 6 },
        { name: 'Flat', seconds: 30, target: 'grade', from: 0, to: 0 },
      ] },
    ] });
    h.Ride.start();
    await flush();
    // The grade step sends a simulation command, not an ERG target.
    assert.equal(h.controls.filter(function (c) { return c.kind === 'power'; }).length, 0);
    // The first write eases from 0 %, the way a free profile starts.
    assert.ok(Number(lastSim(h)[1]) > 0 && Number(lastSim(h)[1]) < 5.5,
      'first climb target eases, got ' + lastSim(h)[1]);
    await settle(h, 6000);
    assert.ok(h.controls.some(function (c) { return c.kind === 'sim' && c.args[1] > 0; }),
      'grade step sent ' + JSON.stringify(h.controls));
    assert.equal(h.Ride.getState().workout.target, 'grade');
    assert.ok(Math.abs(Number(lastSim(h)[1]) - 6) < 0.5, 'the climb eases to 6 %, got ' + lastSim(h)[1]);

    await settle(h, 25000);
    assert.equal(h.Ride.getState().workout.stepName, 'Flat');
    for (let i = 0; i < 8; i++) await settle(h, 1000);
    assert.ok(Math.abs(Number(lastSim(h)[1])) < 0.5, 'the flat step eases to 0 %, got ' + lastSim(h)[1]);
  } finally {
    h.cleanup();
  }
});

test('a finished workout ends through the existing finish path', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setMode('free');
    h.Ride.setWorkout(workout());
    h.Ride.start();
    h.Ride.adjustPower(10);
    const total = 60 + 2 * (60 + 30) + 60; // 300 s
    h.advance((total + 2) * 1000);
    const s = h.Ride.getState();
    assert.equal(s.status, 'finished');
    assert.equal(s.finishReason, 'workout');
    assert.equal(s.summary.name, 'Test workout');
    assert.equal(s.summary.reason, 'workout');
    assert.equal(s.workout.finished, true);
    assert.equal(h.Ride.keepRiding(), false);
    // Nothing posted until Save, and Save uses the existing ride payload.
    assert.equal(h.requests.length, 0);
    assert.equal(await h.Ride.save(), true);
    await flush();
    assert.equal(h.requests.length, 1);
    assert.equal(h.requests[0].name, 'Test workout');
    assert.equal(h.Ride.getState().status, 'idle');
    // The chosen workout stays loaded for a repeat, its offset cleared and
    // the idle target back on the first step.
    assert.equal(h.Ride.getState().workout.id, '20260101-120000-abcd');
    assert.equal(h.Ride.getState().workout.seconds, 0);
    assert.equal(h.Ride.getState().workoutOffsetW, 0);
    assert.equal(h.Ride.getState().ergTarget, 100);
  } finally {
    h.cleanup();
  }
});

test('the rider offset moves the workout ERG target and carries across steps', async () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setMode('free');
    h.Ride.setWorkout(workout());
    h.Ride.start();
    await settle(h, 61000); // into the 200 W On step
    assert.equal(h.Ride.getState().ergTarget, 200);

    assert.equal(h.Ride.adjustPower(10), true);
    assert.equal(h.Ride.getState().ergTarget, 210);
    assert.equal(h.Ride.getState().workoutOffsetW, 10);
    await settle(h, 1000);
    assert.equal(lastPower(h), 210);

    // Reset returns the step's prescribed target.
    assert.equal(h.Ride.resetPower(), true);
    assert.equal(h.Ride.getState().ergTarget, 200);
    assert.equal(h.Ride.getState().workoutOffsetW, 0);

    // A +20 W offset carries into the next step: 100 + 20 = 120 W.
    h.Ride.adjustPower(10);
    h.Ride.adjustPower(10);
    await settle(h, 59000); // into Off
    assert.equal(h.Ride.getState().workout.stepName, 'Off');
    assert.equal(h.Ride.getState().ergTarget, 120);

    // Without an offset reset does nothing.
    h.Ride.resetPower();
    assert.equal(h.Ride.resetPower(), false);
  } finally {
    h.cleanup();
  }
});

test('setWorkout is refused while riding and replaces a profile', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setMode('free');
    h.Ride.setProfile('hills', { duration: 300 });
    assert.ok(h.Ride.getState().profile);
    assert.equal(h.Ride.setWorkout(workout()), true);
    assert.equal(h.Ride.getState().profile, null);
    assert.ok(h.Ride.getState().workout);

    // Choosing a profile again drops the workout.
    assert.equal(h.Ride.setProfile('intervals', { rounds: 1, on: 30, off: 30 }), true);
    assert.equal(h.Ride.getState().workout, null);
    assert.ok(h.Ride.getState().profile);

    // A ride locks the choice.
    h.Ride.setWorkout(workout());
    h.Ride.start();
    assert.equal(h.Ride.setWorkout(null), false);
    assert.ok(h.Ride.getState().workout);
  } finally {
    h.cleanup();
  }
});

test('a workout autosaves and restores with its step clock', () => {
  const first = loadRide({ trainer: true });
  let saved;
  try {
    first.Ride.setMode('free');
    first.Ride.setWorkout(workout());
    first.Ride.start();
    first.advance(61000);
    first.Ride.adjustPower(10);
    first.Ride.pause();
    saved = JSON.parse(first.store.get(AUTOSAVE_KEY));
    assert.equal(saved.workout.name, 'Test workout');
    assert.ok(saved.workoutSeconds >= 60);
    assert.equal(saved.workoutOffsetW, 10);
  } finally {
    first.cleanup();
  }
  const restored = loadRide({ trainer: true, store: [[AUTOSAVE_KEY, JSON.stringify(saved)]] });
  try {
    assert.equal(restored.Ride.restore(restored.Ride.loadAutosave()), true);
    const s = restored.Ride.getState();
    assert.equal(s.status, 'paused');
    assert.equal(s.mode, 'free');
    assert.equal(s.workout.name, 'Test workout');
    assert.ok(s.workout.seconds >= 60);
    assert.equal(s.workoutOffsetW, 10);
    assert.equal(s.ergTarget, 210);
  } finally {
    restored.cleanup();
  }
});

test('a finished workout restored from autosave keeps its reason', async () => {
  const h = loadRide({ trainer: true });
  let saved;
  try {
    h.Ride.setMode('free');
    h.Ride.setWorkout(workout());
    h.Ride.start();
    h.advance(302000);
    assert.equal(h.Ride.getState().status, 'finished');
    saved = JSON.parse(h.store.get(AUTOSAVE_KEY));
    assert.equal(saved.finishReason, 'workout');
  } finally {
    h.cleanup();
  }
  const second = loadRide({ trainer: true, store: [[AUTOSAVE_KEY, JSON.stringify(saved)]] });
  try {
    assert.equal(second.Ride.restore(second.Ride.loadAutosave()), true);
    assert.equal(second.Ride.getState().status, 'finished');
    assert.equal(second.Ride.getState().finishReason, 'workout');
    assert.equal(second.Ride.keepRiding(), false);
  } finally {
    second.cleanup();
  }
});

// --- auto-pause ------------------------------------------------------------

function autoPauseSettings(extra) {
  return Object.assign({
    riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, cw: 0.374,
    estPowerW: 150, units: 'metric', autoPause: true,
  }, extra || {});
}

// A trainer packet with the given speed (km/h) and cadence (rpm).
function pedal(h, kmh, rpm) {
  h.emit('bike', { data: { present: { speed: kmh != null, cadence: rpm != null }, speed: kmh, cadence: rpm } });
}

test('auto-pause is off by default', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setMode('erg');
    h.Ride.start();
    pedal(h, 20, 80);
    h.advance(1000);
    pedal(h, 0.5, 0);
    h.advance(5000);
    const s = h.Ride.getState();
    assert.equal(s.autoPause, false);
    assert.equal(s.status, 'running');
    assert.equal(s.pauseReason, null);
  } finally {
    h.cleanup();
  }
});

test('auto-pause needs the full 3 s below 1 km/h and resumes on pedalling', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(autoPauseSettings());
    h.Ride.setMode('erg');
    h.Ride.start();
    pedal(h, 20, 80);
    h.advance(1000);

    pedal(h, 0.5, 0);
    h.advance(250);
    // Below 1 km/h for less than 3 s: still running.
    for (let i = 0; i < 10; i++) {
      pedal(h, 0.5, 0);
      h.advance(250);
    }
    assert.equal(h.Ride.getState().status, 'running', 'paused before the 3 s window');
    for (let i = 0; i < 3; i++) {
      pedal(h, 0.5, 0);
      h.advance(250);
    }
    const s = h.Ride.getState();
    assert.equal(s.status, 'paused');
    assert.equal(s.pauseReason, 'auto');
    // The trainer stays in the FTMS running state so its data keeps coming;
    // only the neutral grade command goes out.
    assert.equal(h.writes.includes('pause'), false);
    // Moving time stops like a manual pause.
    const pausedAt = s.timerMs;
    h.advance(4000);
    assert.equal(h.Ride.getState().timerMs, pausedAt);

    // Standing still does not resume.
    pedal(h, 0.5, 0);
    h.advance(1000);
    assert.equal(h.Ride.getState().status, 'paused');

    // Pedalling again does, without a button.
    pedal(h, 12, 80);
    h.advance(250);
    const running = h.Ride.getState();
    assert.equal(running.status, 'running');
    assert.equal(running.pauseReason, null);
    h.advance(1000);
    assert.ok(h.Ride.getState().timerMs > pausedAt, 'moving time did not continue');
  } finally {
    h.cleanup();
  }
});

test('a short drop below the threshold does not auto-pause', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(autoPauseSettings());
    h.Ride.setMode('erg');
    h.Ride.start();
    pedal(h, 20, 80);
    h.advance(1000);
    // Two seconds of zero speed, then back up to speed.
    for (let i = 0; i < 8; i++) {
      pedal(h, 0, 0);
      h.advance(250);
    }
    for (let i = 0; i < 8; i++) {
      pedal(h, 20, 80);
      h.advance(250);
    }
    // Again under 3 s stopped: the window restarts, the ride stays running.
    for (let i = 0; i < 8; i++) {
      pedal(h, 0, 0);
      h.advance(250);
    }
    assert.equal(h.Ride.getState().status, 'running');
    assert.equal(h.Ride.getState().pauseReason, null);
  } finally {
    h.cleanup();
  }
});

test('auto-pause counts a speed dropout with cadence 0', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(autoPauseSettings());
    h.Ride.setMode('erg');
    h.Ride.start();
    pedal(h, 20, 80);
    h.advance(1000);
    // Speed notifications stop; the trainer still reports cadence 0. The
    // stale speed plus the cadence pause the ride after the 3 s window.
    for (let i = 0; i < 16; i++) {
      pedal(h, null, 0);
      h.advance(500);
    }
    const s = h.Ride.getState();
    assert.equal(s.status, 'paused');
    assert.equal(s.pauseReason, 'auto');
  } finally {
    h.cleanup();
  }
});

test('a ride without speed readings never auto-pauses', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(autoPauseSettings());
    h.Ride.setMode('erg');
    h.Ride.start();
    for (let i = 0; i < 20; i++) {
      h.emit('bike', { data: { present: { cadence: true, power: true }, cadence: 0, power: 0 } });
      h.advance(500);
    }
    const s = h.Ride.getState();
    assert.equal(s.status, 'running');
    assert.equal(s.pauseReason, null);
  } finally {
    h.cleanup();
  }
});

test('a reference ride never auto-pauses, even with a silent trainer', () => {
  const h = loadRide();
  try {
    h.Ride.setSettings(autoPauseSettings());
    h.Ride.setRoute(route(5000));
    h.Ride.setSource('reference');
    h.Ride.start();
    pedal(h, 0, 0);
    h.advance(10000);
    const s = h.Ride.getState();
    assert.equal(s.status, 'running');
    assert.equal(s.pauseReason, null);
  } finally {
    h.cleanup();
  }
});

test('a manual pause is not resumed by pedalling', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(autoPauseSettings());
    h.Ride.setMode('erg');
    h.Ride.start();
    pedal(h, 20, 80);
    h.advance(1000);
    h.Ride.pause();
    assert.equal(h.Ride.getState().pauseReason, 'manual');
    pedal(h, 20, 80);
    h.advance(2000);
    assert.equal(h.Ride.getState().status, 'paused');
  } finally {
    h.cleanup();
  }
});

test('a ride paused by auto-pause resumes with the Resume button', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(autoPauseSettings());
    h.Ride.setMode('erg');
    h.Ride.start();
    pedal(h, 20, 80);
    h.advance(1000);
    pedal(h, 0, 0);
    for (let i = 0; i < 16; i++) {
      pedal(h, 0, 0);
      h.advance(250);
    }
    assert.equal(h.Ride.getState().status, 'paused');
    assert.equal(h.Ride.getState().pauseReason, 'auto');
    h.Ride.resume();
    const s = h.Ride.getState();
    assert.equal(s.status, 'running');
    assert.equal(s.pauseReason, null);
  } finally {
    h.cleanup();
  }
});


// --- sound cues ------------------------------------------------------------

function cueSettings(extra) {
  return Object.assign({
    riderKg: 75, bikeKg: 10, maxGrade: 10, crr: 0.004, cw: 0.374,
    estPowerW: 150, units: 'metric', soundCues: true, ftpW: 0,
  }, extra || {});
}

function recordCues(h) {
  const cues = [];
  h.Ride.on('cue', function (kind) { cues.push(kind); });
  return cues;
}

test('sound cues are off by default and emit nothing', () => {
  const h = loadRide({ trainer: true });
  try {
    assert.equal(h.Ride.getState().soundCues, false);
    h.Ride.setMode('free');
    h.Ride.setProfile('intervals', { shape: 'flat', rounds: 1, on: 30, off: 30, warmup: 0, cooldown: 0 });
    const cues = recordCues(h);
    h.Ride.start();
    h.advance(62000);
    assert.equal(h.Ride.getState().status, 'finished');
    assert.deepEqual(cues, []);
  } finally {
    h.cleanup();
  }
});

test('a soft profile step warns once and changes at the boundary', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(cueSettings());
    assert.equal(h.Ride.getState().soundCues, true);
    h.Ride.setMode('free');
    h.Ride.setProfile('hills', { duration: 300, flatGrade: 0, climbGrade: 4, flatLen: 30, climbLen: 600 });
    const cues = recordCues(h);
    h.Ride.start();
    h.advance(31000);
    assert.deepEqual(cues, ['warn', 'change']);
    // Ticking on through the next step does not repeat the warning.
    h.advance(5000);
    assert.equal(cues.filter(function (k) { return k === 'warn'; }).length, 1);
    assert.equal(cues.filter(function (k) { return k === 'change'; }).length, 1);
  } finally {
    h.cleanup();
  }
});

test('a hard profile step counts down and the profile ends with one end cue', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(cueSettings());
    h.Ride.setMode('free');
    h.Ride.setProfile('intervals', { shape: 'flat', rounds: 1, on: 30, off: 30, warmup: 0, cooldown: 0 });
    const cues = recordCues(h);
    h.Ride.start();
    h.advance(61000);
    assert.deepEqual(cues, ['count', 'count', 'count', 'change', 'warn', 'end']);
    assert.equal(cues.filter(function (k) { return k === 'warn'; }).length, 1);
  } finally {
    h.cleanup();
  }
});

function cueWorkout() {
  return {
    id: 'w-cue',
    name: 'Cue workout',
    blocks: [
      { repeat: 1, steps: [
        { name: 'Hard', seconds: 30, target: 'watt', from: 200, to: 200 },
        { name: 'Easy', seconds: 30, target: 'watt', from: 100, to: 100 },
        { name: 'Climb', seconds: 30, target: 'grade', from: 6, to: 6 },
      ] },
    ],
  };
}

test('a workout counts hard watt steps, warns soft and grade steps and ends', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(cueSettings({ ftpW: 150 }));
    h.Ride.setMode('free');
    h.Ride.setWorkout(cueWorkout());
    const cues = recordCues(h);
    h.Ride.start();
    h.advance(91000);
    assert.equal(h.Ride.getState().status, 'finished');
    assert.deepEqual(cues, ['count', 'count', 'count', 'change', 'warn', 'change', 'warn', 'end']);
  } finally {
    h.cleanup();
  }
});

test('a workout ramp counts once its interpolated target reaches FTP', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(cueSettings({ ftpW: 150 }));
    h.Ride.setMode('free');
    h.Ride.setWorkout({ id: 'w-ramp', name: 'Ramp', blocks: [
      { repeat: 1, steps: [{ name: 'Ramp', seconds: 30, target: 'watt', from: 100, to: 200 }] },
    ] });
    const cues = recordCues(h);
    h.Ride.start();
    h.advance(31000);
    // At 27 s the target is 190 W, above the 150 W FTP.
    assert.deepEqual(cues, ['count', 'count', 'count', 'end']);
  } finally {
    h.cleanup();
  }
});

test('a ramp that crosses FTP inside the last 3 s still warns once', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(cueSettings({ ftpW: 191 }));
    h.Ride.setMode('free');
    h.Ride.setWorkout({ id: 'w-late', name: 'Late ramp', blocks: [
      { repeat: 1, steps: [{ name: 'Ramp', seconds: 30, target: 'watt', from: 100, to: 200 }] },
    ] });
    const cues = recordCues(h);
    h.Ride.start();
    h.advance(31000);
    // At 27 s the target is 190 W, below the 191 W FTP; it only crosses FTP
    // at 28 s. The step is decided at the countdown start, so it stays soft.
    assert.deepEqual(cues, ['warn', 'end']);
  } finally {
    h.cleanup();
  }
});

test('with FTP unset no workout step counts as hard', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(cueSettings({ ftpW: 0 }));
    h.Ride.setMode('free');
    h.Ride.setWorkout(cueWorkout());
    const cues = recordCues(h);
    h.Ride.start();
    h.advance(91000);
    assert.deepEqual(cues, ['warn', 'change', 'warn', 'change', 'warn', 'end']);
    assert.equal(cues.indexOf('count'), -1);
  } finally {
    h.cleanup();
  }
});

test('pausing after the warning does not replay it on resume', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(cueSettings());
    h.Ride.setMode('free');
    h.Ride.setProfile('hills', { duration: 300, flatGrade: 0, climbGrade: 4, flatLen: 30, climbLen: 600 });
    const cues = recordCues(h);
    h.Ride.start();
    h.advance(28000);
    assert.deepEqual(cues, ['warn']);
    h.Ride.pause();
    h.advance(5000);
    assert.deepEqual(cues, ['warn']);
    h.Ride.resume();
    h.advance(2000);
    assert.deepEqual(cues, ['warn', 'change']);
    h.advance(1000);
    assert.equal(cues.filter(function (k) { return k === 'warn'; }).length, 1);
    assert.equal(cues.filter(function (k) { return k === 'change'; }).length, 1);
  } finally {
    h.cleanup();
  }
});

test('a route ride emits no sound cue', () => {
  const h = loadRide({ trainer: true });
  try {
    h.Ride.setSettings(cueSettings());
    h.Ride.setRoute(route(1000));
    const cues = recordCues(h);
    h.Ride.start();
    h.advance(5000);
    assert.deepEqual(cues, []);
  } finally {
    h.cleanup();
  }
});
