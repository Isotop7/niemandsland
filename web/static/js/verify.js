/*
 * Trainer verification wizard: the step catalogue and the evidence checks
 * that turn the Bluetooth log into a pass/fail list. It speaks the standard
 * Fitness Machine Service, so it works on any FTMS trainer, not only the
 * Van Rysel D100 the script in docs/d100-verification.md was written for.
 *
 * Pure and DOM-free, so it runs under node --test. The page wiring lives in
 * verifypage.js.
 */
(function (root, factory) {
  'use strict';
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.Verify = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  // Every step has a budget in seconds. A step passes as soon as all of its
  // checks are green; the page then counts down before it moves on.
  const CONFIRM_SECONDS = 5;

  function text(e) {
    return (e && e.line) || '';
  }

  function firstLine(entries, fn) {
    for (let i = 0; i < entries.length; i++) {
      if (fn(entries[i])) return text(entries[i]);
    }
    return '';
  }

  // indexAfter scans only entries later than a given index, so a check can
  // prove something happened again (a reconnected link, a second control
  // request) instead of matching the first occurrence.
  function indexAfter(entries, start, fn) {
    for (let i = start + 1; i < entries.length; i++) {
      if (fn(entries[i])) return i;
    }
    return -1;
  }

  // sinceIndex returns the array index to scan from so that only entries
  // newer than the given log seq count. -1 scans the whole log; when no
  // entry is newer yet, the last index scans nothing.
  function sinceIndex(entries, since) {
    if (!since) return -1;
    for (let i = 0; i < entries.length; i++) {
      if (entries[i].seq > since) return i - 1;
    }
    return entries.length - 1;
  }

  function controlTx(entries, re) {
    return firstLine(entries, function (e) {
      return e.kind === 'control' && e.dir === 'tx' && re.test(text(e));
    });
  }

  function controlRx(entries, re) {
    return firstLine(entries, function (e) {
      return e.kind === 'control' && e.dir === 'rx' && re.test(text(e));
    });
  }

  function statusLine(entries, re) {
    return firstLine(entries, function (e) {
      return e.kind === 'status' && e.dir === 'rx' && re.test(text(e));
    });
  }

  // check is a pure log match: ok when the line was found, and the line is
  // kept so the report shows the evidence verbatim.
  function check(id, label, line) {
    return { id: id, label: label, ok: !!line, line: line || '' };
  }

  function flag(id, label, ok) {
    return { id: id, label: label, ok: !!ok, line: '' };
  }

  function escapeRe(s) {
    return String(s).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  }

  // --- capability helpers ---------------------------------------------------
  //
  // Each trainer reports its own target features and ranges, so the wizard
  // reads them instead of assuming the D100's numbers. The fallbacks match
  // ride.js, which drives the same trainer through the same layer.

  function capability(ctx) {
    return (ctx && ctx.capabilities) || {};
  }

  function powerRange(cap) {
    const r = cap && cap.ranges && cap.ranges.power;
    if (r && r.max > r.min) return { lo: Math.max(0, r.min), hi: r.max, inc: r.inc > 0 ? r.inc : 1 };
    return { lo: 0, hi: 2000, inc: 1 };
  }

  function resistanceRange(cap) {
    const r = cap && cap.ranges && cap.ranges.resistance;
    if (r && r.max > r.min) return { lo: r.min, hi: r.max, inc: r.inc > 0 ? r.inc : 1 };
    return { lo: 0, hi: 25.5, inc: 1 };
  }

  function clamp(number, min, max) {
    return Math.min(max, Math.max(min, number));
  }

  function quantize(value, lo, inc) {
    return lo + Math.round((value - lo) / inc) * inc;
  }

  // ergPlan picks the ERG targets from the trainer's reported power range: a
  // nominal 150 W base and two 10 W steps above it, each clamped into the
  // range. A trainer whose range tops out near the base gets fewer targets
  // instead of an impossible step.
  function ergPlan(cap) {
    const range = powerRange(cap);
    const base = quantize(clamp(150, range.lo, range.hi), range.lo, range.inc);
    const plan = [base];
    [10, 20].forEach(function (offset) {
      const next = quantize(clamp(base + offset, range.lo, range.hi), range.lo, range.inc);
      if (plan.indexOf(next) < 0) plan.push(next);
    });
    return plan;
  }

  function resistanceTarget(cap) {
    const range = resistanceRange(cap);
    return quantize(clamp(2, range.lo, range.hi), range.lo, range.inc);
  }

  function fmtWatts(w) {
    return String(Math.round(w)) + ' W';
  }

  function fmtResistance(r) {
    return r.toFixed(1);
  }

  // A step whose needed feature the trainer does not advertise is skipped with
  // the reason kept in the report, so a run never asks for a command the
  // trainer refuses. Before a trainer is connected there is nothing to compare
  // against, so the step stays and its checks simply wait.
  function needsFeature(cap, key, label) {
    if (!cap.connected || cap[key]) return '';
    return 'this trainer does not advertise ' + label;
  }

  const STEPS = [
    {
      id: 'prepare',
      title: 'Before starting',
      budget: 0,
      button: 'Start test',
      todo: [
        'Switch the trainer on and turn the pedals once so it wakes up.',
        'Use Chrome or Edge on a computer with Bluetooth; the page needs Web Bluetooth.',
        'Leave the Bluetooth log on. The wizard switches it on and collects it.',
      ],
      checks: function (ctx) {
        return [
          flag('ble', 'Web Bluetooth available', ctx.supported),
          flag('log', 'Bluetooth log capture on', ctx.logOn),
          flag('settings', 'Settings loaded (rider weight, bike weight, crr, cw)', !!(ctx.boot && ctx.boot.riderKg && ctx.boot.crr)),
        ];
      },
    },
    {
      id: 'connect',
      title: 'Connect and inspect features',
      budget: 90,
      button: 'Connect trainer',
      todo: [
        'Press Connect and pick your trainer in the browser chooser (the Van Rysel D100 shows up as VAN RYSEL D100 or VANRYSEL-HT-…).',
        'Keep the pedals still until the wizard shows control held.',
        'The wizard reads the fitness machine features, the ranges and the device info.',
      ],
      checks: function (ctx) {
        const entries = ctx.entries;
        return [
          check('gatt', 'gatt connected', firstLine(entries, function (e) {
            return e.kind === 'connect' && /gatt connected/.test(text(e));
          })),
          check('features', 'fitness machine feature decoded', firstLine(entries, function (e) {
            return e.kind === 'read' && /feature decoded/.test(text(e));
          })),
          check('notify', 'control point notifications on', firstLine(entries, function (e) {
            return e.kind === 'subscribe' && /control point notifications on/.test(text(e));
          })),
          check('tx', 'control tx 0x00 request control', controlTx(entries, /request control/)),
          check('rx', 'control rx 0x80 0x00 0x01 success', controlRx(entries, /request control: success/)),
          check('held', 'control held', firstLine(entries, function (e) {
            return e.kind === 'control' && /control held/.test(text(e));
          })),
        ];
      },
      result: function (ctx) {
        const cap = capability(ctx);
        const target = (cap.features && cap.features.target) || {};
        const on = Object.keys(target).filter(function (k) { return target[k]; });
        if (!on.length) return '';
        return 'target features: ' + on.join(', ');
      },
    },
    {
      id: 'spindown',
      title: 'Spin down calibration',
      budget: 120,
      button: 'Start spin down',
      unavailable: function (ctx) {
        return needsFeature(capability(ctx), 'spinDown', 'spin down');
      },
      todo: [
        'Press Start spin down, then pedal up to about 60 rpm.',
        'When the trainer asks for intervention, stop pedalling and let the flywheel coast down.',
        'The wizard watches the 0x14 status notifications for the terminal result.',
      ],
      checks: function (ctx) {
        const entries = ctx.entries;
        return [
          check('tx', 'control tx 0x13 0x01 spin down', controlTx(entries, / spin down$/)),
          check('rx', 'spin down accepted', controlRx(entries, /spin down control: success/)),
          check('requested', 'status 0x14 0x01 spin down requested', statusLine(entries, /14 01 spin down status/)),
          check('terminal', 'status 0x14 0x02 success or 0x14 0x03 error', statusLine(entries, /14 0[23] spin down status/)),
        ];
      },
      result: function (ctx) {
        const live = ctx.live || {};
        return live.spinDown ? 'last spin down status: ' + live.spinDown : '';
      },
    },
    {
      id: 'erg',
      title: 'ERG mode',
      budget: 90,
      button: 'Start ERG',
      unavailable: function (ctx) {
        return needsFeature(capability(ctx), 'power', 'a power target');
      },
      todo: function (ctx) {
        const plan = ergPlan(capability(ctx));
        return [
          'The wizard sets ' + fmtWatts(plan[0]) + ' and watches the reported power settle near it.',
          plan.length > 1
            ? 'It then steps the target up: ' + plan.slice(1).map(fmtWatts).join(', ') + '.'
            : 'The trainer reports a range that leaves no room for a step above ' + fmtWatts(plan[0]) + '.',
          'Keep pedalling steadily during the step; the countdown shows how long is left.',
        ];
      },
      checks: function (ctx) {
        const entries = ctx.entries;
        const live = ctx.live || {};
        const plan = ergPlan(capability(ctx));
        const out = [
          check('tx' + plan[0], 'control tx 0x05 target power ' + fmtWatts(plan[0]), controlTx(entries, new RegExp('target power ' + escapeRe(fmtWatts(plan[0]))))),
          check('rx', 'target power acknowledged', controlRx(entries, /set target power: success/)),
          flag('settled', 'reported power within 15 W of ' + fmtWatts(plan[0]), live.ergNear),
        ];
        plan.slice(1).forEach(function (w, i) {
          out.push(check('tx' + i, 'control tx 0x05 target power ' + fmtWatts(w), controlTx(entries, new RegExp('target power ' + escapeRe(fmtWatts(w))))));
        });
        return out;
      },
      result: function (ctx) {
        const live = ctx.live || {};
        const plan = ergPlan(capability(ctx));
        const parts = ['targets: ' + plan.map(fmtWatts).join(', ')];
        if (Number.isFinite(live.power)) parts.push('last reported power: ' + Math.round(live.power) + ' W');
        return parts.join('; ');
      },
    },
    {
      id: 'grade',
      title: 'Route grade simulation',
      budget: 60,
      button: 'Send 2.0 % grade',
      unavailable: function (ctx) {
        const cap = capability(ctx);
        if (!cap.connected || cap.simulation || cap.resistance) return '';
        return 'this trainer advertises neither grade simulation nor a resistance target';
      },
      todo: [
        'The wizard sends indoor bike simulation parameters with a 2.0 % grade.',
        'If the trainer answers opcode not supported, it falls back to target resistance.',
        'Record which path the trainer takes; the report keeps it.',
      ],
      checks: function (ctx) {
        const entries = ctx.entries;
        const live = ctx.live || {};
        return [
          check('tx', 'control tx 0x11 grade 2.0 %', controlTx(entries, /simulation: grade 2\.0 %/)),
          check('rx', '0x11 answered', controlRx(entries, /set indoor bike simulation parameters: (success|opcode not supported)/)),
          flag('path', 'path taken: ' + (live.simPath || 'not answered yet'), live.simPath === 'simulation' || live.simPath === 'resistance fallback'),
        ];
      },
      result: function (ctx) {
        const live = ctx.live || {};
        return live.simPath ? 'path: ' + live.simPath : '';
      },
    },
    {
      id: 'resistance',
      title: 'Free resistance',
      budget: 45,
      button: 'Set resistance',
      unavailable: function (ctx) {
        return needsFeature(capability(ctx), 'resistance', 'a resistance target');
      },
      todo: function (ctx) {
        const level = resistanceTarget(capability(ctx));
        return [
          'The wizard sends target resistance ' + fmtResistance(level) + '.',
          'Keep pedalling: the effort should feel heavier while the target is held.',
        ];
      },
      checks: function (ctx) {
        const entries = ctx.entries;
        const level = fmtResistance(resistanceTarget(capability(ctx)));
        return [
          check('tx', 'control tx 0x04 target resistance ' + level, controlTx(entries, new RegExp('target resistance ' + escapeRe(level)))),
          check('rx', 'target resistance acknowledged', controlRx(entries, /set target resistance: success/)),
        ];
      },
    },
    {
      id: 'reconnect',
      title: 'Reconnect and power cycle',
      budget: 120,
      button: 'Reconnect trainer',
      todo: [
        'Switch the trainer off, or walk out of range, for about 10 seconds.',
        'Switch it back on (or come back) and wait: the app reconnects without the chooser.',
        'The wizard watches for the drop, the reconnect backoff and the new control request.',
      ],
      checks: function (ctx) {
        const entries = ctx.entries;
        // Only a drop inside this step counts: the log spans the whole run,
        // so an earlier drop and its auto-reconnect must not pass the step
        // without a fresh power cycle. ctx.since is the log seq recorded when
        // the step was entered; a retry keeps it, so both attempts count.
        // Everything after the drop proves the reconnect; a check that only
        // matched the first link would pass even if the link never came back.
        const drop = indexAfter(entries, sinceIndex(entries, ctx.since), function (e) {
          return e.kind === 'state' && /gattserverdisconnected/.test(text(e));
        });
        let scheduled = '';
        let back = '';
        let control = '';
        if (drop >= 0) {
          const schedAt = indexAfter(entries, drop, function (e) {
            return e.kind === 'state' && /reconnect scheduled/.test(text(e));
          });
          scheduled = schedAt >= 0 ? text(entries[schedAt]) : '';
          const backAt = indexAfter(entries, drop, function (e) {
            return e.kind === 'connect' && /gatt connected/.test(text(e));
          });
          back = backAt >= 0 ? text(entries[backAt]) : '';
          if (backAt >= 0) {
            const ctlAt = indexAfter(entries, backAt, function (e) {
              return e.kind === 'control' && e.dir === 'tx' && /request control/.test(text(e));
            });
            control = ctlAt >= 0 ? text(entries[ctlAt]) : '';
          }
        }
        return [
          check('drop', 'gattserverdisconnected', drop >= 0 ? text(entries[drop]) : ''),
          check('scheduled', 'reconnect scheduled', scheduled),
          check('back', 'gatt connected again after the drop', back),
          check('control', 'request control sent again after the reconnect', control),
        ];
      },
    },
    {
      // The finish step is never rendered through enterStep() — nextStep(),
      // skipStep() and the skip button all call finish() directly. Only id,
      // title and checks are read (by renderSteps, build and the step-shape
      // test); button and todo would be dead code.
      id: 'finish',
      title: 'Finish and download',
      budget: 0,
      checks: function () {
        return [];
      },
    },
  ];

  function todoOf(step, ctx) {
    return typeof step.todo === 'function' ? step.todo(ctx) : (step.todo || []);
  }

  function unavailable(step, ctx) {
    if (typeof step.unavailable !== 'function') return '';
    return step.unavailable(ctx || {}) || '';
  }

  function assess(step, ctx) {
    return step.checks(ctx || { entries: [], live: {} }).map(function (c) {
      return { id: c.id, label: c.label, ok: !!c.ok, line: c.line || '' };
    });
  }

  function allPassed(checks) {
    if (!checks.length) return false;
    for (let i = 0; i < checks.length; i++) {
      if (!checks[i].ok) return false;
    }
    return true;
  }

  function stepById(id) {
    for (let i = 0; i < STEPS.length; i++) {
      if (STEPS[i].id === id) return STEPS[i];
    }
    return null;
  }

  // slug makes a model name safe for a file name.
  function slug(s) {
    return String(s || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');
  }

  // buildReport turns the finished run into the download. The log goes in
  // verbatim so a reviewer reads the evidence next to the checks.
  function buildReport(input) {
    const run = input || {};
    const steps = (run.steps || []).map(function (s) {
      return {
        id: s.id,
        title: s.title,
        status: s.status,
        seconds: s.seconds || 0,
        result: s.result || '',
        checks: (s.checks || []).map(function (c) {
          return { id: c.id, label: c.label, ok: !!c.ok, line: c.line || '' };
        }),
      };
    });
    const info = run.info || {};
    return {
      app: 'niemandsland',
      kind: 'trainer-verification',
      version: run.version || '',
      startedAt: run.startedAt || '',
      finishedAt: run.finishedAt || new Date().toISOString(),
      userAgent: run.userAgent || '',
      trainer: run.trainer || '',
      info: {
        manufacturer: info.manufacturer || '',
        model: info.model || '',
        firmware: info.firmware || '',
      },
      steps: steps,
      log: run.log || '',
    };
  }

  return {
    CONFIRM_SECONDS: CONFIRM_SECONDS,
    STEPS: STEPS,
    assess: assess,
    allPassed: allPassed,
    stepById: stepById,
    todoOf: todoOf,
    unavailable: unavailable,
    ergPlan: ergPlan,
    resistanceTarget: resistanceTarget,
    powerRange: powerRange,
    resistanceRange: resistanceRange,
    slug: slug,
    buildReport: buildReport,
  };
});
