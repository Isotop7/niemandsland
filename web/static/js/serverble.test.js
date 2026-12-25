// Run with: node --test web/static/js/serverble.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const FILE = require.resolve('./serverble.js');

function settle() {
  return new Promise(function (resolve) { setImmediate(resolve); });
}

async function settleAll() {
  for (let i = 0; i < 8; i++) await settle();
}

// A fake EventSource that records its listeners and lets the test push
// SSE frames through them.
function fakeEventSource() {
  const handlers = {};
  const instances = [];
  class FakeEventSource {
    constructor(url) {
      this.url = url;
      instances.push(this);
    }
    addEventListener(type, fn) {
      (handlers[type] = handlers[type] || []).push(fn);
    }
  }
  return {
    klass: FakeEventSource,
    instances: instances,
    emit(type, payload) {
      (handlers[type] || []).forEach(function (fn) {
        fn({ data: JSON.stringify(payload) });
      });
    },
  };
}

// A fake fetch that records calls and answers from a queue.
function fakeFetch(queue) {
  const calls = [];
  const fn = function (path, opts) {
    calls.push({ path: path, body: JSON.parse(opts.body || '{}') });
    const next = queue.length ? queue.shift() : { ok: true, data: {} };
    return Promise.resolve({
      ok: next.ok,
      status: next.status || (next.ok ? 200 : 400),
      text: function () {
        return Promise.resolve(next.raw !== undefined ? next.raw : JSON.stringify(next.data || {}));
      },
    });
  };
  fn.calls = calls;
  return fn;
}

// A minimal DOM good enough for the picker: elements by id, created
// buttons and stored listeners.
function fakeDocument() {
  const elements = {};
  function element(id) {
    const listeners = {};
    return {
      id: id,
      hidden: true,
      textContent: '',
      innerHTML: '',
      children: [],
      dataset: {},
      classList: { add: function () {}, remove: function () {} },
      addEventListener: function (evt, fn) {
        (listeners[evt] = listeners[evt] || []).push(fn);
      },
      dispatch: function (evt, payload) {
        (listeners[evt] || []).forEach(function (fn) { fn(payload); });
      },
      appendChild: function (child) { this.children.push(child); },
      querySelector: function () { return element('card'); },
      focus: function () {},
      getAttribute: function (name) {
        const key = name.replace(/^data-/, '').replace(/-([a-z])/g, function (_, c) { return c.toUpperCase(); });
        return this.dataset[key] !== undefined ? this.dataset[key] : null;
      },
      closest: function () { return null; },
    };
  }
  return {
    elements: elements,
    getElementById: function (id) {
      if (!elements[id]) elements[id] = element(id);
      return elements[id];
    },
    createElement: function (tag) { return element(tag); },
    querySelectorAll: function () { return []; },
    addEventListener: function () {},
  };
}

// load requires serverble.js fresh with the stubbed globals and returns
// the BLE global plus the stubs. The globals stay in place: post() and
// connect() read them at call time, and the next load replaces them.
function load(options) {
  const opts = options || {};
  const es = fakeEventSource();
  const fetch = fakeFetch(opts.queue || []);
  const doc = fakeDocument();
  const logCalls = [];
  delete require.cache[FILE];
  global.EventSource = es.klass;
  global.fetch = fetch;
  global.document = doc;
  global.BLELog = { add: function () { logCalls.push(Array.from(arguments)); return true; }, enabled: function () { return true; } };
  require(FILE);
  const BLE = global.BLE;
  return { BLE: BLE, es: es, fetch: fetch, doc: doc, logCalls: logCalls };
}

const deviceEvent = {
  kind: 'trainer',
  state: 'on',
  name: 'TestTrainer',
  detail: 'TestTrainer',
  error: '',
  info: { manufacturer: 'TestMaker', model: 'T-1000', firmware: '1.2.3' },
  features: {
    machineRaw: 0x4002,
    targetRaw: 0x200c,
    machine: { cadence: true, 'power measurement': true, 'average speed': false },
    target: {
      'resistance target': true,
      'power target': true,
      'indoor bike simulation': true,
      'speed target': false,
      'spin down': true,
    },
  },
  ranges: { inclination: { min: -10, max: 6, inc: 0.1 }, power: { min: 0, max: 2000, inc: 1 }, speed: null, resistance: null },
  controlPoint: true,
  clickVersion: '',
};

test('supported is true and the event stream connects', function () {
  const env = load();
  assert.equal(env.BLE.supported(), true);
  assert.equal(env.es.instances.length, 1);
  assert.equal(env.es.instances[0].url, '/ble/events');
});

test('device events update the mirror and notify listeners', function () {
  const env = load();
  const seen = [];
  env.BLE.on('device', function (e) { seen.push(e); });
  env.es.emit('device', deviceEvent);
  assert.equal(seen.length, 1);
  const d = env.BLE.devices.trainer;
  assert.equal(d.state, 'on');
  assert.equal(d.device.name, 'TestTrainer');
  assert.equal(d.server.connected, true);
  assert.equal(d.chars.control, true);
  assert.equal(d.info.manufacturer, 'TestMaker');
  assert.equal(d.features.target['power target'], true);

  // A drop clears the link but keeps the name, like ble.js.
  env.es.emit('device', Object.assign({}, deviceEvent, { state: 'error', detail: 'Connection lost, reconnecting…' }));
  assert.equal(env.BLE.devices.trainer.state, 'error');
  assert.equal(env.BLE.devices.trainer.server, null);
  assert.equal(env.BLE.devices.trainer.device.name, 'TestTrainer');
});

test('capabilities compute from the mirrored trainer', function () {
  const env = load();
  const before = env.BLE.capabilities();
  assert.equal(before.connected, false);
  assert.equal(before.simulation, false);
  env.es.emit('device', deviceEvent);
  const cap = env.BLE.capabilities();
  assert.equal(cap.connected, true);
  assert.equal(cap.controlPoint, true);
  assert.equal(cap.simulation, true);
  assert.equal(cap.resistance, true);
  assert.equal(cap.power, true);
  assert.equal(cap.inclination, false);
  assert.equal(cap.cadence, true);
  assert.equal(cap.spinDown, true);
  assert.equal(cap.ranges.power.max, 2000);
  assert.equal(cap.info.model, 'T-1000');
});

test('control events drive hasControl and the listeners', function () {
  const env = load();
  const seen = [];
  env.BLE.on('control', function (e) { seen.push(e); });
  assert.equal(env.BLE.control.hasControl(), false);
  env.es.emit('control', { hasControl: true, reason: 'success' });
  assert.equal(env.BLE.control.hasControl(), true);
  assert.deepEqual(seen, [{ hasControl: true, reason: 'success' }]);
  env.es.emit('control', { hasControl: false, reason: 'disconnected' });
  assert.equal(env.BLE.control.hasControl(), false);
});

test('sensor events pass through to the listeners', function () {
  const env = load();
  const seen = { bike: [], hr: [], csc: [], power: [], click: [], status: [], training: [] };
  Object.keys(seen).forEach(function (type) {
    env.BLE.on(type, function (e) { seen[type].push(e); });
  });
  env.es.emit('bike', { data: { flags: 0x41, present: { power: true }, power: 250 }, raw: '41 00 fa 00', at: 1 });
  env.es.emit('hr', { data: { heartRate: 145, rr: [] }, raw: '00 91', at: 2 });
  env.es.emit('csc', { data: { flags: 2 }, cadence: 90.5, at: 3 });
  env.es.emit('power', { data: { power: 250 }, power: 250, raw: '00 00 fa 00', at: 4 });
  env.es.emit('click', { button: 'plus', slot: 'click', at: 5 });
  env.es.emit('status', { op: 4, name: 'started or resumed by the user', param: null });
  env.es.emit('training', { flags: 0, status: 2, name: 'warming up', string: null });
  assert.equal(seen.bike[0].data.power, 250);
  assert.equal(seen.hr[0].data.heartRate, 145);
  assert.equal(seen.csc[0].cadence, 90.5);
  assert.equal(seen.power[0].power, 250);
  assert.equal(seen.click[0].button, 'plus');
  assert.equal(seen.status[0].op, 4);
  assert.equal(seen.training[0].name, 'warming up');
});

test('log events feed the debug log and only control traffic the listeners', function () {
  const env = load();
  const seen = [];
  env.BLE.on('log', function (e) { seen.push(e); });
  env.es.emit('log', { kind: 'control', dir: 'tx', hex: '05 c8 00', text: 'target power 200 W', at: 1 });
  env.es.emit('log', { kind: 'bike', dir: 'rx', hex: '41 00 fa 00', text: 'indoor bike data', at: 2 });
  assert.equal(env.logCalls.length, 2);
  assert.equal(env.logCalls[0][0], 'control');
  assert.equal(env.logCalls[1][0], 'bike');
  assert.equal(seen.length, 1);
  assert.equal(seen[0].text, 'target power 200 W');
});

test('control operations post and resolve on success', async function () {
  const env = load();
  await env.BLE.control.setPower(200);
  await env.BLE.control.setSimulation(0, 3.25, 0.004, 0.33);
  await env.BLE.control.start();
  await env.BLE.control.spinDown('cancel');
  const calls = env.fetch.calls;
  assert.equal(calls.length, 4);
  assert.deepEqual(calls[0], { path: '/ble/control', body: { op: 'setPower', watts: 200 } });
  assert.deepEqual(calls[1], {
    path: '/ble/control',
    body: { op: 'setSimulation', windSpeed: 0, grade: 3.25, crr: 0.004, cw: 0.33 },
  });
  assert.deepEqual(calls[2], { path: '/ble/control', body: { op: 'start' } });
  assert.deepEqual(calls[3], { path: '/ble/control', body: { op: 'spinDown', cancel: true } });
});

test('control operations reject with the server message', async function () {
  const env = load({ queue: [{ ok: false, status: 400, data: { error: 'no response' } }] });
  await assert.rejects(env.BLE.control.reset(), function (err) {
    return err.message === 'no response';
  });
});

test('a non-JSON error body still surfaces its text', async function () {
  const env = load({ queue: [{ ok: false, status: 502, raw: 'Bad Gateway: bus gone' }] });
  await assert.rejects(env.BLE.control.reset(), function (err) {
    return err.message === 'Bad Gateway: bus gone';
  });
});

test('connectTrainer scans and the picker connects the picked device', async function () {
  const env = load({
    queue: [
      { ok: true, data: { devices: [{ id: 'AA:BB:CC:DD:EE:FF', name: 'TestTrainer', rssi: -50 }] } },
      { ok: true, data: { ok: true } },
    ],
  });
  await env.BLE.connectTrainer(false);
  await settleAll();
  assert.deepEqual(env.fetch.calls[0], { path: '/ble/scan', body: { slot: 'trainer', seconds: 8 } });

  // The picker opened and listed the device.
  const modal = env.doc.getElementById('ble-picker');
  assert.equal(modal.hidden, false);
  assert.equal(env.doc.getElementById('ble-picker-title').textContent, 'Connect Trainer');
  const list = env.doc.getElementById('ble-picker-list');
  assert.equal(list.children.length, 1);
  assert.equal(list.children[0].dataset.deviceId, 'AA:BB:CC:DD:EE:FF');

  // Picking the device posts the connect and closes the picker.
  list.dispatch('click', {
    target: {
      closest: function () {
        return { getAttribute: function () { return 'AA:BB:CC:DD:EE:FF'; } };
      },
    },
  });
  await settleAll();
  assert.deepEqual(env.fetch.calls[1], { path: '/ble/connect', body: { slot: 'trainer', id: 'AA:BB:CC:DD:EE:FF' } });
  assert.equal(modal.hidden, true);
});

test('connectTrainer with scanAll drops the service filter', async function () {
  const env = load({ queue: [{ ok: true, data: { devices: [] } }] });
  await env.BLE.connectTrainer(true);
  await settleAll();
  assert.deepEqual(env.fetch.calls[0], { path: '/ble/scan', body: { slot: '', seconds: 8 } });
});

test('a failed scan shows the error in the picker', async function () {
  const env = load({ queue: [{ ok: false, status: 502, data: { error: 'The scan failed: no adapter' } }] });
  await env.BLE.connectHR();
  await settleAll();
  const status = env.doc.getElementById('ble-picker-status');
  assert.equal(status.textContent, 'The scan failed: no adapter');
});

test('connect is refused while the slot is busy', async function () {
  const env = load();
  env.es.emit('device', deviceEvent);
  await env.BLE.connectTrainer(false);
  await settleAll();
  assert.equal(env.fetch.calls.length, 0);
});

test('disconnect posts the slot', async function () {
  const env = load();
  env.BLE.disconnect('trainer');
  await settleAll();
  assert.deepEqual(env.fetch.calls[0], { path: '/ble/disconnect', body: { slot: 'trainer' } });
  env.BLE.disconnect('toaster');
  await settleAll();
  assert.equal(env.fetch.calls.length, 1);
});

test('click slots connect through the picker', async function () {
  const env = load({ queue: [{ ok: true, data: { devices: [] } }] });
  await env.BLE.connectClick('click-2');
  await settleAll();
  assert.deepEqual(env.fetch.calls[0], { path: '/ble/scan', body: { slot: 'click-2', seconds: 8 } });
  assert.equal(env.doc.getElementById('ble-picker-title').textContent, 'Connect Click 2');
  await env.BLE.connectClick('nope');
  await settleAll();
  assert.equal(env.fetch.calls.length, 1);
});
