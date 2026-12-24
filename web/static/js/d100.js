/*
 * Van Rysel D100 verification wizard: the step catalogue and the evidence
 * checks that turn the Bluetooth log into a pass/fail list.
 *
 * Pure and DOM-free, so it runs under node --test. The page wiring lives in
 * d100page.js; the script the steps follow is docs/d100-verification.md.
 */
(function (root, factory) {
  'use strict';
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.D100 = factory();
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

  function indexOfLine(entries, fn) {
    return indexAfter(entries, -1, fn);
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

  function stateLine(entries, re) {
    return firstLine(entries, function (e) {
      return e.kind === 'state' && re.test(text(e));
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
        'Press Connect and pick the trainer (VAN RYSEL D100 or VANRYSEL-HT-…) in the browser chooser.',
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
        const cap = ctx.capabilities || {};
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
      optional: true,
      // Skipped when the trainer does not advertise spin down (capability check).
      needs: function (ctx) {
        return !!(ctx.capabilities && ctx.capabilities.spinDown);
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
      button: 'Set 150 W',
      todo: [
        'The wizard sets a 150 W target and watches the reported power settle near it.',
        'It then steps the target +10 W twice, to 160 W and 170 W.',
        'Keep pedalling steadily during the step; the countdown shows how long is left.',
      ],
      checks: function (ctx) {
        const entries = ctx.entries;
        const live = ctx.live || {};
        return [
          check('tx150', 'control tx 0x05 target power 150 W', controlTx(entries, /target power 150 W/)),
          check('rx150', 'target power acknowledged', controlRx(entries, /set target power: success/)),
          flag('settled', 'reported power within 15 W of 150 W', live.ergNear),
          check('tx160', 'control tx 0x05 target power 160 W', controlTx(entries, /target power 160 W/)),
          check('tx170', 'control tx 0x05 target power 170 W', controlTx(entries, /target power 170 W/)),
        ];
      },
      result: function (ctx) {
        const live = ctx.live || {};
        return Number.isFinite(live.power) ? 'last reported power: ' + Math.round(live.power) + ' W' : '';
      },
    },
    {
      id: 'grade',
      title: 'Route grade simulation',
      budget: 60,
      button: 'Send 2.0 % grade',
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
      button: 'Set resistance 2.0',
      todo: [
        'The wizard sends target resistance 2.0.',
        'Keep pedalling: the effort should feel heavier while the target is held.',
      ],
      checks: function (ctx) {
        const entries = ctx.entries;
        return [
          check('tx', 'control tx 0x04 target resistance 2.0', controlTx(entries, /target resistance 2\.0/)),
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
        // Everything after the drop proves the reconnect; a check that only
        // matched the first link would pass even if the link never came back.
        const drop = indexOfLine(entries, function (e) {
          return e.kind === 'state' && /gattserverdisconnected/.test(text(e));
        });
        let back = '';
        let control = '';
        if (drop >= 0) {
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
          check('scheduled', 'reconnect scheduled', stateLine(entries, /reconnect scheduled/)),
          check('back', 'gatt connected again after the drop', back),
          check('control', 'request control sent again after the reconnect', control),
        ];
      },
    },
    {
      id: 'finish',
      title: 'Finish and download',
      budget: 0,
      button: 'Download report',
      todo: [
        'The wizard neutralises the trainer and writes the report.',
        'Download the report: it holds every check with its log line and the whole Bluetooth log.',
        'Keep the file local. It contains device names and the complete GATT traffic.',
      ],
      checks: function () {
        return [];
      },
    },
  ];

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
    return {
      app: 'niemandsland',
      kind: 'd100-verification',
      version: run.version || '',
      startedAt: run.startedAt || '',
      finishedAt: run.finishedAt || new Date().toISOString(),
      userAgent: run.userAgent || '',
      trainer: run.trainer || '',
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
    buildReport: buildReport,
  };
});
