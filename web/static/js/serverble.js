/*
 * Server-side Bluetooth client (issue #86). The layout loads this file
 * instead of ble.js when the server runs with --ble server: the GATT links
 * live on the host and this file mirrors their state into the same BLE.*
 * interface app.js, ride.js and verifypage.js use, so the ride engine does
 * not know which link feeds it.
 *
 * Events arrive over SSE from GET /ble/events; commands go out as JSON
 * POSTs and resolve when the server answers, which for control operations
 * is the trainer's indication — the same promise ble.js returns. The
 * device picker replaces the Web Bluetooth chooser: connect* scans on the
 * server and lists what it finds.
 *
 * Like ble.js this is an IIFE on globalThis with no module imports, so the
 * Node tests can stub EventSource, fetch and document before requiring it.
 */
(function (root) {
  'use strict';

  const Log = root.BLELog || null;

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

  function blank(kind, label) {
    return {
      kind: kind,
      label: label,
      device: null, // {name} once a name is known, like ble.js's BluetoothDevice
      server: null, // {connected} while the link is up, for verifypage.js
      chars: {},
      info: {},
      ranges: {},
      features: null,
      state: 'off', // off | connecting | on | error | sleeping
      detail: '',
      error: '',
      clickVersion: '',
    };
  }

  const devices = {
    trainer: blank('trainer', 'Trainer'),
    hr: blank('hr', 'Heart rate'),
    csc: blank('csc', 'Cadence'),
    power: blank('power', 'Power meter'),
    click: blank('click', 'Click'),
    'click-2': blank('click-2', 'Click 2'),
  };

  let hasControl = false;
  let stream = null;

  // Server mode always has a Bluetooth path: the host's adapter.
  function supported() {
    return true;
  }

  // --- event stream -------------------------------------------------------

  function applyDevice(e) {
    const d = devices[e.kind];
    if (!d) return;
    d.state = e.state || 'off';
    d.detail = e.detail || '';
    d.error = e.error || '';
    d.info = e.info || {};
    d.features = e.features || null;
    d.ranges = e.ranges || {};
    d.chars = { control: !!e.controlPoint };
    d.clickVersion = e.clickVersion || '';
    if (e.name) d.device = { name: e.name };
    d.server = d.state === 'on' ? { connected: true } : null;
  }

  function dispatch(type, e) {
    switch (type) {
      case 'device':
        applyDevice(e);
        emit('device', e);
        break;
      case 'control':
        hasControl = !!e.hasControl;
        emit('control', { hasControl: hasControl, reason: e.reason || '' });
        break;
      case 'bike':
      case 'status':
      case 'training':
      case 'hr':
      case 'csc':
      case 'power':
      case 'click':
        emit(type, e);
        break;
      case 'log':
        // ble.js sends control traffic to its log listeners and everything
        // to the debug log; keep that split.
        if (Log && Log.add) Log.add(e.kind, e.dir, e.hex, e.text);
        if (e.kind === 'control') {
          emit('log', { dir: e.dir, hex: e.hex, text: e.text, at: e.at });
        }
        break;
    }
  }

  function connect() {
    if (stream || typeof root.EventSource !== 'function') return;
    stream = new root.EventSource('/ble/events');
    const types = ['device', 'control', 'bike', 'status', 'training', 'hr', 'csc', 'power', 'click', 'log'];
    types.forEach(function (type) {
      stream.addEventListener(type, function (ev) {
        let payload;
        try {
          payload = JSON.parse(ev.data);
        } catch (err) {
          return;
        }
        dispatch(type, payload);
      });
    });
  }

  // --- commands -----------------------------------------------------------

  function post(path, body) {
    if (typeof root.fetch !== 'function') {
      return Promise.reject(new Error('No fetch available.'));
    }
    return root.fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {}),
    }).then(function (resp) {
      // Read the body as text so a non-JSON error page still surfaces its
      // message instead of collapsing to "Request failed: <status>".
      return resp.text().then(function (body) {
        let data;
        try {
          data = body ? JSON.parse(body) : {};
        } catch (err) {
          data = { error: body };
        }
        if (!resp.ok) throw new Error(data.error || 'Request failed: ' + resp.status);
        return data;
      });
    });
  }

  function controlOp(op, args) {
    return post('/ble/control', Object.assign({ op: op }, args || {}));
  }

  const control = {
    hasControl: function () {
      return hasControl;
    },
    request: function () {
      return controlOp('request');
    },
    reset: function () {
      return controlOp('reset');
    },
    start: function () {
      return controlOp('start');
    },
    pause: function () {
      return controlOp('pause');
    },
    stop: function () {
      return controlOp('stop');
    },
    setPower: function (watts) {
      return controlOp('setPower', { watts: watts });
    },
    setResistance: function (level) {
      return controlOp('setResistance', { level: level });
    },
    setSimulation: function (windSpeed, grade, crr, cw) {
      return controlOp('setSimulation', { windSpeed: windSpeed, grade: grade, crr: crr, cw: cw });
    },
    spinDown: function (action) {
      return controlOp('spinDown', { cancel: action === 'cancel' });
    },
  };

  // Same shape as ble.js's capabilities(), computed from the mirrored
  // trainer slot.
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

  // --- device picker ------------------------------------------------------
  // The Web Bluetooth chooser has no server-side equivalent, so connect*
  // scans on the host and lists the result in a modal.

  let pickerSlot = null;

  function pickerEl(id) {
    if (typeof document === 'undefined') return null;
    return document.getElementById(id);
  }

  function openPicker(slot) {
    pickerSlot = slot;
    const modal = pickerEl('ble-picker');
    const title = pickerEl('ble-picker-title');
    const status = pickerEl('ble-picker-status');
    const list = pickerEl('ble-picker-list');
    if (title) title.textContent = 'Connect ' + (devices[slot] ? devices[slot].label : slot);
    if (status) {
      status.textContent = 'Scanning for devices…';
      status.classList.remove('is-danger');
    }
    if (list) list.innerHTML = '';
    if (modal) {
      modal.hidden = false;
      const card = modal.querySelector('.modal-card');
      if (card && card.focus) card.focus();
    }
  }

  function closePicker() {
    pickerSlot = null;
    const modal = pickerEl('ble-picker');
    if (modal) modal.hidden = true;
  }

  function pickerError(message) {
    const status = pickerEl('ble-picker-status');
    if (status) {
      status.textContent = message;
      status.classList.add('is-danger');
    }
  }

  function renderPickerList(slot, found) {
    const list = pickerEl('ble-picker-list');
    const status = pickerEl('ble-picker-status');
    if (status) status.textContent = found.length ? 'Pick a device:' : 'No devices found. Is the trainer awake and in range?';
    if (!list) return;
    list.innerHTML = '';
    found.forEach(function (dev) {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'button is-fullwidth ble-picker-device';
      button.dataset.deviceId = dev.id;
      const name = document.createElement('span');
      name.className = 'ble-picker-name';
      name.textContent = dev.name || dev.id;
      const meta = document.createElement('span');
      meta.className = 'ble-picker-meta';
      meta.textContent = dev.id + (dev.rssi ? ' · ' + dev.rssi + ' dBm' : '');
      button.appendChild(name);
      button.appendChild(meta);
      list.appendChild(button);
    });
  }

  function pickDevice(id) {
    const slot = pickerSlot;
    if (!slot) return;
    const status = pickerEl('ble-picker-status');
    if (status) status.textContent = 'Connecting…';
    post('/ble/connect', { slot: slot, id: id })
      .then(function () { closePicker(); })
      .catch(function (err) { pickerError(err.message || String(err)); });
  }

  function wirePicker() {
    if (typeof document === 'undefined') return;
    const list = pickerEl('ble-picker-list');
    if (list) {
      list.addEventListener('click', function (ev) {
        const button = ev.target && ev.target.closest ? ev.target.closest('[data-device-id]') : null;
        if (button) pickDevice(button.getAttribute('data-device-id'));
      });
    }
    document.querySelectorAll('[data-action="ble-picker-cancel"]').forEach(function (el) {
      el.addEventListener('click', closePicker);
    });
    document.addEventListener('keydown', function (ev) {
      if (ev.key !== 'Escape' || !pickerSlot) return;
      // serverble.js loads before app.js, so this listener runs first:
      // stopping immediate propagation keeps one Escape closing one layer
      // (the picker), the same rule app.js applies to its own layers.
      ev.preventDefault();
      ev.stopImmediatePropagation();
      closePicker();
    });
  }

  // scanAll mirrors connectTrainer(true): no service filter, every device.
  function scanAndPick(slot, scanAll) {
    const d = devices[slot];
    if (!d || d.state === 'connecting' || d.state === 'on' || d.state === 'sleeping') {
      return Promise.resolve();
    }
    openPicker(slot);
    return post('/ble/scan', { slot: scanAll ? '' : slot, seconds: 8 })
      .then(function (data) {
        if (pickerSlot === slot) renderPickerList(slot, data.devices || []);
      })
      .catch(function (err) {
        if (pickerSlot === slot) pickerError(err.message || String(err));
      });
  }

  function connectTrainer(scanAll) {
    return scanAndPick('trainer', !!scanAll);
  }

  function connectHR() {
    return scanAndPick('hr', false);
  }

  function connectCSC() {
    return scanAndPick('csc', false);
  }

  function connectPower() {
    return scanAndPick('power', false);
  }

  function connectClick(slot) {
    const key = slot || 'click';
    if (!devices[key]) return Promise.resolve();
    return scanAndPick(key, false);
  }

  function disconnect(kind) {
    if (!devices[kind]) return;
    post('/ble/disconnect', { slot: kind }).catch(function () {});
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

  connect();
  wirePicker();
})(typeof globalThis !== 'undefined' ? globalThis : this);
