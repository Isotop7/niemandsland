// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const BLELog = require('./blelog.js');

function view(bytes) {
  return new DataView(Uint8Array.from(bytes).buffer);
}

function fakeStorage(initial) {
  const data = Object.assign({}, initial);
  return {
    data: data,
    getItem: function (key) {
      return Object.prototype.hasOwnProperty.call(data, key) ? data[key] : null;
    },
    setItem: function (key, value) {
      data[key] = String(value);
    },
  };
}

function clock(start) {
  let t = start || 1000;
  const fn = function () {
    return t;
  };
  fn.tick = function (ms) {
    t += ms;
  };
  return fn;
}

function log(opts) {
  return BLELog.create(Object.assign({ storage: fakeStorage(), now: clock() }, opts));
}

test('off by default and add is a no-op', function () {
  const l = log();
  let calls = 0;
  l.on(function () { calls += 1; });
  assert.equal(l.enabled(), false);
  assert.equal(l.add('bike', 'rx', view([0x74]), 'packet'), false);
  assert.equal(l.size(), 0);
  assert.equal(calls, 0);
});

test('the key is persisted when the toggle changes', function () {
  const storage = fakeStorage();
  const l = BLELog.create({ storage: storage, now: clock() });
  assert.equal(l.setEnabled(true), true);
  assert.equal(storage.getItem(BLELog.KEY), '1');
  assert.equal(l.enabled(), true);
  assert.equal(l.setEnabled(false), false);
  assert.equal(storage.getItem(BLELog.KEY), '0');
  l.setEnabled(true);
  assert.equal(BLELog.create({ storage: storage }).enabled(), true);
});

test('storage that throws does not break the log', function () {
  const storage = {
    getItem: function () { throw new Error('blocked'); },
    setItem: function () { throw new Error('blocked'); },
  };
  const l = BLELog.create({ storage: storage, now: clock() });
  assert.equal(l.enabled(), false);
  assert.equal(l.setEnabled(true), true);
  assert.equal(l.add('state', '', null, 'connected'), true);
});

test('hex from a DataView, a typed array, a hex string and null', function () {
  const l = log();
  l.setEnabled(true);
  l.add('bike', 'rx', view([0x74, 0x09, 0x0a]), 'packet');
  l.add('bike', 'rx', Uint8Array.from([0xff, 0x00]), 'typed');
  l.add('control', 'tx', '11 00 00', 'simulation');
  l.add('state', '', null, 'connected');
  const lines = l.entries().map(function (e) { return e.line; });
  assert.equal(lines[0], 'bike      rx 74 09 0a packet');
  assert.equal(lines[1], 'bike      rx ff 00 typed');
  assert.equal(lines[2], 'control   tx 11 00 00 simulation');
  assert.equal(lines[3], 'state     -- connected');
});

test('fields render hex for known keys and drop objects', function () {
  const l = log();
  l.setEnabled(true);
  l.add('bike', 'rx', view([0x74]), 'indoor bike data', {
    flags: 0x0974,
    speed: 31.25,
    cadence: 86,
    present: { speed: true },
    heartRate: null,
    ok: true,
    name: 'Van Rysel',
    skipped: undefined,
  });
  assert.equal(
    l.entries()[0].line,
    "bike      rx 74 indoor bike data flags=0x0974 speed=31.25 cadence=86 heartRate=null ok=true name='Van Rysel'"
  );
});

test('the stream ring wraps and the event ring survives it', function () {
  const l = log({ streamCap: 3, eventCap: 2 });
  l.setEnabled(true);
  l.add('control', '', null, 'before');
  for (let i = 0; i < 5; i++) l.add('bike', 'rx', view([i]), 'packet ' + i);
  l.add('error', '', null, 'after');
  assert.deepEqual(l.dropped(), { stream: 2, events: 0 });
  const lines = l.entries().map(function (e) { return e.line; });
  assert.equal(lines.length, 5);
  assert.equal(lines[0], 'control   -- before');
  assert.equal(lines[1], 'bike      rx 02 packet 2');
  assert.equal(lines[2], 'bike      rx 03 packet 3');
  assert.equal(lines[3], 'bike      rx 04 packet 4');
  assert.equal(lines[4], 'error     -- after');
});

test('entries merge both rings in sequence order', function () {
  const l = log();
  l.setEnabled(true);
  l.add('bike', 'rx', view([1]), 'one');
  l.add('state', '', null, 'two');
  l.add('bike', 'rx', view([2]), 'three');
  assert.deepEqual(l.entries().map(function (e) { return e.seq; }), [1, 2, 3]);
});

test('tail returns the newest matches, oldest first', function () {
  const l = log();
  l.setEnabled(true);
  l.add('control', 'tx', '01', 'a');
  l.add('bike', 'rx', view([2]), 'b');
  l.add('control', 'rx', '80', 'c');
  l.add('control', 'tx', '02', 'd');
  assert.deepEqual(l.tail({ group: 'control' }, 2).map(function (e) { return e.seq; }), [3, 4]);
  assert.deepEqual(l.tail({ group: 'notify' }, 5).map(function (e) { return e.seq; }), [2]);
  assert.deepEqual(l.tail({ group: 'lifecycle' }, 5).map(function (e) { return e.seq; }), []);
  assert.deepEqual(l.tail({ dir: 'tx' }, 1).map(function (e) { return e.seq; }), [4]);
  assert.deepEqual(l.tail({ group: 'all' }, 2).map(function (e) { return e.seq; }), [3, 4]);
});

test('format adds a stamp and the delta to the previous entry', function () {
  const now = clock(Date.UTC(2026, 0, 1, 10, 0, 0, 120));
  const l = BLELog.create({ storage: fakeStorage(), now: now });
  l.setEnabled(true);
  l.add('bike', 'rx', view([1]), 'first');
  now.tick(250);
  l.add('bike', 'rx', view([2]), 'second');
  const list = l.entries();
  const at = new Date(list[0].t);
  const stamp = String(at.getHours()).padStart(2, '0') + ':00:00.120';
  assert.match(l.format(list[0], null), new RegExp('^' + stamp + ' +' + ' ' + 'bike'));
  assert.match(l.format(list[1], list[0].t), /^\d\d:00:00\.370 \+250 +bike/);
});

test('toText carries a header and the counts', function () {
  const l = log();
  l.setEnabled(true);
  l.add('bike', 'rx', view([0x74, 0x09]), 'packet');
  for (let i = 0; i < 3; i++) l.add('bike', 'rx', view([i]), 'later');
  const text = l.toText();
  const lines = text.trim().split('\n');
  assert.equal(lines[0], '# niemandsland bluetooth log');
  assert.match(lines[2], /# entries 4 \(dropped 0\)/);
  assert.match(lines[3], /^# columns: /);
  assert.match(text, /74 09 packet/);
  assert.equal(l.toText({ group: 'control' }).trim().split('\n').length, 4);
});

test('clear empties both rings and the dropped counters', function () {
  const l = log({ streamCap: 1 });
  l.setEnabled(true);
  let calls = 0;
  l.on(function () { calls += 1; });
  l.add('bike', 'rx', view([1]), 'one');
  l.add('bike', 'rx', view([2]), 'two');
  l.add('state', '', null, 'three');
  l.clear();
  assert.equal(l.size(), 0);
  assert.deepEqual(l.dropped(), { stream: 0, events: 0 });
  assert.equal(l.tail(null, 10).length, 0);
  assert.ok(calls >= 4);
});

test('stats reports caps and counts', function () {
  const l = log({ streamCap: 4, eventCap: 2 });
  l.setEnabled(true);
  l.add('bike', 'rx', view([1]), 'one');
  assert.deepEqual(l.stats(), {
    enabled: true,
    entries: 1,
    droppedStream: 0,
    droppedEvents: 0,
    streamCap: 4,
    eventCap: 2,
  });
});

test('toJSON writes a header line and one entry per line', function () {
  const l = log();
  l.setEnabled(true);
  l.add('bike', 'rx', view([0x74]), 'packet');
  const rows = l.toJSON().trim().split('\n');
  assert.equal(rows.length, 2);
  const head = JSON.parse(rows[0]);
  assert.equal(head.app, 'niemandsland');
  assert.equal(head.entries, 1);
  assert.equal(JSON.parse(rows[1]).kind, 'bike');
});
