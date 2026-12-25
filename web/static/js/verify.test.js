// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const Verify = require('./verify.js');

// A log line the way blelog.js builds it: kind, dir, text.
function entry(kind, dir, text, seq) {
  return { seq: seq || 1, t: 0, kind: kind, dir: dir || '', line: kind.padEnd(9) + ' ' + (dir || '--').padEnd(2) + ' ' + text };
}

// cap is the capability blob BLE.capabilities() returns for the mock D100:
// power 0-2000 W and a resistance range of 0-25.5 unless a test overrides it.
function cap(extra) {
  return Object.assign({
    connected: true,
    power: true,
    resistance: true,
    simulation: true,
    spinDown: true,
    inclination: true,
    ranges: {
      power: { min: 0, max: 2000, inc: 1 },
      resistance: { min: 0, max: 25.5, inc: 0.1 },
    },
    features: { target: { 'indoor bike simulation': true, 'resistance target': true, 'power target': true, 'spin down': true } },
  }, extra || {});
}

function ctx(entries, extra) {
  return Object.assign({
    entries: entries || [],
    live: {},
    capabilities: cap(),
    supported: true,
    logOn: true,
    boot: { riderKg: 75, crr: 0.004 },
  }, extra || {});
}

test('every step has an id, a title and checks', function () {
  const seen = new Set();
  for (const step of Verify.STEPS) {
    assert.ok(step.id, 'step without id');
    assert.ok(!seen.has(step.id), 'duplicate step id ' + step.id);
    seen.add(step.id);
    assert.ok(step.title);
    assert.equal(typeof step.checks, 'function');
  }
  assert.equal(Verify.STEPS[0].id, 'prepare');
  assert.equal(Verify.STEPS[Verify.STEPS.length - 1].id, 'finish');
});

test('prepare passes only when Web Bluetooth, the log and the boot settings are there', function () {
  const step = Verify.stepById('prepare');
  assert.equal(Verify.allPassed(Verify.assess(step, ctx([], { supported: false }))), false);
  assert.equal(Verify.allPassed(Verify.assess(step, ctx([], { logOn: false }))), false);
  assert.equal(Verify.allPassed(Verify.assess(step, ctx([], { boot: {} }))), false);
  assert.equal(Verify.allPassed(Verify.assess(step, ctx())), true);
});

test('connect needs the gatt link, the features, the notifications and the control handshake', function () {
  const step = Verify.stepById('connect');
  const partial = [
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
    entry('read', '', 'feature decoded machine=cadence,target=indoor bike simulation,resistance target'),
  ];
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(partial))), false);
  const full = partial.concat([
    entry('subscribe', '', 'control point notifications on'),
    entry('control', 'tx', '00 request control'),
    entry('control', 'rx', '80 00 01 request control: success'),
    entry('control', '', 'control held reason='),
  ]);
  const checks = Verify.assess(step, ctx(full));
  assert.equal(Verify.allPassed(checks), true);
  // the evidence line is kept verbatim for the report
  const tx = checks.find(function (c) { return c.id === 'tx'; });
  assert.match(tx.line, /00 request control/);
});

test('connect fails when control is refused', function () {
  const step = Verify.stepById('connect');
  const entries = [
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
    entry('read', '', 'feature decoded machine=cadence'),
    entry('subscribe', '', 'control point notifications on'),
    entry('control', 'tx', '00 request control'),
    entry('control', 'rx', '80 00 05 request control: control not permitted'),
  ];
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries))), false);
});

test('spindown needs the write, the acceptance and the terminal status', function () {
  const step = Verify.stepById('spindown');
  const entries = [
    entry('control', 'tx', '13 01 spin down'),
    entry('control', 'rx', '80 13 01 spin down control: success'),
    entry('status', 'rx', '14 01 spin down status'),
  ];
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries))), false);
  entries.push(entry('status', 'rx', '14 02 spin down status'));
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries))), true);
});

test('a step names the missing feature instead of running', function () {
  const caps = function (extra) { return { connected: true, ...extra }; };
  assert.match(Verify.unavailable(Verify.stepById('spindown'), ctx([], { capabilities: caps({ spinDown: false }) })), /spin down/);
  assert.match(Verify.unavailable(Verify.stepById('erg'), ctx([], { capabilities: caps({ power: false }) })), /power target/);
  assert.match(Verify.unavailable(Verify.stepById('resistance'), ctx([], { capabilities: caps({ resistance: false }) })), /resistance target/);
  assert.match(
    Verify.unavailable(Verify.stepById('grade'), ctx([], { capabilities: caps({ simulation: false, resistance: false }) })),
    /neither grade simulation nor a resistance target/
  );
  assert.equal(Verify.unavailable(Verify.stepById('erg'), ctx()), '');
  // the grade step is available through either path
  assert.equal(Verify.unavailable(Verify.stepById('grade'), ctx([], { capabilities: caps({ simulation: false, resistance: true }) })), '');
  assert.equal(Verify.unavailable(Verify.stepById('grade'), ctx([], { capabilities: caps({ simulation: true, resistance: false }) })), '');
});

test('nothing is skipped before a trainer reports its features', function () {
  // capabilities() has connected=false and empty features before the first
  // link, so the wizard must not skip steps on that empty data.
  const empty = { connected: false, ranges: {}, features: {} };
  for (const step of Verify.STEPS) {
    assert.equal(Verify.unavailable(step, ctx([], { capabilities: empty })), '', step.id + ' skipped before connect');
  }
});

test('erg uses the trainer power range instead of a fixed 150 W', function () {
  assert.deepEqual(Verify.ergPlan(cap()), [150, 160, 170]);
  // a trainer that reports no range gets the FTMS default and the full plan
  assert.deepEqual(Verify.ergPlan({}), [150, 160, 170]);
  // a 0-100 W trainer is clamped to its own ceiling, so no 160 W target
  assert.deepEqual(Verify.ergPlan({ ranges: { power: { min: 0, max: 100, inc: 1 } } }), [100]);
  // a narrow range above the base keeps the steps inside the range
  assert.deepEqual(Verify.ergPlan({ ranges: { power: { min: 0, max: 155, inc: 1 } } }), [150, 155]);
  // the base follows a range that starts above 150 W
  assert.deepEqual(Verify.ergPlan({ ranges: { power: { min: 200, max: 400, inc: 5 } } }), [200, 210, 220]);
});

test('erg checks follow the planned targets and the settled power', function () {
  const step = Verify.stepById('erg');
  const entries = [
    entry('control', 'tx', '05 96 00 target power 150 W'),
    entry('control', 'rx', '80 05 01 set target power: success'),
    entry('control', 'tx', '05 a0 00 target power 160 W'),
    entry('control', 'tx', '05 aa 00 target power 170 W'),
  ];
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries))), false, 'without settled power');
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries, { live: { ergNear: true } }))), true);
  // the labels follow the plan the page will send
  const low = Verify.assess(step, ctx([], { capabilities: { ranges: { power: { min: 0, max: 100, inc: 1 } } } }));
  assert.match(low[0].label, /target power 100 W/);
  assert.equal(low.some(function (c) { return /160 W|170 W/.test(c.label); }), false);
  assert.match(Verify.todoOf(step, ctx([], { capabilities: { ranges: { power: { min: 0, max: 100, inc: 1 } } } }))[1], /no room/);
});

test('resistance follows the trainer resistance range', function () {
  assert.equal(Verify.resistanceTarget(cap()), 2);
  assert.equal(Verify.resistanceTarget({ ranges: { resistance: { min: 0, max: 100, inc: 1 } } }), 2);
  assert.equal(Verify.resistanceTarget({ ranges: { resistance: { min: 1, max: 10, inc: 1 } } }), 2);
  // the default 0-25.5 range is used when the trainer reports none
  assert.equal(Verify.resistanceTarget({}), 2);
  const step = Verify.stepById('resistance');
  const entries = [
    entry('control', 'tx', '04 14 target resistance 2.0'),
    entry('control', 'rx', '80 04 01 set target resistance: success'),
  ];
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries))), true);
});

test('grade records both paths and requires an answer', function () {
  const step = Verify.stepById('grade');
  const entries = [
    entry('control', 'tx', '11 00 00 c8 00 28 25 simulation: grade 2.0 %, crr 0.0040, cw 0.37'),
    entry('control', 'rx', '80 11 02 set indoor bike simulation parameters: opcode not supported'),
  ];
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries))), false, 'path unknown');
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries, { live: { simPath: 'simulation' } }))), true);
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries, { live: { simPath: 'resistance fallback' } }))), true);
});

test('reconnect needs the drop, the backoff, a second link and a second control request', function () {
  const step = Verify.stepById('reconnect');
  const entries = [
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
    entry('control', 'tx', '00 request control'),
    entry('state', '', 'gattserverdisconnected kind=trainer reconnect=true'),
    entry('state', '', 'reconnect scheduled kind=trainer attempt=1 delay=2000'),
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
  ];
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(entries))), false, 'no second control request');
  entries.push(entry('control', 'tx', '00 request control'));
  const checks = Verify.assess(step, ctx(entries));
  assert.equal(Verify.allPassed(checks), true);
  assert.match(checks.find(function (c) { return c.id === 'back'; }).line, /gatt connected/);
});

test('reconnect fails on the first link alone', function () {
  const step = Verify.stepById('reconnect');
  // Only the first link: the reconnect never happened, so the checks must
  // not match the evidence that preceded the drop.
  const entries = [
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
    entry('control', 'tx', '00 request control'),
    entry('state', '', 'gattserverdisconnected kind=trainer reconnect=true'),
    entry('state', '', 'reconnect scheduled kind=trainer attempt=1 delay=2000'),
  ];
  const checks = Verify.assess(step, ctx(entries));
  assert.equal(checks.find(function (c) { return c.id === 'back'; }).ok, false);
  assert.equal(checks.find(function (c) { return c.id === 'control'; }).ok, false);
  assert.equal(Verify.allPassed(checks), false);
});

test('reconnect ignores a drop from before the step started', function () {
  const step = Verify.stepById('reconnect');
  // A complete drop and auto-reconnect from an earlier step: the log spans
  // the whole run, so without the step anchor this would pass the step.
  const earlier = [
    entry('state', '', 'gattserverdisconnected kind=trainer reconnect=true', 1),
    entry('state', '', 'reconnect scheduled kind=trainer attempt=1 delay=2000', 2),
    entry('connect', '', 'gatt connected device=VAN RYSEL D100', 3),
    entry('control', 'tx', '00 request control', 4),
  ];
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(earlier, { since: 4 }))), false);
  // A fresh power cycle inside the step still passes.
  const fresh = earlier.concat([
    entry('state', '', 'gattserverdisconnected kind=trainer reconnect=true', 5),
    entry('state', '', 'reconnect scheduled kind=trainer attempt=1 delay=2000', 6),
    entry('connect', '', 'gatt connected device=VAN RYSEL D100', 7),
    entry('control', 'tx', '00 request control', 8),
  ]);
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(fresh, { since: 4 }))), true);
  // No since anchor: the whole log counts, as before.
  assert.equal(Verify.allPassed(Verify.assess(step, ctx(earlier))), true);
});

test('buildReport keeps the checks, the device info and the log verbatim', function () {
  const report = Verify.buildReport({
    version: '0.9.0',
    startedAt: '2026-12-24T10:00:00.000Z',
    userAgent: 'test',
    trainer: 'VAN RYSEL D100',
    info: { manufacturer: 'Van Rysel', model: 'D100', firmware: '1.2.3' },
    steps: [{
      id: 'connect',
      title: 'Connect and inspect features',
      status: 'passed',
      seconds: 12,
      result: 'target features: indoor bike simulation',
      checks: [{ id: 'gatt', label: 'gatt connected', ok: true, line: 'gatt connected device=VAN RYSEL D100' }],
    }],
    log: '# niemandsland bluetooth log\n13:00:00.000 connect -- gatt connected\n',
  });
  assert.equal(report.kind, 'trainer-verification');
  assert.equal(report.version, '0.9.0');
  assert.equal(report.info.model, 'D100');
  assert.equal(report.info.firmware, '1.2.3');
  assert.equal(report.steps.length, 1);
  assert.equal(report.steps[0].checks[0].ok, true);
  assert.match(report.log, /gatt connected/);
  assert.match(report.finishedAt, /^\d{4}-/);
  // a report without info still carries the empty block
  const bare = Verify.buildReport({});
  assert.equal(bare.info.manufacturer, '');
  assert.equal(bare.info.model, '');
});

test('slug makes a model name safe for a report file name', function () {
  assert.equal(Verify.slug('VAN RYSEL D100'), 'van-rysel-d100');
  assert.equal(Verify.slug('Wahoo KICKR   V6'), 'wahoo-kickr-v6');
  assert.equal(Verify.slug(''), '');
  assert.equal(Verify.slug('Tacx/Neo 2T'), 'tacx-neo-2t');
});

test('stepById returns null for an unknown step', function () {
  assert.equal(Verify.stepById('nope'), null);
});
