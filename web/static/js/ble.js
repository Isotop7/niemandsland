/*
 * Web Bluetooth layer: the trainer (FTMS), a heart rate strap, an
 * optional cadence sensor and an optional power meter. Everything
 * protocol-level lives in ftms.js; this file owns the GATT connections,
 * the control point write queue and reconnection.
 */
(function (root) {
  'use strict';

  const FTMS = root.FTMS;
  const Click = root.Click || null;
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
      // Bumped whenever the link is replaced, abandoned or quarantined. Every
      // attempt, timer and listener captures it and only acts when current.
      gen: 0,
      onDisconnect: null,
    };
  }

  const devices = {
    trainer: blank('trainer', 'Trainer'),
    hr: blank('hr', 'Heart rate'),
    csc: blank('csc', 'Cadence'),
    power: blank('power', 'Power meter'),
    // Two Click slots: each puck is its own GATT link. The kind doubles as
    // the chip id (dev-click, dev-click-2) and travels in the click event.
    click: blank('click', 'Click'),
    'click-2': blank('click-2', 'Click 2'),
  };

  // Kept across an automatic reconnect so a button still held while the
  // Click slept does not count as a second press. A manual connect resets it.
  function isClick(d) {
    return d.kind === 'click' || d.kind === 'click-2';
  }

  ['click', 'click-2'].forEach(function (slot) {
    devices[slot].clickTracker = null;
    devices[slot].clickReady = false;
    devices[slot].clickVersion = '';
    devices[slot].clickReply = null;
  });

  let hasControl = false;
  let lastCSC = null;

  function stale(d, gen) {
    return gen !== d.gen;
  }

  function ensureCurrent(d, gen) {
    if (stale(d, gen)) {
      const err = new Error('connection superseded');
      err.stale = true;
      throw err;
    }
  }

  function withGen(d, gen, fn) {
    return function (event) {
      if (stale(d, gen)) return;
      return fn(event);
    };
  }

  function detachDisconnect(d) {
    const old = d.onDisconnect;
    d.onDisconnect = null;
    if (old && old.device && typeof old.device.removeEventListener === 'function') {
      old.device.removeEventListener('gattserverdisconnected', old.fn);
    }
  }

  function attachDisconnect(d, device, gen) {
    detachDisconnect(d);
    const fn = function () {
      if (stale(d, gen)) return;
      onDisconnected(d, gen);
    };
    d.onDisconnect = { device: device, fn: fn };
    if (typeof device.addEventListener === 'function') {
      device.addEventListener('gattserverdisconnected', fn);
    }
  }

  function deviceEvent(d) {
    return { kind: d.kind, state: d.state, name: d.device ? d.device.name : '', detail: d.detail, error: d.error, info: d.info };
  }

  function setState(d, state, detail) {
    d.state = state;
    d.detail = detail || '';
    if (state !== 'error') d.error = '';
    trace('state', '', null, d.kind + ' ' + state, { detail: d.detail, error: d.error, attempts: d.attempts });
    emit('device', deviceEvent(d));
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
      case 'NotFoundError':
        // Chromium uses this name for a missing adapter, a disabled API and
        // more; the browser message says which. manualConnect filters the
        // cancelled chooser out before fail() ever sees it.
        return err.message || 'No Bluetooth device found.';
      default:
        return err.message || String(err);
    }
  }

  // Missing services, denied access and incompatible devices will not fix
  // themselves; retrying them forever only hides the real error.
  function isTerminalError(err) {
    if (!err) return false;
    switch (err.name) {
      case 'NotSupportedError':
      case 'NotFoundError':
      case 'NotAllowedError':
      case 'SecurityError':
        return true;
    }
    return false;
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
      // The trainer took the control back; ask for it again once.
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

  function onPower(event) {
    const value = event.target.value;
    const data = FTMS.parseCyclingPower(value);
    trace('power', 'rx', value, data ? 'cycling power' : 'cycling power: parse failed', data);
    if (!data) return;
    emit('power', { data: data, power: data.power, raw: FTMS.hex(value), at: Date.now() });
  }

  // --- Zwift Click ---------------------------------------------------------

  function clickBytes(value) {
    if (!value) return null;
    return new Uint8Array(value.buffer, value.byteOffset || 0, value.byteLength || 0);
  }

  function cancelClickReply(d, gen) {
    const waiter = d.clickReply;
    if (!waiter || (gen !== undefined && waiter.gen !== gen)) return;
    d.clickReply = null;
    clearTimeout(waiter.timer);
    waiter.resolve(null);
  }

  function waitForClickReply(d, gen) {
    return new Promise(function (resolve) {
      const timer = setTimeout(function () {
        if (!d.clickReply || d.clickReply.gen !== gen) return;
        d.clickReply = null;
        trace('click', '', null, 'handshake reply timed out after ' + RESPONSE_TIMEOUT + ' ms', { slot: d.kind });
        resolve(null);
      }, RESPONSE_TIMEOUT);
      d.clickReply = { gen: gen, timer: timer, resolve: resolve };
    });
  }

  function onClickState(event, d, gen) {
    if (stale(d, gen) || !Click) return;
    const value = event.target.value;
    const bytes = clickBytes(value);
    trace('click', 'rx', value, 'click notification', { slot: d.kind });
    const battery = Click.parseBattery(bytes);
    if (battery !== null) {
      if (d.info.battery !== battery) {
        d.info.battery = battery;
        emit('device', deviceEvent(d));
      }
      return;
    }
    if (!d.clickReady || !d.clickTracker) return;
    const presses = d.clickTracker.update(bytes);
    for (let i = 0; i < presses.length; i++) {
      trace('click', '', null, 'button pressed', { button: presses[i], slot: d.kind });
      emit('click', { button: presses[i], slot: d.kind, at: Date.now() });
    }
  }

  function onClickSync(event, d, gen) {
    if (stale(d, gen) || !Click) return;
    const value = event.target.value;
    trace('click', 'rx', value, 'click sync reply', { slot: d.kind });
    const version = Click.parseHandshakeReply(clickBytes(value));
    if (!version) return;
    const waiter = d.clickReply;
    if (!waiter || waiter.gen !== gen) {
      trace('click', '', null, 'click handshake reply had no waiter', { version: version, slot: d.kind });
      return;
    }
    clearTimeout(waiter.timer);
    d.clickReply = null;
    waiter.resolve(version);
  }

  async function writeClickCommand(d, ch, bytes, label, gen) {
    ensureCurrent(d, gen);
    const data = Uint8Array.from(bytes);
    trace('click', 'tx', data, label, { slot: d.kind });
    if (ch.writeValueWithoutResponse) await ch.writeValueWithoutResponse(data);
    else if (ch.writeValueWithResponse) await ch.writeValueWithResponse(data);
    else await ch.writeValue(data);
    ensureCurrent(d, gen);
  }

  // --- control point -------------------------------------------------------

  // One write at a time: each waits for the trainer's indication before the
  // next one goes out. FTMS responses carry the request opcode but no
  // sequence number, so only one exchange is ever open on a link.
  let writeChain = Promise.resolve();
  let exchange = null;
  let controlRequest = null;

  function log(dir, hex, text) {
    trace('control', dir, hex, text);
    emit('log', { dir: dir, hex: hex, text: text, at: Date.now() });
  }

  function waitForResponse(op, gen) {
    return new Promise(function (resolve) {
      const timer = setTimeout(function () {
        if (!exchange || exchange.op !== op || exchange.gen !== gen) return;
        exchange = null;
        trace('control', '', null, 'op ' + hex2(op) + ': no response after ' + RESPONSE_TIMEOUT + ' ms');
        // A command the trainer never acknowledged did not succeed. A late
        // indication for this opcode could otherwise acknowledge the next
        // command, so the link is quarantined and reconnected.
        quarantineLink(gen);
        resolve({ ok: false, timeout: true, resultName: 'no response' });
      }, RESPONSE_TIMEOUT);
      exchange = { op: op, gen: gen, resolve: resolve, timer: timer };
    });
  }

  function cancelExchange(reason) {
    if (!exchange) return;
    const e = exchange;
    exchange = null;
    clearTimeout(e.timer);
    trace('control', '', null, 'op ' + hex2(e.op) + ': ' + reason);
    e.resolve({ ok: false, timeout: false, resultName: reason });
  }

  function onControlIndication(event, gen) {
    const d = devices.trainer;
    if (stale(d, gen)) return;
    const value = event.target.value;
    const res = FTMS.parseControlResponse(value);
    if (!res) {
      log('rx', FTMS.hex(value), 'unrecognised indication');
      return;
    }
    log('rx', FTMS.hex(value), res.requestName + ': ' + res.resultName);
    const e = exchange;
    if (e && e.gen === gen && e.op === res.requestOp) {
      clearTimeout(e.timer);
      exchange = null;
      e.resolve({ ok: res.ok, timeout: false, resultName: res.resultName });
    } else {
      trace('control', '', null, 'indication for op ' + hex2(res.requestOp) + ' had no waiter');
    }
    if (res.requestOp === FTMS.OPCODE.REQUEST_CONTROL) setControl(res.ok, res.resultName);
  }

  function quarantineLink(gen) {
    const d = devices.trainer;
    if (stale(d, gen)) return;
    const server = d.server;
    d.gen += 1;
    clearTimeout(d.timer);
    d.timer = null;
    detachDisconnect(d);
    setControl(false, 'no response');
    d.chars = {};
    d.server = null;
    d.closing = false;
    if (server && server.connected) server.disconnect();
    if (!d.wantReconnect || !d.device) {
      setState(d, 'off', '');
      return;
    }
    setState(d, 'error', 'No answer from the trainer, reconnecting…');
    scheduleReconnect(d);
  }

  function writeControl(bytes, label) {
    const gen = devices.trainer.gen;
    const run = writeChain.then(function () {
      return writeNow(bytes, label, gen);
    });
    writeChain = run.catch(function () {});
    return run;
  }

  async function writeNow(bytes, label, gen) {
    const d = devices.trainer;
    if (stale(d, gen)) {
      trace('control', 'tx', bytes, label + ': connection changed');
      throw new Error('The trainer connection changed.');
    }
    const ch = d.chars.control;
    if ((d.state !== 'on' && !d.closing) || !ch) {
      trace('control', 'tx', bytes, label + ': refused, trainer not ready');
      throw new Error('The trainer is not ready.');
    }
    const op = bytes[0];
    const started = Date.now();
    log('tx', FTMS.hex(bytes), label);
    const response = waitForResponse(op, gen);
    try {
      if (ch.writeValueWithResponse) await ch.writeValueWithResponse(bytes);
      else await ch.writeValue(bytes);
    } catch (err) {
      trace('control', 'tx', null, label + ' write rejected', { error: errText(err) });
      cancelExchange('write failed');
      throw err;
    }
    const res = await response;
    trace('control', '', null, label + ': ' + res.resultName + ' after ' + (Date.now() - started) + ' ms', { timeout: res.timeout });
    if (!res.ok) throw new Error(res.resultName);
    return res;
  }

  // Two callers asking at once share one control write.
  function requestControl() {
    if (controlRequest) return controlRequest;
    let p;
    p = writeControl(FTMS.requestControl(), 'request control').then(
      function (res) {
        if (controlRequest === p) controlRequest = null;
        return res;
      },
      function (err) {
        if (controlRequest === p) controlRequest = null;
        throw err;
      }
    );
    controlRequest = p;
    return p;
  }

  const control = {
    hasControl: function () {
      return hasControl;
    },
    request: requestControl,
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
    spinDown: function (action) {
      const cancel = action === 'cancel';
      return writeControl(FTMS.spinDown(cancel ? 'cancel' : 'start'), cancel ? 'cancel spin down' : 'spin down');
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
      spinDown: !!(d.features && d.features.target && d.features.target['spin down']),
      speed: true, // mandatory unless the more-data bit is set
      ranges: d.ranges,
      features: d.features,
      info: d.info,
    };
  }

  // --- trainer -------------------------------------------------------------

  async function openTrainer(d, gen) {
    setState(d, 'connecting', 'Connecting…');
    let server = null;
    try {
      server = await d.device.gatt.connect();
      ensureCurrent(d, gen);
      trace('connect', '', null, 'gatt connected', { device: d.device.name || '' });
      d.server = server;
      const ftms = await server.getPrimaryService(FTMS.SERVICE.FTMS);
      ensureCurrent(d, gen);
      const chars = {};
      const ranges = {};
      const info = {};
      lastCSC = null;

      const featureValue = await readOptional(server, FTMS.SERVICE.FTMS, FTMS.CHAR.FEATURE, 'fitness machine feature');
      ensureCurrent(d, gen);
      const features = featureValue ? FTMS.parseFeatures(featureValue) : null;
      if (features) {
        trace('read', '', null, 'feature decoded', {
          machine: Object.keys(features.machine).filter(function (k) { return features.machine[k]; }).join(','),
          target: Object.keys(features.target).filter(function (k) { return features.target[k]; }).join(','),
        });
      }

      const range = async function (label, uuid, parse) {
        const value = await readOptional(server, FTMS.SERVICE.FTMS, uuid, label);
        ensureCurrent(d, gen);
        const parsed = value ? parse(value) : null;
        if (parsed) trace('read', '', null, label + ' decoded', parsed);
        return parsed;
      };
      ranges.inclination = await range('inclination range', FTMS.CHAR.INCLINATION_RANGE, FTMS.parseInclinationRange);
      ranges.power = await range('power range', FTMS.CHAR.POWER_RANGE, FTMS.parsePowerRange);
      ranges.speed = await range('speed range', FTMS.CHAR.SPEED_RANGE, FTMS.parseSpeedRange);
      ranges.resistance = await range('resistance range', FTMS.CHAR.RESISTANCE_RANGE, FTMS.parseResistanceRange);

      chars.bike = await subscribe(ftms, FTMS.CHAR.INDOOR_BIKE_DATA, withGen(d, gen, onBikeData), true, 'indoor bike data');
      ensureCurrent(d, gen);
      await subscribe(ftms, FTMS.CHAR.STATUS, withGen(d, gen, onStatus), false, 'fitness machine status');
      ensureCurrent(d, gen);
      await subscribe(ftms, FTMS.CHAR.TRAINING_STATUS, withGen(d, gen, onTrainingStatus), false, 'training status');
      ensureCurrent(d, gen);

      const cp = await optional(ftms.getCharacteristic(FTMS.CHAR.CONTROL_POINT), 'control point');
      ensureCurrent(d, gen);
      if (cp) {
        try {
          await cp.startNotifications();
          ensureCurrent(d, gen);
          trace('subscribe', '', null, 'control point notifications on');
          cp.addEventListener('characteristicvaluechanged', withGen(d, gen, function (event) {
            onControlIndication(event, gen);
          }));
          chars.control = cp;
        } catch (err) {
          trace('subscribe', '', null, 'control point startNotifications failed', { error: errText(err) });
          chars.control = null;
        }
      }

      const infoService = FTMS.SERVICE.DEVICE_INFO;
      info.manufacturer = await readText(server, infoService, FTMS.CHAR.MANUFACTURER_NAME, 'manufacturer name');
      ensureCurrent(d, gen);
      info.model = await readText(server, infoService, FTMS.CHAR.MODEL_NUMBER, 'model number');
      ensureCurrent(d, gen);
      info.firmware = await readText(server, infoService, FTMS.CHAR.FIRMWARE_REVISION, 'firmware revision');
      ensureCurrent(d, gen);

      d.chars = chars;
      d.ranges = ranges;
      d.info = info;
      d.features = features;
      d.attempts = 0;
      clearTimeout(d.timer);
      d.timer = null;
      setState(d, 'on', d.device.name || 'Connected');
    } catch (err) {
      if (d.server === server) {
        d.chars = {};
        d.server = null;
      }
      if (server && server.connected) server.disconnect();
      throw err;
    }

    if (d.chars.control) {
      try {
        ensureCurrent(d, gen);
        await requestControl();
      } catch (err) {
        if (err && err.stale) return;
        if (stale(d, gen)) return;
        trace('control', '', null, 'request control failed', { error: errText(err) });
        setControl(false, err.message);
      }
    } else {
      setControl(false, 'no control point');
    }
  }

  // --- heart rate and cadence ----------------------------------------------

  async function openHR(d, gen) {
    setState(d, 'connecting', 'Connecting…');
    let server = null;
    try {
      server = await d.device.gatt.connect();
      ensureCurrent(d, gen);
      trace('connect', '', null, 'gatt connected', { device: d.device.name || '' });
      d.server = server;
      const hrs = await server.getPrimaryService(FTMS.SERVICE.HEART_RATE);
      ensureCurrent(d, gen);
      const chars = {};
      chars.measurement = await subscribe(hrs, FTMS.CHAR.HEART_RATE_MEASUREMENT, withGen(d, gen, onHeartRate), true, 'heart rate measurement');
      ensureCurrent(d, gen);
      const battery = await readOptional(server, FTMS.SERVICE.BATTERY, FTMS.CHAR.BATTERY_LEVEL, 'battery level');
      ensureCurrent(d, gen);
      const info = {};
      if (battery && battery.byteLength >= 1) info.battery = battery.getUint8(0);
      d.chars = chars;
      d.info = info;
      d.attempts = 0;
      clearTimeout(d.timer);
      d.timer = null;
      setState(d, 'on', d.device.name || 'Connected');
    } catch (err) {
      if (d.server === server) {
        d.chars = {};
        d.server = null;
      }
      if (server && server.connected) server.disconnect();
      throw err;
    }
  }

  async function openCSC(d, gen) {
    setState(d, 'connecting', 'Connecting…');
    let server = null;
    try {
      server = await d.device.gatt.connect();
      ensureCurrent(d, gen);
      trace('connect', '', null, 'gatt connected', { device: d.device.name || '' });
      d.server = server;
      const csc = await server.getPrimaryService(FTMS.SERVICE.CSC);
      ensureCurrent(d, gen);
      const chars = {};
      chars.measurement = await subscribe(csc, FTMS.CHAR.CSC_MEASUREMENT, withGen(d, gen, onCSC), true, 'csc measurement');
      ensureCurrent(d, gen);
      const battery = await readOptional(server, FTMS.SERVICE.BATTERY, FTMS.CHAR.BATTERY_LEVEL, 'battery level');
      ensureCurrent(d, gen);
      const info = {};
      if (battery && battery.byteLength >= 1) info.battery = battery.getUint8(0);
      lastCSC = null;
      d.chars = chars;
      d.info = info;
      d.attempts = 0;
      clearTimeout(d.timer);
      d.timer = null;
      setState(d, 'on', d.device.name || 'Connected');
    } catch (err) {
      if (d.server === server) {
        d.chars = {};
        d.server = null;
      }
      if (server && server.connected) server.disconnect();
      throw err;
    }
  }

  async function openPower(d, gen) {
    setState(d, 'connecting', 'Connecting…');
    let server = null;
    try {
      server = await d.device.gatt.connect();
      ensureCurrent(d, gen);
      trace('connect', '', null, 'gatt connected', { device: d.device.name || '' });
      d.server = server;
      const cps = await server.getPrimaryService(FTMS.SERVICE.POWER);
      ensureCurrent(d, gen);
      const chars = {};
      chars.measurement = await subscribe(cps, FTMS.CHAR.POWER_MEASUREMENT, withGen(d, gen, onPower), true, 'cycling power measurement');
      ensureCurrent(d, gen);
      const battery = await readOptional(server, FTMS.SERVICE.BATTERY, FTMS.CHAR.BATTERY_LEVEL, 'battery level');
      ensureCurrent(d, gen);
      const info = {};
      if (battery && battery.byteLength >= 1) info.battery = battery.getUint8(0);
      d.chars = chars;
      d.info = info;
      d.attempts = 0;
      clearTimeout(d.timer);
      d.timer = null;
      setState(d, 'on', d.device.name || 'Connected');
    } catch (err) {
      if (d.server === server) {
        d.chars = {};
        d.server = null;
      }
      if (server && server.connected) server.disconnect();
      throw err;
    }
  }

  // --- Zwift Click connection ----------------------------------------------

  async function openClick(d, gen) {
    if (!Click) throw new Error('The Click protocol is not available.');
    const quiet = d.state === 'sleeping';
    if (!quiet) setState(d, 'connecting', 'Connecting…');
    let server = null;
    try {
      server = await d.device.gatt.connect();
      ensureCurrent(d, gen);
      trace('connect', '', null, 'gatt connected', { device: d.device.name || '', slot: d.kind });
      d.server = server;

      let service = null;
      try {
        service = await server.getPrimaryService(Click.SERVICE.PRIMARY);
      } catch (err) {
        trace('connect', '', null, 'click primary service unavailable', { error: errText(err), slot: d.kind });
        ensureCurrent(d, gen);
      }
      if (!service) {
        service = await server.getPrimaryService(Click.SERVICE.FALLBACK);
        ensureCurrent(d, gen);
      }

      const asyncCh = await subscribe(service, Click.CHAR.ASYNC, withGen(d, gen, function (event) {
        onClickState(event, d, gen);
      }), true, 'click state');
      ensureCurrent(d, gen);
      const syncTx = await subscribe(service, Click.CHAR.SYNC_TX, withGen(d, gen, function (event) {
        onClickSync(event, d, gen);
      }), true, 'click sync');
      ensureCurrent(d, gen);
      const syncRx = await service.getCharacteristic(Click.CHAR.SYNC_RX);
      ensureCurrent(d, gen);

      const reply = waitForClickReply(d, gen);
      await writeClickCommand(d, syncRx, Click.RIDE_ON, 'handshake RideOn', gen);
      const version = await reply;
      if (!version) {
        throw new Error('No answer from the Zwift Click. Press a button and try again.');
      }
      ensureCurrent(d, gen);
      trace('click', '', null, 'handshake complete', { version: version, slot: d.kind });
      if (version === 'v2') {
        await writeClickCommand(d, syncRx, Click.V2_FINALIZE, 'handshake v2 finalize', gen);
      }

      const info = d.info || {};
      const battery = await readOptional(server, FTMS.SERVICE.BATTERY, FTMS.CHAR.BATTERY_LEVEL, 'battery level');
      ensureCurrent(d, gen);
      if (battery && battery.byteLength >= 1) info.battery = battery.getUint8(0);

      if (!d.clickTracker) d.clickTracker = Click.createTracker();
      d.chars = { async: asyncCh, syncTx: syncTx, syncRx: syncRx };
      d.info = info;
      d.clickVersion = version;
      d.clickReady = true;
      d.attempts = 0;
      clearTimeout(d.timer);
      d.timer = null;
      setState(d, 'on', d.device.name || 'Connected');
    } catch (err) {
      d.clickReady = false;
      cancelClickReply(d, gen);
      if (d.server === server) {
        d.chars = {};
        d.server = null;
      }
      if (server && server.connected) server.disconnect();
      throw err;
    }
  }

  async function openDevice(d, gen) {
    if (d.kind === 'trainer') await openTrainer(d, gen);
    else if (d.kind === 'hr') await openHR(d, gen);
    else if (d.kind === 'csc') await openCSC(d, gen);
    else if (d.kind === 'power') await openPower(d, gen);
    else await openClick(d, gen);
  }

  // --- manual connection ---------------------------------------------------

  function sameDevice(a, b) {
    if (!a || !b) return false;
    if (a === b) return true;
    return !!(a.id && b.id && a.id === b.id);
  }

  async function manualConnect(d, options, label) {
    if (!supported() || d.state === 'connecting') return;
    // Never open a second GATT link while the current one is wanted and up.
    if (d.state === 'on' && d.server && d.server.connected) return;
    clearTimeout(d.timer);
    d.timer = null;
    if (isClick(d)) {
      cancelClickReply(d, d.gen);
      d.clickReady = false;
      d.clickTracker = Click ? Click.createTracker() : null;
      d.info = {};
    }
    d.gen += 1;
    const gen = d.gen;
    detachDisconnect(d);
    const oldServer = d.server;
    d.server = null;
    d.chars = {};
    d.closing = false;
    d.wantReconnect = false;
    if (oldServer && oldServer.connected) oldServer.disconnect();

    setState(d, 'connecting', 'Choose a device…');
    trace('connect', '', null, label);
    let device;
    try {
      device = await navigator.bluetooth.requestDevice(options);
    } catch (err) {
      if (stale(d, gen)) return;
      // Chromium reports every chooser failure as NotFoundError: a cancelled
      // chooser, but also a missing adapter, a disabled API or an unsupported
      // platform. Only the cancellation stays silent; the message says which
      // one it was, and the rest must surface through fail().
      const msg = (err && err.message) || '';
      if (err && err.name === 'NotFoundError' && /cancelled/i.test(msg)) {
        trace('connect', '', null, 'chooser cancelled');
        setState(d, 'off', '');
        return;
      }
      fail(d, err);
      return;
    }
    if (stale(d, gen)) return;
    // Two chips (the Click slots, above all) must never share one GATT link:
    // both would subscribe to the same characteristics and every press would
    // fire twice.
    let clash = null;
    Object.keys(devices).forEach(function (key) {
      const other = devices[key];
      if (other !== d && other.wantReconnect && sameDevice(other.device, device)) clash = other;
    });
    if (clash) {
      fail(d, new Error('That device is already connected as ' + clash.label + '.'));
      return;
    }
    d.device = device;
    d.wantReconnect = true;
    d.attempts = 0;
    attachDisconnect(d, device, gen);
    try {
      await openDevice(d, gen);
    } catch (err) {
      if (stale(d, gen) || (err && err.stale)) return;
      // Setup failed; keep the real error and let the rider retry by hand.
      d.wantReconnect = false;
      detachDisconnect(d);
      fail(d, err);
    }
  }

  function connectTrainer(scanAll) {
    const options = scanAll
      ? { acceptAllDevices: true, optionalServices: [FTMS.SERVICE.FTMS, FTMS.SERVICE.DEVICE_INFO] }
      : { filters: [{ services: [FTMS.SERVICE.FTMS] }], optionalServices: [FTMS.SERVICE.DEVICE_INFO] };
    return manualConnect(devices.trainer, options, 'requestDevice trainer');
  }

  function connectHR() {
    return manualConnect(devices.hr, {
      filters: [{ services: [FTMS.SERVICE.HEART_RATE] }],
      optionalServices: [FTMS.SERVICE.BATTERY, FTMS.SERVICE.DEVICE_INFO],
    }, 'requestDevice heart rate');
  }

  function connectCSC() {
    return manualConnect(devices.csc, {
      filters: [{ services: [FTMS.SERVICE.CSC] }],
      optionalServices: [FTMS.SERVICE.BATTERY],
    }, 'requestDevice cadence');
  }

  function connectPower() {
    return manualConnect(devices.power, {
      filters: [{ services: [FTMS.SERVICE.POWER] }],
      optionalServices: [FTMS.SERVICE.BATTERY],
    }, 'requestDevice power meter');
  }

  function clickOptions() {
    return {
      filters: [
        { services: [Click.SERVICE.PRIMARY] },
        { services: [Click.SERVICE.FALLBACK] },
      ],
      optionalServices: [Click.SERVICE.PRIMARY, Click.SERVICE.FALLBACK, FTMS.SERVICE.BATTERY],
    };
  }

  function connectClick(slot) {
    if (!Click) return Promise.resolve();
    const key = slot || 'click';
    const d = devices[key];
    if (!d || !isClick(d)) return Promise.resolve();
    return manualConnect(d, clickOptions(), 'requestDevice Zwift Click' + (key === 'click-2' ? ' 2' : ''));
  }

  // --- disconnection and reconnection --------------------------------------

  function onDisconnected(d, gen) {
    if (stale(d, gen)) return;
    trace('state', '', null, 'gattserverdisconnected', { kind: d.kind, reconnect: d.wantReconnect });
    d.gen += 1;
    clearTimeout(d.timer);
    d.timer = null;
    detachDisconnect(d);
    if (d.kind === 'trainer') {
      cancelExchange('disconnected');
      setControl(false, 'disconnected');
    }
    if (isClick(d)) {
      cancelClickReply(d, gen);
      d.clickReady = false;
    }
    d.chars = {};
    d.server = null;
    d.closing = false;
    if (!d.wantReconnect || !d.device) {
      setState(d, 'off', '');
      return;
    }
    if (isClick(d)) {
      setState(d, 'sleeping', 'Asleep — press a button to wake');
      scheduleReconnect(d);
      return;
    }
    setState(d, 'error', 'Connection lost, reconnecting…');
    scheduleReconnect(d);
  }

  function scheduleReconnect(d) {
    if (!d.wantReconnect || !d.device) return;
    if (d.state === 'connecting' || d.state === 'on') return;
    if (d.server && d.server.connected) return;
    // Keep trying at the last delay instead of giving up: the rider is on
    // the bike and the granted device is still known, so a trainer that
    // wakes late reconnects without the chooser.
    const gen = d.gen;
    const delay = RECONNECT_DELAYS[Math.min(d.attempts, RECONNECT_DELAYS.length - 1)];
    d.attempts += 1;
    if (d.attempts === RECONNECT_DELAYS.length + 1) {
      trace('state', '', null, 'reconnect continuing at the last delay', { kind: d.kind, attempts: d.attempts });
      if (!isClick(d)) setState(d, 'error', 'Connection lost, retrying every ' + delay / 1000 + ' s.');
    }
    trace('state', '', null, 'reconnect scheduled', { kind: d.kind, attempt: d.attempts, delay: delay });
    clearTimeout(d.timer);
    d.timer = setTimeout(async function () {
      d.timer = null;
      if (stale(d, gen) || !d.wantReconnect || !d.device) return;
      if (d.state === 'connecting' || d.state === 'on') return;
      attachDisconnect(d, d.device, gen);
      try {
        await openDevice(d, gen);
      } catch (err) {
        if (stale(d, gen) || (err && err.stale)) return;
        trace('error', '', null, 'reconnect attempt failed', { kind: d.kind, error: errText(err) });
        if (!d.device || !d.wantReconnect) return;
        if (isTerminalError(err)) {
          d.wantReconnect = false;
          detachDisconnect(d);
          fail(d, err);
          return;
        }
        // openTrainer left the state at connecting; the attempt failed, so
        // say so before scheduling the next one. A sleeping Click stays in
        // that quiet state instead of turning the chip into an error.
        if (isClick(d)) setState(d, 'sleeping', 'Asleep — press a button to wake');
        else setState(d, 'error', 'Connection lost, retrying…');
        scheduleReconnect(d);
      }
    }, delay);
  }

  function disconnect(kind) {
    const d = devices[kind];
    if (!d) return;
    if (d.closing) return;
    trace('state', '', null, 'disconnect requested', { kind: kind });
    clearTimeout(d.timer);
    d.timer = null;
    detachDisconnect(d);
    d.wantReconnect = false;
    d.attempts = 0;
    if (isClick(d)) {
      cancelClickReply(d, d.gen);
      d.clickReady = false;
    }
    if (d.kind === 'trainer' && d.state === 'on' && d.chars.control) {
      // Hand the trainer back in a neutral state before letting go. The link
      // must stay usable until the reset is answered, so the generation stays
      // current for the indication and the state only changes to off after.
      const gen = d.gen;
      d.closing = true;
      control.reset().catch(function (err) {
        trace('control', '', null, 'reset before disconnect failed', { error: errText(err) });
      }).then(function () {
        if (stale(d, gen)) return; // a newer connection took over
        d.gen += 1;
        const server = d.server;
        d.chars = {};
        d.server = null;
        d.closing = false;
        if (server && server.connected) server.disconnect();
        setControl(false, 'disconnected');
        setState(d, 'off', '');
      });
      return;
    }
    d.gen += 1;
    const server = d.server;
    d.chars = {};
    d.server = null;
    d.closing = false;
    if (server && server.connected) server.disconnect();
    // The link is gone: control is no longer held, so the next connect must
    // report it again instead of assuming the old value still holds.
    if (d.kind === 'trainer') setControl(false, 'disconnected');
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
    connectPower: connectPower,
    connectClick: connectClick,
    disconnect: disconnect,
  };
})(typeof globalThis !== 'undefined' ? globalThis : this);
