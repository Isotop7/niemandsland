// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const FTMS = require('./ftms.js');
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
    getPrimaryService(uuid) {
      // Device info and battery are optional: their reads fail, which is
      // exactly the path ble.js already tolerates.
      return Promise.resolve(service);
    },
    disconnect() { this.connected = false; },
  };
  const gatt = {
    connect() {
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
// navigator.bluetooth and the timers from globalThis at call time.
function loadBLE(trainer) {
  delete require.cache[BLE_FILE];
  delete globalThis.BLE;
  globalThis.FTMS = FTMS;
  // Node exposes navigator as a getter, so it is replaced rather than
  // assigned.
  Object.defineProperty(globalThis, 'navigator', {
    configurable: true,
    value: {
      bluetooth: {
        requestDevice() { return Promise.resolve(trainer.device); },
      },
    },
  });
  require('./ble.js');
  return globalThis.BLE;
}

function cleanupBLE() {
  delete globalThis.BLE;
  delete globalThis.FTMS;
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

test('an indication that never arrives times out and releases the queue', async () => {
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
      await settleAll();
      const timeout = timers.find(function (t) { return t.ms === 4000; });
      assert.ok(timeout, 'response timeout was not scheduled');
      timeout.fn();

      // A command the trainer never acknowledged did not succeed.
      await assert.rejects(noAnswer, /no response/);

      // The next command is no longer blocked behind the silent one.
      const power = BLE.control.setPower(200);
      await settleAll();
      assert.equal(trainer.control.writes[trainer.control.writes.length - 1][0], FTMS.OPCODE.SET_TARGET_POWER);
      trainer.control.emit([0x80, FTMS.OPCODE.SET_TARGET_POWER, FTMS.RESULT.SUCCESS]);
      await power;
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
