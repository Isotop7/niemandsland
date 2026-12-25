// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const FTMS = require('./ftms.js');
const Click = require('./click.js');
const BLE_FILE = require.resolve('./ble.js');

function settle() {
  return new Promise(function (resolve) { setImmediate(resolve); });
}

async function settleAll() {
  for (let i = 0; i < 8; i++) await settle();
}

// A GATT characteristic good enough for ble.js: notifications, writes and
// reads that can be made to fail.
function fakeChar(uuid, options) {
  const opts = options || {};
  const listeners = {};
  return {
    uuid: uuid,
    writes: [],
    notifications: false,
    readValue() {
      if (opts.readFails) return Promise.reject(new Error('not supported'));
      return Promise.resolve(new DataView(new ArrayBuffer(0)));
    },
    startNotifications() {
      this.notifications = true;
      return Promise.resolve();
    },
    addEventListener(evt, fn) {
      (listeners[evt] = listeners[evt] || []).push(fn);
    },
    dispatch(evt, payload) {
      (listeners[evt] || []).forEach(function (fn) { fn(payload); });
    },
    writeValueWithResponse(bytes) {
      this.writes.push(Array.from(bytes));
      return Promise.resolve();
    },
    // Deliver an indication or notification to ble.js.
    emit(bytes) {
      this.value = new DataView(Uint8Array.from(bytes).buffer);
      this.dispatch('characteristicvaluechanged', { target: this });
    },
  };
}

// One trainer with a control point and indoor bike data. Every other
// characteristic is optional and fails its read, which ble.js treats as
// absent.
function fakeTrainer() {
  const chars = {};
  chars[FTMS.CHAR.FEATURE] = fakeChar(FTMS.CHAR.FEATURE, { readFails: true });
  chars[FTMS.CHAR.INCLINATION_RANGE] = fakeChar(FTMS.CHAR.INCLINATION_RANGE, { readFails: true });
  chars[FTMS.CHAR.POWER_RANGE] = fakeChar(FTMS.CHAR.POWER_RANGE, { readFails: true });
  chars[FTMS.CHAR.SPEED_RANGE] = fakeChar(FTMS.CHAR.SPEED_RANGE, { readFails: true });
  chars[FTMS.CHAR.RESISTANCE_RANGE] = fakeChar(FTMS.CHAR.RESISTANCE_RANGE, { readFails: true });
  chars[FTMS.CHAR.INDOOR_BIKE_DATA] = fakeChar(FTMS.CHAR.INDOOR_BIKE_DATA);
  chars[FTMS.CHAR.STATUS] = fakeChar(FTMS.CHAR.STATUS, { readFails: true });
  chars[FTMS.CHAR.TRAINING_STATUS] = fakeChar(FTMS.CHAR.TRAINING_STATUS, { readFails: true });
  chars[FTMS.CHAR.CONTROL_POINT] = fakeChar(FTMS.CHAR.CONTROL_POINT);

  const service = {
    getCharacteristic(uuid) {
      const ch = chars[uuid];
      return ch ? Promise.resolve(ch) : Promise.reject(new Error('characteristic not found: ' + uuid));
    },
  };
  const server = {
    connected: true,
    failConnect: false,
    missingService: false,
    getPrimaryService() {
      if (this.missingService) {
        const err = new Error('service not found');
        err.name = 'NotFoundError';
        return Promise.reject(err);
      }
      // Device info and battery are optional: their reads fail, which is
      // exactly the path ble.js already tolerates.
      return Promise.resolve(service);
    },
    disconnect() { this.connected = false; },
  };
  const gatt = {
    connectCalls: 0,
    connect() {
      this.connectCalls += 1;
      if (server.failConnect) return Promise.reject(new Error('Connection failed'));
      server.connected = true;
      return Promise.resolve(server);
    },
  };
  const listeners = {};
  const device = {
    name: 'Fake trainer',
    gatt: gatt,
    addEventListener(evt, fn) {
      (listeners[evt] = listeners[evt] || []).push(fn);
    },
    removeEventListener(evt, fn) {
      const list = listeners[evt] || [];
      const i = list.indexOf(fn);
      if (i >= 0) list.splice(i, 1);
    },
    listeners(evt) {
      return (listeners[evt] || []).slice();
    },
    dispatch(evt) {
      (listeners[evt] || []).forEach(function (fn) { fn({ target: device }); });
    },
  };
  return {
    device: device,
    server: server,
    control: chars[FTMS.CHAR.CONTROL_POINT],
    bike: chars[FTMS.CHAR.INDOOR_BIKE_DATA],
  };
}

// Load ble.js against a fake navigator. The control code reads FTMS,
// navigator.bluetooth and the timers from globalThis at call time. A list
// of fakes hands out one device per chooser open, in order; an Error fake
// makes requestDevice reject with it, like a failed or cancelled chooser.
let lastRequest = null;
function loadBLE(fake) {
  delete require.cache[BLE_FILE];
  delete globalThis.BLE;
  globalThis.FTMS = FTMS;
  globalThis.Click = Click;
  lastRequest = null;
  const queue = Array.isArray(fake) ? fake.slice() : [fake];
  const next = function () {
    const f = queue.length > 1 ? queue.shift() : queue[0];
    return f && f.device ? f.device : f;
  };
  // Node exposes navigator as a getter, so it is replaced rather than
  // assigned.
  Object.defineProperty(globalThis, 'navigator', {
    configurable: true,
    value: {
      bluetooth: {
        requestDevice(options) {
          lastRequest = options;
          const f = next();
          if (f instanceof Error) return Promise.reject(f);
          return Promise.resolve(f);
        },
      },
    },
  });
  require('./ble.js');
  return globalThis.BLE;
}

function cleanupBLE() {
  delete globalThis.BLE;
  delete globalThis.FTMS;
  delete globalThis.Click;
  delete globalThis.navigator;
  delete require.cache[BLE_FILE];
}

// Connect the fake trainer and answer the request for control, which
// openTrainer waits for before it settles.
async function connectTrainer(BLE, trainer) {
  const connecting = BLE.connectTrainer(false);
  await settleAll();
  assert.equal(trainer.control.writes.length, 1, 'request control is the first write');
  trainer.control.emit([0x80, FTMS.OPCODE.REQUEST_CONTROL, FTMS.RESULT.SUCCESS]);
  await connecting;
  assert.equal(BLE.capabilities().connected, true);
}

test('control writes wait for the previous indication, in order', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  try {
    await connectTrainer(BLE, trainer);
    assert.equal(BLE.control.hasControl(), true);

    const first = BLE.control.setPower(150);
    const second = BLE.control.setResistance(3);
    await settleAll();
    // Only the first is on the wire: the second waits for the indication.
    assert.equal(trainer.control.writes.length, 2);
    assert.equal(trainer.control.writes[1][0], FTMS.OPCODE.SET_TARGET_POWER);

    trainer.control.emit([0x80, FTMS.OPCODE.SET_TARGET_POWER, FTMS.RESULT.SUCCESS]);
    await settleAll();
    assert.equal(trainer.control.writes.length, 3);
    assert.equal(trainer.control.writes[2][0], FTMS.OPCODE.SET_TARGET_RESISTANCE);

    trainer.control.emit([0x80, FTMS.OPCODE.SET_TARGET_RESISTANCE, FTMS.RESULT.SUCCESS]);
    await settleAll();
    await first;
    await second;
  } finally {
    cleanupBLE();
  }
});

test('a rejected write is reported and the queue moves on', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  try {
    await connectTrainer(BLE, trainer);

    // The trainer answers with a failure result: setSimulation throws.
    const sim = BLE.control.setSimulation(0, 4, 0.004, 0.374);
    await settleAll();
    trainer.control.emit([0x80, FTMS.OPCODE.SET_SIM_PARAMS, FTMS.RESULT.CONTROL_NOT_PERMITTED]);
    await assert.rejects(sim, /not permitted/i);

    // The queue is not stuck: the next command still goes out.
    const power = BLE.control.setPower(200);
    await settleAll();
    assert.equal(trainer.control.writes[trainer.control.writes.length - 1][0], FTMS.OPCODE.SET_TARGET_POWER);
    trainer.control.emit([0x80, FTMS.OPCODE.SET_TARGET_POWER, FTMS.RESULT.SUCCESS]);
    await power;
  } finally {
    cleanupBLE();
  }
});

test('an indication that never arrives times out and quarantines the link', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  try {
    await connectTrainer(BLE, trainer);

    // Capture the 4 s response timeout instead of waiting for it.
    const timers = [];
    const realSetTimeout = globalThis.setTimeout;
    globalThis.setTimeout = function (fn, ms) {
      timers.push({ fn: fn, ms: ms });
      return timers.length;
    };
    try {
      const noAnswer = BLE.control.setPower(150);
      const queued = BLE.control.setPower(200);
      await settleAll();
      const timeout = timers.find(function (t) { return t.ms === 4000; });
      assert.ok(timeout, 'response timeout was not scheduled');
      timeout.fn();

      // A command the trainer never acknowledged did not succeed.
      await assert.rejects(noAnswer, /no response/);
      // The queued command must not go out on the stale link.
      await assert.rejects(queued, /not ready|connection changed/);
      assert.equal(trainer.control.writes.length, 2, 'only request control and the timed-out write');
      assert.equal(trainer.server.connected, false, 'the quarantined link is closed');
      assert.equal(BLE.control.hasControl(), false);
      assert.equal(BLE.devices.trainer.state, 'error');

      // A late indication for the old link cannot satisfy anything.
      trainer.control.emit([0x80, FTMS.OPCODE.SET_TARGET_POWER, FTMS.RESULT.SUCCESS]);

      // Reconnection opens a fresh link; only then do commands go out again.
      const reconnect = timers.find(function (t) { return t.ms === 2000; });
      assert.ok(reconnect, 'reconnect was not scheduled');
      const timerCount = timers.length;
      reconnect.fn();
      await settleAll();
      assert.ok(trainer.control.writes.length >= 3, 'request control is sent on the new link');
      trainer.control.emit([0x80, FTMS.OPCODE.REQUEST_CONTROL, FTMS.RESULT.SUCCESS]);
      await settleAll();
      assert.equal(BLE.capabilities().connected, true);
      assert.ok(timers.length >= timerCount);
    } finally {
      globalThis.setTimeout = realSetTimeout;
    }
  } finally {
    cleanupBLE();
  }
});

test('disconnect neutralises the trainer before letting go', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  try {
    await connectTrainer(BLE, trainer);
    BLE.disconnect('trainer');
    await settleAll();
    // The reset goes out while the link is still usable, not after the state
    // was flipped to off.
    const last = trainer.control.writes[trainer.control.writes.length - 1];
    assert.equal(last[0], FTMS.OPCODE.RESET);

    trainer.control.emit([0x80, FTMS.OPCODE.RESET, FTMS.RESULT.SUCCESS]);
    await settleAll();
    assert.equal(BLE.devices.trainer.state, 'off');
    assert.equal(trainer.server.connected, false);
    assert.equal(BLE.control.hasControl(), false, 'a closed link does not hold control');
  } finally {
    cleanupBLE();
  }
});

test('a manual disconnect without a control point also drops control', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  try {
    await connectTrainer(BLE, trainer);
    assert.equal(BLE.control.hasControl(), true);
    // A link that never got a control point takes the second disconnect path.
    trainer.server.getPrimaryService = function () {
      return Promise.resolve({
        getCharacteristic: function () { return Promise.reject(new Error('gone')); },
      });
    };
    BLE.devices.trainer.chars.control = null;
    BLE.disconnect('trainer');
    await settleAll();
    assert.equal(BLE.control.hasControl(), false);
    assert.equal(trainer.server.connected, false);
  } finally {
    cleanupBLE();
  }
});

test('reconnection backs off and then keeps trying every 30 s', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  try {
    await connectTrainer(BLE, trainer);

    const timers = [];
    const realSetTimeout = globalThis.setTimeout;
    globalThis.setTimeout = function (fn, ms) {
      timers.push({ fn: fn, ms: ms });
      return timers.length;
    };
    try {
      trainer.device.dispatch('gattserverdisconnected');
      assert.equal(BLE.devices.trainer.state, 'error');
      assert.equal(timers.length, 1);
      assert.equal(timers[0].ms, 2000);

      // Every attempt fails: the delays grow, then stay at 30 s. The rider
      // is on the bike, so the layer does not give up and need the chooser.
      trainer.server.failConnect = true;
      const delays = [];
      for (let i = 0; i < 7; i++) {
        const timer = timers.shift();
        assert.ok(timer, 'an attempt was not scheduled');
        delays.push(timer.ms);
        timer.fn();
        await settleAll();
      }
      assert.deepEqual(delays, [2000, 4000, 8000, 16000, 30000, 30000, 30000]);
      assert.ok(timers.length > 0, 'retrying must continue');
      assert.equal(BLE.devices.trainer.state, 'error');
      assert.match(BLE.devices.trainer.detail, /retrying/i);
    } finally {
      globalThis.setTimeout = realSetTimeout;
    }
  } finally {
    cleanupBLE();
  }
});

test('a pending reconnect timer does nothing once a manual connect owns the link', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  const timers = [];
  const realSetTimeout = globalThis.setTimeout;
  globalThis.setTimeout = function (fn, ms) {
    timers.push({ fn: fn, ms: ms });
    return timers.length;
  };
  try {
    await connectTrainer(BLE, trainer);
    trainer.device.dispatch('gattserverdisconnected');
    const retry = timers.find(function (t) { return t.ms === 2000; });
    assert.ok(retry, 'reconnect was scheduled');

    // Manual connect takes over before the timer fires.
    const connecting = BLE.connectTrainer(false);
    await settleAll();
    const writesBefore = trainer.control.writes.length;
    retry.fn();
    await settleAll();
    // Only the manual attempt opened a link and asked for control once.
    assert.equal(trainer.device.gatt.connectCalls, 2);
    assert.equal(trainer.control.writes.length, writesBefore);
    trainer.control.emit([0x80, FTMS.OPCODE.REQUEST_CONTROL, FTMS.RESULT.SUCCESS]);
    await connecting;
    assert.equal(BLE.capabilities().connected, true);
  } finally {
    globalThis.setTimeout = realSetTimeout;
    cleanupBLE();
  }
});

test('an old link listener cannot tear down the new connection', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  try {
    await connectTrainer(BLE, trainer);
    const oldListener = trainer.device.listeners('gattserverdisconnected')[0];
    assert.ok(oldListener);

    // Drop and connect again through the public manual path instead of
    // waiting for the reconnect timer.
    trainer.device.dispatch('gattserverdisconnected');
    BLE.disconnect('trainer');
    const connecting = BLE.connectTrainer(false);
    await settleAll();
    trainer.control.emit([0x80, FTMS.OPCODE.REQUEST_CONTROL, FTMS.RESULT.SUCCESS]);
    await connecting;
    assert.equal(BLE.capabilities().connected, true);
    const server = trainer.server;
    assert.ok(server.connected);

    // A late event delivered to the old listener must be ignored.
    oldListener({ target: trainer.device });
    await settleAll();
    assert.equal(BLE.devices.trainer.server, server);
    assert.equal(BLE.devices.trainer.state, 'on');
    assert.equal(trainer.device.listeners('gattserverdisconnected').length, 1);
  } finally {
    cleanupBLE();
  }
});

test('an incompatible device fails once instead of retrying forever', async () => {
  const trainer = fakeTrainer();
  trainer.server.missingService = true;
  const BLE = loadBLE(trainer);
  const timers = [];
  const realSetTimeout = globalThis.setTimeout;
  globalThis.setTimeout = function (fn, ms) {
    timers.push({ fn: fn, ms: ms });
    return timers.length;
  };
  try {
    await BLE.connectTrainer(false);
    await settleAll();
    assert.equal(BLE.devices.trainer.state, 'error');
    assert.match(BLE.devices.trainer.error, /not offer|not found/i);
    assert.equal(timers.length, 0, 'no reconnect timer for an incompatible device');
  } finally {
    globalThis.setTimeout = realSetTimeout;
    cleanupBLE();
  }
});

test('a cancelled chooser stays silent', async () => {
  const err = new Error('User cancelled the requestDevice() chooser.');
  err.name = 'NotFoundError';
  const BLE = loadBLE(err);
  try {
    await BLE.connectTrainer(false);
    assert.equal(BLE.devices.trainer.state, 'off');
    assert.equal(BLE.devices.trainer.error, '');
  } finally {
    cleanupBLE();
  }
});

test('a NotFoundError that is not a cancellation surfaces the real failure', async () => {
  // Chromium reports a missing adapter, a disabled API and an unsupported
  // platform as NotFoundError too; only the message tells them apart.
  const err = new Error('Bluetooth adapter not available.');
  err.name = 'NotFoundError';
  const BLE = loadBLE(err);
  try {
    await BLE.connectTrainer(false);
    assert.equal(BLE.devices.trainer.state, 'error');
    assert.match(BLE.devices.trainer.error, /adapter not available/i);
  } finally {
    cleanupBLE();
  }
});

test('manual disconnect cancels a pending reconnect', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  const timers = [];
  const realSetTimeout = globalThis.setTimeout;
  globalThis.setTimeout = function (fn, ms) {
    timers.push({ fn: fn, ms: ms });
    return timers.length;
  };
  try {
    await connectTrainer(BLE, trainer);
    trainer.device.dispatch('gattserverdisconnected');
    const retry = timers.find(function (t) { return t.ms === 2000; });
    assert.ok(retry, 'reconnect was scheduled');
    BLE.disconnect('trainer');
    assert.equal(BLE.devices.trainer.state, 'off');
    const calls = trainer.device.gatt.connectCalls;
    retry.fn();
    await settleAll();
    assert.equal(trainer.device.gatt.connectCalls, calls);
    assert.equal(BLE.devices.trainer.state, 'off');
  } finally {
    globalThis.setTimeout = realSetTimeout;
    cleanupBLE();
  }
});

test('simultaneous control requests share one write and a refusal is not repeated', async () => {
  const trainer = fakeTrainer();
  const BLE = loadBLE(trainer);
  try {
    const connecting = BLE.connectTrainer(false);
    await settleAll();
    assert.equal(trainer.control.writes.length, 1);
    const first = BLE.control.request();
    const second = BLE.control.request();
    assert.equal(first, second);
    await settleAll();
    assert.equal(trainer.control.writes.length, 1, 'still one control request');
    trainer.control.emit([0x80, FTMS.OPCODE.REQUEST_CONTROL, FTMS.RESULT.CONTROL_NOT_PERMITTED]);
    await connecting;
    await assert.rejects(first, /not permitted/i);
    await settleAll();
    assert.equal(BLE.control.hasControl(), false);
    assert.equal(trainer.control.writes.length, 1, 'a refusal is not retried on its own');
  } finally {
    cleanupBLE();
  }
});

// One Click with the control service plus an optional standard battery
// service. The caller answers the RideOn handshake on SYNC_TX.
function fakeClick(options) {
  const opts = options || {};
  const chars = {};
  chars[Click.CHAR.ASYNC] = fakeChar(Click.CHAR.ASYNC);
  chars[Click.CHAR.SYNC_TX] = fakeChar(Click.CHAR.SYNC_TX);
  chars[Click.CHAR.SYNC_RX] = fakeChar(Click.CHAR.SYNC_RX);
  const battery = opts.battery;
  const batteryChar = fakeChar(FTMS.CHAR.BATTERY_LEVEL);
  batteryChar.readValue = function () {
    if (battery == null) return Promise.reject(new Error('not supported'));
    return Promise.resolve(new DataView(Uint8Array.from([battery]).buffer));
  };

  const service = {
    getCharacteristic(uuid) {
      const ch = chars[uuid];
      return ch ? Promise.resolve(ch) : Promise.reject(new Error('characteristic not found: ' + uuid));
    },
  };
  const server = {
    connected: true,
    failConnect: false,
    getPrimaryService(uuid) {
      if (!opts.fallback && uuid === (opts.service || Click.SERVICE.PRIMARY)) return Promise.resolve(service);
      if (opts.fallback && uuid === Click.SERVICE.FALLBACK) return Promise.resolve(service);
      if (uuid === FTMS.SERVICE.BATTERY && battery != null) {
        return Promise.resolve({
          getCharacteristic() { return Promise.resolve(batteryChar); },
        });
      }
      const err = new Error('service not found');
      err.name = 'NotFoundError';
      return Promise.reject(err);
    },
    disconnect() { this.connected = false; },
  };
  const gatt = {
    connectCalls: 0,
    connect() {
      this.connectCalls += 1;
      if (server.failConnect) return Promise.reject(new Error('Connection failed'));
      server.connected = true;
      return Promise.resolve(server);
    },
  };
  const listeners = {};
  const device = {
    name: 'Zwift Click',
    gatt: gatt,
    addEventListener(evt, fn) {
      (listeners[evt] = listeners[evt] || []).push(fn);
    },
    removeEventListener(evt, fn) {
      const list = listeners[evt] || [];
      const i = list.indexOf(fn);
      if (i >= 0) list.splice(i, 1);
    },
    dispatch(evt) {
      (listeners[evt] || []).forEach(function (fn) { fn({ target: device }); });
    },
  };
  return {
    device: device,
    server: server,
    chars: chars,
    state: chars[Click.CHAR.ASYNC],
    syncTx: chars[Click.CHAR.SYNC_TX],
    syncRx: chars[Click.CHAR.SYNC_RX],
  };
}

const CLICK_REPLY_V1 = [0x52, 0x69, 0x64, 0x65, 0x4f, 0x6e, 0x01, 0x03];
const CLICK_REPLY_V2 = [0x52, 0x69, 0x64, 0x65, 0x4f, 0x6e, 0x02, 0x03];
const CLICK_V2_IDLE = [0x23, 0x08, 0xff, 0xff, 0xff, 0xff, 0x0f];
const CLICK_V2_PLUS = [0x23, 0x08, 0xff, 0xdf, 0xff, 0xff, 0x0f];
const CLICK_V2_MINUS = [0x23, 0x08, 0xff, 0xfd, 0xff, 0xff, 0x0f];

async function handshakeClick(click, version, slot) {
  const key = slot || 'click';
  const connecting = globalThis.BLE.connectClick(key);
  await settleAll();
  assert.deepEqual(click.syncRx.writes[0], Click.RIDE_ON, 'RideOn goes out first');
  click.syncTx.emit(version === 'v2' ? CLICK_REPLY_V2 : CLICK_REPLY_V1);
  await settleAll();
  if (version === 'v2') {
    assert.deepEqual(click.syncRx.writes[1], Click.V2_FINALIZE, 'v2 finalizes after the reply');
  } else {
    assert.equal(click.syncRx.writes.length, 1, 'v1 has no finalize write');
  }
  await connecting;
  assert.equal(globalThis.BLE.devices[key].state, 'on');
}

test('Click connects, handshakes, reports battery and dedupes presses', async () => {
  const click = fakeClick({ battery: 87 });
  const BLE = loadBLE(click);
  const presses = [];
  try {
    BLE.on('click', function (e) { presses.push(e.button); });
    await handshakeClick(click, 'v2');
    assert.equal(BLE.devices.click.info.battery, 87);
    assert.equal(BLE.devices.click.clickVersion, 'v2');

    click.state.emit(CLICK_V2_IDLE);
    click.state.emit(CLICK_V2_PLUS);
    click.state.emit(CLICK_V2_PLUS);
    click.state.emit(CLICK_V2_PLUS);
    click.state.emit(CLICK_V2_IDLE);
    click.state.emit(CLICK_V2_MINUS);
    assert.deepEqual(presses, ['plus', 'minus']);

    click.state.emit([0x19, 0x10, 0x2a]);
    assert.equal(BLE.devices.click.info.battery, 42);
  } finally {
    cleanupBLE();
  }
});

test('Click v1 works through the fallback service and skips v2 finalize', async () => {
  const click = fakeClick({ fallback: true });
  const BLE = loadBLE(click);
  const presses = [];
  try {
    BLE.on('click', function (e) { presses.push(e.button); });
    await handshakeClick(click, 'v1');
    click.state.emit([0x37, 0x08, 0x00, 0x10, 0x01]);
    click.state.emit([0x37, 0x08, 0x00, 0x10, 0x01]);
    click.state.emit([0x37, 0x08, 0x01, 0x10, 0x00]);
    assert.deepEqual(presses, ['plus', 'minus']);
    assert.equal(BLE.devices.click.info.battery, undefined);
  } finally {
    cleanupBLE();
  }
});

test('a sleeping Click reconnects quietly and keeps a held press from repeating', async () => {
  const click = fakeClick();
  const BLE = loadBLE(click);
  const presses = [];
  try {
    BLE.on('click', function (e) { presses.push(e.button); });
    await handshakeClick(click, 'v2');
    click.state.emit(CLICK_V2_PLUS);
    assert.deepEqual(presses, ['plus']);

    const timers = [];
    const realSetTimeout = globalThis.setTimeout;
    globalThis.setTimeout = function (fn, ms) {
      timers.push({ fn: fn, ms: ms });
      return timers.length;
    };
    try {
      click.server.connected = false;
      click.device.dispatch('gattserverdisconnected');
      assert.equal(BLE.devices.click.state, 'sleeping');
      assert.match(BLE.devices.click.detail, /press a button/i);
      assert.equal(BLE.devices.click.error, '');

      const reconnect = timers.find(function (t) { return t.ms === 2000; });
      assert.ok(reconnect, 'reconnect was scheduled');
      reconnect.fn();
      await settleAll();
      assert.equal(BLE.devices.click.state, 'sleeping', 'retry does not flash connecting or error');
      assert.deepEqual(click.syncRx.writes[click.syncRx.writes.length - 1], Click.RIDE_ON);

      click.syncTx.emit(CLICK_REPLY_V2);
      await settleAll();
      assert.equal(BLE.devices.click.state, 'on');

      // The same held button arrives on the new link: no second press.
      click.state.emit(CLICK_V2_PLUS);
      assert.deepEqual(presses, ['plus']);
      click.state.emit(CLICK_V2_IDLE);
      click.state.emit(CLICK_V2_PLUS);
      assert.deepEqual(presses, ['plus', 'plus']);
    } finally {
      globalThis.setTimeout = realSetTimeout;
    }
  } finally {
    cleanupBLE();
  }
});

test('a failed Click reconnect stays asleep instead of entering error', async () => {
  const click = fakeClick();
  const BLE = loadBLE(click);
  try {
    await handshakeClick(click, 'v2');
    const timers = [];
    const realSetTimeout = globalThis.setTimeout;
    globalThis.setTimeout = function (fn, ms) {
      timers.push({ fn: fn, ms: ms });
      return timers.length;
    };
    try {
      click.server.connected = false;
      click.server.failConnect = true;
      click.device.dispatch('gattserverdisconnected');
      const reconnect = timers.find(function (t) { return t.ms === 2000; });
      reconnect.fn();
      await settleAll();
      assert.equal(BLE.devices.click.state, 'sleeping');
      assert.equal(BLE.devices.click.error, '');
      assert.ok(timers.some(function (t) { return t.ms === 4000; }), 'next quiet retry scheduled');
    } finally {
      globalThis.setTimeout = realSetTimeout;
    }
  } finally {
    cleanupBLE();
  }
});

test('disconnecting during the Click handshake ignores the late reply', async () => {
  const click = fakeClick();
  const BLE = loadBLE(click);
  try {
    const connecting = BLE.connectClick();
    await settleAll();
    BLE.disconnect('click');
    click.syncTx.emit(CLICK_REPLY_V2);
    await settleAll();
    await connecting;
    assert.equal(BLE.devices.click.state, 'off');
    assert.equal(click.syncRx.writes.length, 1, 'no v2 finalize after disconnect');
  } finally {
    cleanupBLE();
  }
});

test('two Click pucks connect as separate slots and report their own presses', async () => {
  const first = fakeClick({ battery: 80 });
  const second = fakeClick({ battery: 60 });
  second.device.name = 'Zwift Click 2';
  const BLE = loadBLE([first, second]);
  const presses = [];
  try {
    BLE.on('click', function (e) { presses.push(e.button + '@' + e.slot); });
    await handshakeClick(first, 'v2', 'click');
    await handshakeClick(second, 'v2', 'click-2');
    assert.equal(BLE.devices.click.state, 'on');
    assert.equal(BLE.devices['click-2'].state, 'on');
    assert.equal(BLE.devices.click.info.battery, 80);
    assert.equal(BLE.devices['click-2'].info.battery, 60);
    assert.notEqual(BLE.devices.click.server, BLE.devices['click-2'].server);

    first.state.emit(CLICK_V2_PLUS);
    second.state.emit(CLICK_V2_MINUS);
    first.state.emit(CLICK_V2_IDLE);
    first.state.emit(CLICK_V2_MINUS);
    second.state.emit(CLICK_V2_IDLE);
    second.state.emit(CLICK_V2_PLUS);
    assert.deepEqual(presses, ['plus@click', 'minus@click-2', 'minus@click', 'plus@click-2']);

    // Disconnecting one puck leaves the other link up.
    BLE.disconnect('click-2');
    assert.equal(BLE.devices['click-2'].state, 'off');
    assert.equal(BLE.devices.click.state, 'on');
    first.state.emit(CLICK_V2_IDLE);
    first.state.emit(CLICK_V2_PLUS);
    assert.equal(presses[presses.length - 1], 'plus@click');
  } finally {
    cleanupBLE();
  }
});

// One cycling power meter (service 0x1818) serving a single measurement
// characteristic, with an optional battery service.
function fakePower(options) {
  const opts = options || {};
  const chars = {};
  chars[FTMS.CHAR.POWER_MEASUREMENT] = fakeChar(FTMS.CHAR.POWER_MEASUREMENT);
  const battery = opts.battery;
  const batteryChar = fakeChar(FTMS.CHAR.BATTERY_LEVEL);
  batteryChar.readValue = function () {
    if (battery == null) return Promise.reject(new Error('not supported'));
    return Promise.resolve(new DataView(Uint8Array.from([battery]).buffer));
  };
  const service = {
    getCharacteristic(uuid) {
      const ch = chars[uuid];
      return ch ? Promise.resolve(ch) : Promise.reject(new Error('characteristic not found: ' + uuid));
    },
  };
  const server = {
    connected: true,
    failConnect: false,
    getPrimaryService(uuid) {
      if (uuid === FTMS.SERVICE.POWER) return Promise.resolve(service);
      if (uuid === FTMS.SERVICE.BATTERY && battery != null) {
        return Promise.resolve({
          getCharacteristic() { return Promise.resolve(batteryChar); },
        });
      }
      const err = new Error('service not found');
      err.name = 'NotFoundError';
      return Promise.reject(err);
    },
    disconnect() { this.connected = false; },
  };
  const gatt = {
    connectCalls: 0,
    connect() {
      this.connectCalls += 1;
      if (server.failConnect) return Promise.reject(new Error('Connection failed'));
      server.connected = true;
      return Promise.resolve(server);
    },
  };
  const listeners = {};
  const device = {
    name: 'Fake power meter',
    gatt: gatt,
    addEventListener(evt, fn) {
      (listeners[evt] = listeners[evt] || []).push(fn);
    },
    removeEventListener(evt, fn) {
      const list = listeners[evt] || [];
      const i = list.indexOf(fn);
      if (i >= 0) list.splice(i, 1);
    },
    dispatch(evt) {
      (listeners[evt] || []).forEach(function (fn) { fn({ target: device }); });
    },
  };
  return {
    device: device,
    server: server,
    measurement: chars[FTMS.CHAR.POWER_MEASUREMENT],
  };
}

test('a cycling power meter connects, reports power and falls off on disconnect', async () => {
  const meter = fakePower({ battery: 73 });
  const BLE = loadBLE(meter);
  const readings = [];
  try {
    BLE.on('power', function (e) { readings.push(e.power); });
    await BLE.connectPower();
    assert.deepEqual(
      lastRequest && lastRequest.filters.length ? lastRequest.filters[0].services : [],
      [FTMS.SERVICE.POWER],
      'the chooser asks for the cycling power service'
    );
    assert.equal(BLE.devices.power.state, 'on');
    assert.equal(BLE.devices.power.info.battery, 73);
    assert.equal(meter.measurement.notifications, true);

    // 250 W with no optional fields, then 310 W with crank revolution data.
    meter.measurement.emit([0x00, 0x00, 0xfa, 0x00]);
    meter.measurement.emit([0x20, 0x00, 0x36, 0x01, 0x0a, 0x00, 0x00, 0x08]);
    assert.deepEqual(readings, [250, 310]);

    // A malformed notification is ignored rather than reported as power.
    meter.measurement.emit([0x00, 0x00]);
    assert.deepEqual(readings, [250, 310]);

    BLE.disconnect('power');
    assert.equal(BLE.devices.power.state, 'off');
    assert.equal(meter.server.connected, false);
  } finally {
    cleanupBLE();
  }
});

test('the same Click puck cannot fill both slots', async () => {
  const click = fakeClick({ battery: 80 });
  const BLE = loadBLE(click);
  const presses = [];
  try {
    BLE.on('click', function (e) { presses.push(e.slot); });
    await handshakeClick(click, 'v2', 'click');
    await BLE.connectClick('click-2');
    await settleAll();
    assert.equal(BLE.devices['click-2'].state, 'error');
    assert.match(BLE.devices['click-2'].error, /already connected as Click/);
    assert.equal(BLE.devices['click-2'].device, null);
    assert.equal(BLE.devices.click.state, 'on');
    assert.equal(click.server.connected, true);

    click.state.emit(CLICK_V2_IDLE);
    click.state.emit(CLICK_V2_PLUS);
    assert.deepEqual(presses, ['click']);
  } finally {
    cleanupBLE();
  }
});

test('a Click that never answers RideOn times out with a retryable error', async () => {
  const click = fakeClick();
  const BLE = loadBLE(click);
  const timers = [];
  const realSetTimeout = globalThis.setTimeout;
  globalThis.setTimeout = function (fn, ms) {
    timers.push({ fn: fn, ms: ms });
    return timers.length;
  };
  try {
    const connecting = BLE.connectClick();
    await settleAll();
    const timeout = timers.find(function (t) { return t.ms === 4000; });
    assert.ok(timeout, 'handshake timeout was scheduled');
    timeout.fn();
    await connecting;
    assert.equal(BLE.devices.click.state, 'error');
    assert.match(BLE.devices.click.error, /No answer from the Zwift Click/);
    assert.equal(click.server.connected, false);
  } finally {
    globalThis.setTimeout = realSetTimeout;
    cleanupBLE();
  }
});

