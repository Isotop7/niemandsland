// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const D100 = require('./d100.js');

// A log line the way blelog.js builds it: kind, dir, text.
function entry(kind, dir, text) {
  return { seq: 1, t: 0, kind: kind, dir: dir || '', line: kind.padEnd(9) + ' ' + (dir || '--').padEnd(2) + ' ' + text };
}

function ctx(entries, extra) {
  return Object.assign({
    entries: entries || [],
    live: {},
    capabilities: {},
    supported: true,
    logOn: true,
    boot: { riderKg: 75, crr: 0.004 },
  }, extra || {});
}

test('every step has an id, a title and checks', function () {
  const seen = new Set();
  for (const step of D100.STEPS) {
    assert.ok(step.id, 'step without id');
    assert.ok(!seen.has(step.id), 'duplicate step id ' + step.id);
    seen.add(step.id);
    assert.ok(step.title);
    assert.equal(typeof step.checks, 'function');
  }
  assert.equal(D100.STEPS[0].id, 'prepare');
  assert.equal(D100.STEPS[D100.STEPS.length - 1].id, 'finish');
});

test('prepare passes only when Web Bluetooth, the log and the boot settings are there', function () {
  const step = D100.stepById('prepare');
  assert.equal(D100.allPassed(D100.assess(step, ctx([], { supported: false }))), false);
  assert.equal(D100.allPassed(D100.assess(step, ctx([], { logOn: false }))), false);
  assert.equal(D100.allPassed(D100.assess(step, ctx([], { boot: {} }))), false);
  assert.equal(D100.allPassed(D100.assess(step, ctx())), true);
});

test('connect needs the gatt link, the features, the notifications and the control handshake', function () {
  const step = D100.stepById('connect');
  const partial = [
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
    entry('read', '', 'feature decoded machine=cadence,target=indoor bike simulation,resistance target'),
  ];
  assert.equal(D100.allPassed(D100.assess(step, ctx(partial))), false);
  const full = partial.concat([
    entry('subscribe', '', 'control point notifications on'),
    entry('control', 'tx', '00 request control'),
    entry('control', 'rx', '80 00 01 request control: success'),
    entry('control', '', 'control held reason='),
  ]);
  const checks = D100.assess(step, ctx(full));
  assert.equal(D100.allPassed(checks), true);
  // the evidence line is kept verbatim for the report
  const tx = checks.find(function (c) { return c.id === 'tx'; });
  assert.match(tx.line, /00 request control/);
});

test('connect fails when control is refused', function () {
  const step = D100.stepById('connect');
  const entries = [
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
    entry('read', '', 'feature decoded machine=cadence'),
    entry('subscribe', '', 'control point notifications on'),
    entry('control', 'tx', '00 request control'),
    entry('control', 'rx', '80 00 05 request control: control not permitted'),
  ];
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries))), false);
});

test('spindown needs the write, the acceptance and the terminal status', function () {
  const step = D100.stepById('spindown');
  const entries = [
    entry('control', 'tx', '13 01 spin down'),
    entry('control', 'rx', '80 13 01 spin down control: success'),
    entry('status', 'rx', '14 01 spin down status'),
  ];
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries))), false);
  entries.push(entry('status', 'rx', '14 02 spin down status'));
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries))), true);
});

test('spindown is skipped when the trainer does not advertise it', function () {
  const step = D100.stepById('spindown');
  assert.equal(step.needs(ctx([], { capabilities: { spinDown: false } })), false);
  assert.equal(step.needs(ctx([], { capabilities: { spinDown: true } })), true);
});

test('erg needs the 150 W target, the settled power and both steps', function () {
  const step = D100.stepById('erg');
  const entries = [
    entry('control', 'tx', '05 96 00 target power 150 W'),
    entry('control', 'rx', '80 05 01 set target power: success'),
    entry('control', 'tx', '05 a0 00 target power 160 W'),
    entry('control', 'tx', '05 aa 00 target power 170 W'),
  ];
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries))), false, 'without settled power');
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries, { live: { ergNear: true } }))), true);
});

test('grade records both paths and requires an answer', function () {
  const step = D100.stepById('grade');
  const entries = [
    entry('control', 'tx', '11 00 00 c8 00 28 25 simulation: grade 2.0 %, crr 0.0040, cw 0.37'),
    entry('control', 'rx', '80 11 02 set indoor bike simulation parameters: opcode not supported'),
  ];
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries))), false, 'path unknown');
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries, { live: { simPath: 'simulation' } }))), true);
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries, { live: { simPath: 'resistance fallback' } }))), true);
});

test('resistance needs the write and its indication', function () {
  const step = D100.stepById('resistance');
  const entries = [
    entry('control', 'tx', '04 14 target resistance 2.0'),
    entry('control', 'rx', '80 04 01 set target resistance: success'),
  ];
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries))), true);
});

test('reconnect needs the drop, the backoff, a second link and a second control request', function () {
  const step = D100.stepById('reconnect');
  const entries = [
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
    entry('control', 'tx', '00 request control'),
    entry('state', '', 'gattserverdisconnected kind=trainer reconnect=true'),
    entry('state', '', 'reconnect scheduled kind=trainer attempt=1 delay=2000'),
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
  ];
  assert.equal(D100.allPassed(D100.assess(step, ctx(entries))), false, 'no second control request');
  entries.push(entry('control', 'tx', '00 request control'));
  const checks = D100.assess(step, ctx(entries));
  assert.equal(D100.allPassed(checks), true);
  assert.match(checks.find(function (c) { return c.id === 'back'; }).line, /gatt connected/);
});

test('reconnect fails on the first link alone', function () {
  const step = D100.stepById('reconnect');
  // Only the first link: the reconnect never happened, so the checks must
  // not match the evidence that preceded the drop.
  const entries = [
    entry('connect', '', 'gatt connected device=VAN RYSEL D100'),
    entry('control', 'tx', '00 request control'),
    entry('state', '', 'gattserverdisconnected kind=trainer reconnect=true'),
    entry('state', '', 'reconnect scheduled kind=trainer attempt=1 delay=2000'),
  ];
  const checks = D100.assess(step, ctx(entries));
  assert.equal(checks.find(function (c) { return c.id === 'back'; }).ok, false);
  assert.equal(checks.find(function (c) { return c.id === 'control'; }).ok, false);
  assert.equal(D100.allPassed(checks), false);
});

test('buildReport keeps the checks and the log verbatim', function () {
  const report = D100.buildReport({
    version: '0.9.0',
    startedAt: '2026-12-24T10:00:00.000Z',
    userAgent: 'test',
    trainer: 'VAN RYSEL D100',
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
  assert.equal(report.kind, 'd100-verification');
  assert.equal(report.version, '0.9.0');
  assert.equal(report.steps.length, 1);
  assert.equal(report.steps[0].checks[0].ok, true);
  assert.match(report.log, /gatt connected/);
  assert.match(report.finishedAt, /^\d{4}-/);
});

test('stepById returns null for an unknown step', function () {
  assert.equal(D100.stepById('nope'), null);
});
