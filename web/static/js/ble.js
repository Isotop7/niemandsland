/*
 * Web Bluetooth layer: the trainer (FTMS), a heart rate strap and an
 * optional cadence sensor. Everything protocol-level lives in ftms.js;
 * this file owns the GATT connections, the control point write queue and
 * reconnection.
 */
(function (root) {
  'use strict';

  const FTMS = root.FTMS;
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
    emit('device', { kind: d.kind, state: d.state, name: d.device ? d.device.name : '', detail: d.detail, error: d.error, info: d.info });
  }

  function setControl(value, reason) {
    if (hasControl === value) return;
    hasControl = value;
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
    console.warn(d.kind + ': ' + d.error, err);
    setState(d, 'error', d.error);
  }

  // --- small GATT helpers -------------------------------------------------

  async function optional(promise) {
    try {
      return await promise;
    } catch (err) {
      return null;
    }
  }

  async function readValue(server, serviceUUID, charUUID) {
    const service = await server.getPrimaryService(serviceUUID);
    const ch = await service.getCharacteristic(charUUID);
    return ch.readValue();
  }

  async function readOptional(server, serviceUUID, charUUID) {
    return optional(readValue(server, serviceUUID, charUUID));
  }

  async function readText(server, serviceUUID, charUUID) {
    const value = await readOptional(server, serviceUUID, charUUID);
    if (!value) return '';
    return new TextDecoder().decode(new Uint8Array(value.buffer, value.byteOffset, value.byteLength)).replace(/\0+$/, '').trim();
  }

  async function subscribe(service, charUUID, handler, required) {
    const ch = required ? await service.getCharacteristic(charUUID) : await optional(service.getCharacteristic(charUUID));
    if (!ch) return null;
    try {
      await ch.startNotifications();
    } catch (err) {
      if (required) throw err;
      return null;
    }
    ch.addEventListener('characteristicvaluechanged', handler);
    return ch;
  }

  async function readDeviceInfo(d) {
    const s = FTMS.SERVICE.DEVICE_INFO;
    d.info.manufacturer = await readText(d.server, s, FTMS.CHAR.MANUFACTURER_NAME);
    d.info.model = await readText(d.server, s, FTMS.CHAR.MODEL_NUMBER);
    d.info.firmware = await readText(d.server, s, FTMS.CHAR.FIRMWARE_REVISION);
  }

  // --- notifications -------------------------------------------------------

  function onBikeData(event) {
    const value = event.target.value;
    const data = FTMS.parseIndoorBikeData(value);
    if (!data) return;
    emit('bike', { data: data, raw: FTMS.hex(value), at: Date.now() });
  }

  function onStatus(event) {
    const status = FTMS.parseStatus(event.target.value);
    if (!status) return;
    emit('status', status);
    if (status.op === 0xff) {
      // The trainer took the control back; ask for it again.
      setControl(false, status.name);
      control.request().catch(function () {});
    }
  }

  function onTrainingStatus(event) {
    const status = FTMS.parseTrainingStatus(event.target.value);
    if (status) emit('training', status);
  }

  function onHeartRate(event) {
    const value = event.target.value;
    const data = FTMS.parseHeartRate(value);
    if (!data) return;
    emit('hr', { data: data, raw: FTMS.hex(value), at: Date.now() });
  }

  function onCSC(event) {
    const data = FTMS.parseCSC(event.target.value);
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
    emit('log', { dir: dir, hex: hex, text: text, at: Date.now() });
  }

  function waitForResponse(op) {
    return new Promise(function (resolve) {
      const timer = setTimeout(function () {
        waiting.delete(op);
        resolve({ ok: true, timeout: true, resultName: 'no response' });
      }, RESPONSE_TIMEOUT);
      waiting.set(op, { resolve: resolve, timer: timer });
    });
  }

  function cancelWait(op) {
    const w = waiting.get(op);
    if (!w) return;
    clearTimeout(w.timer);
    waiting.delete(op);
    w.resolve({ ok: false, timeout: false, resultName: 'write failed' });
  }

  function clearWaiting() {
    waiting.forEach(function (w, op) {
      clearTimeout(w.timer);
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
    if (d.state !== 'on' || !ch) throw new Error('The trainer is not ready.');
    const op = bytes[0];
    log('tx', FTMS.hex(bytes), label);
    const response = waitForResponse(op);
    try {
      if (ch.writeValueWithResponse) await ch.writeValueWithResponse(bytes);
      else await ch.writeValue(bytes);
    } catch (err) {
      cancelWait(op);
      throw err;
    }
    const res = await response;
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
    const ftms = await d.server.getPrimaryService(FTMS.SERVICE.FTMS);
    d.chars = {};
    d.ranges = {};
    d.info = {};
    lastCSC = null;

    const featureValue = await readOptional(d.server, FTMS.SERVICE.FTMS, FTMS.CHAR.FEATURE);
    d.features = featureValue ? FTMS.parseFeatures(featureValue) : null;

    const range = async function (uuid, parse) {
      const value = await readOptional(d.server, FTMS.SERVICE.FTMS, uuid);
      const parsed = value ? parse(value) : null;
      return parsed;
    };
    d.ranges.inclination = await range(FTMS.CHAR.INCLINATION_RANGE, FTMS.parseInclinationRange);
    d.ranges.power = await range(FTMS.CHAR.POWER_RANGE, FTMS.parsePowerRange);
    d.ranges.speed = await range(FTMS.CHAR.SPEED_RANGE, FTMS.parseSpeedRange);
    d.ranges.resistance = await range(FTMS.CHAR.RESISTANCE_RANGE, FTMS.parseResistanceRange);

    d.chars.bike = await subscribe(ftms, FTMS.CHAR.INDOOR_BIKE_DATA, onBikeData, true);
    await subscribe(ftms, FTMS.CHAR.STATUS, onStatus, false);
    await subscribe(ftms, FTMS.CHAR.TRAINING_STATUS, onTrainingStatus, false);

    const cp = await optional(ftms.getCharacteristic(FTMS.CHAR.CONTROL_POINT));
    if (cp) {
      try {
        await cp.startNotifications();
        cp.addEventListener('characteristicvaluechanged', onControlIndication);
        d.chars.control = cp;
      } catch (err) {
        d.chars.control = null;
      }
    }

    await optional(readDeviceInfo(d));

    d.attempts = 0;
    setState(d, 'on', d.device.name || 'Connected');
    if (d.chars.control) {
      try {
        await control.request();
      } catch (err) {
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
    let device;
    try {
      device = await navigator.bluetooth.requestDevice(options);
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
    const hrs = await d.server.getPrimaryService(FTMS.SERVICE.HEART_RATE);
    d.chars = {};
    d.chars.measurement = await subscribe(hrs, FTMS.CHAR.HEART_RATE_MEASUREMENT, onHeartRate, true);
    const battery = await readOptional(d.server, FTMS.SERVICE.BATTERY, FTMS.CHAR.BATTERY_LEVEL);
    d.info = {};
    if (battery && battery.byteLength >= 1) d.info.battery = battery.getUint8(0);
    d.attempts = 0;
    setState(d, 'on', d.device.name || 'Connected');
  }

  async function connectHR() {
    const d = devices.hr;
    if (!supported() || d.state === 'connecting') return;
    setState(d, 'connecting', 'Choose a device…');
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
    const csc = await d.server.getPrimaryService(FTMS.SERVICE.CSC);
    d.chars = {};
    d.chars.measurement = await subscribe(csc, FTMS.CHAR.CSC_MEASUREMENT, onCSC, true);
    const battery = await readOptional(d.server, FTMS.SERVICE.BATTERY, FTMS.CHAR.BATTERY_LEVEL);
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
    if (d.kind === 'trainer') {
      clearWaiting();
      setControl(false, 'disconnected');
    }
    d.chars = {};
    d.server = null;
    if (!d.wantReconnect) {
      setState(d, 'off', '');
      return;
    }
    setState(d, 'error', 'Connection lost, reconnecting…');
    scheduleReconnect(d);
  }

  function scheduleReconnect(d) {
    if (d.attempts >= RECONNECT_DELAYS.length) {
      setState(d, 'error', 'Connection lost. Connect again to continue.');
      return;
    }
    const delay = RECONNECT_DELAYS[d.attempts];
    d.attempts += 1;
    clearTimeout(d.timer);
    d.timer = setTimeout(async function () {
      if (!d.wantReconnect || !d.device) return;
      try {
        if (d.kind === 'trainer') await openTrainer(d);
        else if (d.kind === 'hr') await openHR(d);
        else await openCSC(d);
      } catch (err) {
        if (!d.device || !d.wantReconnect) return;
        scheduleReconnect(d);
      }
    }, delay);
  }

  function disconnect(kind) {
    const d = devices[kind];
    if (!d) return;
    d.wantReconnect = false;
    d.attempts = 0;
    clearTimeout(d.timer);
    if (d.kind === 'trainer' && d.state === 'on' && d.chars.control) {
      // Hand the trainer back in a neutral state before letting go.
      control.reset().catch(function () {}).then(function () {
        if (d.server && d.server.connected) d.server.disconnect();
      });
      setState(d, 'off', '');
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
