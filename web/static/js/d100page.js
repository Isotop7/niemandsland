/*
 * Page wiring for the Van Rysel D100 verification wizard. It runs the steps
 * from d100.js, sends the control commands through BLE, watches the
 * Bluetooth log for the evidence and writes the report.
 *
 * This page loads ftms.js, blelog.js and ble.js, but not the ride engine:
 * the wizard talks to the trainer directly, one command at a time.
 */
(function () {
  'use strict';

  const D100 = window.D100;
  const BLE = window.BLE;
  const BLELog = window.BLELog;

  const $ = function (sel, root) { return (root || document).querySelector(sel); };
  const $$ = function (sel, root) { return Array.from((root || document).querySelectorAll(sel)); };

  const boot = (function () {
    const el = $('#boot');
    if (!el) return {};
    try {
      return JSON.parse(el.dataset.boot || '{}');
    } catch (err) {
      return {};
    }
  })();

  // The wizard needs crr and cw for the simulation command; the defaults
  // match the settings defaults when the boot blob is unreadable.
  const crr = Number.isFinite(Number(boot.crr)) ? Number(boot.crr) : 0.004;
  const cw = Number.isFinite(Number(boot.cw)) ? Number(boot.cw) : 0.374;

  const state = {
    index: 0,
    startedAt: new Date().toISOString(),
    results: {},
    live: { power: null, ergTarget: null, ergNear: false, simPath: '', spinDown: '' },
    stepStarted: 0,
    remaining: 0,
    confirmLeft: 0,
    running: false,
    busy: false,
  };

  let tickTimer = null;

  function fmtSeconds(s) {
    const total = Math.max(0, Math.ceil(s));
    const m = Math.floor(total / 60);
    const sec = total % 60;
    return m + ':' + String(sec).padStart(2, '0');
  }

  function toast(message, kind) {
    const box = $('#toasts');
    if (!box) return;
    const el = document.createElement('div');
    el.className = 'toast is-' + (kind || 'info');
    el.textContent = message;
    box.append(el);
    setTimeout(function () { el.remove(); }, kind === 'danger' ? 8000 : 5000);
  }

  // --- BLE and log events ---------------------------------------------------

  BLE.on('bike', function (payload) {
    const data = payload && payload.data;
    if (!data || !Number.isFinite(data.power)) return;
    state.live.power = data.power;
    if (state.live.ergTarget != null && Math.abs(data.power - state.live.ergTarget) <= 15) {
      state.live.ergNear = true;
    }
  });

  BLE.on('device', function (e) {
    if (e.kind === 'trainer' && e.state === 'error' && e.error) {
      state.live.lastError = e.error;
    }
  });

  // The spin down result arrives on Fitness Machine Status 0x14. The wizard
  // neutralises the trainer after a terminal result, like the app does.
  BLE.on('status', function (status) {
    if (!status || status.op !== 0x14 || !status.param) return;
    state.live.spinDown = status.param.spinDownState;
    if (status.param.spinDown === 0x02 || status.param.spinDown === 0x03) {
      neutralize();
    }
  });

  function neutralize() {
    const cap = BLE.capabilities();
    if (cap.simulation) BLE.control.setSimulation(0, 0, crr, cw).catch(function () {});
    else if (cap.resistance) BLE.control.setResistance(0).catch(function () {});
  }

  // --- context for the checks ----------------------------------------------

  function context() {
    // The evidence lives in the event ring; the notification stream only
    // matters for the reported power, so it stays out of the line scan.
    const entries = BLELog.entries().filter(function (e) {
      return e.kind !== 'bike' && e.kind !== 'hr' && e.kind !== 'csc' && e.kind !== 'training';
    });
    return {
      entries: entries,
      live: state.live,
      capabilities: BLE.capabilities(),
      supported: BLE.supported(),
      logOn: BLELog.enabled(),
      boot: boot,
    };
  }

  function step() {
    return D100.STEPS[state.index];
  }

  // --- rendering ------------------------------------------------------------

  function renderSteps() {
    const list = $('#d100-steps');
    list.replaceChildren();
    D100.STEPS.forEach(function (s, i) {
      const li = document.createElement('li');
      li.className = 'd100-step-item';
      li.dataset.state = i < state.index ? 'done' : i === state.index ? 'current' : 'todo';
      const num = document.createElement('span');
      num.className = 'd100-step-num';
      num.textContent = String(i + 1);
      const label = document.createElement('span');
      label.textContent = s.title;
      li.append(num, label);
      list.append(li);
    });
  }

  function renderStep() {
    const s = step();
    $('#d100-step-title').textContent = s.title;
    $('#d100-step-count').textContent = 'Step ' + (state.index + 1) + ' of ' + D100.STEPS.length;
    const todo = $('#d100-todo');
    todo.replaceChildren();
    s.todo.forEach(function (line) {
      const li = document.createElement('li');
      li.textContent = line;
      todo.append(li);
    });
    const action = $('#d100-action');
    action.hidden = !s.button;
    if (s.button) action.textContent = s.button;
    $('#d100-skip').hidden = !s.optional && s.id !== 'reconnect';
    $('#d100-retry').hidden = s.id !== 'reconnect';
    renderChecks();
    renderLive();
  }

  function renderChecks() {
    const s = step();
    const checks = D100.assess(s, context());
    const box = $('#d100-checks');
    box.replaceChildren();
    if (!checks.length) return;
    checks.forEach(function (c) {
      const row = document.createElement('div');
      row.className = 'd100-check ' + (c.ok ? 'is-ok' : 'is-wait');
      const mark = document.createElement('span');
      mark.className = 'd100-check-mark';
      mark.textContent = c.ok ? '✓' : '…';
      const label = document.createElement('span');
      label.textContent = c.label;
      row.append(mark, label);
      if (c.line) {
        const evidence = document.createElement('code');
        evidence.className = 'd100-evidence';
        evidence.textContent = c.line;
        row.append(evidence);
      }
      box.append(row);
    });
  }

  function renderLive() {
    const box = $('#d100-live');
    const cap = BLE.capabilities();
    const trainer = BLE.devices && BLE.devices.trainer;
    const stateName = trainer ? trainer.state : 'off';
    const parts = [
      'Trainer: ' + (stateName === 'on' ? (trainer.device && trainer.device.name ? trainer.device.name : 'connected') : stateName),
      'Control: ' + (cap.connected ? (BLE.control.hasControl() ? 'held' : 'not held') : '–'),
    ];
    if (Number.isFinite(state.live.power)) parts.push('Power: ' + Math.round(state.live.power) + ' W');
    if (state.live.ergTarget != null) parts.push('ERG target: ' + state.live.ergTarget + ' W');
    if (state.live.simPath) parts.push('Simulation path: ' + state.live.simPath);
    if (state.live.lastError) parts.push('Last error: ' + state.live.lastError);
    box.textContent = parts.join(' · ');
  }

  // --- the run --------------------------------------------------------------

  function startRun() {
    state.index = 0;
    state.startedAt = new Date().toISOString();
    state.results = {};
    state.live = { power: null, ergTarget: null, ergNear: false, simPath: '', spinDown: '' };
    state.running = true;
    $('#d100-finish').hidden = true;
    BLELog.setEnabled(true);
    document.body.dataset.bleLog = 'on';
    enterStep();
  }

  function enterStep() {
    const s = step();
    // An optional step whose capability the trainer lacks is skipped right
    // away, so the run never asks for a command the trainer cannot take.
    if (s.optional && s.needs && !s.needs(context())) {
      state.results[s.id] = {
        id: s.id,
        title: s.title,
        status: 'skipped',
        seconds: 0,
        result: 'this trainer does not advertise it',
        checks: [],
      };
      if (state.index + 1 >= D100.STEPS.length) {
        finish();
        return;
      }
      state.index += 1;
      if (step().id === 'finish') {
        finish();
        return;
      }
    }
    state.stepStarted = Date.now();
    state.remaining = step().budget || 0;
    state.confirmLeft = 0;
    state.busy = false;
    renderSteps();
    renderStep();
    if (step().budget) startTicking();
    else stopTicking();
  }

  function startTicking() {
    stopTicking();
    tickTimer = setInterval(tick, 500);
  }

  function stopTicking() {
    if (tickTimer) {
      clearInterval(tickTimer);
      tickTimer = null;
    }
  }

  function tick() {
    if (!state.running) return;
    const s = step();
    if (state.confirmLeft > 0) {
      state.confirmLeft -= 0.5;
      $('#d100-countdown').textContent = 'All checks green. Next step in ' + Math.max(0, Math.ceil(state.confirmLeft)) + ' s';
      if (state.confirmLeft <= 0) {
        nextStep();
        return;
      }
    } else {
      const checks = D100.assess(s, context());
      if (checks.length && D100.allPassed(checks)) {
        state.confirmLeft = D100.CONFIRM_SECONDS;
      } else if (s.budget) {
        const spent = (Date.now() - state.stepStarted) / 1000;
        const left = Math.max(0, s.budget - spent);
        $('#d100-countdown').textContent = left > 0
          ? 'Time left ' + fmtSeconds(left)
          : 'Time budget reached — check the log, use Retry or Skip';
      }
    }
    renderChecks();
    renderLive();
  }

  function record() {
    const s = step();
    const checks = D100.assess(s, context());
    return {
      id: s.id,
      title: s.title,
      status: (s.optional && s.needs && !s.needs(context())) ? 'skipped' : D100.allPassed(checks) ? 'passed' : 'failed',
      seconds: Math.round((Date.now() - state.stepStarted) / 1000),
      result: s.result ? s.result(context()) : '',
      checks: checks,
    };
  }

  function nextStep() {
    state.results[step().id] = record();
    state.confirmLeft = 0;
    if (state.index + 1 >= D100.STEPS.length) {
      finish();
      return;
    }
    state.index += 1;
    if (step().id === 'finish') finish();
    else enterStep();
  }

  function finish() {
    state.running = false;
    stopTicking();
    neutralize();
    state.results.finish = {
      id: 'finish',
      title: 'Finish and download',
      status: 'passed',
      seconds: 0,
      result: 'the report is ready to download',
      checks: [],
    };
    renderSteps();
    $('#d100-step-title').textContent = 'Done';
    $('#d100-todo').replaceChildren();
    $('#d100-action').hidden = true;
    $('#d100-retry').hidden = true;
    $('#d100-skip').hidden = true;
    $('#d100-countdown').textContent = '';
    $('#d100-checks').replaceChildren();
    const report = build();
    const passed = report.steps.filter(function (r) { return r.status === 'passed'; }).length;
    const failed = report.steps.filter(function (r) { return r.status === 'failed'; }).length;
    $('#d100-finish-summary').textContent = passed + ' passed, ' + failed + ' failed, '
      + report.steps.filter(function (r) { return r.status === 'skipped'; }).length + ' skipped.';
    $('#d100-finish').hidden = false;
    $('#d100-finish').scrollIntoView({ block: 'nearest' });
  }

  function build() {
    const trainer = BLE.devices && BLE.devices.trainer;
    const name = trainer && trainer.device ? trainer.device.name : '';
    const page = $('.d100-page');
    return D100.buildReport({
      version: page ? page.dataset.d100Version || '' : '',
      startedAt: state.startedAt,
      finishedAt: new Date().toISOString(),
      userAgent: navigator.userAgent,
      trainer: name,
      steps: D100.STEPS.map(function (s) {
        return state.results[s.id] || { id: s.id, title: s.title, status: 'not run', checks: [] };
      }),
      log: BLELog.toText(),
    });
  }

  function download() {
    const report = build();
    const name = 'niemandsland-d100-' + new Date().toISOString().replace(/[-:]/g, '').slice(0, 15) + '.json';
    const url = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], { type: 'application/json' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = name;
    link.hidden = true;
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(function () { URL.revokeObjectURL(url); }, 1000);
  }

  // --- step actions ---------------------------------------------------------

  const actions = {
    prepare: function () {
      BLELog.setEnabled(true);
      document.body.dataset.bleLog = 'on';
    },
    connect: function () {
      BLE.connectTrainer(false);
    },
    spindown: function () {
      return BLE.control.spinDown('start');
    },
    // ERG: 150 W, wait for the reported power to settle within 15 W, then
    // step +10 W twice. Each write waits for its indication.
    erg: async function () {
      const setTarget = async function (watts) {
        state.live.ergTarget = watts;
        await BLE.control.setPower(watts);
      };
      $('#d100-countdown').textContent = 'Setting 150 W…';
      await setTarget(150);
      const deadline = Date.now() + 30000;
      while (!state.live.ergNear && Date.now() < deadline) {
        $('#d100-countdown').textContent = 'Waiting for power to reach 150 W (' + Math.max(0, Math.ceil((deadline - Date.now()) / 1000)) + ' s)';
        await new Promise(function (r) { setTimeout(r, 500); });
        renderLive();
      }
      if (!state.live.ergNear) {
        toast('Power did not settle within 15 W of 150 W in 30 s.', 'danger');
        return;
      }
      for (const watts of [160, 170]) {
        $('#d100-countdown').textContent = 'Setting ' + watts + ' W…';
        await setTarget(watts);
        await new Promise(function (r) { setTimeout(r, 1500); });
      }
    },
    // Simulation with a 2.0 % grade; the trainer's "not supported" answer
    // falls back to target resistance, like the ride engine does.
    grade: async function () {
      state.live.simPath = '';
      try {
        await BLE.control.setSimulation(0, 2.0, crr, cw);
        state.live.simPath = 'simulation';
      } catch (err) {
        if (!/not supported/i.test(err.message || '')) throw err;
        await BLE.control.setResistance(2.0);
        state.live.simPath = 'resistance fallback';
      }
    },
    resistance: function () {
      return BLE.control.setResistance(2.0);
    },
    // Reconnect: connect once more through the chooser, so a trainer that
    // dropped gets a fresh link. The checks then look for the second link
    // and the second control request.
    reconnect: function () {
      if (!BLE.devices.trainer.server || !BLE.devices.trainer.server.connected) {
        BLE.connectTrainer(false);
      }
    },
    finish: function () {
      download();
    },
  };

  function runAction() {
    const s = step();
    const fn = actions[s.id];
    if (!fn) {
      nextStep();
      return;
    }
    if (state.busy) return;
    state.busy = true;
    Promise.resolve()
      .then(function () { return fn(); })
      .catch(function (err) {
        toast(err && err.message ? err.message : String(err), 'danger');
      })
      .then(function () {
        state.busy = false;
        renderChecks();
        renderLive();
        if (s.id === 'prepare') nextStep();
      });
  }

  // --- wiring ---------------------------------------------------------------

  if (!D100 || !BLE || !BLELog) return;

  $('#d100-action').addEventListener('click', runAction);
  $('#d100-skip').addEventListener('click', function () {
    if (!state.running) return;
    state.results[step().id] = Object.assign(record(), { status: 'skipped' });
    state.index = Math.min(state.index + 1, D100.STEPS.length - 1);
    if (step().id === 'finish') finish();
    else enterStep();
  });
  $('#d100-retry').addEventListener('click', function () {
    // Keep the log: a second attempt adds to the same evidence, so the
    // checks see the whole run.
    state.live.lastError = '';
    enterStep();
  });
  $('#d100-download').addEventListener('click', download);
  $('#d100-restart').addEventListener('click', startRun);

  if (!BLE.supported()) {
    $('#d100-warning').hidden = false;
    $$('.device button').forEach(function (button) { button.disabled = true; });
  }

  BLELog.on(function () {
    if (!state.running) return;
    renderChecks();
  });

  renderSteps();
  renderStep();
  startRun();
})();
