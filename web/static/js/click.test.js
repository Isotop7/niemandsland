// Run with: node --test web/static/js/click.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const Click = require('./click.js');

const RIDE = [0x52, 0x69, 0x64, 0x65, 0x4f, 0x6e];
const V1_IDLE = [0x37, 0x08, 0x01, 0x10, 0x01];
const V1_PLUS = [0x37, 0x08, 0x00, 0x10, 0x01];
const V1_MINUS = [0x37, 0x08, 0x01, 0x10, 0x00];
const V1_BOTH = [0x37, 0x08, 0x00, 0x10, 0x00];
const V2_IDLE = [0x23, 0x08, 0xff, 0xff, 0xff, 0xff, 0x0f];
const V2_PLUS = [0x23, 0x08, 0xff, 0xdf, 0xff, 0xff, 0x0f];
const V2_MINUS = [0x23, 0x08, 0xff, 0xfd, 0xff, 0xff, 0x0f];
const V2_BOTH = [0x23, 0x08, 0xff, 0xdd, 0xff, 0xff, 0x0f];

test('v1 frames decode plus and minus by field', function () {
  assert.deepEqual(Click.parse(V1_IDLE), { version: 'v1', plus: false, minus: false });
  assert.deepEqual(Click.parse(V1_PLUS), { version: 'v1', plus: true, minus: false });
  assert.deepEqual(Click.parse(V1_MINUS), { version: 'v1', plus: false, minus: true });
  assert.deepEqual(Click.parse(V1_BOTH), { version: 'v1', plus: true, minus: true });
});

test('v1 omitted fields follow the protobuf enum default ON', function () {
  assert.deepEqual(Click.parse([0x37, 0x08, 0x01]), { version: 'v1', plus: false, minus: true });
  assert.deepEqual(Click.parse([0x37, 0x10, 0x01]), { version: 'v1', plus: true, minus: false });
});

test('v2 varint bitmask is active-low for plus and minus', function () {
  assert.deepEqual(Click.parse(V2_IDLE), { version: 'v2', plus: false, minus: false });
  assert.deepEqual(Click.parse(V2_PLUS), { version: 'v2', plus: true, minus: false });
  assert.deepEqual(Click.parse(V2_MINUS), { version: 'v2', plus: false, minus: true });
  assert.deepEqual(Click.parse(V2_BOTH), { version: 'v2', plus: true, minus: true });
});

test('device generation comes from the frame type, not the name', function () {
  assert.equal(Click.parse(new DataView(Uint8Array.from(V1_PLUS).buffer)).version, 'v1');
  assert.equal(Click.parse(new DataView(Uint8Array.from(V2_PLUS).buffer)).version, 'v2');
});

test('unknown, empty and malformed frames are ignored', function () {
  assert.equal(Click.parse([0x15]), null);
  assert.equal(Click.parse([0x19, 0x10, 0x64]), null);
  assert.equal(Click.parse([0x23]), null, 'v2 without ButtonMap');
  assert.equal(Click.parse([0x23, 0x08, 0xff]), null, 'truncated varint');
  assert.equal(Click.parse([0x37, 0x08, 0x80]), null, 'truncated v1 varint');
  assert.equal(Click.parse([0x07, 0x08]), null, 'Play frames are not clicks');
  assert.equal(Click.parse([]), null);
  assert.equal(Click.parse(null), null);
});

test('battery notification reads field 2', function () {
  assert.equal(Click.parseBattery([0x19, 0x10, 0x64]), 100);
  assert.equal(Click.parseBattery([0x19, 0x10, 0x2a]), 42);
  assert.equal(Click.parseBattery([0x19, 0x10, 0x65]), null, 'over 100 percent');
  assert.equal(Click.parseBattery([0x19, 0x08, 0x64]), null, 'field 1 is not the Click v2 level');
  assert.equal(Click.parseBattery([0x23, 0x08, 0xff]), null);
});

test('handshake replies identify v1 and v2', function () {
  assert.equal(Click.parseHandshakeReply(RIDE.concat([0x01, 0x03])), 'v1');
  assert.equal(Click.parseHandshakeReply(RIDE.concat([0x02, 0x03])), 'v2');
  assert.equal(Click.parseHandshakeReply(RIDE.concat([0x01, 0x04])), null, 'Play reply');
  assert.equal(Click.parseHandshakeReply(RIDE.concat([0x03, 0x03])), null);
  assert.equal(Click.parseHandshakeReply(RIDE), null, 'short reply');
  assert.equal(Click.parseHandshakeReply([0x00, 0x69, 0x64, 0x65, 0x4f, 0x6e, 0x01, 0x03]), null);
});

test('repeated state snapshots produce one press per edge', function () {
  const tracker = Click.createTracker();
  assert.deepEqual(tracker.update(V1_PLUS), ['plus'], 'first pressed frame is a press');
  assert.deepEqual(tracker.update(V1_PLUS), [], 'held repeat');
  assert.deepEqual(tracker.update(V1_PLUS), [], 'held repeat');
  assert.deepEqual(tracker.update(V1_IDLE), [], 'release');
  assert.deepEqual(tracker.update(V1_PLUS), ['plus'], 'pressed again');

  assert.deepEqual(tracker.update(V1_MINUS), ['minus']);
  assert.deepEqual(tracker.update(V1_IDLE), []);
  assert.deepEqual(tracker.update(V1_BOTH), ['plus', 'minus']);
  assert.deepEqual(tracker.update(V2_PLUS), [], 'v2 plus is still held, minus released');
  assert.deepEqual(tracker.update(V2_IDLE), []);
  assert.deepEqual(tracker.update(V2_PLUS), ['plus']);
});

test('left puck relaying the right button map is deduplicated', function () {
  const tracker = Click.createTracker();
  tracker.update(V2_IDLE);
  assert.deepEqual(tracker.update(V2_PLUS), ['plus']);
  assert.deepEqual(tracker.update(V2_PLUS), [], 'relayed frame from the other puck');
});

test('reset starts from a fresh released baseline', function () {
  const tracker = Click.createTracker();
  tracker.update(V1_PLUS);
  tracker.reset();
  assert.deepEqual(tracker.update(V1_PLUS), ['plus']);
});
