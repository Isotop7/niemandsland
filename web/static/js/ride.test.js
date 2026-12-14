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
      setSimulation() { writes.push('sim'); return Promise.resolve(); },
      setResistance() { writes.push('resistance'); return Promise.resolve(); },
      setPower() { writes.push('power'); return Promise.resolve(); },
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
