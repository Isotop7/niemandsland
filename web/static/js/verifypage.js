/*
 * Page wiring for the trainer verification wizard. It runs the steps from
 * verify.js, sends the control commands through BLE, watches the Bluetooth
 * log for the evidence and writes the report.
 *
 * This page loads ftms.js, blelog.js and ble.js, but not the ride engine:
 * the wizard talks to the trainer directly, one command at a time.
 */
(function () {
  'use strict';

  const Verify = window.Verify;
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
    live: { power: null, ergTarget: null, ergNear: false, simPath: '', spinDown: '', lastError: '' },
    stepStarted: 0,
    remaining: 0,
    confirmLeft: 0,
    running: false,
    busy: false,
    // Log evidence anchor: the seq of the newest log entry when the current
    // step was entered, and the step index it belongs to. Checks that scan
    // the log (the reconnect step) only count entries after this mark, so an
    // earlier step's evidence cannot pass them. A retry of the same step
    // keeps the mark, so a second attempt adds to the same evidence.
    since: 0,
    markIndex: -1,
    // The rider's Bluetooth log setting before the wizard switched capture
    // on; finish() restores it so a visit never leaves the main app logging.
    logWasOn: false,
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
      since: state.since,
    };
  }

  function step() {
    return Verify.STEPS[state.index];
  }

  // --- rendering ------------------------------------------------------------

  function renderSteps() {
    const list = $('#verify-steps');
    list.replaceChildren();
    Verify.STEPS.forEach(function (s, i) {
      const li = document.createElement('li');
      li.className = 'verify-step-item';
      li.dataset.state = i < state.index ? 'done' : i === state.index ? 'current' : 'todo';
      const num = document.createElement('span');
      num.className = 'verify-step-num';
      num.textContent = String(i + 1);
      const label = document.createElement('span');
      label.textContent = s.title;
      li.append(num, label);
      list.append(li);
    });
  }

  function renderStep() {
    const s = step();
    $('#verify-step-title').textContent = s.title;
    $('#verify-step-count').textContent = 'Step ' + (state.index + 1) + ' of ' + Verify.STEPS.length;
    const todo = $('#verify-todo');
    todo.replaceChildren();
    Verify.todoOf(s, context()).forEach(function (line) {
      const li = document.createElement('li');
      li.textContent = line;
      todo.append(li);
    });
    const action = $('#verify-action');
    action.hidden = !s.button;
    if (s.button) action.textContent = s.button;
    $('#verify-skip').hidden = s.id !== 'reconnect' && s.id !== 'spindown' && s.id !== 'erg' && s.id !== 'grade' && s.id !== 'resistance';
    // Retry re-arms the step clock and the live flags, so it is offered on
    // every timed step, not only where a skip is also possible.
    $('#verify-retry').hidden = !s.budget;
    renderChecks();
    renderLive();
  }

  function renderChecks() {
    const s = step();
    const ctx = context();
    const checks = Verify.assess(s, ctx);
    const box = $('#verify-checks');
    box.replaceChildren();
    const reason = Verify.unavailable(s, ctx);
    if (reason) {
      const row = document.createElement('div');
      row.className = 'verify-check is-skip';
      row.textContent = 'Skipped: ' + reason;
      box.append(row);
      return;
    }
    if (!checks.length) return;
    checks.forEach(function (c) {
      const row = document.createElement('div');
      row.className = 'verify-check ' + (c.ok ? 'is-ok' : 'is-wait');
      const mark = document.createElement('span');
      mark.className = 'verify-check-mark';
      mark.textContent = c.ok ? '✓' : '…';
      const label = document.createElement('span');
      label.textContent = c.label;
      row.append(mark, label);
      if (c.line) {
        const evidence = document.createElement('code');
        evidence.className = 'verify-evidence';
        evidence.textContent = c.line;
        row.append(evidence);
      }
      box.append(row);
    });
  }

  function renderLive() {
    const box = $('#verify-live');
    const cap = BLE.capabilities();
    const trainer = BLE.devices && BLE.devices.trainer;
    const stateName = trainer ? trainer.state : 'off';
    const info = cap.info || {};
    const model = [info.manufacturer, info.model].filter(Boolean).join(' ');
    const parts = [
      'Trainer: ' + (stateName === 'on' ? (trainer.device && trainer.device.name ? trainer.device.name : 'connected') : stateName),
    ];
    if (model) parts.push('Model: ' + model + (info.firmware ? ' (firmware ' + info.firmware + ')' : ''));
    parts.push('Control: ' + (cap.connected ? (BLE.control.hasControl() ? 'held' : 'not held') : '–'));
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
    state.live = { power: null, ergTarget: null, ergNear: false, simPath: '', spinDown: '', lastError: '' };
    state.since = 0;
    state.markIndex = -1;
    state.running = true;
    $('#verify-finish').hidden = true;
    state.logWasOn = BLELog.enabled();
    // A new run starts from a clean slate. A link the previous run left up
    // must be dropped first: manualConnect no-ops while the trainer is
    // connected, so the connect step could never produce fresh evidence.
    // The log is cleared so no stale line can pass this run's checks; the
    // previous run's report is hidden from here on either way.
    const trainer = BLE.devices.trainer;
    if (trainer && trainer.server && trainer.server.connected) BLE.disconnect('trainer');
    BLELog.clear();
    BLELog.setEnabled(true);
    document.body.dataset.bleLog = 'on';
    enterStep();
  }

  function skipStep(reason) {
    const s = step();
    state.results[s.id] = {
      id: s.id,
      title: s.title,
      status: 'skipped',
      seconds: 0,
      result: reason,
      checks: [],
    };
    if (state.index + 1 >= Verify.STEPS.length) {
      finish();
      return;
    }
    state.index += 1;
    if (step().id === 'finish') {
      finish();
      return;
    }
    enterStep();
  }

  function enterStep() {
    // A step whose needed feature the trainer does not advertise is skipped
    // right away, so the run never asks for a command the trainer refuses.
    const reason = Verify.unavailable(step(), context());
    if (reason) {
      skipStep(reason);
      return;
    }
    // Anchor the log evidence to this step. A retry re-enters the same index
    // and keeps the anchor, so both attempts stay visible to the checks.
    if (state.markIndex !== state.index) {
      state.markIndex = state.index;
      const entries = BLELog.entries();
      state.since = entries.length ? entries[entries.length - 1].seq : 0;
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
    // Freeze the step clock while an action is in flight: the action may
    // still be sending commands (e.g. the ERG step-up loop) and writing its
    // own status into the countdown, and advancing here would let those
    // commands leak into the next step.
    if (state.busy) {
      renderChecks();
      renderLive();
      return;
    }
    if (state.confirmLeft > 0) {
      state.confirmLeft -= 0.5;
      $('#verify-countdown').textContent = 'All checks green. Next step in ' + Math.max(0, Math.ceil(state.confirmLeft)) + ' s';
      if (state.confirmLeft <= 0) {
        nextStep();
        return;
      }
    } else {
      const checks = Verify.assess(s, context());
      if (checks.length && Verify.allPassed(checks)) {
        state.confirmLeft = Verify.CONFIRM_SECONDS;
      } else if (s.budget) {
        const spent = (Date.now() - state.stepStarted) / 1000;
        const left = Math.max(0, s.budget - spent);
        $('#verify-countdown').textContent = left > 0
          ? 'Time left ' + fmtSeconds(left)
          : 'Time budget reached — check the log, then Retry' + ($('#verify-skip').hidden ? '.' : ' or Skip.');
      }
    }
    renderChecks();
    renderLive();
  }

  function record() {
    const s = step();
    const ctx = context();
    const checks = Verify.assess(s, ctx);
    const reason = Verify.unavailable(s, ctx);
    return {
      id: s.id,
      title: s.title,
      status: reason ? 'skipped' : Verify.allPassed(checks) ? 'passed' : 'failed',
      seconds: Math.round((Date.now() - state.stepStarted) / 1000),
      result: reason || (s.result ? s.result(ctx) : ''),
      checks: checks,
    };
  }

  function nextStep() {
    state.results[step().id] = record();
    state.confirmLeft = 0;
    if (state.index + 1 >= Verify.STEPS.length) {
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
    // Restore the rider's log setting: the wizard enabled capture for the
    // run, but the visit must not leave the main app logging GATT traffic.
    BLELog.setEnabled(state.logWasOn);
    document.body.dataset.bleLog = state.logWasOn ? 'on' : 'off';
    state.results.finish = {
      id: 'finish',
      title: 'Finish and download',
      status: 'passed',
      seconds: 0,
      result: 'the report is ready to download',
      checks: [],
    };
    renderSteps();
    $('#verify-step-title').textContent = 'Done';
    $('#verify-todo').replaceChildren();
    $('#verify-action').hidden = true;
    $('#verify-retry').hidden = true;
    $('#verify-skip').hidden = true;
    $('#verify-countdown').textContent = '';
    $('#verify-checks').replaceChildren();
    const report = build();
    const passed = report.steps.filter(function (r) { return r.status === 'passed'; }).length;
    const failed = report.steps.filter(function (r) { return r.status === 'failed'; }).length;
    $('#verify-finish-summary').textContent = passed + ' passed, ' + failed + ' failed, '
      + report.steps.filter(function (r) { return r.status === 'skipped'; }).length + ' skipped.';
    $('#verify-finish').hidden = false;
    $('#verify-finish').scrollIntoView({ block: 'nearest' });
  }

  function build() {
    const trainer = BLE.devices && BLE.devices.trainer;
    const name = trainer && trainer.device ? trainer.device.name : '';
    const page = $('.verify-page');
    const cap = BLE.capabilities();
    return Verify.buildReport({
      version: page ? page.dataset.verifyVersion || '' : '',
      startedAt: state.startedAt,
      finishedAt: new Date().toISOString(),
      userAgent: navigator.userAgent,
      trainer: name,
      info: cap.info || {},
      steps: Verify.STEPS.map(function (s) {
        return state.results[s.id] || { id: s.id, title: s.title, status: 'not run', checks: [] };
      }),
      log: BLELog.toText(),
    });
  }

  function download() {
    const report = build();
    const model = Verify.slug(report.info.model || report.trainer) || 'trainer';
    const name = 'niemandsland-verify-' + model + '-' + new Date().toISOString().replace(/[-:]/g, '').slice(0, 15) + '.json';
    const url = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], { type: 'application/json' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = name;
    link.hidden = true;
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(function () { URL.revokeObjectURL(url); }, 5000);
  }

  // --- step actions ---------------------------------------------------------

  const actions = {
    prepare: function () {
      BLELog.setEnabled(true);
      document.body.dataset.bleLog = 'on';
    },
    connect: function () {
      return BLE.connectTrainer(false);
    },
    spindown: function () {
      return BLE.control.spinDown('start');
    },
    // ERG: set the plan's base target, wait for the reported power to settle
    // within 15 W, then step up. The plan comes from the trainer's power
    // range, so a 0-100 W trainer is not sent a 160 W target. Each write
    // waits for its indication.
    erg: async function () {
      const plan = Verify.ergPlan(BLE.capabilities());
      const base = plan[0];
      const setTarget = async function (watts) {
        state.live.ergTarget = watts;
        await BLE.control.setPower(watts);
      };
      $('#verify-countdown').textContent = 'Setting ' + base + ' W…';
      await setTarget(base);
      state.live.lastError = '';
      const deadline = Date.now() + 30000;
      while (!state.live.ergNear && !state.live.lastError && Date.now() < deadline) {
        $('#verify-countdown').textContent = 'Waiting for power to reach ' + base + ' W (' + Math.max(0, Math.ceil((deadline - Date.now()) / 1000)) + ' s)';
        await new Promise(function (r) { setTimeout(r, 500); });
        renderLive();
      }
      if (state.live.lastError) {
        toast('Trainer error during ERG: ' + state.live.lastError, 'danger');
        return;
      }
      if (!state.live.ergNear) {
        toast('Power did not settle within 15 W of ' + base + ' W in 30 s.', 'danger');
        return;
      }
      for (const watts of plan.slice(1)) {
        $('#verify-countdown').textContent = 'Setting ' + watts + ' W…';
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
        await BLE.control.setResistance(Verify.resistanceTarget(BLE.capabilities()));
        state.live.simPath = 'resistance fallback';
      }
    },
    resistance: function () {
      return BLE.control.setResistance(Verify.resistanceTarget(BLE.capabilities()));
    },
    // Reconnect: connect once more through the chooser, so a trainer that
    // dropped gets a fresh link. The checks then look for the second link
    // and the second control request.
    reconnect: function () {
      if (!BLE.devices.trainer.server || !BLE.devices.trainer.server.connected) {
        return BLE.connectTrainer(false);
      }
      return Promise.resolve();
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

  if (!Verify || !BLE || !BLELog) return;

  $('#verify-action').addEventListener('click', runAction);
  $('#verify-skip').addEventListener('click', function () {
    if (!state.running || state.busy) return;
    const s = step();
    state.results[s.id] = Object.assign(record(), { status: 'skipped', result: 'skipped by the rider' });
    state.index = Math.min(state.index + 1, Verify.STEPS.length - 1);
    if (step().id === 'finish') finish();
    else enterStep();
  });
  $('#verify-retry').addEventListener('click', function () {
    if (state.busy) return;
    // Keep the log: a second attempt adds to the same evidence, so the
    // checks see the whole run. Reset the live flags so a previous attempt's
    // latched values (ergNear, simPath, spinDown) cannot pass the checks
    // without fresh evidence.
    state.live = { power: null, ergTarget: null, ergNear: false, simPath: '', spinDown: '', lastError: '' };
    enterStep();
  });
  $('#verify-download').addEventListener('click', download);
  $('#verify-restart').addEventListener('click', startRun);

  // Leaving the page mid-run must not leave Bluetooth capture on in the
  // main app. A bfcache freeze keeps the page alive, so only a real unload
  // restores the rider's setting; finish() already did it for completed
  // runs (state.running is false then).
  window.addEventListener('pagehide', function (event) {
    if (event.persisted || !state.running) return;
    BLELog.setEnabled(state.logWasOn);
  });

  if (!BLE.supported()) {
    $('#verify-warning').hidden = false;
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
