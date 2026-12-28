/*
 * UI wiring: device controls, live metrics, ride buttons, route planning
 * with htmx, settings, toasts and the raw Bluetooth view.
 */
(function () {
  'use strict';

  const BLE = window.BLE;
  const Ride = window.Ride;
  const SIM = window.SIM;
  const Chart = window.Chart;
  const LiveChart = window.LiveChart;
  const LoopLength = window.LoopLength;
  const RideFilter = window.RideFilter;
  const WORKOUTS = window.WORKOUTS;
  const Units = window.Units;
  const SoundCues = window.SoundCues;
  const ACTIVE_ROUTE_KEY = 'niemandsland.activeRoute';
  const STRAVA_UPLOAD_URL = 'https://www.strava.com/upload/select';
  const REFRESH_MS = 250;

  const $ = function (sel, root) { return (root || document).querySelector(sel); };
  const $$ = function (sel, root) { return Array.from((root || document).querySelectorAll(sel)); };

  // The rider's display unit system; stored values stay metric.
  let unitsMode = 'metric';

  // Convert a stored metric value for display in the current unit system.
  function asDistance(metres) {
    return Units ? Units.distance(metres, unitsMode) : metres / 1000;
  }

  function asElevation(metres) {
    return Units ? Units.elevation(metres, unitsMode) : metres;
  }

  function asSpeed(metresPerSecond) {
    return Units ? Units.speed(metresPerSecond, unitsMode) : metresPerSecond * 3.6;
  }

  function asTrainerSpeed(kmh) {
    return Units ? Units.speedFromKmh(kmh, unitsMode) : kmh;
  }

  function unitLabel(kind) {
    if (!Units) return kind === 'speed' ? 'km/h' : kind === 'elevation' ? 'm' : 'km';
    return Units.unitText(kind, unitsMode);
  }

  // Unit labels in the markup carry their meaning in data-unit, so a unit
  // change repaints them without the server rendering the page again.
  function paintUnitLabels() {
    $$('[data-unit]').forEach(function (el) {
      el.textContent = unitLabel(el.dataset.unit);
    });
  }

  // Fill the track up to the thumb; the CSS uses this value per input.
  function paintRange(input) {
    const min = Number(input.min);
    const max = Number(input.max);
    const value = Number(input.value);
    const pct = max > min ? ((value - min) / (max - min)) * 100 : 0;
    input.style.setProperty('--range-fill', pct.toFixed(2) + '%');
  }

  $$('input[type="range"]').forEach(function (input) {
    paintRange(input);
    input.addEventListener('input', function () {
      paintRange(input);
    });
  });

  if (LiveChart) LiveChart.attach($('#live-chart'));

  const metricEls = {};
  $$('[data-metric]').forEach(function (el) {
    const name = el.dataset.metric;
    (metricEls[name] = metricEls[name] || []).push(el);
  });

  // Each tile is keyed by the primary metric of its value cell; the strip
  // hides a tile whose primary value is absent.
  const tileEls = [];
  $$('.tiles .tile').forEach(function (tile) {
    const num = $('.tile-value .num', tile);
    if (num && num.dataset.metric) {
      tileEls.push({ el: tile, metric: num.dataset.metric, route: tile.classList.contains('is-route') });
    }
  });
  const tileNames = tileEls.map(function (tile) { return tile.metric; });

  function setMetric(name, value) {
    const list = metricEls[name];
    if (!list) return;
    const text = value == null || value === '' ? '–' : String(value);
    for (let i = 0; i < list.length; i++) {
      if (list[i].textContent !== text) list[i].textContent = text;
    }
  }

  function int(v) {
    return v == null || !Number.isFinite(v) ? null : Math.round(v);
  }

  function one(v) {
    return v == null || !Number.isFinite(v) ? null : v.toFixed(1);
  }

  function two(v) {
    return v == null || !Number.isFinite(v) ? null : v.toFixed(2);
  }

  function signed(v) {
    if (v == null || !Number.isFinite(v)) return null;
    return (v > 0 ? '+' : '') + v.toFixed(1);
  }

  function signedInt(v) {
    if (v == null || !Number.isFinite(v)) return null;
    return (v > 0 ? '+' : '') + Math.round(v);
  }

  // --- toasts --------------------------------------------------------------

  function toast(message, kind) {
    const box = $('#toasts');
    const el = document.createElement('div');
    el.className = 'toast is-' + (kind || 'info');
    el.setAttribute('role', kind === 'danger' ? 'alert' : 'status');
    const text = document.createElement('span');
    text.textContent = message;
    const close = document.createElement('button');
    close.type = 'button';
    close.className = 'toast-close';
    close.setAttribute('aria-label', 'Dismiss');
    close.innerHTML = '<svg class="icon" aria-hidden="true"><use href="#i-x"/></svg>';
    close.addEventListener('click', function () {
      el.remove();
    });
    el.append(text, close);
    box.append(el);
    // The cockpit has little room: the oldest message gives way.
    while (box.children.length > 3) box.firstElementChild.remove();
    setTimeout(function () {
      el.remove();
    }, kind === 'danger' ? 8000 : 5000);
  }

  // --- devices -------------------------------------------------------------

  function deviceLabel(e) {
    let label;
    switch (e.state) {
      case 'on':
        label = e.name || 'connected';
        if (e.info && typeof e.info.battery === 'number') label += ' · ' + e.info.battery + '%';
        return label;
      case 'sleeping':
        return e.detail || 'asleep — press a button to wake';
      case 'connecting':
        return e.detail || 'connecting…';
      case 'error':
        return e.error || 'connection problem';
      default:
        return 'not connected';
    }
  }

  function renderDevice(e) {
    const el = $('#dev-' + e.kind);
    if (!el) return;
    el.dataset.state = e.state;
    const label = deviceLabel(e);
    const state = $('.device-state', el);
    state.textContent = label;
    state.title = label;
    const connected = e.state === 'on' || e.state === 'sleeping';
    const button = $('button[data-action="connect"]', el);
    // The button shows the device name; the action and its state live in the
    // aria-label and the state text next to it.
    button.disabled = e.state === 'connecting' || !BLE.supported();
    const action = (connected ? 'Disconnect ' : 'Connect ') + el.dataset.label;
    button.setAttribute('aria-label', action);
    button.title = action;
    const scan = $('button[data-action="scan-trainer"]', el);
    if (scan) scan.hidden = connected || e.state === 'connecting';
  }

  const lastDeviceStates = {};

  BLE.on('device', function (e) {
    const previous = lastDeviceStates[e.kind];
    lastDeviceStates[e.kind] = e.state;
    renderDevice(e);
    renderDevicesSummary();
    updateRetryControl();
    render();
    // Trainer drops have their own announcement in the status listener; the
    // other devices used to fail silently when their chip hid the state.
    if (e.kind !== 'trainer' && e.state === 'error' && previous !== 'error') {
      const row = $('#dev-' + e.kind);
      const name = row ? $('.device-name', row).textContent : e.kind;
      toast(name + ': ' + (e.error || e.detail || 'connection problem'), 'danger');
    }
  });

  // --- devices popover -----------------------------------------------------

  const devicesMenu = $('#devices-menu');
  const devicesToggle = $('#devices-toggle');
  const devicesPanel = $('#devices-panel');
  const devicesCount = $('#devices-count');
  const deviceRows = $$('.device', devicesPanel);

  // Colour precedence for the collapsed toggle: an error outranks a sleeping
  // or connected device, so a closed panel never hides a problem.
  const DEVICE_STATE_RANK = { off: 0, on: 1, connecting: 2, sleeping: 3, error: 4 };

  function renderDevicesSummary() {
    let connected = 0;
    let errors = 0;
    let worst = 'off';
    const problems = [];
    deviceRows.forEach(function (row) {
      const state = row.dataset.state || 'off';
      if (state === 'on' || state === 'sleeping') connected++;
      if (state === 'error') {
        errors++;
        const text = $('.device-state', row);
        if (text) problems.push(text.textContent);
      }
      if (DEVICE_STATE_RANK[state] > DEVICE_STATE_RANK[worst]) worst = state;
    });
    devicesMenu.dataset.state = worst;
    devicesCount.textContent = connected + '/' + deviceRows.length;
    devicesCount.hidden = connected === 0;
    let label = 'Bluetooth devices';
    if (connected) label += ', ' + connected + ' of ' + deviceRows.length + ' connected';
    if (errors) label += ', ' + errors + ' with ' + (errors === 1 ? 'an error' : 'errors');
    devicesToggle.setAttribute('aria-label', label);
    devicesToggle.title = problems.length ? problems.join(' · ') : label;
  }

  function devicesOpen() {
    return devicesToggle.getAttribute('aria-expanded') === 'true';
  }

  // The toggle keeps focus when the panel opens. A keyboard rider reaches the
  // rows with Tab; a mouse click must not leave Space on a Connect button,
  // where the native activation would fire instead of the pause shortcut.
  function setDevices(open, moveFocus) {
    devicesToggle.setAttribute('aria-expanded', String(open));
    devicesPanel.hidden = !open;
    if (!open && moveFocus && devicesMenu.contains(document.activeElement)) {
      devicesToggle.focus();
    }
  }

  devicesToggle.addEventListener('click', function () {
    setDevices(!devicesOpen(), true);
  });

  // A click outside the menu closes the popover; clicks inside the panel keep
  // it open so the state text stays readable while a device connects or fails.
  document.addEventListener('click', function (event) {
    if (!devicesOpen() || devicesMenu.contains(event.target)) return;
    setDevices(false, false);
  });

  renderDevicesSummary();

  const deviceConnect = {
    trainer: function () { return BLE.connectTrainer(false); },
    hr: function () { return BLE.connectHR(); },
    csc: function () { return BLE.connectCSC(); },
    power: function () { return BLE.connectPower(); },
    click: function () { return BLE.connectClick('click'); },
    'click-2': function () { return BLE.connectClick('click-2'); },
  };

  $$('.device').forEach(function (el) {
    const kind = el.dataset.kind;
    $('button[data-action="connect"]', el).addEventListener('click', function () {
      if (el.dataset.state === 'on' || el.dataset.state === 'sleeping' || el.dataset.state === 'connecting') {
        BLE.disconnect(kind);
        return;
      }
      const connect = deviceConnect[kind];
      if (connect) connect();
    });
    const scan = $('button[data-action="scan-trainer"]', el);
    if (scan) {
      scan.addEventListener('click', function () {
        BLE.connectTrainer(true);
      });
    }
  });

  const retryControl = $('#retry-control');
  if (retryControl) {
    retryControl.addEventListener('click', function () {
      BLE.control.request().then(function () {
        updateRetryControl();
        render();
      }, function (err) {
        toast(err.message || String(err), 'danger');
      });
    });
  }

  // --- ride tools drawer ---------------------------------------------------

  // The cockpit drops the topbar from the layout and keeps it as an overlay
  // drawer so the chart and the map get the height. The chips and the
  // Settings button are the same nodes, not copies.
  const topbar = $('#topbar');
  const rideTools = $('#ride-tools');

  function rideInCockpit(status) {
    return status === 'running' || status === 'paused' || status === 'saving' || status === 'finished';
  }

  function rideToolsOpen() {
    return document.body.dataset.rideTools === 'on';
  }

  function setRideTools(open, moveFocus) {
    if (!open && devicesOpen()) setDevices(false, false);
    document.body.dataset.rideTools = open ? 'on' : 'off';
    rideTools.setAttribute('aria-expanded', String(open));
    if (open) {
      const first = $$('button:not(:disabled)', topbar)[0];
      if (first) first.focus();
    } else if (moveFocus && topbar.contains(document.activeElement)) {
      rideTools.focus();
    }
  }

  rideTools.addEventListener('click', function () {
    setRideTools(!rideToolsOpen(), true);
  });

  // --- raw Bluetooth view --------------------------------------------------

  const rawPacket = $('#raw-packet');
  const rawLog = $('#raw-log');
  const logLines = [];
  let lastPacketText = '–';

  function hex4(v) {
    return '0x' + v.toString(16).padStart(4, '0');
  }

  // The legacy views sit behind two closed disclosures. Updating their DOM
  // on every notification is wasted work, so the latest values are kept and
  // painted when the rider actually opens them.
  let rawDetails = null;
  let rawLegacy;

  // The outer panel being open is enough: the legacy views are inside it
  // and stay cheap until the rider opens them, but their content must be
  // current when that happens.
  function rawVisible() {
    return !!(rawDetails && rawDetails.open);
  }

  function paintRaw() {
    rawPacket.textContent = lastPacketText;
    rawLog.textContent = logLines.length ? logLines.join('\n') : '–';
    rawLog.scrollTop = rawLog.scrollHeight;
  }

  BLE.on('bike', function (e) {
    const d = e.data;
    const lines = [e.raw, 'flags ' + hex4(d.flags) + '  ' + window.FTMS.describeIndoorBikeFlags(d.flags).join(', ')];
    Object.keys(d.present).forEach(function (name) {
      lines.push('  ' + name.padEnd(16) + (d[name] == null ? 'not available' : d[name]));
    });
    if (d.truncated) lines.push('  (unexpected extra bytes)');
    lastPacketText = lines.join('\n');
    if (rawVisible()) rawPacket.textContent = lastPacketText;
  });

  BLE.on('log', function (e) {
    const t = new Date(e.at);
    const stamp = t.toLocaleTimeString(undefined, { hour12: false });
    logLines.push(stamp + ' ' + (e.dir === 'tx' ? '→' : '←') + ' ' + (e.hex ? e.hex + '  ' : '') + e.text);
    if (logLines.length > 60) logLines.shift();
    if (rawVisible()) {
      rawLog.textContent = logLines.join('\n');
      rawLog.scrollTop = rawLog.scrollHeight;
    }
  });

  // --- debug Bluetooth log -------------------------------------------------

  const BLELog = window.BLELog;
  rawDetails = $('#raw');
  rawLegacy = $('.raw-legacy');
  if (rawDetails) rawDetails.addEventListener('toggle', paintRaw);
  // In the cockpit the log takes its own row, so opening or closing it
  // changes the map box; Leaflet only watches the window and must be told.
  if (rawDetails) rawDetails.addEventListener('toggle', function () { RouteMap.refresh(); });
  if (rawLegacy) rawLegacy.addEventListener('toggle', paintRaw);
  const logToggle = $('#ble-log-toggle');
  const logPre = $('#ble-debug-log');
  const logCount = $('#ble-log-count');
  const logBadge = $('#ble-log-badge');
  const logGroup = $('#ble-log-group');
  const LOG_TAIL = 400;
  const LOG_RENDER_MS = 250;
  let logDirty = false;
  let logQueued = false;
  let logPaintedAt = 0;

  function logFilter() {
    return { group: logGroup.value };
  }

  function renderLog() {
    const entries = BLELog.tail(logFilter(), LOG_TAIL);
    const stick = logPre.scrollHeight - logPre.scrollTop - logPre.clientHeight < 8;
    let prev = null;
    const lines = entries.map(function (e) {
      const line = BLELog.format(e, prev);
      prev = e.t;
      return line;
    });
    logPre.textContent = entries.length ? lines.join('\n') : BLELog.enabled() ? 'No entries yet.' : 'Logging is off.';
    if (stick) logPre.scrollTop = logPre.scrollHeight;

    const st = BLELog.stats();
    const dropped = st.droppedStream + st.droppedEvents;
    logCount.textContent = st.entries + (st.entries === 1 ? ' entry' : ' entries') + (dropped ? ' (' + dropped + ' dropped)' : '');
    logBadge.hidden = !st.enabled;
    logToggle.setAttribute('aria-pressed', String(st.enabled));
    $('span', logToggle).textContent = st.enabled ? 'Logging on' : 'Logging off';
    // The cockpit's pill doubles as the drawer handle: it says what capture
    // is doing and whether the log is showing.
    const rideButton = $('#ble-log-ride');
    if (rideButton) {
      rideButton.textContent = st.enabled ? 'Logging · ' + st.entries : 'Start Bluetooth log';
      rideButton.setAttribute('aria-expanded', String(st.enabled && rawDetails.open));
    }
    logPaintedAt = performance.now();
    logDirty = false;
  }

  // Entries arrive about ten times a second; the panel repaints at most four
  // times a second, and only while it is open and the tab is visible.
  function scheduleLogRender() {
    logDirty = true;
    if (!rawDetails.open || document.hidden || logQueued) return;
    logQueued = true;
    requestAnimationFrame(function () {
      logQueued = false;
      const wait = LOG_RENDER_MS - (performance.now() - logPaintedAt);
      if (wait > 0) {
        setTimeout(scheduleLogRender, wait);
        return;
      }
      if (logDirty) renderLog();
    });
  }

  BLELog.on(scheduleLogRender);
  rawDetails.addEventListener('toggle', renderLog);
  document.addEventListener('visibilitychange', scheduleLogRender);
  logGroup.addEventListener('change', renderLog);

  function setLogEnabled(on) {
    BLELog.setEnabled(on);
    document.body.dataset.bleLog = BLELog.enabled() ? 'on' : 'off';
    if (BLELog.enabled()) {
      BLELog.add('meta', '', null, 'capture started', { userAgent: navigator.userAgent });
      rawDetails.open = true;
    }
    renderLog();
    toast(BLELog.enabled() ? 'Bluetooth logging on.' : 'Bluetooth logging off.');
  }

  logToggle.addEventListener('click', function () {
    setLogEnabled(!BLELog.enabled());
  });

  // The cockpit hides the Bluetooth panel while capture is off, so the ride
  // layout gets its own way in: the first press starts capture, the next
  // opens and closes the log drawer.
  $('#ble-log-ride').addEventListener('click', function () {
    if (BLELog.enabled()) rawDetails.open = !rawDetails.open;
    else setLogEnabled(true);
    renderLog();
  });

  $('[data-action="ble-log-clear"]').addEventListener('click', function () {
    BLELog.clear();
    renderLog();
  });

  function copyLog() {
    const text = BLELog.toText(logFilter());
    const done = function () {
      toast('Log copied (' + text.split('\n').length + ' lines).');
    };
    const fallback = function () {
      const field = document.createElement('textarea');
      field.value = text;
      field.readOnly = true;
      field.setAttribute('aria-hidden', 'true');
      field.style.cssText = 'position:fixed;top:0;left:0;width:1px;height:1px;opacity:0';
      document.body.append(field);
      field.select();
      let copied;
      try {
        copied = document.execCommand('copy');
      } catch (err) {
        copied = false;
      }
      field.remove();
      if (copied) done();
      else toast('The browser refused the clipboard. Use Download instead.', 'danger');
    };
    if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(text).then(done, fallback);
    else fallback();
  }

  $('[data-action="ble-log-copy"]').addEventListener('click', copyLog);

  $('[data-action="ble-log-download"]').addEventListener('click', function () {
    const text = BLELog.toText(logFilter());
    const stamp = function (n) { return String(n).padStart(2, '0'); };
    const d = new Date();
    const name = 'niemandsland-ble-' + d.getFullYear() + stamp(d.getMonth() + 1) + stamp(d.getDate())
      + '-' + stamp(d.getHours()) + stamp(d.getMinutes()) + stamp(d.getSeconds()) + '.log';
    const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = name;
    link.hidden = true;
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(function () { URL.revokeObjectURL(url); }, 1000);
  });

  document.body.dataset.bleLog = BLELog.enabled() ? 'on' : 'off';
  renderLog();

  // The status line lists what the trainer reported, newest value per item,
  // and leaves out what is not known.
  const statusParts = { trainer: '', training: '', control: '' };
  const statusLine = $('#status-line');

  function renderStatusLine() {
    const parts = [];
    if (statusParts.trainer) parts.push('Trainer: ' + statusParts.trainer);
    if (statusParts.training) parts.push('Training: ' + statusParts.training);
    if (statusParts.control) parts.push(statusParts.control);
    statusLine.textContent = parts.length ? parts.join(' · ') : 'No trainer connected.';
  }

  // Only the status changes a rider needs; the target-change chatter stays in
  // the raw Bluetooth log.
  function riderStatus(e) {
    switch (e.op) {
      case 0x02:
        return e.param && e.param.controlName === 'stop' ? 'stopped' : 'paused';
      case 0x03:
        return 'stopped by the safety key';
      case 0x04:
        return 'running';
      case 0x12:
        return 'grade set';
      case 0xff:
        return 'lost control';
      default:
        return null;
    }
  }

  BLE.on('status', function (e) {
    const text = riderStatus(e);
    if (text === null) return;
    statusParts.trainer = text;
    renderStatusLine();
  });

  BLE.on('training', function (e) {
    statusParts.training = e.name + (e.string ? ' (' + e.string + ')' : '');
    renderStatusLine();
  });

  BLE.on('control', function (e) {
    statusParts.control = e.hasControl ? 'control held' : 'no control' + (e.reason ? ' (' + e.reason + ')' : '');
    renderStatusLine();
    updateRetryControl();
    render();
  });

  function updateRetryControl() {
    const button = $('#retry-control');
    if (!button) return;
    button.hidden = !(BLE.capabilities().connected && !BLE.control.hasControl());
  }

  // A trainer that drops or comes back mid-ride changes the resistance under
  // the rider, so it is announced, not left to the small status line.
  let lastTrainerState = '';
  BLE.on('device', function (e) {
    if (e.kind !== 'trainer') return;
    const previous = lastTrainerState;
    lastTrainerState = e.state;
    if (e.state === 'on') {
      if (!statusParts.trainer) statusParts.trainer = 'connected';
      renderStatusLine();
      if (previous === 'error') toast('Trainer reconnected.');
      return;
    }
    if (e.state === 'connecting') return;
    statusParts.trainer = '';
    statusParts.training = '';
    statusParts.control = '';
    renderStatusLine();
    if (e.state === 'error' && previous !== 'error') {
      toast(e.detail || 'Trainer disconnected. Reconnecting…', 'danger');
    }
  });

  // --- ride controls -------------------------------------------------------

  const startButton = $('#btn-start');
  const startLabel = $('span', startButton);
  const pauseButton = $('#btn-pause');
  const lapButton = $('#btn-lap');
  const finishButton = $('#btn-finish');
  const hint = $('#control-hint');

  function renderControls(s) {
    const cap = BLE.capabilities();
    // The trainer is needed unless the route is played at reference power.
    const reference = s.mode === 'route' && s.source === 'reference';
    const ready = cap.connected && cap.controlPoint;
    const canStart = reference ? !!s.route : (ready && BLE.control.hasControl() && !calibration);
    const idle = s.status === 'idle';
    const paused = s.status === 'paused';
    const running = s.status === 'running';
    // The ride is over but not saved yet, or is being saved.
    const ended = s.status === 'saving' || s.status === 'finished';

    // Only the label changes: the play icon in front of it must survive.
    startLabel.textContent = paused ? 'Resume' : 'Start';
    startButton.disabled = ended || !(idle || paused) || !canStart;
    pauseButton.disabled = !running;
    lapButton.disabled = !running;
    finishButton.disabled = idle || ended;

    // The status line already says that no trainer is connected; only
    // problems the rider can act on deserve a second line here.
    let text = '';
    if (reference) {
      if (!s.route) text = idle ? 'Load a route to ride at reference power.' : 'The route of this ride is not loaded.';
    } else if (!cap.connected) {
      // The source is fixed once a ride starts, so only an idle ride may be
      // told to pick reference power.
      text = s.mode === 'route'
        ? (idle ? 'Connect a trainer, or pick Reference power.' : 'Connect a trainer to continue.')
        : 'Connect a trainer to start.';
    } else if (!cap.controlPoint) text = 'This trainer cannot be controlled.';
    else if (!BLE.control.hasControl()) text = 'The trainer has not granted control. Reconnect it or retry control.';
    else if (calibration) text = 'Calibration in progress.';
    else if (s.controlError) text = 'Trainer: ' + s.controlError;
    else if (s.status === 'paused' && s.pauseReason === 'auto') text = 'Auto-paused. Start pedalling to resume.';
    else if (idle && s.mode === 'route' && !s.route) text = 'No route loaded: the ride will be free.';
    // The line is always rendered (CSS reserves its height), so the ride
    // buttons never move when a warning appears.
    hint.textContent = text;
    // Hint and status line share one slot: while the hint has something to
    // say, the trainer report underneath would only repeat it.
    statusLine.hidden = text !== '';
  }

  // The route pane's source picker: the trainer, or a reference power for a
  // ride without one.
  const sourceButtons = $$('#source-picker [data-source]');
  const sourceNote = $('#source-note');
  const sourceChip = $('#source-chip');

  function renderSource(s) {
    const editable = s.status === 'idle';
    syncSegPicker(sourceButtons, 'source', s.source);
    sourceButtons.forEach(function (button) {
      button.disabled = !editable;
    });
    const reference = s.mode === 'route' && s.source === 'reference';
    const text = reference
      ? 'Simulated at ' + Math.round(s.refPowerW) + ' W, the power for time estimates in Settings. No trainer is used; a heart rate strap and cadence sensor still record.'
      : '';
    sourceNote.textContent = text;
    sourceNote.hidden = text === '';
    // While riding the picker is gone; the chip says what drives the ride.
    sourceChip.textContent = reference
      ? 'Reference power · ' + Math.round(s.refPowerW) + ' W'
      : 'Trainer';
    sourceChip.hidden = s.mode !== 'route';
    // The mode is fixed once a ride starts, including while paused.
    $$('#control .mode-tabs [role="tab"]').forEach(function (tab) {
      tab.disabled = !editable;
    });
  }

  sourceButtons.forEach(function (button) {
    button.addEventListener('click', function () {
      Ride.setSource(button.dataset.source);
      render();
    });
  });

  startButton.addEventListener('click', function () {
    // The click is the user gesture Web Audio needs; the same button resumes.
    unlockSound();
    try {
      if (Ride.getState().status === 'paused') Ride.resume();
      else Ride.start();
    } catch (err) {
      toast(err.message || String(err), 'danger');
    }
    render();
  });

  pauseButton.addEventListener('click', function () {
    Ride.pause();
    render();
  });

  function takeLap() {
    if (!Ride.lap()) return false;
    render();
    return true;
  }

  lapButton.addEventListener('click', function () {
    takeLap();
  });

  finishButton.addEventListener('click', function () {
    // The summary dialog asks whether to save; nothing is saved here.
    Ride.finish('manual');
    render();
  });

  // Mode tabs.
  function renderMode(mode) {
    $$('#control .mode-tabs [role="tab"]').forEach(function (tab) {
      const selected = tab.dataset.mode === mode;
      tab.setAttribute('aria-selected', selected ? 'true' : 'false');
      tab.tabIndex = selected ? 0 : -1;
      tab.parentElement.classList.toggle('is-active', selected);
      const pane = $('#' + tab.getAttribute('aria-controls'));
      if (pane) pane.hidden = !selected;
    });
  }

  $$('#control .mode-tabs [role="tab"]').forEach(function (tab, index, tabs) {
    tab.addEventListener('click', function () {
      Ride.setMode(tab.dataset.mode);
    });
    tab.addEventListener('keydown', function (event) {
      if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return;
      event.preventDefault();
      const next = tabs[(index + (event.key === 'ArrowRight' ? 1 : tabs.length - 1)) % tabs.length];
      next.focus();
      Ride.setMode(next.dataset.mode);
    });
  });

  const ergRange = $('#erg-range');
  ergRange.addEventListener('input', function () {
    Ride.setErgTarget(Number(ergRange.value));
  });

  // One power control for every mode: ERG steps its target, a reference ride
  // the power it plays at, a route or profile ride trims the grade.
  const powerButtons = $$('[data-action="power-minus"], [data-action="power-plus"]');
  const powerReset = $('[data-action="power-reset"]');
  const powerLabel = $('#power-label');
  const trimLine = $('#trim-line');
  const trimHint = $('#trim-hint');

  function nudgePower(deltaW) {
    if (!Ride.adjustPower(deltaW)) return false;
    render();
    return true;
  }

  powerButtons.forEach(function (button) {
    button.addEventListener('click', function () {
      nudgePower(button.dataset.action === 'power-plus' ? 10 : -10);
    });
  });

  // The test readout shows the last press on either puck even where the ride
  // cannot take the adjustment (idle desk, manual resistance, ended ride);
  // it says so when the press was refused.
  const clickReadout = $('#click-readout');
  let clickCount = 0;
  function showClickPress(e, applied) {
    clickCount += 1;
    if (!clickReadout) return;
    const button = e.button === 'plus' ? '+10' : e.button === 'minus' ? '−10' : e.button;
    const slot = e.slot === 'click-2' ? 'Click 2' : 'Click';
    clickReadout.textContent = button + ' · ' + slot + ' · press ' + clickCount + (applied ? '' : ' · not applied');
  }
  BLE.on('click', function (e) {
    if (!e) return;
    let applied = false;
    if (e.button === 'plus') applied = nudgePower(10);
    else if (e.button === 'minus') applied = nudgePower(-10);
    showClickPress(e, applied);
  });
  powerReset.addEventListener('click', function () {
    Ride.resetPower();
    render();
  });

  function renderPower(s) {
    const workoutWatt = !!(s.workout && s.workout.target === 'watt');
    const erg = s.mode === 'erg' || workoutWatt;
    const reference = s.mode === 'route' && s.source === 'reference';
    // Manual resistance has no grade and no honest watt figure.
    const manual = !erg && !reference && s.targetGrade == null;
    // On a route or profile the number is a grade trim, not a power target;
    // the label says so instead of leaving the rider guessing.
    if (powerLabel) {
      powerLabel.textContent = erg ? 'Target power'
        : reference ? 'Reference power'
          : manual ? 'Power' : 'Grade trim';
    }
    // The sliders stay live while riding; only an ended ride freezes them.
    const frozen = s.status === 'saving' || s.status === 'finished';
    const locked = frozen || manual;
    powerButtons.forEach(function (button) {
      button.disabled = locked;
    });
    ergRange.disabled = frozen;
    resRange.disabled = frozen;
    // ERG has nothing to reset; a workout's watt step resets its ±10 W offset.
    powerReset.hidden = s.mode === 'erg';
    powerReset.disabled = locked || (workoutWatt ? !s.workoutOffsetW
      : reference ? s.refPowerW === s.estPowerW : s.powerTrim === 0);
    $$('#power-value [data-metric]').forEach(function (el) {
      const name = el.dataset.metric;
      el.hidden = name === 'ergTarget' ? !erg : name === 'refPowerW' ? !reference : erg || reference;
    });
    setMetric('powerTrim', signedInt(s.powerTrim));
    setMetric('refPowerW', int(s.refPowerW));

    const trim = !erg && !manual && s.targetGrade != null && (s.status === 'running' || s.status === 'paused');
    trimLine.hidden = !trim;
    if (trim) {
      setMetric('trimFrom', signed(s.targetGrade));
      setMetric('trimTo', s.status === 'running' && s.sentGrade != null ? signed(s.sentGrade) : signed(s.effectiveGrade));
    }
    trimHint.hidden = !manual;
  }

  const resRange = $('#res-range');
  resRange.addEventListener('input', function () {
    Ride.setResistance(Number(resRange.value));
  });
  $$('[data-action="res-minus"], [data-action="res-plus"]').forEach(function (button) {
    button.addEventListener('click', function () {
      Ride.setResistance(Ride.getState().resistance + (button.dataset.action === 'res-plus' ? 0.5 : -0.5));
    });
  });

  // --- free ride profiles --------------------------------------------------

  const PROFILE_KEY = 'niemandsland.freeProfile.v1';
  const PROFILES = window.PROFILES;
  const profileButtons = $$('#pane-free [data-profile]');
  const shapeButtons = $$('#shape-picker [data-shape]');
  const knobInputs = $$('#pane-free input[data-param]');
  const gradeInputs = knobInputs.filter(function (el) { return el.matches('[data-grade]'); });
  const hillsKnobs = $('#hills-knobs');
  const intervalsKnobs = $('#intervals-knobs');
  const manualKnobs = $('#manual-knobs');
  const stepKnob = $('#pf-step-knob');
  const previewBox = $('#profile-preview');
  const strip = $('#profile-strip');
  const axis = $('#profile-axis');

  // The rider's profile choice and last-used values, kept between visits.
  let maxGrade = 10;
  let stripSegs = [];
  let stripIndex = -1;
  const free = loadFree();

  function loadFree() {
    const saved = { preset: 'manual', values: PROFILES.defaults() };
    try {
      const raw = JSON.parse(localStorage.getItem(PROFILE_KEY) || 'null');
      if (raw && raw.values) {
        if (raw.preset === 'hills' || raw.preset === 'intervals') saved.preset = raw.preset;
        Object.keys(saved.values).forEach(function (preset) {
          if (raw.values[preset]) Object.assign(saved.values[preset], raw.values[preset]);
        });
      }
    } catch (err) {
      // Defaults stay.
    }
    return saved;
  }

  function saveFree() {
    try {
      localStorage.setItem(PROFILE_KEY, JSON.stringify(free));
    } catch (err) {
      // Storage unavailable.
    }
  }

  function knobText(key, value) {
    if (key === 'rounds') return String(Math.round(value));
    if (key === 'duration' || key === 'on' || key === 'off' || key === 'flatLen'
        || key === 'climbLen' || key === 'warmup' || key === 'cooldown') {
      return value % 60 === 0 ? (value / 60) + ' min' : value + ' s';
    }
    return value.toFixed(1) + ' %';
  }

  function syncKnob(input) {
    const preset = input.dataset.preset;
    const key = input.dataset.param;
    const value = free.values[preset][key];
    input.value = String(value);
    paintRange(input);
    const out = $('[data-param-out="' + preset + '.' + key + '"]');
    if (out) out.textContent = knobText(key, value);
  }

  // Bring the pickers, the knobs and their readouts in line with the state.
  function syncFree() {
    Object.keys(free.values).forEach(function (preset) {
      free.values[preset] = PROFILES.clampParams(preset, free.values[preset], maxGrade);
    });
    const workoutOn = !!workoutSource;
    profileButtons.forEach(function (b) {
      const pressed = !workoutOn && b.dataset.profile === free.preset;
      b.setAttribute('aria-pressed', pressed ? 'true' : 'false');
    });
    const shape = free.values.intervals.shape;
    shapeButtons.forEach(function (b) {
      b.setAttribute('aria-pressed', b.dataset.shape === shape ? 'true' : 'false');
    });
    hillsKnobs.hidden = workoutOn || free.preset !== 'hills';
    intervalsKnobs.hidden = workoutOn || free.preset !== 'intervals';
    manualKnobs.hidden = workoutOn || free.preset !== 'manual';
    stepKnob.hidden = shape === 'flat';
    knobInputs.forEach(syncKnob);
  }

  function pushProfile() {
    const preset = free.preset === 'manual' ? null : free.preset;
    const params = preset ? free.values[preset] : null;
    workoutSource = null;
    Ride.setProfile(preset, params);
    renderPreview(preset ? PROFILES.build(preset, params, maxGrade) : null);
    syncWorkoutButtons();
  }

  // --- structured workouts -------------------------------------------------

  // The chosen library workout, kept here so the preview strip and the
  // cockpit line can render it without a second parse.
  let workoutSource = null;
  const workoutFile = $('#workout-file');

  function syncWorkoutButtons() {
    const id = workoutSource && workoutSource.id ? workoutSource.id : '';
    $$('[data-action="pick-workout"]').forEach(function (button) {
      const pressed = !!id && button.dataset.workoutId === id;
      button.setAttribute('aria-pressed', pressed ? 'true' : 'false');
      const row = button.closest('[data-workout-row]');
      if (row) row.classList.toggle('is-picked', pressed);
    });
  }

  function pickWorkout(button) {
    if (Ride.getState().status !== 'idle') return;
    let raw;
    try {
      raw = JSON.parse(button.dataset.workout || 'null');
    } catch (err) {
      toast('The workout data could not be read.', 'danger');
      return;
    }
    if (!raw) return;
    if (workoutSource && raw.id && workoutSource.id === raw.id) {
      // Picking the chosen workout again returns to the profile choice; the
      // engine's workout event puts the strip and buttons back.
      Ride.setWorkout(null);
      return;
    }
    if (!Ride.setWorkout(raw)) return;
    workoutSource = raw;
    syncFree();
    syncWorkoutButtons();
    renderPreview(WORKOUTS.build(raw));
    render();
  }

  function workoutTargetText(w) {
    if (w.target === 'grade') return w.value.toFixed(1) + ' %';
    if (w.ramp) return Math.round(w.from) + '–' + Math.round(w.to) + ' W';
    return Math.round(w.value) + ' W';
  }

  function updateWorkout(s) {
    const w = s.workout;
    if (w) {
      previewBox.hidden = false;
      let text = w.stepName + ' · ' + workoutTargetText(w) + ' · '
        + SIM.formatDuration(Math.max(0, w.left) * 1000) + ' left';
      if (w.round && w.rounds > 1) text += ' · Round ' + w.round + ' of ' + w.rounds;
      if (w.target === 'watt' && w.offsetW) {
        text += ' · ' + (w.offsetW > 0 ? '+' : '') + Math.round(w.offsetW) + ' W';
      }
      const line = $('#profile-line');
      if (line.textContent !== text) line.textContent = text;
      setStripIndex(w.finished ? -1 : w.index);
    }
  }

  // Delegated: the list is swapped by htmx, so its buttons come and go.
  document.addEventListener('click', function (event) {
    const pick = event.target.closest ? event.target.closest('[data-action="pick-workout"]') : null;
    if (pick) pickWorkout(pick);
  });

  // A list swap replaces the buttons; keep the chosen workout's pressed
  // state and clear the file input only after a successful import. The
  // backup import swaps the list out of band, so that path lands on the
  // oob event, not on the request target.
  function reconcileWorkoutList() {
    const list = $('#workouts-list');
    if (!list) return;
    if (workoutFile && list.querySelector('.hint[role="status"]')) workoutFile.value = '';
    const chosenId = workoutSource && workoutSource.id ? workoutSource.id : '';
    if (!chosenId) {
      syncWorkoutButtons();
      return;
    }
    const chosen = $('#workouts-list [data-workout-id="' + chosenId + '"]');
    if (!chosen) {
      // The chosen workout was deleted from the library.
      if (Ride.getState().status === 'idle') Ride.setWorkout(null);
      return;
    }
    syncWorkoutButtons();
  }

  document.body.addEventListener('htmx:afterSwap', function (event) {
    const target = event.detail.target;
    if (target && target.id === 'workouts-list') reconcileWorkoutList();
  });

  document.body.addEventListener('htmx:oobAfterSwap', function (event) {
    const target = event.detail.target;
    if (target && target.id === 'workouts-list') reconcileWorkoutList();
  });

  // A 200 answer with an error notice is a rejected import, not a save.
  document.body.addEventListener('htmx:afterRequest', function (event) {
    const source = event.detail.requestConfig && event.detail.requestConfig.elt;
    if (!event.detail.successful || !source || (source.id !== 'workout-import' && source.id !== 'workout-upload')) return;
    const list = $('#workouts-list');
    const note = list && list.querySelector('.notice.is-danger');
    if (note) {
      toast(note.textContent.trim(), 'danger');
      return;
    }
    const ok = list && list.querySelector('.hint[role="status"]');
    if (ok) toast(ok.textContent.trim());
  });

  function setWorkoutIdle(editable) {
    $$('[data-action="pick-workout"]').forEach(function (button) { button.disabled = !editable; });
    $$('.workout-delete').forEach(function (button) { button.disabled = !editable; });
    $$('.workout-edit').forEach(function (button) { button.disabled = !editable; });
    const importButton = $('#workout-import');
    if (importButton) importButton.disabled = !editable;
    const file = $('#workout-file');
    if (file) file.disabled = !editable;
    const newButton = $('#workout-new');
    if (newButton) newButton.disabled = !editable;
  }

  // --- workout builder -----------------------------------------------------

  // The modal builds the same workout JSON the .zwo import stores, so the
  // library, the runner and the ride engine need no changes. The rows live
  // in the DOM; WORKOUTS.builder validates and resolves them for the
  // preview and the save, and the server validates once more.
  const workoutModal = $('#workout-modal');
  const builderName = $('#workout-builder-name');
  const builderBlocks = $('#workout-builder-blocks');
  const builderError = $('#workout-builder-error');
  const builderErrorText = $('#workout-builder-error-text');
  const builderSave = $('#workout-builder-save');
  const builderPreview = $('#workout-builder-preview');
  const builderStrip = $('#workout-builder-strip');
  const builderTotal = $('#workout-builder-total');
  const builderBlockTpl = $('#workout-builder-block-tpl');
  const builderStepTpl = $('#workout-builder-step-tpl');
  let builderOpener = null;
  let builderEditID = null;
  let builderKeepFTPW = 0;
  let builderErrorShown = false;

  function showBuilderError(message) {
    builderErrorText.textContent = message;
    builderError.hidden = false;
    builderErrorShown = true;
  }

  function hideBuilderError() {
    builderError.hidden = true;
    builderErrorText.textContent = '';
    builderErrorShown = false;
  }

  function builderStepRow(step) {
    const node = builderStepTpl.content.firstElementChild.cloneNode(true);
    if (step) {
      $('[data-field="name"]', node).value = step.name;
      $('[data-field="seconds"]', node).value = String(step.seconds);
      $('[data-field="target"]', node).value = step.target;
      $('[data-field="from"]', node).value = String(step.from);
      $('[data-field="ramp"]', node).setAttribute('aria-pressed', step.ramp ? 'true' : 'false');
      const to = $('[data-field="to"]', node);
      to.value = String(step.to);
      to.hidden = !step.ramp;
    }
    return node;
  }

  function addBuilderBlock(block) {
    const node = builderBlockTpl.content.firstElementChild.cloneNode(true);
    const steps = $('[data-steps]', node);
    const list = block && block.steps && block.steps.length ? block.steps : [null];
    list.forEach(function (step) { steps.appendChild(builderStepRow(step)); });
    if (block) $('[data-field="repeat"]', node).value = String(block.repeat || 1);
    builderBlocks.appendChild(node);
    renumberBuilder();
    return node;
  }

  // Block and step numbers follow the DOM order; the edge move buttons
  // disable so a row cannot move out of its list.
  function renumberBuilder() {
    const blocks = $$('[data-block]', builderBlocks);
    blocks.forEach(function (block, i) {
      $('[data-block-title]', block).textContent = 'Block ' + (i + 1);
      $('[data-action="workout-block-up"]', block).disabled = i === 0;
      $('[data-action="workout-block-down"]', block).disabled = i === blocks.length - 1;
      const steps = $$('[data-step]', block);
      steps.forEach(function (step, j) {
        $('[data-action="workout-step-up"]', step).disabled = j === 0;
        $('[data-action="workout-step-down"]', step).disabled = j === steps.length - 1;
      });
    });
  }

  function readBuilder() {
    const blocks = $$('[data-block]', builderBlocks).map(function (block) {
      return {
        repeat: Number($('[data-field="repeat"]', block).value),
        steps: $$('[data-step]', block).map(function (row) {
          const ramp = $('[data-field="ramp"]', row).getAttribute('aria-pressed') === 'true';
          return {
            name: $('[data-field="name"]', row).value,
            seconds: Number($('[data-field="seconds"]', row).value),
            target: $('[data-field="target"]', row).value,
            from: $('[data-field="from"]', row).value,
            to: ramp ? $('[data-field="to"]', row).value : '',
          };
        }),
      };
    });
    return { name: builderName.value, blocks: blocks };
  }

  function buildDraft() {
    const rows = readBuilder();
    return WORKOUTS.builder(rows.name, rows.blocks, { ftpW: ftpW, keepFTPW: builderKeepFTPW });
  }

  // The preview follows every edit; the error box only speaks after a save
  // attempt, so typing a name is not scolded mid-word.
  function updateBuilderPreview() {
    const res = buildDraft();
    if (res.error) {
      builderPreview.hidden = true;
      if (builderErrorShown) showBuilderError(res.error);
      return;
    }
    if (builderErrorShown) hideBuilderError();
    const profile = WORKOUTS.build(res.workout);
    builderPreview.hidden = !profile;
    if (!profile) return;
    buildStrip(profile, builderStrip);
    const steps = profile.segments.length;
    builderTotal.textContent = 'Workout · ' + SIM.formatDuration(profile.total * 1000)
      + ' · ' + steps + (steps === 1 ? ' step' : ' steps');
  }

  function openWorkoutBuilder(id) {
    if (Ride.getState().status !== 'idle' || !workoutModal.hidden) return;
    // One dialog at a time; while another owns the screen its trigger is
    // inert anyway.
    if (!summaryModal.hidden || !trainerModal.hidden || !modal.hidden || !helpModal.hidden) return;
    builderEditID = id || null;
    builderKeepFTPW = 0;
    builderName.value = '';
    builderBlocks.replaceChildren();
    hideBuilderError();
    let title = 'New workout';
    if (id) {
      const button = $('#workouts-list [data-action="pick-workout"][data-workout-id="' + id + '"]');
      let raw;
      try {
        raw = JSON.parse((button && button.dataset.workout) || 'null');
      } catch (err) {
        raw = null;
      }
      if (!raw) {
        toast('The workout data could not be read.', 'danger');
        return;
      }
      title = 'Edit workout';
      builderName.value = raw.name || '';
      builderKeepFTPW = Number(raw.ftpW) || 0;
      WORKOUTS.rows(raw).forEach(function (block) { addBuilderBlock(block); });
    }
    if (!builderBlocks.children.length) addBuilderBlock(null);
    $('#workout-modal-title').textContent = title;
    builderOpener = document.activeElement;
    setDevices(false, false);
    closeSuggestions();
    workoutModal.hidden = false;
    workoutModal.classList.add('is-active');
    pageShell.forEach(function (el) { el.inert = true; });
    updateBuilderPreview();
    builderName.focus();
  }

  function closeWorkoutBuilder() {
    if (workoutModal.hidden) return;
    workoutModal.hidden = true;
    workoutModal.classList.remove('is-active');
    pageShell.forEach(function (el) { el.inert = false; });
    // The opener may have been swapped away by the list refresh after a
    // save; walk to a stable control instead of dropping focus to <body>.
    const candidates = [builderOpener, $('#workout-new'), $('[data-action="open-settings"]')];
    let target = null;
    for (let i = 0; i < candidates.length; i++) {
      const el = candidates[i];
      if (el && el.isConnected && !el.disabled && !el.hidden && typeof el.focus === 'function') {
        target = el;
        break;
      }
    }
    builderOpener = null;
    if (target) target.focus();
  }

  function saveWorkoutBuilder() {
    // The click path cannot re-fire while the button is disabled, but the
    // Enter handler calls this directly; one save in flight at a time.
    if (builderSave.disabled) return;
    const res = buildDraft();
    if (res.error) {
      showBuilderError(res.error);
      return;
    }
    const workout = res.workout;
    if (builderEditID) workout.id = builderEditID;
    builderSave.disabled = true;
    fetch(builderEditID ? '/api/workouts/' + encodeURIComponent(builderEditID) : '/api/workouts', {
      method: builderEditID ? 'PUT' : 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(workout),
    }).then(function (resp) {
      return resp.json().catch(function () { return {}; }).then(function (body) {
        if (!resp.ok) throw new Error(body.error || 'The workout could not be saved.');
        return body;
      });
    }).then(function (saved) {
      closeWorkoutBuilder();
      toast('Saved as ' + (saved.name || workout.name) + '.');
      // The list fragment carries the new row and its pick button.
      window.htmx.ajax('GET', '/workouts', { target: '#workouts-list', swap: 'outerHTML' });
      // An edit of the chosen workout must not leave the engine riding the
      // old steps.
      if (workoutSource && saved.id && workoutSource.id === saved.id && Ride.getState().status === 'idle') {
        workoutSource = saved;
        Ride.setWorkout(saved);
        renderPreview(WORKOUTS.build(saved));
        syncWorkoutButtons();
      }
    }).catch(function (err) {
      showBuilderError(err && err.message ? err.message : 'The workout could not be saved.');
    }).finally(function () {
      builderSave.disabled = false;
    });
  }

  builderSave.addEventListener('click', saveWorkoutBuilder);
  workoutModal.addEventListener('keydown', trapTab);

  // Enter in the name box saves the workout, like the favourites name box.
  builderName.addEventListener('keydown', function (event) {
    if (event.key !== 'Enter' || event.isComposing) return;
    event.preventDefault();
    saveWorkoutBuilder();
  });

  // Typing and target changes repaint the preview.
  workoutModal.addEventListener('input', function () {
    updateBuilderPreview();
  });

  // Delegated: the library list is swapped by htmx, so its edit buttons
  // come and go, and the modal rows are clones that change often.
  document.addEventListener('click', function (event) {
    const trigger = event.target.closest ? event.target.closest('[data-action]') : null;
    if (!trigger) return;
    const action = trigger.dataset.action;
    if (action === 'new-workout') {
      openWorkoutBuilder(null);
      return;
    }
    if (action === 'edit-workout') {
      openWorkoutBuilder(trigger.dataset.workoutId);
      return;
    }
    if (action === 'close-workout-builder') {
      closeWorkoutBuilder();
      return;
    }
    if (action.indexOf('workout-') !== 0 || !workoutModal.contains(trigger)) return;
    const block = trigger.closest('[data-block]');
    const step = trigger.closest('[data-step]');
    switch (action) {
      case 'workout-add-block':
        addBuilderBlock(null);
        break;
      case 'workout-block-del':
        if (block) block.remove();
        break;
      case 'workout-block-up':
        if (block && block.previousElementSibling) {
          builderBlocks.insertBefore(block, block.previousElementSibling);
        }
        break;
      case 'workout-block-down':
        if (block && block.nextElementSibling) {
          builderBlocks.insertBefore(block.nextElementSibling, block);
        }
        break;
      case 'workout-step-add':
        if (block) $('[data-steps]', block).appendChild(builderStepRow(null));
        break;
      case 'workout-step-ramp':
        if (step) {
          const ramp = $('[data-field="ramp"]', step);
          const on = ramp.getAttribute('aria-pressed') !== 'true';
          ramp.setAttribute('aria-pressed', on ? 'true' : 'false');
          const to = $('[data-field="to"]', step);
          to.hidden = !on;
          if (on && !to.value) to.value = $('[data-field="from"]', step).value;
        }
        break;
      case 'workout-step-del':
        if (step) step.remove();
        break;
      case 'workout-step-up':
        if (step && step.previousElementSibling) {
          step.parentNode.insertBefore(step, step.previousElementSibling);
        }
        break;
      case 'workout-step-down':
        if (step && step.nextElementSibling) {
          step.parentNode.insertBefore(step.nextElementSibling, step);
        }
        break;
      default:
        return;
    }
    renumberBuilder();
    updateBuilderPreview();
  });

  // A time step that gives the axis about five labels.
  function timeStep(total) {
    const steps = [30, 60, 120, 300, 600, 900, 1800, 3600];
    for (let i = 0; i < steps.length; i++) {
      if (total / steps[i] <= 6) return steps[i];
    }
    return 3600;
  }

  // The preview strip takes the current programme: a profile (grade) or a
  // library workout (target). Either is drawn from the same segment list.
  // A target draws into another SVG (the workout builder) without touching
  // the ride cursor state.
  function buildStrip(profile, target) {
    const el = target || strip;
    const H = 120;
    const pad = 6;
    const total = profile.total > 0 ? profile.total : 1;
    const cap = profile.isWorkout ? 1 : (maxGrade > 0 ? maxGrade : 1);
    const frag = document.createDocumentFragment();
    const segs = [];
    profile.segments.forEach(function (seg, i) {
      const x = profile.starts[i] / total * 1000;
      const w = Math.max(seg.seconds / total * 1000, 1);
      const share = profile.isWorkout ? (seg.height != null ? seg.height : 0.5) : seg.grade / cap;
      const h = Math.max(3, Math.min(1, share) * (H - pad * 2));
      const rect = document.createElementNS('http://www.w3.org/2000/svg', 'rect');
      rect.setAttribute('x', x.toFixed(1));
      rect.setAttribute('y', (H - pad - h).toFixed(1));
      rect.setAttribute('width', Math.max(w - 0.5, 0.5).toFixed(1));
      rect.setAttribute('height', h.toFixed(1));
      rect.setAttribute('class', 'strip-seg' + (profile.isWorkout ? ' is-workout' : ''));
      frag.appendChild(rect);
      segs.push(rect);
    });
    // Minute guides through the blocks, so the widths read as time.
    const step = timeStep(total);
    for (let t = step; t < total; t += step) {
      const line = document.createElementNS('http://www.w3.org/2000/svg', 'line');
      const x = (t / total * 1000).toFixed(1);
      line.setAttribute('x1', x);
      line.setAttribute('x2', x);
      line.setAttribute('y1', '0');
      line.setAttribute('y2', String(H));
      line.setAttribute('class', 'strip-tick');
      frag.appendChild(line);
    }
    el.replaceChildren(frag);
    if (!target) {
      stripSegs = segs;
      stripIndex = -1;
    }
  }

  function buildAxis(profile) {
    const total = profile.total > 0 ? profile.total : 1;
    const step = timeStep(total);
    const frag = document.createDocumentFragment();
    const add = function (seconds) {
      const span = document.createElement('span');
      span.style.left = Math.min(100, seconds / total * 100).toFixed(2) + '%';
      if (seconds === 0) span.textContent = '0';
      else if (step < 60) span.textContent = SIM.formatDuration(seconds * 1000);
      else span.textContent = Math.round(seconds / 60) + ' min';
      frag.appendChild(span);
    };
    let last = 0;
    for (let t = 0; t <= total + 0.5; t += step) {
      add(t);
      last = t;
    }
    if (last < total - 0.5) add(total);
    axis.replaceChildren(frag);
  }

  function setStripIndex(index) {
    if (index === stripIndex) return;
    stripIndex = index;
    stripSegs.forEach(function (rect, i) {
      rect.classList.toggle('is-current', i === index);
    });
  }

  function renderPreview(profile) {
    previewBox.hidden = !profile;
    if (!profile) {
      stripSegs = [];
      strip.replaceChildren();
      axis.replaceChildren();
      return;
    }
    buildStrip(profile);
    buildAxis(profile);
    const steps = profile.segments.length;
    const noun = profile.isWorkout
      ? (steps === 1 ? 'step' : 'steps')
      : (steps === 1 ? 'segment' : 'segments');
    $('#profile-total').textContent = (profile.isWorkout ? 'Workout · ' : 'Total ')
      + SIM.formatDuration(profile.total * 1000) + ' · ' + steps + ' ' + noun;
  }

  function updateProfile(s) {
    const p = s.profile;
    const line = $('#profile-line');
    if (p) {
      previewBox.hidden = false;
      let text = p.label + ' · ' + p.grade.toFixed(1) + ' % · '
        + SIM.formatDuration(Math.max(0, p.left) * 1000) + ' left';
      if (p.round) text += ' · Round ' + p.round + ' of ' + p.rounds;
      if (line.textContent !== text) line.textContent = text;
      setStripIndex(p.finished ? -1 : p.index);
    } else if (s.workout) {
      updateWorkout(s);
    } else {
      if (line.textContent !== '–') line.textContent = '–';
      setStripIndex(-1);
    }
    // A workout must not change under the rider.
    const editable = s.status === 'idle';
    profileButtons.forEach(function (b) { b.disabled = !editable; });
    shapeButtons.forEach(function (b) { b.disabled = !editable; });
    knobInputs.forEach(function (el) { el.disabled = !editable; });
    setWorkoutIdle(editable);
  }

  profileButtons.forEach(function (button) {
    button.addEventListener('click', function () {
      if (free.preset === button.dataset.profile && !workoutSource) return;
      free.preset = button.dataset.profile;
      saveFree();
      pushProfile();
      syncFree();
    });
  });

  shapeButtons.forEach(function (button) {
    button.addEventListener('click', function () {
      free.values.intervals.shape = button.dataset.shape;
      saveFree();
      syncFree();
      pushProfile();
    });
  });

  knobInputs.forEach(function (input) {
    input.addEventListener('input', function () {
      free.values[input.dataset.preset][input.dataset.param] = Number(input.value);
      syncKnob(input);
      saveFree();
      pushProfile();
    });
  });

  // --- live metrics --------------------------------------------------------

  let ftpW = 0;

  function renderPowerZone(s) {
    const tile = $('#tile-power');
    const zoneEl = $('#power-zone');
    if (!tile || !zoneEl) return;
    const zone = ftpW > 0 && s.live.power != null ? SIM.powerZone(s.live.power, ftpW) : null;
    const stats = $$('.power-stat', tile);
    for (let i = 0; i < stats.length; i++) stats[i].hidden = !!zone;
    zoneEl.hidden = !zone;
    if (zone) {
      const text = 'Z' + zone.zone + ' ' + zone.name;
      if (zoneEl.textContent !== text) zoneEl.textContent = text;
      if (tile.dataset.zone !== String(zone.zone)) tile.dataset.zone = String(zone.zone);
    } else if (tile.dataset.zone) {
      delete tile.dataset.zone;
      if (zoneEl.textContent !== '') zoneEl.textContent = '';
    }
  }

  // The route profile is the default view on a route ride; free and ERG
  // rides open the live chart unless a route profile is not available at
  // all. The rider's Profile/Live choice lasts until the next ride starts.
  let chartView = null;

  function profileChartAvailable() {
    return !!$('#route-result .chart svg[data-length]');
  }

  function syncChartView(s) {
    const active = s.status !== 'idle';
    const hasProfile = profileChartAvailable();
    const view = !active ? 'profile'
      : !hasProfile ? 'live'
        : (chartView || (s.mode === 'route' ? 'profile' : 'live'));
    document.body.dataset.chart = view;

    const liveEl = $('#live-chart');
    const liveOn = active && view === 'live';
    if (liveEl) liveEl.hidden = !liveOn;

    const sw = $('[data-chart-switch]');
    if (sw) {
      sw.hidden = !(active && hasProfile);
      $$('[data-chart-mode]', sw).forEach(function (btn) {
        btn.setAttribute('aria-pressed', btn.dataset.chartMode === view ? 'true' : 'false');
      });
    }

    if (!LiveChart) return;
    if (liveOn) {
      LiveChart.render(Ride.getSamples(), {
        power: s.live.power,
        hr: s.live.hr,
        cadence: s.live.cadence,
        speed: s.live.speed,
        grade: s.targetGrade != null ? s.targetGrade : s.grade,
      }, {
        active: true,
        running: s.status === 'running',
        timerMs: s.timerMs,
        units: unitsMode,
        laps: Ride.getLaps(),
      });
    } else {
      LiveChart.setActive(false);
    }
  }

  document.addEventListener('click', function (event) {
    const btn = event.target && event.target.closest ? event.target.closest('[data-chart-mode]') : null;
    if (!btn) return;
    chartView = btn.dataset.chartMode;
    render();
  });

  function render() {
    const s = Ride.getState();
    const previousStatus = document.body.dataset.ride;
    if (previousStatus === 'idle' && s.status !== 'idle') chartView = null;
    const metrics = {
      power: int(s.live.power),
      avgPower: int(s.avgPower),
      maxPower: int(s.maxPower),
      heartRate: int(s.live.hr),
      avgHr: int(s.avgHr),
      maxHr: int(s.maxHr),
      cadence: int(s.live.cadence),
      avgCadence: int(s.avgCadence),
      maxCadence: int(s.maxCadence),
      speed: one(s.live.speed == null ? null : asTrainerSpeed(s.live.speed)),
      avgSpeed: one(s.avgSpeed == null ? null : asSpeed(s.avgSpeed)),
      distance: two(asDistance(s.dist)),
      routeLength: s.length ? one(asDistance(s.length)) : null,
      progress: s.length ? Math.round(SIM.clamp(s.dist / s.length, 0, 1) * 100) + ' %' : null,
      time: SIM.formatDuration(s.timerMs),
      eta: s.remaining > 0 && s.avgSpeed > 0.5 ? SIM.formatDuration(s.remaining / s.avgSpeed * 1000) : null,
      grade: signed(s.targetGrade),
      ele: s.ele == null ? null : int(asElevation(s.ele)),
      // A free or ERG ride has no distance left to its route.
      remaining: s.mode === 'route' && s.route ? one(asDistance(s.remaining)) : null,
      climbLeft: s.climbLeft == null ? null : int(asElevation(s.climbLeft)),
      ergTarget: s.ergTarget,
      resTarget: one(s.resistance),
      // Laps: the lap in progress and, once one is closed, the last one.
      lapCount: s.laps + 1,
      lapPower: int(s.lap.avgPower),
      lapHr: int(s.lap.avgHr),
      lapTime: SIM.formatDuration(s.lap.timerMs),
      lastLapPower: s.lastLap ? int(s.lastLap.avgPower) : null,
      lastLapHr: s.lastLap ? int(s.lastLap.avgHr) : null,
      lastLapTime: s.lastLap ? SIM.formatDuration(s.lastLap.timerMs) : null,
    };
    Object.keys(metrics).forEach(function (name) { setMetric(name, metrics[name]); });
    renderPowerZone(s);
    // At rest the desk shows the four sensor cells alone. While riding a tile
    // without a primary value gives its space to the others; it comes back as
    // soon as the state has something to show.
    const idle = s.status === 'idle';
    const visible = SIM.tileVisibility(metrics, tileNames);
    for (let i = 0; i < tileEls.length; i++) {
      const tile = tileEls[i];
      if (!idle && !Object.prototype.hasOwnProperty.call(visible, tile.metric)) continue;
      const hide = idle ? tile.route : !visible[tile.metric];
      if (tile.el.hidden !== hide) tile.el.hidden = hide;
    }

    if (Number(ergRange.value) !== s.ergTarget) {
      ergRange.value = s.ergTarget;
      paintRange(ergRange);
    }
    if (Number(resRange.value) !== s.resistance) {
      resRange.value = s.resistance;
      paintRange(resRange);
    }

    const onRoute = s.mode === 'route' && !!s.route;
    const riding = onRoute && s.status !== 'idle';
    if (onRoute) {
      // The map eases the distance and paints the chart cursor from the same
      // clock; a direct draw is only the fallback with no map view.
      if (!RouteMap.setPosition(s.dist, riding)) Chart.setCursor(s.dist, riding);
      Chart.setLaps(riding && LiveChart
        ? LiveChart.lapDistances(Ride.getSamples(), Ride.getLaps(), s.route.length)
        : []);
    } else {
      Chart.setCursor(s.dist, false);
      Chart.setLaps([]);
    }
    const rideChanged = document.body.dataset.ride !== s.status;
    document.body.dataset.ride = s.status;
    document.body.dataset.mode = s.mode;
    document.body.dataset.source = s.source;
    syncChartView(s);
    // The drawer belongs to the cockpit; leaving it restores the topbar to
    // the flow and must not leave the overlay flag behind.
    if (!rideInCockpit(s.status) && rideToolsOpen()) setRideTools(false, false);
    // The layout follows the ride state, so the map box changes size with
    // it. Leaflet only watches the window, so it is told here.
    if (rideChanged) {
      // A ride starts with the profile unobstructed; the log drawer is one
      // click away.
      if (rawDetails && s.status !== 'idle') rawDetails.open = false;
      RouteMap.refresh();
    }
    renderControls(s);
    renderSource(s);
    renderPower(s);
    renderCalibration();
    // Without a trainer there is nothing to report, but a reference ride has
    // to say where its numbers come from.
    if (!statusParts.trainer) {
      statusLine.textContent = s.mode === 'route' && s.source === 'reference'
        ? 'No trainer used: the ride is simulated.'
        : 'No trainer connected.';
    }
    updateProfile(s);
    updateSuggestAvailability(s);
    // A ride owns the map: candidate loops give way when one starts.
    if (s.status !== 'idle') {
      const box = $('#suggestions');
      if (box && box.children.length) dismissSuggestions();
    }
    syncSummary(s);
    if (!trainerModal.hidden) renderTrainerPanel();
  }

  // Live values only change while a ride runs or a sensor streams. With no
  // ride and no device the event handlers already repaint on every state
  // change, so a four-times-a-second pass would only re-query the DOM.
  function liveValues() {
    if (Ride.getState().status !== 'idle') return true;
    const d = BLE.devices;
    return BLE.capabilities().connected
      || (d.hr && d.hr.state === 'on')
      || (d.csc && d.csc.state === 'on')
      || (d.power && d.power.state === 'on');
  }
  setInterval(function () {
    if (liveValues()) render();
  }, REFRESH_MS);

  // --- screen wake lock ----------------------------------------------------

  let wakeLock = null;

  async function updateWakeLock(running) {
    if (running && 'wakeLock' in navigator && !wakeLock) {
      try {
        wakeLock = await navigator.wakeLock.request('screen');
        wakeLock.addEventListener('release', function () {
          wakeLock = null;
        });
      } catch (err) {
        // Not allowed, for example in battery saver mode.
      }
    } else if (!running && wakeLock) {
      try {
        await wakeLock.release();
      } catch (err) {
        // Already released.
      }
      wakeLock = null;
    }
  }

  document.addEventListener('visibilitychange', function () {
    if (document.visibilityState === 'visible') updateWakeLock(Ride.getState().status === 'running');
  });

  // --- ride events ---------------------------------------------------------

  Ride.on('change', function () {
    updateWakeLock(Ride.getState().status === 'running');
    render();
  });
  Ride.on('mode', renderMode);
  Ride.on('source', render);
  Ride.on('target', render);
  Ride.on('route', render);
  Ride.on('profile', render);
  Ride.on('cue', function (kind) {
    if (SoundCues) SoundCues.play(kind);
  });
  // The engine drops a workout on its own when Free mode is left; the
  // library buttons, the strip and the stored profile follow it.
  Ride.on('workout', function (w) {
    if (!w && workoutSource) {
      workoutSource = null;
      pushProfile();
      return;
    }
    render();
  });
  Ride.on('autosave-error', function () {
    toast('This browser cannot store the unfinished ride. Reloading now would lose it.', 'danger');
  });
  Ride.on('saved', function (data) {
    // The saved card in the Rides panel already confirms the save.
    window.htmx.ajax('GET', '/rides/' + encodeURIComponent(data.id) + '/card', { target: '#ride-result', swap: 'innerHTML' });
    window.htmx.ajax('GET', '/partials/rides', { target: '#rides-list', swap: 'outerHTML' });
  });

  // --- saved ride filter ---------------------------------------------------

  const applyRideFilter = RideFilter && typeof RideFilter.createAdapter === 'function'
    ? RideFilter.createAdapter(RideFilter, document, window).apply
    : function () {};

  // --- chart and map hover -------------------------------------------------

  // The two views share one hovered distance: the pointer over either one
  // puts the circle on both. Neither side notifies the other back, so this
  // cannot loop.
  RouteMap.onHover(function (dist) {
    if (dist == null) Chart.hideHover();
    else Chart.showHover(dist);
  });
  Chart.onHover(function (dist) {
    RouteMap.setHover(dist);
  });
  // The rider marker and the chart cursor share the eased ride distance.
  RouteMap.onRiderMove(function (dist, visible) {
    Chart.setCursor(dist, visible);
  });

  // --- routes --------------------------------------------------------------

  // The submit button is disabled while a route is being planned. Doing that
  // with hx-disabled-elt on the form would make the address fields inside it
  // inherit the attribute, and a disabled field loses the cursor.
  const routeForm = $('#route-form');
  const planButton = $('button[type=submit]', routeForm);
  const fromRouteForm = function (event) {
    return event.detail.requestConfig && event.detail.requestConfig.elt === routeForm;
  };
  routeForm.addEventListener('htmx:beforeRequest', function (event) {
    if (fromRouteForm(event)) planButton.disabled = true;
  });
  routeForm.addEventListener('htmx:afterRequest', function (event) {
    if (fromRouteForm(event)) planButton.disabled = false;
  });

  // --- loop suggestions ----------------------------------------------------

  const plannerTabs = $$('#planner .planner-tabs [role="tab"]');

  // Plan and Suggest are separate panes of one form: From is shared, the
  // rest belongs to a tab.
  function setPlannerTab(mode) {
    plannerTabs.forEach(function (tab) {
      const selected = tab.dataset.planner === mode;
      tab.setAttribute('aria-selected', selected ? 'true' : 'false');
      tab.tabIndex = selected ? 0 : -1;
    });
    const plan = mode !== 'suggest';
    // The CSS lays the Plan pane out inside the form's own grid.
    routeForm.dataset.planner = plan ? 'plan' : 'suggest';
    $('#pane-plan').hidden = !plan;
    $('#pane-suggest').hidden = plan;
    const to = $('#to-label');
    if (to) to.required = plan;
    if (plan) {
      // A suggestion request started in the other tab must not paint its
      // cards over the planner after the switch.
      if (suggestPending) {
        suggestPending = false;
        if (suggestButton) window.htmx.trigger(suggestButton, 'htmx:abort');
        updateSuggestAvailability(Ride.getState());
      }
      dismissSuggestions();
    }
    // Plan and Suggest have different heights, so the route panel and its
    // map change with the tab.
    refreshMapSoon();
  }

  plannerTabs.forEach(function (tab, index, tabs) {
    tab.addEventListener('click', function () {
      setPlannerTab(tab.dataset.planner);
    });
    tab.addEventListener('keydown', function (event) {
      if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return;
      event.preventDefault();
      const next = tabs[(index + (event.key === 'ArrowRight' ? 1 : tabs.length - 1)) % tabs.length];
      next.focus();
      setPlannerTab(next.dataset.planner);
    });
  });

  const suggestButton = $('#suggest-button');
  const suggestLengthInput = $('#suggest-length');
  const suggestLengthValue = $('#suggest-length-value');
  const suggestLengthButtons = $$('[data-suggest-step]');
  const suggestLevelInput = $('#suggest-intensity');
  const suggestLevelButtons = $$('[data-suggest-level]');
  let suggestPending = false;
  let suggestLengthBusy = false;

  // Repaint the length stepper from the hidden input: snap the value into
  // the range, show it, and disable a button at its bound or while busy.
  function paintSuggestLength() {
    const value = LoopLength.clamp(suggestLengthInput.value);
    suggestLengthInput.value = String(value);
    if (suggestLengthValue) suggestLengthValue.textContent = LoopLength.label(value, unitsMode);
    suggestLengthButtons.forEach(function (button) {
      const dir = Number(button.dataset.suggestStep);
      button.disabled = suggestLengthBusy || LoopLength.step(value, dir) === value;
    });
  }

  function rideBusy(s) {
    return s.status === 'running' || s.status === 'paused'
      || s.status === 'finished' || s.status === 'saving';
  }

  // A ride must not have its route swapped underneath it. The same rule
  // covers planning another route, loading a saved one and clearing it:
  // below 1024px those stay visible while the ride runs.
  function updateSuggestAvailability(s) {
    const busy = rideBusy(s) || suggestPending;
    if (suggestButton) suggestButton.disabled = busy;
    suggestLengthBusy = busy;
    paintSuggestLength();
    suggestLevelButtons.forEach(function (button) { button.disabled = busy; });
    $$('#suggestions .suggestion-pick').forEach(function (button) { button.disabled = busy; });
    $$('#route-form button[type="submit"]').forEach(function (button) { button.disabled = busy; });
    $$('.route-load').forEach(function (button) { button.disabled = busy; });
    $$('.route-reverse').forEach(function (button) { button.disabled = busy; });
    $$('.route-import-submit').forEach(function (button) { button.disabled = busy; });
    $$('[data-action="clear-route"]').forEach(function (button) { button.disabled = busy; });
  }

  function syncSegPicker(buttons, attr, value) {
    buttons.forEach(function (button) {
      button.setAttribute('aria-pressed', button.dataset[attr] === value ? 'true' : 'false');
    });
  }

  suggestLengthButtons.forEach(function (button) {
    button.addEventListener('click', function () {
      const dir = Number(button.dataset.suggestStep);
      suggestLengthInput.value = String(LoopLength.step(suggestLengthInput.value, dir));
      paintSuggestLength();
    });
  });
  if (suggestLengthInput) paintSuggestLength();
  suggestLevelButtons.forEach(function (button) {
    button.addEventListener('click', function () {
      suggestLevelInput.value = button.dataset.suggestLevel;
      syncSegPicker(suggestLevelButtons, 'suggestLevel', suggestLevelInput.value);
    });
  });

  if (suggestButton) {
    suggestButton.addEventListener('htmx:beforeRequest', function () {
      suggestPending = true;
      updateSuggestAvailability(Ride.getState());
    });
    suggestButton.addEventListener('htmx:afterRequest', function () {
      suggestPending = false;
      updateSuggestAvailability(Ride.getState());
    });
  }

  // Put the active route back on the map and drop the candidate cards.
  function dismissSuggestions() {
    const box = $('#suggestions');
    if (box) box.replaceChildren();
    RouteMap.setRoute(activeProfile || null);
  }

  function parseCardRoute(card) {
    try {
      return JSON.parse(card.dataset.route);
    } catch (err) {
      toast('The route data could not be read.', 'danger');
      return null;
    }
  }

  // Candidate cards carry their full route JSON, so the map can draw all
  // of them and the time estimate can be computed here.
  function onSuggestionsSwapped(container) {
    const cards = $$('.suggestion-card', container);
    if (!cards.length) {
      // An error replaced the candidates: go back to the active route.
      RouteMap.setRoute(activeProfile || null);
      return;
    }
    const profiles = [];
    cards.forEach(function (card) {
      const profile = parseCardRoute(card);
      if (!profile) return;
      profiles.push(profile);
      const est = $('[data-route-estimate]', card);
      if (est) {
        const seconds = SIM.estimateTime(profile, estimate.powerW, estimate.massKg, estimate.crr, estimate.cw);
        est.textContent = seconds == null ? '–' : SIM.formatDuration(seconds * 1000);
      }
    });
    if (profiles.length) RouteMap.setRoutes(profiles);
  }

  const positionButton = $('[data-action="use-position"]');
  if (positionButton) {
    positionButton.addEventListener('click', function () {
      if (!navigator.geolocation) {
        toast('This browser has no location service.', 'danger');
        return;
      }
      positionButton.disabled = true;
      navigator.geolocation.getCurrentPosition(function (pos) {
        positionButton.disabled = false;
        $('#from-label').value = 'Current position';
        $('#from-lat').value = pos.coords.latitude.toFixed(6);
        $('#from-lon').value = pos.coords.longitude.toFixed(6);
        $('#from-suggest').replaceChildren();
        setSuggestExpanded('from', false);
        setStarPressed('from', false);
        toast('Start point set to your current position.');
      }, function (err) {
        positionButton.disabled = false;
        toast(err && err.message ? 'Location unavailable: ' + err.message : 'Location unavailable.', 'danger');
      }, { timeout: 15000, maximumAge: 60000 });
    });
  }

  function onRouteSwapped(container) {
    // A picked suggestion becomes the active route; the candidate list has
    // done its job. Planning a normal route clears it the same way.
    const pickBox = $('#suggestions');
    if (pickBox) pickBox.replaceChildren();
    suggestPending = false;
    const card = $('.route-card', container);
    if (!card) {
      activeProfile = null;
      Ride.setRoute(null);
      Chart.detach();
      RouteMap.setRoute(null);
      try {
        localStorage.removeItem(ACTIVE_ROUTE_KEY);
      } catch (err) {
        // Storage unavailable.
      }
      return;
    }
    const profile = parseCardRoute(card);
    if (!profile) return;
    activeProfile = profile;
    Ride.setRoute(profile);
    Chart.attach(card, profile);
    updateEstimate();
    RouteMap.setRoute(profile);
    // A route picked from the saved-routes sheet gets out of its own way.
    // Below 1024 the sheet is inline and its summary sits far down the
    // page, so focusing it would scroll the header out of view.
    closeSheet($('#routes-sheet'), deskMQ.matches);
    try {
      localStorage.setItem(ACTIVE_ROUTE_KEY, profile.id);
    } catch (err) {
      // Storage unavailable.
    }
  }

  // A request that resolves while a ride is running must not replace the
  // route under it: the engine keeps the route it started with, so the
  // profile and the map would show a different one. The check runs before
  // the swap, so nothing in the page changes.
  document.body.addEventListener('htmx:beforeSwap', function (event) {
    const target = event.detail.target;
    if (!target || target.id !== 'route-result') return;
    const s = Ride.getState();
    if (!rideBusy(s)) return;
    const doc = new DOMParser().parseFromString(event.detail.serverResponse || '', 'text/html');
    const card = doc.querySelector('.route-card');
    const id = card ? card.dataset.routeId : null;
    // The ride's own route is fine, and so is a clear of the empty route
    // placeholder. A paused ride whose route is still loading accepts the
    // card it was restored for.
    const own = id && (id === (s.route && s.route.id) || (!s.route && id === s.resumeRouteId));
    if (own || (!card && !s.route)) return;
    event.detail.shouldSwap = false;
    toast('The route cannot change during a ride.', 'danger');
    // The saved routes list may have changed with the request that lost.
    window.htmx.ajax('GET', '/partials/routes', { target: '#routes-list', swap: 'outerHTML' });
  });

  document.body.addEventListener('htmx:afterSwap', function (event) {
    const target = event.detail.target;
    const renameInput = target && target.querySelector
      ? target.querySelector('.rename-input') : null;
    if (renameInput) {
      renameInput.focus();
      if (renameInput.select) renameInput.select();
    }
    if (target.id === 'route-result') onRouteSwapped(target);
    if (target.id === 'suggestions') onSuggestionsSwapped(target);
    if (target.id && target.id.slice(-8) === '-suggest') {
      setSuggestExpanded(target.id.slice(0, -8), target.children.length > 0);
    }
    if (target.id === 'backup-report') {
      localTime();
      // A successful restore swaps the routes and rides lists out of band
      // and may replace the settings; pick the new boot values up here.
      // A rejected archive leaves the data alone, so nothing to apply.
      if ($('.notice.is-success', target)) {
        const boot = $('#boot');
        if (boot && boot.dataset.boot) {
          applyBoot(boot);
          updateEstimate();
          render();
        }
        const file = $('#backup-file');
        if (file) file.value = '';
      }
    }
    if (target.id === 'rides-list' || target.id === 'ride-result') localTime();
    if (target.id === 'ride-result') {
      updateSheetCounts();
      // A saved ride answers from inside the Rides sheet, so open it.
      if ($('.ride-saved', target)) openSheet($('#rides'), deskMQ.matches);
    }
    if (target.id === 'settings-body') {
      // The server rejected the form: put the cursor on the first problem.
      const invalid = $('[aria-invalid="true"]', target);
      if (invalid) invalid.focus();
    }
    updateSheetCounts();
  });

  document.body.addEventListener('htmx:responseError', function (event) {
    const path = event.detail.pathInfo ? event.detail.pathInfo.requestPath : '';
    if (path.indexOf('/favourites') === 0) {
      // The list did not load: do not leave the star claiming it is open.
      closeSuggestions();
      return;
    }
    if (event.detail.xhr.status === 404 && path.indexOf('/routes/') === 0) {
      try {
        localStorage.removeItem(ACTIVE_ROUTE_KEY);
      } catch (err) {
        // Storage unavailable.
      }
      // A restored ride whose route was deleted cannot resume. Keep the
      // banner reachable so its Discard button can still clear the autosave.
      const s = Ride.getState();
      if (s.status === 'paused' && !s.route) {
        toast('The route of this ride no longer exists. Discard the unfinished ride to start over.', 'danger');
        showResumeBanner(Ride.loadAutosave() || {});
      }
      return;
    }
    toast('The request failed (HTTP ' + event.detail.xhr.status + ').', 'danger');
  });

  document.body.addEventListener('htmx:sendError', function () {
    toast('The server is unreachable.', 'danger');
  });

  // --- inline row rename ---------------------------------------------------

  function startRowRename(button) {
    const row = button.closest('[data-row]');
    if (!row || row.dataset.editing === 'on') return;
    const kind = row.dataset.kind;
    const id = row.dataset.id;
    const name = row.dataset.name || '';
    row._renameOriginal = row.innerHTML;
    row._renameDone = false;
    row.dataset.editing = 'on';
    const form = document.createElement('form');
    form.className = 'rename-form';
    form.setAttribute('hx-patch', (kind === 'route' ? '/routes/' : '/rides/') + encodeURIComponent(id));
    form.setAttribute('hx-target', 'closest li');
    form.setAttribute('hx-swap', 'outerHTML');
    const input = document.createElement('input');
    input.className = 'input is-small rename-input';
    input.name = 'name';
    input.value = name;
    input.maxLength = 100;
    input.setAttribute('aria-label', kind === 'route' ? 'Route name' : 'Ride name');
    const save = document.createElement('button');
    save.type = 'submit';
    save.className = 'button is-small';
    save.textContent = 'Save';
    const cancel = document.createElement('button');
    cancel.type = 'button';
    cancel.className = 'button is-small';
    cancel.dataset.action = 'rename-cancel';
    cancel.textContent = 'Cancel';
    form.append(input, save, cancel);
    row.replaceChildren(form);
    if (window.htmx) window.htmx.process(form);
    input.focus();
    input.select();
  }

  function cancelRowRename(row) {
    if (!row) return;
    row._renameDone = true;
    if (row._renameOriginal) {
      row.innerHTML = row._renameOriginal;
      row._renameOriginal = null;
      delete row.dataset.editing;
      applyRideFilter();
      const pencil = row.querySelector('[data-action="rename-row"]');
      if (pencil) pencil.focus();
      return;
    }
    // A row that came back from a server validation error has no captured
    // markup; reload the list it belongs to.
    const kind = row.dataset.kind;
    window.htmx.ajax('GET', kind === 'route' ? '/partials/routes' : '/partials/rides', {
      target: kind === 'route' ? '#routes-list' : '#rides-list',
      swap: 'outerHTML',
    });
  }

  document.addEventListener('submit', function (event) {
    const form = event.target.closest ? event.target.closest('.rename-form') : null;
    if (!form) return;
    const row = form.closest('[data-row]');
    if (row) row._renameDone = true;
  });

  document.addEventListener('focusout', function (event) {
    const input = event.target;
    if (!input || !input.matches || !input.matches('.rename-input')) return;
    const form = input.closest('.rename-form');
    const row = form && form.closest('[data-row]');
    if (!form || !row) return;
    setTimeout(function () {
      if (!form.isConnected || row._renameDone) return;
      if (input.value.trim() === (row.dataset.name || '')) {
        cancelRowRename(row);
        return;
      }
      row._renameDone = true;
      if (typeof form.requestSubmit === 'function') form.requestSubmit();
    }, 0);
  });

  document.addEventListener('keydown', function (event) {
    if (event.key !== 'Escape') return;
    const input = event.target;
    if (!input || !input.matches || !input.matches('.rename-input')) return;
    const row = input.closest('[data-row]');
    if (!row) return;
    event.preventDefault();
    event.stopPropagation();
    cancelRowRename(row);
  });

  document.addEventListener('click', function (event) {
    const strava = event.target.closest('[data-action="strava-upload"]');
    if (strava) {
      const win = window.open(STRAVA_UPLOAD_URL, '_blank');
      if (win) win.opener = null;
      else toast('Strava upload page was blocked. The FIT file is downloading; open strava.com/upload/select.', 'danger');
      return;
    }
    const star = event.target.closest('[data-action="toggle-favourites"]');
    if (star) {
      toggleFavourites(star.dataset.field);
      return;
    }
    const rename = event.target.closest('[data-action="rename-row"]');
    if (rename) {
      startRowRename(rename);
      return;
    }
    const renameCancel = event.target.closest('[data-action="rename-cancel"]');
    if (renameCancel) {
      cancelRowRename(renameCancel.closest('[data-row]'));
      return;
    }
    const clear = event.target.closest('[data-action="clear-route"]');
    if (clear) {
      window.htmx.ajax('GET', '/partials/route-empty', { target: '#route-result', swap: 'innerHTML' });
      return;
    }
    const dismiss = event.target.closest('[data-action="dismiss-suggestions"]');
    if (dismiss) {
      dismissSuggestions();
      return;
    }
    const pick = event.target.closest('[data-pick]');
    if (pick) {
      const field = pick.dataset.field;
      $('#' + field + '-label').value = pick.dataset.label;
      $('#' + field + '-lat').value = pick.dataset.lat;
      $('#' + field + '-lon').value = pick.dataset.lon;
      if (pick.closest('[data-fav]')) {
        // A favourite fills the field and closes every open list.
        closeSuggestions();
        setStarPressed(field, true);
      } else {
        $('#' + field + '-suggest').replaceChildren();
        setSuggestExpanded(field, false);
        setStarPressed(field, false);
      }
      $('#' + field + '-label').focus();
      return;
    }
    // The lists of a field stay open while that field has the cursor; a
    // click into another field closes them.
    const place = event.target.closest('[data-place]');
    if (place) {
      closeSuggestions(place.dataset.place);
      return;
    }
    if (!event.target.closest('.suggest')) closeSuggestions();
  });

  // Hovering a candidate card brings its loop forward on the shared map.
  document.addEventListener('pointerover', function (event) {
    const card = event.target.closest('.suggestion-card');
    if (card) RouteMap.highlightRoute(card.dataset.suggestId);
  });
  document.addEventListener('pointerout', function (event) {
    const card = event.target.closest('.suggestion-card');
    if (!card) return;
    if (event.relatedTarget && card.contains(event.relatedTarget)) return;
    RouteMap.highlightRoute(null);
  });

  // Typing after picking a suggestion invalidates the stored coordinates.
  document.addEventListener('input', function (event) {
    const el = event.target;
    if (!el.matches || !el.matches('[data-place]')) return;
    const field = el.dataset.place;
    $('#' + field + '-lat').value = '';
    $('#' + field + '-lon').value = '';
    // The text is no longer the favourite, and the geocode list takes the slot.
    $('#' + field + '-fav').replaceChildren();
    setSuggestExpanded(field, false);
    setStarPressed(field, false);
    setStarExpanded(field, false);
  });

  // Enter in the name box of the favourites list saves the place. Left to
  // the browser, Enter in an input of the route form would plan a route.
  document.addEventListener('keydown', function (event) {
    if (event.key !== 'Enter' || event.isComposing) return;
    const input = event.target.closest ? event.target.closest('[data-fav-name]') : null;
    if (!input) return;
    event.preventDefault();
    const save = $('#fav-save-' + input.dataset.field);
    if (save) save.click();
  });

  // The server reports a stored favourite through the HX-Trigger header.
  document.body.addEventListener('fav-saved', function (event) {
    const detail = event.detail || {};
    setStarPressed(detail.field, true);
    if (detail.existed) return;
    toast('Favourite saved as ' + detail.name + '.');
  });

  // Empty every suggestion list. The lists of keepField stay open.
  function closeSuggestions(keepField) {
    $$('.suggest').forEach(function (el) {
      if (keepField && (el.id === keepField + '-suggest' || el.id === keepField + '-fav')) return;
      el.replaceChildren();
      if (el.id.slice(-8) === '-suggest') setSuggestExpanded(el.id.slice(0, -8), false);
    });
    $$('[data-action="toggle-favourites"]').forEach(function (button) {
      if (keepField && button.dataset.field === keepField) return;
      button.setAttribute('aria-expanded', 'false');
    });
  }

  function starFor(field) {
    return $('[data-action="toggle-favourites"][data-field="' + field + '"]');
  }

  // The star is filled while the field holds a saved favourite.
  function setStarPressed(field, pressed) {
    const star = starFor(field);
    if (star) star.setAttribute('aria-pressed', pressed ? 'true' : 'false');
  }

  function setStarExpanded(field, expanded) {
    const star = starFor(field);
    if (star) star.setAttribute('aria-expanded', expanded ? 'true' : 'false');
  }

  // The suggestion input is the combobox; its list is the popup.
  function setSuggestExpanded(field, expanded) {
    const input = $('#' + field + '-label');
    if (input) input.setAttribute('aria-expanded', expanded ? 'true' : 'false');
  }

  // The star opens the favourites of one field under it, and closes them
  // when they are already open.
  function toggleFavourites(field) {
    const box = $('#' + field + '-fav');
    if (!box) return;
    if (box.firstElementChild) {
      box.replaceChildren();
      setStarExpanded(field, false);
      return;
    }
    closeSuggestions();
    setStarExpanded(field, true);
    window.htmx.ajax('GET', '/favourites?field=' + field, { target: '#' + field + '-fav', swap: 'innerHTML' });
  }

  // --- settings ------------------------------------------------------------

  const modal = $('#settings-modal');
  let modalOpener = null;

  // What the route time estimate assumes. The ride engine keeps its own
  // copy of the settings it needs.
  let estimate = { powerW: 150, massKg: 85, crr: 0.004, cw: 0.374 };
  let activeProfile = null;

  function applyBoot(el) {
    if (!el) return;
    try {
      const b = JSON.parse(el.dataset.boot);
      Ride.setSettings(b);
      unitsMode = Units ? Units.mode(b.units) : 'metric';
      Chart.setUnits(unitsMode);
      RouteMap.setUnits(unitsMode);
      paintUnitLabels();
      paintSuggestLength();
      estimate = {
        // The engine sanitises the power; the card estimate uses the same value.
        powerW: Ride.getState().estPowerW,
        massKg: Number(b.riderKg) + Number(b.bikeKg),
        crr: Number(b.crr),
        cw: Number(b.cw),
      };
      ftpW = Number(b.ftpW) > 0 ? Number(b.ftpW) : 0;
      // The profile grade sliders cannot go steeper than the rider's limit.
      // A saved 0 % cap is a valid setting, so only a missing or unusable
      // value falls back to the default.
      maxGrade = Number(b.maxGrade);
      if (!Number.isFinite(maxGrade)) maxGrade = 10;
      gradeInputs.forEach(function (el) { el.max = String(maxGrade); });
      syncFree();
      // A selected workout replaces the profile; saving Settings must not
      // drop it.
      if (!workoutSource) pushProfile();
    } catch (err) {
      // Defaults stay in place.
    }
  }

  // The Start and Resume paths pass the click's user activation; a settings
  // save that turns cues on mid-ride needs the same gesture to open the
  // audio context now instead of at the next resume.
  function unlockSound() {
    if (SoundCues && Ride.getState().soundCues) SoundCues.unlock();
  }

  function updateEstimate() {
    const card = activeProfile && $('.route-card');
    if (!card) return;
    const seconds = SIM.estimateTime(activeProfile, estimate.powerW, estimate.massKg, estimate.crr, estimate.cw);
    $('[data-route-estimate]', card).textContent = seconds == null ? '–' : SIM.formatDuration(seconds * 1000);
    $('[data-route-power]', card).textContent = Math.round(estimate.powerW);
  }

  $('[data-action="map-zoom-in"]').addEventListener('click', function () {
    RouteMap.zoom(1);
  });
  $('[data-action="map-zoom-out"]').addEventListener('click', function () {
    RouteMap.zoom(-1);
  });
  $('[data-action="map-route"]').addEventListener('click', function () {
    RouteMap.showRoute();
  });
  $('[data-action="map-recenter"]').addEventListener('click', function () {
    RouteMap.recenter();
  });

  function openSettings() {
    // The ride summary owns the screen while it is open.
    if (summaryModal && !summaryModal.hidden) return;
    if (!workoutModal.hidden) return;
    // The dialog covers the popover; leaving the popover open behind it would
    // add a layer to close after Settings.
    setDevices(false, false);
    modalOpener = document.activeElement;
    modal.hidden = false;
    modal.classList.add('is-active');
    // Tab is trapped by script; inert also keeps a screen reader's virtual
    // cursor inside the dialog.
    pageShell.forEach(function (el) { el.inert = true; });
    window.htmx.ajax('GET', '/settings', { target: '#settings-body', swap: 'innerHTML' }).then(function () {
      const first = $('#settings-body input');
      if (first) first.focus();
    });
  }

  function closeSettings() {
    if (modal.hidden) return;
    modal.hidden = true;
    modal.classList.remove('is-active');
    pageShell.forEach(function (el) { el.inert = false; });
    if (modalOpener && modalOpener.focus) modalOpener.focus();
  }

  // Delegated: the form inside the dialog is replaced by htmx, so its
  // buttons only exist after the swap.
  document.addEventListener('click', function (event) {
    if (event.target.closest('[data-action="open-settings"]')) {
      openSettings();
      return;
    }
    if (event.target.closest('[data-action="close-settings"]')) closeSettings();
  });

  document.body.addEventListener('htmx:afterRequest', function (event) {
    // After a swap, detail.elt is the target; requestConfig.elt made the request.
    const source = event.detail.requestConfig && event.detail.requestConfig.elt;
    if (!event.detail.successful || !source || source.id !== 'settings-form') return;
    // A validation error also answers 200, with field errors and no success
    // notice; only a response that carries the notice is a real save.
    const body = $('#settings-body');
    const notice = body && body.querySelector('.notice.is-success');
    if (!notice) return;
    const boot = $('#boot');
    if (!boot) return;
    const warning = $('#settings-warning');
    if (warning) warning.remove();
    applyBoot(boot);
    unlockSound();
    // The route card, saved lists and chart axes carry server-rendered
    // units; a changed unit system is picked up by reloading the page.
    if (unitsMode !== document.body.dataset.units) {
      window.location.reload();
      return;
    }
    updateEstimate();
    render();
    toast('Settings saved.');
  });

  // Resetting a corrupt settings file answers with the defaults and the OOB
  // #boot, but no form submit follows, so the reset button gets its own
  // handler that applies the fresh boot values to the ride engine.
  document.body.addEventListener('htmx:afterRequest', function (event) {
    const source = event.detail.requestConfig && event.detail.requestConfig.elt;
    if (!event.detail.successful || !source || source.id !== 'settings-reset') return;
    const body = $('#settings-body');
    const notice = body && body.querySelector('.notice.is-success');
    if (!notice) return;
    const boot = $('#boot');
    if (!boot || !boot.dataset.boot) return;
    const warning = $('#settings-warning');
    if (warning) warning.remove();
    applyBoot(boot);
    unlockSound();
    if (unitsMode !== document.body.dataset.units) {
      window.location.reload();
      return;
    }
    updateEstimate();
    render();
  });

  document.addEventListener('keydown', function (event) {
    if (event.key !== 'Escape') return;
    // The ride summary is the topmost dialog and decides for itself whether
    // Escape may close it.
    if (summaryModal && !summaryModal.hidden) {
      event.preventDefault();
      dismissSummary();
      return;
    }
    if (!trainerModal.hidden) {
      event.preventDefault();
      closeTrainerDetails();
      return;
    }
    if (!helpModal.hidden) {
      event.preventDefault();
      closeShortcuts();
      return;
    }
    if (!workoutModal.hidden) {
      event.preventDefault();
      closeWorkoutBuilder();
      return;
    }
    // A place list or dialog sits above a desk sheet; close that first.
    const settingsWasOpen = !modal.hidden;
    closeSuggestions();
    closeSettings();
    if (settingsWasOpen) return;
    // The devices popover sits above the desk sheet and the ride drawer.
    if (devicesOpen()) {
      event.preventDefault();
      setDevices(false, true);
      return;
    }
    // Then the ride's header drawer, so one Escape closes one layer.
    if (rideToolsOpen()) {
      event.preventDefault();
      setRideTools(false, true);
      return;
    }
    // A desk sheet covers the workspace; Escape returns to the tray.
    const openDeskSheet = document.body.dataset.ride === 'idle'
      ? sheets.filter(function (el) { return el.open; })[0] : null;
    if (openDeskSheet) {
      event.preventDefault();
      closeSheet(openDeskSheet, true);
      return;
    }
    // An open log drawer covers part of the profile, so Escape closes it.
    if (rawDetails && rawDetails.open && document.body.dataset.ride !== 'idle') {
      rawDetails.open = false;
      renderLog();
    }
  });

  // Keep Tab inside a dialog while it is open.
  function trapTab(event) {
    if (event.key !== 'Tab') return;
    const container = event.currentTarget;
    const focusable = $$('button, input, select, a[href]', container).filter(function (el) {
      // checkVisibility also finds links in an open popover, which have no offsetParent.
      return !el.disabled && (el.checkVisibility ? el.checkVisibility({ visibilityProperty: true }) : el.offsetParent !== null);
    });
    if (focusable.length === 0) return;
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  }

  modal.addEventListener('keydown', trapTab);

  // --- spin down calibration ------------------------------------------------

  const CALIBRATION_KEY = 'niemandsland.calibration.v1';
  const CALIBRATION_TIMEOUT_MS = 180000;
  let calibration = null; // { phase: 'starting' | 'running', intervention: bool, timer }
  let calibrationResult = null; // { outcome, detail, at }

  function calibrationTrainerName() {
    const d = BLE.devices && BLE.devices.trainer;
    return d && d.device && d.device.name ? d.device.name : '';
  }

  function loadCalibrationRecords() {
    try {
      const raw = localStorage.getItem(CALIBRATION_KEY);
      const parsed = raw ? JSON.parse(raw) : null;
      if (parsed && parsed.v === 1 && parsed.byTrainer) return parsed;
    } catch (err) {
      // Storage unavailable or corrupt: keep no record.
    }
    return { v: 1, byTrainer: {} };
  }

  function saveCalibrationRecord(outcome, detail) {
    const name = calibrationTrainerName();
    if (!name) return;
    const records = loadCalibrationRecords();
    records.byTrainer[name] = { at: Date.now(), result: outcome, detail: detail || '' };
    try {
      localStorage.setItem(CALIBRATION_KEY, JSON.stringify(records));
    } catch (err) {
      // Storage unavailable; the result is still shown until reload.
    }
  }

  function calibrationBlockReason(s, cap) {
    if (s.status !== 'idle') return 'Finish the ride before calibrating.';
    if (!cap.connected) return 'Connect a trainer first.';
    if (!cap.controlPoint) return 'This trainer cannot be controlled.';
    if (!BLE.control.hasControl()) return 'The trainer has not granted control.';
    if (!cap.spinDown) return 'This trainer does not advertise spin down calibration.';
    return '';
  }

  function neutraliseAfterCalibration() {
    const cap = BLE.capabilities();
    if (!cap.connected || !cap.controlPoint) return;
    if (cap.simulation) {
      BLE.control.setSimulation(0, 0, estimate.crr, estimate.cw).catch(function () {});
    } else if (cap.resistance) {
      BLE.control.setResistance(0).catch(function () {});
    }
  }

  function finishCalibration(outcome, detail) {
    if (!calibration) return;
    clearTimeout(calibration.timer);
    calibration = null;
    if (outcome === 'success' || outcome === 'failure') saveCalibrationRecord(outcome, detail);
    calibrationResult = { outcome: outcome, detail: detail || '', at: Date.now() };
    neutraliseAfterCalibration();
    renderCalibration();
    if (outcome === 'success') toast('Calibration complete.');
    else if (outcome === 'failure') toast('Calibration failed: ' + detail, 'danger');
  }

  function cancelCalibration(reason, tellTrainer) {
    if (!calibration) return;
    clearTimeout(calibration.timer);
    calibration = null;
    // A lost link cannot take the cancel command.
    if (tellTrainer) BLE.control.spinDown('cancel').catch(function () {});
    calibrationResult = { outcome: 'cancelled', detail: reason || '', at: Date.now() };
    renderCalibration();
    toast('Calibration cancelled' + (reason ? ': ' + reason : '.'));
  }

  function startCalibration() {
    if (calibration) return;
    const cap = BLE.capabilities();
    const reason = calibrationBlockReason(Ride.getState(), cap);
    if (reason) {
      renderCalibration();
      return;
    }
    calibrationResult = null;
    calibration = { phase: 'starting', intervention: false, timer: null };
    calibration.timer = setTimeout(function () {
      if (!calibration) return;
      BLE.control.spinDown('cancel').catch(function () {});
      finishCalibration('failure', 'Timed out.');
    }, CALIBRATION_TIMEOUT_MS);
    renderCalibration();
    BLE.control.spinDown('start').then(function () {
      if (!calibration) return;
      calibration.phase = 'running';
      renderCalibration();
    }, function (err) {
      if (!calibration) return;
      finishCalibration('failure', err && err.message ? err.message : String(err));
    });
  }

  function renderCalibration() {
    const startButton = $('#calibration-start');
    if (!startButton) return;
    const cancelButton = $('#calibration-cancel');
    const statusEl = $('#calibration-status');
    const lastEl = $('#calibration-last');
    const reason = calibrationBlockReason(Ride.getState(), BLE.capabilities());
    startButton.hidden = !!calibration;
    cancelButton.hidden = !calibration;
    startButton.disabled = !!reason;
    if (calibration) {
      let text = calibration.phase === 'starting' ? 'Starting spin down…' : 'Spin down in progress.';
      if (calibration.phase === 'running' && calibration.intervention) {
        text = 'Rider action needed: pedal up, then stop pedalling and let the flywheel coast.';
      }
      if (statusEl.textContent !== text) statusEl.textContent = text;
    } else if (calibrationResult) {
      statusEl.textContent = calibrationResult.outcome === 'success'
        ? 'Calibration succeeded.'
        : calibrationResult.outcome === 'failure'
          ? 'Calibration failed: ' + calibrationResult.detail
          : 'Calibration cancelled' + (calibrationResult.detail ? ': ' + calibrationResult.detail : '.');
    } else {
      statusEl.textContent = reason;
    }
    const name = calibrationTrainerName();
    const record = name ? loadCalibrationRecords().byTrainer[name] : null;
    let last = '';
    if (record) {
      const when = new Date(record.at);
      const date = isNaN(when.getTime())
        ? ''
        : when.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
      last = 'Last: ' + record.result + (date ? ' · ' + date : '');
    }
    if (lastEl && lastEl.textContent !== last) lastEl.textContent = last;
  }

  const calibrationStart = $('#calibration-start');
  if (calibrationStart) calibrationStart.addEventListener('click', startCalibration);
  const calibrationCancel = $('#calibration-cancel');
  if (calibrationCancel) {
    calibrationCancel.addEventListener('click', function () {
      cancelCalibration('Cancelled by rider.', true);
    });
  }

  BLE.on('status', function (status) {
    if (!calibration || !status || status.op !== 0x14 || !status.param) return;
    const state = status.param.spinDownState;
    if (state === 'requested') {
      calibration.phase = 'running';
      renderCalibration();
      return;
    }
    if (state === 'intervention required') {
      calibration.phase = 'running';
      calibration.intervention = true;
      renderCalibration();
      return;
    }
    if (state === 'success') finishCalibration('success', 'Spin down complete.');
    else if (state === 'error') finishCalibration('failure', 'The trainer reported a spin down error.');
  });

  BLE.on('device', function (e) {
    if (e.kind === 'trainer' && e.state !== 'on' && calibration) {
      cancelCalibration('Trainer disconnected.', false);
    }
  });

  BLE.on('control', function (e) {
    if (!e.hasControl && calibration) cancelCalibration('Control lost.', false);
  });

  // --- ride summary ---------------------------------------------------------

  // A finished ride waits here: save it, discard it, or go back to it after a
  // manual finish. The dialog follows the engine's status, so a missed event
  // cannot leave it stuck open.
  const summaryModal = $('#ride-summary-modal');
  const summaryCard = $('.modal-card', summaryModal);
  const summaryActions = $('#ride-summary-actions');
  const summaryTitle = $('#ride-summary-title');
  const summaryName = $('#ride-summary-name');
  const summaryError = $('#ride-summary-error');
  const summaryErrorText = $('#ride-summary-error-text');
  const summarySave = $('#ride-summary-save');
  const summaryKeep = $('#ride-summary-keep');
  const summaryDiscard = $('#ride-summary-discard');
  // Everything behind the dialog, made inert while it is open.
  const pageShell = $$('body > *:not(.sprite):not(#boot):not(#toasts):not(.modal)');
  const DISCARD_ARMED = 'Really discard? This cannot be undone';
  // A fast double click must not arm and discard in one go.
  const DISCARD_ARM_MS = 400;
  let summaryOpener = null;
  let discardArmedAt = 0;

  function setSummaryValue(name, value) {
    const el = $('[data-summary="' + name + '"]', summaryModal);
    if (el) el.textContent = value == null || value === '' ? '–' : String(value);
  }

  function setSummaryRow(id, visible) {
    const row = $('#' + id, summaryModal);
    if (row) row.hidden = !visible;
  }

  function setDiscardArmed(armed) {
    $('span', summaryDiscard).textContent = armed ? DISCARD_ARMED : 'Discard';
    discardArmedAt = armed ? Date.now() : 0;
  }

  function resetSummary() {
    setDiscardArmed(false);
    summaryError.hidden = true;
    summaryErrorText.textContent = '';
  }

  function openSummary(s) {
    const sum = s.summary;
    if (!sum) return;
    closeSettings();
    closeShortcuts();
    summaryOpener = document.activeElement;
    summaryTitle.textContent = sum.reason === 'route' ? 'Route complete'
      : sum.reason === 'profile' || sum.reason === 'workout' ? 'Workout complete' : 'Ride finished';
    summaryName.textContent = sum.name;
    setSummaryValue('time', SIM.formatDuration(sum.timerMs));
    setSummaryValue('distance', two(asDistance(sum.dist)));
    setSummaryValue('ascent', sum.ascent == null ? null : int(asElevation(sum.ascent)));
    setSummaryValue('laps', sum.laps || 0);
    setSummaryValue('avgSpeed', one(sum.avgSpeed == null ? null : asSpeed(sum.avgSpeed)));
    setSummaryValue('avgPower', int(sum.avgPower));
    setSummaryValue('maxPower', int(sum.maxPower));
    setSummaryValue('avgHr', int(sum.avgHr));
    setSummaryValue('avgCadence', int(sum.avgCadence));
    // A ride without a track has no climb to report; without lap marks it
    // has no laps to show either.
    setSummaryRow('ride-summary-ascent', sum.hasElevation);
    setSummaryRow('ride-summary-laps', !!sum.laps);
    summaryKeep.hidden = sum.reason !== 'manual';
    summaryActions.classList.toggle('is-single', summaryKeep.hidden);
    resetSummary();
    summaryModal.hidden = false;
    summaryModal.classList.add('is-active');
    pageShell.forEach(function (el) { el.inert = true; });
    // Not Save: a held Enter from Finish would save without intent.
    summaryCard.focus();
  }

  function closeSummary() {
    if (summaryModal.hidden) return;
    summaryModal.hidden = true;
    summaryModal.classList.remove('is-active');
    pageShell.forEach(function (el) { el.inert = false; });
    // Finish is disabled after the ride ends, and Start may be unavailable
    // too; walk to a stable control instead of dropping focus to <body>.
    const candidates = [summaryOpener, $('#btn-start'), $('[data-action="open-settings"]'), $('.brand')];
    let target = null;
    for (let i = 0; i < candidates.length; i++) {
      const el = candidates[i];
      if (el && el.isConnected && !el.disabled && !el.hidden) {
        target = el;
        break;
      }
    }
    summaryOpener = null;
    if (target) target.focus();
  }

  function syncSummary(s) {
    const want = s.status === 'finished' || s.status === 'saving';
    if (want && summaryModal.hidden) openSummary(s);
    else if (!want && !summaryModal.hidden) closeSummary();
    if (summaryModal.hidden) return;
    const saving = s.status === 'saving';
    summarySave.disabled = saving;
    summaryKeep.disabled = saving;
    summaryDiscard.disabled = saving;
    $('span', summarySave).textContent = saving ? 'Saving…' : 'Save';
  }

  // Escape and the backdrop go back to the paused ride, which only a manual
  // finish allows; otherwise the focus stays in the dialog.
  function dismissSummary() {
    if (!Ride.keepRiding()) summaryCard.focus();
  }

  summarySave.addEventListener('click', function () {
    setDiscardArmed(false);
    summaryCard.focus();
    Ride.save();
  });
  summaryKeep.addEventListener('click', function () {
    Ride.keepRiding();
  });
  summaryDiscard.addEventListener('click', function () {
    if (Ride.getState().status !== 'finished') return;
    if (!discardArmedAt) {
      setDiscardArmed(true);
      return;
    }
    if (Date.now() - discardArmedAt < DISCARD_ARM_MS) return;
    Ride.discard();
  });
  $('[data-action="ride-summary-dismiss"]', summaryModal).addEventListener('click', dismissSummary);
  summaryModal.addEventListener('keydown', trapTab);

  Ride.on('finished', resetSummary);
  Ride.on('save-error', function (message) {
    summaryError.hidden = false;
    summaryErrorText.textContent = 'The ride could not be saved: ' + message;
  });
  $('#ride-summary-download').addEventListener('click', function () {
    // The server could not take the ride, so give the rider the exact payload
    // save() would have posted. Nothing is lost with the tab.
    const s = Ride.getState();
    const id = s.summary && s.summary.id ? s.summary.id : 'ride';
    const blob = new Blob([Ride.saveJSON()], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = 'niemandsland-' + id + '.json';
    document.body.appendChild(link);
    link.click();
    link.remove();
    setTimeout(function () { URL.revokeObjectURL(url); }, 1000);
    toast('Ride data downloaded. It is the payload the server would have stored.');
  });
  Ride.on('discarded', function () {
    toast('Ride discarded.');
  });

  // --- trainer details dialog ----------------------------------------------

  // Everything shown here is already on the client: the GATT reads from the
  // connect step, the FTMS feature and range characteristics, the control
  // state and the spin-down result in localStorage. Both BLE stacks (the
  // browser one and the server mirror) fill the same fields, so this dialog
  // has no server route and no mode switch.
  const trainerModal = $('#trainer-modal');
  const trainerCard = $('.modal-card', trainerModal);
  const trainerEmpty = $('#trainer-empty');
  const trainerFacts = $('#trainer-facts');
  let trainerOpener = null;

  function setTrainerFact(name, text) {
    const row = $('[data-trainer-row="' + name + '"]', trainerFacts);
    if (!row) return;
    row.hidden = !text;
    if (text) $('dd', row).textContent = text;
  }

  function featureList(features, group) {
    const flags = features && features[group];
    if (!flags) return '';
    return Object.keys(flags).filter(function (k) { return flags[k]; }).join(', ');
  }

  function trimmedNum(v) {
    return String(Math.round(v * 100) / 100);
  }

  function rangeText(range, unit) {
    if (!range || !Number.isFinite(range.min) || !Number.isFinite(range.max)) return '';
    const suffix = unit ? ' ' + unit : '';
    let text = trimmedNum(range.min) + ' – ' + trimmedNum(range.max) + suffix;
    if (Number.isFinite(range.inc) && range.inc > 0) text += ' · step ' + trimmedNum(range.inc) + suffix;
    return text;
  }

  function trainerStateText(d) {
    switch (d.state) {
      case 'on':
        return 'connected';
      case 'connecting':
        return d.detail || 'connecting…';
      case 'sleeping':
        return d.detail || 'asleep — press a button to wake';
      case 'error':
        return d.error || d.detail || 'connection problem';
      default:
        return 'not connected';
    }
  }

  function trainerSpinDownText(name) {
    if (!name) return '';
    const record = loadCalibrationRecords().byTrainer[name];
    if (!record || !record.at) return '';
    const when = new Date(record.at);
    const date = isNaN(when.getTime())
      ? ''
      : when.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
    let text = record.result === 'success' ? 'passed' : record.result === 'failure' ? 'failed' : record.result;
    if (record.detail) text += ' · ' + record.detail;
    if (date) text += ' · ' + date;
    return text;
  }

  function renderTrainerPanel() {
    const d = BLE.devices && BLE.devices.trainer;
    if (!d) return;
    if (d.state !== 'on') {
      trainerFacts.hidden = true;
      trainerEmpty.hidden = false;
      const detail = d.state === 'error'
        ? (d.error || d.detail || '')
        : d.state === 'connecting' ? (d.detail || '') : '';
      trainerEmpty.textContent = 'No trainer connected.' + (detail ? ' ' + detail : '');
      return;
    }
    const info = d.info || {};
    const ranges = d.ranges || {};
    const features = d.features || null;
    const s = Ride.getState();
    const name = d.device && d.device.name ? d.device.name : '';
    trainerEmpty.hidden = true;
    trainerFacts.hidden = false;
    setTrainerFact('connection', trainerStateText(d));
    setTrainerFact('device', name);
    setTrainerFact('manufacturer', info.manufacturer || '');
    setTrainerFact('model', info.model || '');
    setTrainerFact('firmware', info.firmware || '');
    setTrainerFact('battery', typeof info.battery === 'number' ? info.battery + ' %' : '');
    setTrainerFact('targets', featureList(features, 'target'));
    setTrainerFact('machine', featureList(features, 'machine'));
    setTrainerFact('power', rangeText(ranges.power, 'W'));
    setTrainerFact('inclination', rangeText(ranges.inclination, '%'));
    setTrainerFact('resistance', rangeText(ranges.resistance, ''));
    const speed = ranges.speed;
    if (speed && Number.isFinite(speed.min) && Number.isFinite(speed.max)) {
      setTrainerFact('speed', rangeText({
        min: asTrainerSpeed(speed.min),
        max: asTrainerSpeed(speed.max),
        inc: Number.isFinite(speed.inc) ? asTrainerSpeed(speed.inc) : NaN,
      }, unitLabel('speed')));
    } else {
      setTrainerFact('speed', '');
    }
    let control = statusParts.control || (BLE.control.hasControl() ? 'control held' : 'no control');
    if (s.controlError) control += ' · ' + s.controlError;
    setTrainerFact('control', control);
    setTrainerFact('spindown', trainerSpinDownText(name));
  }

  function openTrainerDetails() {
    if (summaryModal && !summaryModal.hidden) return;
    if (!workoutModal.hidden) return;
    // The popover closes under the dialog; focus returns to the Devices
    // button, which stays visible, not to a row inside the hidden panel.
    trainerOpener = devicesMenu.contains(document.activeElement) ? devicesToggle : document.activeElement;
    setDevices(false, false);
    closeSuggestions();
    renderTrainerPanel();
    trainerModal.hidden = false;
    trainerModal.classList.add('is-active');
    pageShell.forEach(function (el) { el.inert = true; });
    trainerCard.focus();
  }

  function closeTrainerDetails() {
    if (trainerModal.hidden) return;
    trainerModal.hidden = true;
    trainerModal.classList.remove('is-active');
    pageShell.forEach(function (el) { el.inert = false; });
    if (trainerOpener && trainerOpener.focus) trainerOpener.focus();
  }

  trainerModal.addEventListener('keydown', trapTab);

  document.addEventListener('click', function (event) {
    if (event.target.closest('[data-action="trainer-details"]')) {
      openTrainerDetails();
      return;
    }
    if (event.target.closest('[data-action="close-trainer"]')) closeTrainerDetails();
  });

  // --- shortcut help dialog ------------------------------------------------

  // The dialog lists the keys of the shortcut handler below. The list lives
  // in the template as plain text; the e2e compares it with SHORTCUT_KEYS.
  const helpModal = $('#shortcuts-modal');
  const helpCard = $('.modal-card', helpModal);
  let helpOpener = null;

  function openShortcuts() {
    if (!helpModal.hidden) return;
    // One dialog at a time: the summary, the trainer details, Settings and
    // the workout builder own the screen first; while they are open the
    // trigger is inert anyway.
    if (!summaryModal.hidden || !trainerModal.hidden || !modal.hidden || !workoutModal.hidden) return;
    helpOpener = document.activeElement;
    setDevices(false, false);
    if (rideToolsOpen()) setRideTools(false, false);
    closeSuggestions();
    helpModal.hidden = false;
    helpModal.classList.add('is-active');
    pageShell.forEach(function (el) { el.inert = true; });
    helpCard.focus();
  }

  function closeShortcuts() {
    if (helpModal.hidden) return;
    helpModal.hidden = true;
    helpModal.classList.remove('is-active');
    pageShell.forEach(function (el) { el.inert = false; });
    // Walk to a focusable control: the opener may have been disabled or
    // hidden while the dialog was open.
    const candidates = [helpOpener, $('#shortcuts-help')];
    let target = null;
    for (let i = 0; i < candidates.length; i++) {
      const el = candidates[i];
      if (el && el.isConnected && !el.disabled && !el.hidden && typeof el.focus === 'function') {
        target = el;
        break;
      }
    }
    helpOpener = null;
    if (target) target.focus();
  }

  helpModal.addEventListener('keydown', trapTab);

  document.addEventListener('click', function (event) {
    if (event.target.closest('[data-action="open-shortcuts"]')) {
      openShortcuts();
      return;
    }
    if (event.target.closest('[data-action="close-shortcuts"]')) closeShortcuts();
  });

  // --- keyboard shortcuts and fullscreen -----------------------------------

  // Keys drive the cockpit from across the room. They never fire while the
  // rider is typing, while a dialog or the tools drawer covers the ride, or
  // outside a live ride; Escape keeps its own layer-closing handler.
  function shortcutsLiveRide() {
    const s = Ride.getState();
    return s.status === 'running' || s.status === 'paused';
  }

  function modalLayerOpen() {
    if (!modal.hidden) return true;
    if (!trainerModal.hidden) return true;
    if (!helpModal.hidden) return true;
    if (!workoutModal.hidden) return true;
    return !!(summaryModal && !summaryModal.hidden);
  }

  function typingTarget(el) {
    if (!el || !el.tagName) return false;
    const tag = el.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
    return !!el.isContentEditable;
  }

  function togglePauseByKey() {
    try {
      if (Ride.getState().status === 'paused') {
        // A keydown is a user gesture too, so a restored ride resumed from
        // the keyboard still gets its audio context.
        unlockSound();
        Ride.resume();
      } else {
        Ride.pause();
      }
    } catch (err) {
      toast(err.message || String(err), 'danger');
    }
    render();
  }

  function interactiveTarget(el) {
    if (!el || typeof el.closest !== 'function') return false;
    return !!el.closest('button, a[href], summary, [role="tab"]');
  }

  function toggleFullscreen() {
    const active = document.fullscreenElement || document.webkitFullscreenElement;
    const root = document.documentElement;
    const request = root.requestFullscreen || root.webkitRequestFullscreen;
    const exit = document.exitFullscreen || document.webkitExitFullscreen;
    try {
      if (active) {
        if (typeof exit === 'function') {
          const p = exit.call(document);
          if (p && typeof p.catch === 'function') p.catch(function () {});
        }
      } else if (typeof request === 'function') {
        const p = request.call(root);
        if (p && typeof p.catch === 'function') p.catch(function () {});
      }
    } catch (err) {
      // Fullscreen can be refused by the browser; the ride goes on.
    }
  }

  // Every key the handler acts on: the label names the row in the shortcut
  // dialog (#shortcut-list), the test tells whether a key event is that key.
  // The e2e reads this table and compares it with the dialog.
  const SHORTCUT_KEYS = [
    ['Space', function (k) { return k === ' ' || k === 'Spacebar'; }],
    ['ArrowUp', function (k) { return k === 'ArrowUp'; }],
    ['ArrowDown', function (k) { return k === 'ArrowDown'; }],
    ['F', function (k) { return k === 'f' || k === 'F'; }],
    ['L', function (k) { return k === 'l' || k === 'L'; }],
    ['E', function (k) { return k === 'e' || k === 'E'; }],
    ['?', function (k) { return k === '?'; }],
    ['H', function (k) { return k === 'h' || k === 'H'; }],
  ];

  document.addEventListener('keydown', function (event) {
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    // A question mark needs Shift on every layout, and the dialog names the
    // help key H; no other shortcut takes a modifier at all.
    if (event.shiftKey && event.key !== '?' && event.key !== 'H') return;
    if (event.repeat || event.isComposing) return;
    const key = event.key;
    let name = null;
    for (let i = 0; i < SHORTCUT_KEYS.length; i++) {
      if (SHORTCUT_KEYS[i][1](key)) {
        name = SHORTCUT_KEYS[i][0];
        break;
      }
    }
    if (!name) return;
    if (!shortcutsLiveRide()) return;
    // An open dialog or the devices drawer owns the keyboard; the help
    // dialog closes with its own Escape handler.
    if (modalLayerOpen() || rideToolsOpen()) return;
    if (typingTarget(event.target) || typingTarget(document.activeElement)) return;
    if (name === 'Space') {
      // Space belongs to a focused control (Finish, Pause, a tab or a link);
      // let its native activation run instead of hijacking it as pause.
      if (interactiveTarget(event.target) || interactiveTarget(document.activeElement)) return;
      event.preventDefault();
      togglePauseByKey();
      return;
    }
    if (name === 'ArrowUp' || name === 'ArrowDown') {
      event.preventDefault();
      nudgePower(name === 'ArrowUp' ? 10 : -10);
      return;
    }
    if (name === 'F') {
      event.preventDefault();
      toggleFullscreen();
      return;
    }
    if (name === 'L') {
      event.preventDefault();
      takeLap();
      return;
    }
    if (name === 'E') {
      event.preventDefault();
      // The summary dialog asks whether to save; nothing is saved here.
      Ride.finish('manual');
      render();
      return;
    }
    if (name === '?' || name === 'H') {
      event.preventDefault();
      openShortcuts();
    }
  });

  // --- unfinished ride -----------------------------------------------------

  const resumeBanner = $('#resume-banner');

  function showResumeBanner(saved) {
    const dist = asDistance(Number(saved.dist)).toFixed(1) + ' ' + unitLabel('distance');
    const minutes = Math.round(Number(saved.timerMs) / 60000);
    const text = $('#resume-text');
    const finished = saved.status === 'finished' || saved.status === 'saving';
    text.textContent = (finished
      ? 'A finished ride is waiting to be saved in this browser: '
      : 'An unfinished ride is saved in this browser: ')
      + dist + ' in ' + minutes + ' min'
      + (saved.routeName ? ' on ' + saved.routeName : '')
      + (saved.source === 'reference' ? ' at reference power' : '') + '.';
    resumeBanner.hidden = false;
    // The banner takes a row above the desk; the route panel below shrinks.
    refreshMapSoon();
  }

  $('#resume-ride').addEventListener('click', function () {
    const saved = Ride.loadAutosave();
    if (!saved || !Ride.restore(saved)) {
      toast('The saved ride could not be restored.', 'danger');
      return;
    }
    resumeBanner.hidden = true;
    refreshMapSoon();
    bannerDiscardAt = 0;
    const discardLabel = $('span', $('#discard-ride'));
    if (discardLabel) discardLabel.textContent = 'Discard';
    if (saved.routeId) {
      window.htmx.ajax('GET', '/routes/' + encodeURIComponent(saved.routeId), { target: '#route-result', swap: 'innerHTML' });
    }
    if (saved.workout && saved.mode === 'free') {
      // The restored ride continues a library workout; rebuild its strip.
      workoutSource = saved.workout;
      syncFree();
      renderPreview(WORKOUTS.build(saved.workout));
      syncWorkoutButtons();
    }
    if (saved.status === 'finished' || saved.status === 'saving') {
      toast('Finished ride restored. Save or discard it.');
    } else {
      toast(saved.source === 'reference'
        ? 'Ride restored in the paused state. Press Resume to continue.'
        : 'Ride restored in the paused state. Check your trainer, then resume.');
    }
  });

  // The banner's discard is the only copy of a ride, so it arms first like
  // the summary dialog's.
  let bannerDiscardAt = 0;
  $('#discard-ride').addEventListener('click', function () {
    const button = this;
    const label = $('span', button);
    if (!bannerDiscardAt) {
      bannerDiscardAt = Date.now();
      if (label) label.textContent = 'Really discard?';
      return;
    }
    if (Date.now() - bannerDiscardAt < DISCARD_ARM_MS) return;
    bannerDiscardAt = 0;
    if (label) label.textContent = 'Discard';
    Ride.discardAutosave();
    resumeBanner.hidden = true;
    refreshMapSoon();
  });

  // --- theme ----------------------------------------------------------------

  // The server renders the saved theme, so the page never flashes the wrong
  // colours. The button switches it and stores the choice in a cookie for
  // the next page load.
  const themeButton = $('[data-action="toggle-theme"]');

  function applyTheme(theme) {
    document.documentElement.setAttribute('data-theme', theme);
    const scheme = document.querySelector('meta[name="color-scheme"]');
    if (scheme) scheme.setAttribute('content', theme);
    const color = document.querySelector('meta[name="theme-color"]');
    if (color) color.setAttribute('content', theme === 'light' ? '#f1f4f8' : '#0b0d10');
    document.cookie = 'nl_theme=' + theme + '; path=/; max-age=31536000; samesite=lax';
    // The map swaps to the tile set of the new theme.
    RouteMap.setTheme(theme);
    if (themeButton) {
      const next = theme === 'light' ? 'dark' : 'light';
      themeButton.setAttribute('aria-label', 'Switch to ' + next + ' mode');
      themeButton.setAttribute('title', 'Switch to ' + next + ' mode');
      const label = $('.topbar-label', themeButton);
      if (label) label.textContent = next === 'dark' ? 'Dark' : 'Light';
    }
  }

  if (themeButton) {
    themeButton.addEventListener('click', function () {
      const current = document.documentElement.getAttribute('data-theme');
      applyTheme(current === 'light' ? 'dark' : 'light');
    });
  }

  // --- start-up ------------------------------------------------------------

  // --- desk sheets ---------------------------------------------------------

  // Saved routes, rides and Bluetooth are collapsed rows in one tray. On a
  // wide screen one opens at a time as a sheet over the workspace; below
  // 1024 the two lists open inline, as before.
  const deskMQ = window.matchMedia('(min-width: 1024px)');
  const sheets = $$('[data-sheet]');

  function sheetSummary(el) {
    return el ? $('summary', el) : null;
  }

  function closeSheet(el, focus) {
    if (!el || !el.open) return;
    el.open = false;
    if (focus) {
      const summary = sheetSummary(el);
      if (summary) summary.focus();
    }
  }

  function closeSheets(except, focus) {
    sheets.forEach(function (el) {
      if (el !== except) closeSheet(el, focus && !except);
    });
  }

  function openSheet(el, focus) {
    if (!el) return;
    if (deskMQ.matches) closeSheets(el, false);
    el.open = true;
    if (focus) {
      const summary = sheetSummary(el);
      if (summary) summary.focus();
    }
  }

  function syncSheets() {
    if (deskMQ.matches) {
      closeSheets(null, false);
      return;
    }
    openSheet($('#routes-sheet'), false);
    openSheet($('#rides'), false);
  }

  sheets.forEach(function (el) {
    el.addEventListener('toggle', function () {
      if (el.open && deskMQ.matches) closeSheets(el, false);
    });
  });
  if (deskMQ.addEventListener) deskMQ.addEventListener('change', syncSheets);

  function updateSheetCounts() {
    const routes = $('[data-sheet-count="routes"]');
    const rides = $('[data-sheet-count="rides"]');
    if (routes) routes.textContent = String($$('#routes-list .route-item').length);
    if (rides) rides.textContent = String($$('#rides-list .ride-item').length);
  }

  document.body.addEventListener('htmx:afterSettle', function () {
    updateSheetCounts();
  });

  // The map box changes height when the planner swaps panes or a notice
  // appears; Leaflet measures only on invalidateSize.
  function refreshMapSoon() {
    requestAnimationFrame(function () { RouteMap.refresh(); });
  }

  function localTime() {
    $$('time[datetime]').forEach(function (el) {
      const d = new Date(el.dateTime);
      if (!isNaN(d.getTime())) el.textContent = d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
    });
  }

  function boot() {
    window.htmx.config.allowEval = false;

    applyBoot($('#boot'));

    if (!BLE.supported()) {
      $('#ble-warning').hidden = false;
      $$('.device button').forEach(function (button) {
        button.disabled = true;
      });
    } else if (typeof navigator.bluetooth.getAvailability === 'function') {
      // The API exists but no adapter may be usable (powered off, bluetoothd
      // stopped, sandboxed browser). This only informs the notice: the Connect
      // buttons stay enabled because availability can change after boot.
      navigator.bluetooth.getAvailability().then(function (available) {
        if (available) return;
        $('#ble-warning-unsupported').hidden = true;
        $('#ble-warning-unavailable').hidden = false;
        $('#ble-warning').hidden = false;
      }).catch(function () {
        // Availability unknown: leave the notice hidden.
      });
    }

    renderMode(Ride.getState().mode);
    localTime();
    render();
    syncSheets();
    updateSheetCounts();

    const saved = Ride.loadAutosave();
    if (saved) showResumeBanner(saved);

    let active;
    try {
      active = localStorage.getItem(ACTIVE_ROUTE_KEY);
    } catch (err) {
      active = null;
    }
    // A demo instance has nothing in storage yet; give it the sample route.
    const bootEl = $('#boot');
    if (!active && bootEl && bootEl.dataset.demoRoute) active = bootEl.dataset.demoRoute;
    if (active) {
      window.htmx.ajax('GET', '/routes/' + encodeURIComponent(active), { target: '#route-result', swap: 'innerHTML' });
    }

    // Register the service worker for offline shell caching. The server stays
    // required for BLE and ride recording; the SW only caches the static
    // shell and serves an offline page when the server is unreachable.
    // Skip registration when a worker already controls the page — the
    // browser deduplicates but the call is wasted on every navigation.
    if ('serviceWorker' in navigator && !navigator.serviceWorker.controller) {
      navigator.serviceWorker.register('/sw.js').catch(function (err) {
        console.warn('service worker registration failed:', err);
      });
    }

    // PWA install prompt: the browser fires beforeinstallprompt when the app
    // meets the installability criteria. Stash the event and reveal the
    // install button; the click handler calls prompt() on the stashed event.
    let deferredInstallPrompt = null;
    const installButton = $('#install-button');

    window.addEventListener('beforeinstallprompt', function (event) {
      event.preventDefault();
      deferredInstallPrompt = event;
      if (installButton) installButton.hidden = false;
    });

    if (installButton) {
      installButton.addEventListener('click', function () {
        if (!deferredInstallPrompt) return;
        const promptEvent = deferredInstallPrompt;
        // Don't clear state or hide the button until the user responds —
        // if prompt() rejects for a non-dismissal reason (policy block,
        // missing user gesture), beforeinstallprompt won't fire again and
        // the button must stay available.
        promptEvent.prompt().catch(function (err) {
          console.warn('install prompt failed:', err);
        });
        promptEvent.userChoice.then(function () {
          deferredInstallPrompt = null;
          installButton.hidden = true;
        }).catch(function (err) {
          console.warn('install prompt userChoice failed:', err);
        });
      });
    }

    window.addEventListener('appinstalled', function () {
      deferredInstallPrompt = null;
      if (installButton) installButton.hidden = true;
    });
  }

  boot();
})();
