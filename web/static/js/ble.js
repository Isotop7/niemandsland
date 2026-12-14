/*
 * Web Bluetooth layer: the trainer (FTMS), a heart rate strap and an
 * optional cadence sensor. Everything protocol-level lives in ftms.js;
 * this file owns the GATT connections, the control point write queue and
 * reconnection.
 */
(function (root) {
  'use strict';

  const FTMS = root.FTMS;
  const Log = root.BLELog || null;
  const RECONNECT_DELAYS = [2000, 4000, 8000, 16000, 30000];
  const RESPONSE_TIMEOUT = 4000;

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

  function supported() {
    return typeof navigator !== 'undefined' && !!navigator.bluetooth;
  }

  // The debug log is optional: without it every call is one boolean test.
  function trace(kind, dir, value, text, fields) {
    if (!Log || !Log.enabled()) return;
    Log.add(kind, dir, value, text, fields);
  }

  function errText(err) {
    if (!err) return 'unknown error';
    return (err.name || 'Error') + ': ' + (err.message || String(err));
  }

  function hex2(value) {
    return '0x' + value.toString(16).padStart(2, '0');
  }

  function blank(kind, label) {
    return {
      kind: kind,
      label: label,
      device: null,
      server: null,
      chars: {},
      info: {},
      ranges: {},
      features: null,
      state: 'off', // off | connecting | on | error
      detail: '',
      error: '',
      wantReconnect: false,
      attempts: 0,
      timer: null,
      // Set while a disconnect waits for the trainer's reset answer.
      closing: false,
    };
  }

  const devices = {
    trainer: blank('trainer', 'Trainer'),
    hr: blank('hr', 'Heart rate'),
    csc: blank('csc', 'Cadence'),
  };

  let hasControl = false;
  let lastCSC = null;

  function setState(d, state, detail) {
    d.state = state;
    d.detail = detail || '';
    if (state !== 'error') d.error = '';
    trace('state', '', null, d.kind + ' ' + state, { detail: d.detail, error: d.error, attempts: d.attempts });
    emit('device', { kind: d.kind, state: d.state, name: d.device ? d.device.name : '', detail: d.detail, error: d.error, info: d.info });
  }

  function setControl(value, reason) {
    if (hasControl === value) return;
    hasControl = value;
    trace('control', '', null, 'control ' + (value ? 'held' : 'lost'), { reason: reason || '' });
    emit('control', { hasControl: value, reason: reason || '' });
  }

  function describeError(err) {
    if (!err) return 'Unknown error';
    switch (err.name) {
      case 'SecurityError':
        return 'Web Bluetooth needs a secure page (https or localhost).';
      case 'NotAllowedError':
        return 'Bluetooth permission was denied.';
      case 'NetworkError':
        return 'Connection failed. Is the device powered on and in range?';
      case 'InvalidStateError':
        return 'Bluetooth is switched off or unavailable.';
      case 'NotSupportedError':
        return 'This device does not offer the expected Bluetooth service.';
      default:
        return err.message || String(err);
    }
  }

  function fail(d, err) {
    d.error = describeError(err);
    trace('error', '', null, d.kind + ': ' + d.error, { raw: errText(err) });
    console.warn(d.kind + ': ' + d.error, err);
    setState(d, 'error', d.error);
  }

  // --- small GATT helpers -------------------------------------------------

  async function optional(promise, what) {
    try {
      return await promise;
    } catch (err) {
      trace('optional', '', null, (what || 'optional read') + ' failed', { error: errText(err) });
      return null;
    }
  }

  async function readValue(server, serviceUUID, charUUID) {
    const service = await server.getPrimaryService(serviceUUID);
    const ch = await service.getCharacteristic(charUUID);
    return ch.readValue();
  }

  async function readOptional(server, serviceUUID, charUUID, label) {
    const value = await optional(readValue(server, serviceUUID, charUUID), label);
    if (value) trace('read', 'rx', value, label || 'read');
    return value;
  }

  async function readText(server, serviceUUID, charUUID, label) {
    const value = await optional(readValue(server, serviceUUID, charUUID), label);
    if (!value) return '';
    const text = new TextDecoder().decode(new Uint8Array(value.buffer, value.byteOffset, value.byteLength)).replace(/\0+$/, '').trim();
    trace('read', 'rx', value, label || 'text', { text: text });
    return text;
  }

  async function subscribe(service, charUUID, handler, required, label) {
    const name = label || 'characteristic';
    const ch = required ? await service.getCharacteristic(charUUID) : await optional(service.getCharacteristic(charUUID), name);
    if (!ch) return null;
    try {
      await ch.startNotifications();
    } catch (err) {
      trace('subscribe', '', null, name + ' startNotifications failed', { error: errText(err) });
      if (required) throw err;
      return null;
    }
    trace('subscribe', '', null, name + ' notifications on');
    ch.addEventListener('characteristicvaluechanged', handler);
    return ch;
  }

  async function readDeviceInfo(d) {
    const s = FTMS.SERVICE.DEVICE_INFO;
    d.info.manufacturer = await readText(d.server, s, FTMS.CHAR.MANUFACTURER_NAME, 'manufacturer name');
    d.info.model = await readText(d.server, s, FTMS.CHAR.MODEL_NUMBER, 'model number');
    d.info.firmware = await readText(d.server, s, FTMS.CHAR.FIRMWARE_REVISION, 'firmware revision');
  }

  // --- notifications -------------------------------------------------------

  function onBikeData(event) {
    const value = event.target.value;
    const data = FTMS.parseIndoorBikeData(value);
    trace('bike', 'rx', value, data ? 'indoor bike data' : 'indoor bike data: parse failed', data);
    if (!data) return;
    emit('bike', { data: data, raw: FTMS.hex(value), at: Date.now() });
  }

  function onStatus(event) {
    const value = event.target.value;
    const status = FTMS.parseStatus(value);
    trace('status', 'rx', value, status ? status.name : 'status: parse failed', status ? { op: status.op } : null);
    if (!status) return;
    emit('status', status);
    if (status.op === 0xff) {
      // The trainer took the control back; ask for it again.
      setControl(false, status.name);
      control.request().catch(function (err) {
        trace('control', '', null, 're-request control failed', { error: errText(err) });
      });
    }
  }

  function onTrainingStatus(event) {
    const value = event.target.value;
    const status = FTMS.parseTrainingStatus(value);
    trace('training', 'rx', value, status ? status.name : 'training status: parse failed', status);
    if (status) emit('training', status);
  }

  function onHeartRate(event) {
    const value = event.target.value;
    const data = FTMS.parseHeartRate(value);
    trace('hr', 'rx', value, data ? 'heart rate' : 'heart rate: parse failed', data);
    if (!data) return;
    emit('hr', { data: data, raw: FTMS.hex(value), at: Date.now() });
  }

  function onCSC(event) {
    const value = event.target.value;
    const data = FTMS.parseCSC(value);
    trace('csc', 'rx', value, data ? 'csc measurement' : 'csc: parse failed', data);
    if (!data) return;
    const cadence = FTMS.crankCadence(lastCSC, data);
    lastCSC = data;
    emit('csc', { data: data, cadence: cadence, at: Date.now() });
  }

  // --- control point -------------------------------------------------------

  // One write at a time: each waits for the trainer's indication before the
  // next one goes out.
  let writeChain = Promise.resolve();
  const waiting = new Map();

  function log(dir, hex, text) {
    trace('control', dir, hex, text);
    emit('log', { dir: dir, hex: hex, text: text, at: Date.now() });
  }

  function waitForResponse(op) {
    return new Promise(function (resolve) {
      const timer = setTimeout(function () {
        waiting.delete(op);
        trace('control', '', null, 'op ' + hex2(op) + ': no response after ' + RESPONSE_TIMEOUT + ' ms');
        // A command the trainer never acknowledged did not succeed. Callers
        // must be able to tell, or the grade silently falls behind.
        resolve({ ok: false, timeout: true, resultName: 'no response' });
      }, RESPONSE_TIMEOUT);
      waiting.set(op, { resolve: resolve, timer: timer });
    });
  }

  function cancelWait(op) {
    const w = waiting.get(op);
    if (!w) return;
    clearTimeout(w.timer);
    waiting.delete(op);
    trace('control', '', null, 'op ' + hex2(op) + ': write failed');
    w.resolve({ ok: false, timeout: false, resultName: 'write failed' });
  }

  function clearWaiting() {
    waiting.forEach(function (w, op) {
      clearTimeout(w.timer);
      trace('control', '', null, 'op ' + hex2(op) + ': disconnected while waiting');
      w.resolve({ ok: false, timeout: false, resultName: 'disconnected' });
      waiting.delete(op);
    });
  }

  function onControlIndication(event) {
    const value = event.target.value;
    const res = FTMS.parseControlResponse(value);
    if (!res) {
      log('rx', FTMS.hex(value), 'unrecognised indication');
      return;
    }
    log('rx', FTMS.hex(value), res.requestName + ': ' + res.resultName);
    const w = waiting.get(res.requestOp);
    if (w) {
      clearTimeout(w.timer);
      waiting.delete(res.requestOp);
      w.resolve({ ok: res.ok, timeout: false, resultName: res.resultName });
    } else {
      trace('control', '', null, 'indication for op ' + hex2(res.requestOp) + ' had no waiter');
    }
    if (res.requestOp === FTMS.OPCODE.REQUEST_CONTROL) setControl(res.ok, res.resultName);
  }

  function writeControl(bytes, label) {
    const run = writeChain.then(function () {
      return writeNow(bytes, label);
    });
    writeChain = run.catch(function () {});
    return run;
  }

  async function writeNow(bytes, label) {
    const d = devices.trainer;
    const ch = d.chars.control;
    if ((d.state !== 'on' && !d.closing) || !ch) {
      trace('control', 'tx', bytes, label + ': refused, trainer not ready');
      throw new Error('The trainer is not ready.');
    }
    const op = bytes[0];
    const started = Date.now();
    log('tx', FTMS.hex(bytes), label);
    const response = waitForResponse(op);
    try {
      if (ch.writeValueWithResponse) await ch.writeValueWithResponse(bytes);
      else await ch.writeValue(bytes);
    } catch (err) {
      trace('control', 'tx', null, label + ' write rejected', { error: errText(err) });
      cancelWait(op);
      throw err;
    }
    const res = await response;
    trace('control', '', null, label + ': ' + res.resultName + ' after ' + (Date.now() - started) + ' ms', { timeout: res.timeout });
    if (!res.ok) throw new Error(res.resultName);
    return res;
  }

  const control = {
    hasControl: function () {
      return hasControl;
    },
    request: function () {
      return writeControl(FTMS.requestControl(), 'request control');
    },
    reset: function () {
      return writeControl(FTMS.reset(), 'reset');
    },
    start: function () {
      return writeControl(FTMS.startResume(), 'start or resume');
    },
    pause: function () {
      return writeControl(FTMS.stopPause('pause'), 'pause');
    },
    stop: function () {
      return writeControl(FTMS.stopPause('stop'), 'stop');
    },
    setPower: function (watts) {
      return writeControl(FTMS.setTargetPower(watts), 'target power ' + Math.round(watts) + ' W');
    },
    setResistance: function (level) {
      return writeControl(FTMS.setTargetResistance(level), 'target resistance ' + level.toFixed(1));
    },
    setSimulation: function (windSpeed, grade, crr, cw) {
      return writeControl(
        FTMS.setSimulationParameters(windSpeed, grade, crr, cw),
        'simulation: grade ' + grade.toFixed(1) + ' %, crr ' + crr.toFixed(4) + ', cw ' + cw.toFixed(2)
      );
    },
  };

  function capabilities() {
    const d = devices.trainer;
    const target = d.features ? d.features.target : {};
    return {
      connected: d.state === 'on',
      controlPoint: !!d.chars.control,
      simulation: !!target['indoor bike simulation'],
      resistance: !!target['resistance target'],
      power: !!target['power target'],
      inclination: !!target['inclination target'],
      cadence: !!(d.features && d.features.machine.cadence),
      speed: true, // mandatory unless the more-data bit is set
      ranges: d.ranges,
      features: d.features,
      info: d.info,
    };
  }

  // --- trainer -------------------------------------------------------------

  async function openTrainer(d) {
    setState(d, 'connecting', 'Connecting…');
    d.server = await d.device.gatt.connect();
    trace('connect', '', null, 'gatt connected', { device: d.device.name || '' });
    const ftms = await d.server.getPrimaryService(FTMS.SERVICE.FTMS);
    d.chars = {};
    d.ranges = {};
    d.info = {};
    lastCSC = null;

    const featureValue = await readOptional(d.server, FTMS.SERVICE.FTMS, FTMS.CHAR.FEATURE, 'fitness machine feature');
    d.features = featureValue ? FTMS.parseFeatures(featureValue) : null;
    if (d.features) {
      trace('read', '', null, 'feature decoded', {
        machine: Object.keys(d.features.machine).filter(function (k) { return d.features.machine[k]; }).join(','),
        target: Object.keys(d.features.target).filter(function (k) { return d.features.target[k]; }).join(','),
      });
    }

    const range = async function (label, uuid, parse) {
      const value = await readOptional(d.server, FTMS.SERVICE.FTMS, uuid, label);
      const parsed = value ? parse(value) : null;
      if (parsed) trace('read', '', null, label + ' decoded', parsed);
      return parsed;
    };
    d.ranges.inclination = await range('inclination range', FTMS.CHAR.INCLINATION_RANGE, FTMS.parseInclinationRange);
    d.ranges.power = await range('power range', FTMS.CHAR.POWER_RANGE, FTMS.parsePowerRange);
    d.ranges.speed = await range('speed range', FTMS.CHAR.SPEED_RANGE, FTMS.parseSpeedRange);
    d.ranges.resistance = await range('resistance range', FTMS.CHAR.RESISTANCE_RANGE, FTMS.parseResistanceRange);

    d.chars.bike = await subscribe(ftms, FTMS.CHAR.INDOOR_BIKE_DATA, onBikeData, true, 'indoor bike data');
    await subscribe(ftms, FTMS.CHAR.STATUS, onStatus, false, 'fitness machine status');
    await subscribe(ftms, FTMS.CHAR.TRAINING_STATUS, onTrainingStatus, false, 'training status');

    const cp = await optional(ftms.getCharacteristic(FTMS.CHAR.CONTROL_POINT), 'control point');
    if (cp) {
      try {
        await cp.startNotifications();
        trace('subscribe', '', null, 'control point notifications on');
        cp.addEventListener('characteristicvaluechanged', onControlIndication);
        d.chars.control = cp;
      } catch (err) {
        trace('subscribe', '', null, 'control point startNotifications failed', { error: errText(err) });
        d.chars.control = null;
      }
    }

    await optional(readDeviceInfo(d), 'device info');

    d.attempts = 0;
    setState(d, 'on', d.device.name || 'Connected');
    if (d.chars.control) {
      try {
        await control.request();
      } catch (err) {
        trace('control', '', null, 'request control failed', { error: errText(err) });
        setControl(false, err.message);
      }
    } else {
      setControl(false, 'no control point');
    }
  }

  async function connectTrainer(scanAll) {
    const d = devices.trainer;
    if (!supported() || d.state === 'connecting') return;
    const options = scanAll
      ? { acceptAllDevices: true, optionalServices: [FTMS.SERVICE.FTMS, FTMS.SERVICE.DEVICE_INFO] }
      : { filters: [{ services: [FTMS.SERVICE.FTMS] }], optionalServices: [FTMS.SERVICE.DEVICE_INFO] };
    setState(d, 'connecting', 'Choose a device…');
    trace('connect', '', null, 'requestDevice trainer', { scanAll: !!scanAll });
    let device;
    try {
      device = await navigator.bluetooth.requestDevice(options);
    } catch (err) {
      if (err && err.name === 'NotFoundError') {
        trace('connect', '', null, 'chooser cancelled');
        setState(d, 'off', '');
        return;
      }
      fail(d, err);
      return;
    }
    d.device = device;
    d.wantReconnect = true;
    device.addEventListener('gattserverdisconnected', function () {
      onDisconnected(d);
    });
    try {
      await openTrainer(d);
    } catch (err) {
      fail(d, err);
      if (d.server && d.server.connected) d.server.disconnect();
    }
  }

  // --- heart rate and cadence ----------------------------------------------

  async function openHR(d) {
    setState(d, 'connecting', 'Connecting…');
    d.server = await d.device.gatt.connect();
    trace('connect', '', null, 'gatt connected', { device: d.device.name || '' });
    const hrs = await d.server.getPrimaryService(FTMS.SERVICE.HEART_RATE);
    d.chars = {};
    d.chars.measurement = await subscribe(hrs, FTMS.CHAR.HEART_RATE_MEASUREMENT, onHeartRate, true, 'heart rate measurement');
    const battery = await readOptional(d.server, FTMS.SERVICE.BATTERY, FTMS.CHAR.BATTERY_LEVEL, 'battery level');
    d.info = {};
    if (battery && battery.byteLength >= 1) d.info.battery = battery.getUint8(0);
    d.attempts = 0;
    setState(d, 'on', d.device.name || 'Connected');
  }

  async function connectHR() {
    const d = devices.hr;
    if (!supported() || d.state === 'connecting') return;
    setState(d, 'connecting', 'Choose a device…');
    trace('connect', '', null, 'requestDevice heart rate');
    let device;
    try {
      device = await navigator.bluetooth.requestDevice({
        filters: [{ services: [FTMS.SERVICE.HEART_RATE] }],
        optionalServices: [FTMS.SERVICE.BATTERY, FTMS.SERVICE.DEVICE_INFO],
      });
    } catch (err) {
      if (err && err.name === 'NotFoundError') {
        setState(d, 'off', '');
        return;
      }
      fail(d, err);
      return;
    }
    d.device = device;
    d.wantReconnect = true;
    device.addEventListener('gattserverdisconnected', function () {
      onDisconnected(d);
    });
    try {
      await openHR(d);
    } catch (err) {
      fail(d, err);
      if (d.server && d.server.connected) d.server.disconnect();
    }
  }

  async function openCSC(d) {
    setState(d, 'connecting', 'Connecting…');
    d.server = await d.device.gatt.connect();
    trace('connect', '', null, 'gatt connected', { device: d.device.name || '' });
    const csc = await d.server.getPrimaryService(FTMS.SERVICE.CSC);
    d.chars = {};
    d.chars.measurement = await subscribe(csc, FTMS.CHAR.CSC_MEASUREMENT, onCSC, true, 'csc measurement');
    const battery = await readOptional(d.server, FTMS.SERVICE.BATTERY, FTMS.CHAR.BATTERY_LEVEL, 'battery level');
    d.info = {};
    if (battery && battery.byteLength >= 1) d.info.battery = battery.getUint8(0);
    lastCSC = null;
    d.attempts = 0;
    setState(d, 'on', d.device.name || 'Connected');
  }

  async function connectCSC() {
    const d = devices.csc;
    if (!supported() || d.state === 'connecting') return;
    setState(d, 'connecting', 'Choose a device…');
    trace('connect', '', null, 'requestDevice cadence');
    let device;
    try {
      device = await navigator.bluetooth.requestDevice({
        filters: [{ services: [FTMS.SERVICE.CSC] }],
        optionalServices: [FTMS.SERVICE.BATTERY],
      });
    } catch (err) {
      if (err && err.name === 'NotFoundError') {
        setState(d, 'off', '');
        return;
      }
      fail(d, err);
      return;
    }
    d.device = device;
    d.wantReconnect = true;
    device.addEventListener('gattserverdisconnected', function () {
      onDisconnected(d);
    });
    try {
      await openCSC(d);
    } catch (err) {
      fail(d, err);
      if (d.server && d.server.connected) d.server.disconnect();
    }
  }

  // --- disconnection and reconnection --------------------------------------

  function onDisconnected(d) {
    trace('state', '', null, 'gattserverdisconnected', { kind: d.kind, reconnect: d.wantReconnect });
    if (d.kind === 'trainer') {
      clearWaiting();
      setControl(false, 'disconnected');
    }
    d.chars = {};
    d.server = null;
    d.closing = false;
    if (!d.wantReconnect) {
      setState(d, 'off', '');
      return;
    }
    setState(d, 'error', 'Connection lost, reconnecting…');
    scheduleReconnect(d);
  }

  function scheduleReconnect(d) {
    // Keep trying at the last delay instead of giving up: the rider is on
    // the bike and the granted device is still known, so a trainer that
    // wakes late reconnects without the chooser.
    const delay = RECONNECT_DELAYS[Math.min(d.attempts, RECONNECT_DELAYS.length - 1)];
    d.attempts += 1;
    if (d.attempts === RECONNECT_DELAYS.length + 1) {
      trace('state', '', null, 'reconnect continuing at the last delay', { kind: d.kind, attempts: d.attempts });
      setState(d, 'error', 'Connection lost, retrying every ' + delay / 1000 + ' s.');
    }
    trace('state', '', null, 'reconnect scheduled', { kind: d.kind, attempt: d.attempts, delay: delay });
    clearTimeout(d.timer);
    d.timer = setTimeout(async function () {
      if (!d.wantReconnect || !d.device) return;
      try {
        if (d.kind === 'trainer') await openTrainer(d);
        else if (d.kind === 'hr') await openHR(d);
        else await openCSC(d);
      } catch (err) {
        trace('error', '', null, 'reconnect attempt failed', { kind: d.kind, error: errText(err) });
        if (!d.device || !d.wantReconnect) return;
        // openTrainer left the state at connecting; the attempt failed, so
        // say so before scheduling the next one.
        setState(d, 'error', 'Connection lost, retrying…');
        scheduleReconnect(d);
      }
    }, delay);
  }

  function disconnect(kind) {
    const d = devices[kind];
    if (!d) return;
    trace('state', '', null, 'disconnect requested', { kind: kind });
    d.wantReconnect = false;
    d.attempts = 0;
    clearTimeout(d.timer);
    if (d.kind === 'trainer' && d.state === 'on' && d.chars.control) {
      // Hand the trainer back in a neutral state before letting go. The link
      // must stay usable until the reset is answered, so the state only
      // changes to off afterwards; setting it first made the queued write
      // fail with "The trainer is not ready" and left the resistance on.
      d.closing = true;
      control.reset().catch(function (err) {
        trace('control', '', null, 'reset before disconnect failed', { error: errText(err) });
      }).then(function () {
        if (d.server && d.server.connected) d.server.disconnect();
        d.chars = {};
        d.server = null;
        d.closing = false;
        setState(d, 'off', '');
      });
      return;
    }
    if (d.server && d.server.connected) d.server.disconnect();
    d.chars = {};
    d.server = null;
    setState(d, 'off', '');
  }

  root.BLE = {
    supported: supported,
    on: on,
    devices: devices,
    control: control,
    capabilities: capabilities,
    connectTrainer: connectTrainer,
    connectHR: connectHR,
    connectCSC: connectCSC,
    disconnect: disconnect,
  };
})(typeof globalThis !== 'undefined' ? globalThis : this);
