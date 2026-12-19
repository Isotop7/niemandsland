// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const FTMS = require('./ftms.js');

function view(bytes) {
  return new DataView(Uint8Array.from(bytes).buffer);
}

// Indoor Bike Data: speed, cadence, distance, power, energy, heart rate, elapsed time.
const FULL_FLAGS = 0x04 | 0x10 | 0x40 | 0x100 | 0x200 | 0x800;
const FULL = [
  0x54, 0x0b, // flags 0x0b54
  0xb8, 0x0b, // speed 30.00 km/h
  0xb4, 0x00, // cadence 90 rpm
  0x40, 0xe2, 0x01, // distance 123456 m
  0xfa, 0x00, // power 250 W
  0x7b, 0x00, // total energy 123 kcal
  0x58, 0x02, // energy per hour 600 kcal
  0x0a, // energy per minute 10 kcal
  0x91, // heart rate 145 bpm
  0x10, 0x0e, // elapsed time 3600 s
];

test('indoor bike data: speed only', () => {
  const d = FTMS.parseIndoorBikeData(view([0x00, 0x00, 0xc4, 0x09]));
  assert.equal(d.flags, 0);
  assert.equal(d.speed, 25);
  assert.deepEqual(d.present, { speed: true });
  assert.equal(d.truncated, false);
});

test('indoor bike data: every field in flag order', () => {
  const d = FTMS.parseIndoorBikeData(view(FULL));
  assert.equal(d.flags, FULL_FLAGS);
  assert.equal(d.speed, 30);
  assert.equal(d.cadence, 90);
  assert.equal(d.distance, 123456);
  assert.equal(d.power, 250);
  assert.equal(d.energy, 123);
  assert.equal(d.energyPerHour, 600);
  assert.equal(d.energyPerMinute, 10);
  assert.equal(d.heartRate, 145);
  assert.equal(d.elapsedTime, 3600);
  assert.equal(d.length, FULL.length);
  assert.equal(d.truncated, false);
  for (const name of ['avgSpeed', 'avgCadence', 'resistance', 'avgPower', 'met', 'remainingTime']) {
    assert.equal(d.present[name], undefined, name + ' must be absent');
  }
});

test('indoor bike data: more-data bit hides the speed', () => {
  const d = FTMS.parseIndoorBikeData(view([0x41, 0x00, 0xfa, 0x00]));
  assert.equal(d.present.speed, undefined);
  assert.equal(d.power, 250);
});

test('indoor bike data: negative power', () => {
  const d = FTMS.parseIndoorBikeData(view([0x41, 0x00, 0xce, 0xff]));
  assert.equal(d.power, -50);
});

test('indoor bike data: resistance level is a raw byte', () => {
  const d = FTMS.parseIndoorBikeData(view([0x20, 0x00, 0x00, 0x00, 0x25]));
  assert.equal(d.resistance, 37);
  assert.equal(d.speed, 0);
});

test('indoor bike data: energy marked unavailable', () => {
  const d = FTMS.parseIndoorBikeData(view([0x01, 0x01, 0xff, 0xff, 0xff, 0xff, 0xff]));
  assert.equal(d.present.energy, true);
  assert.equal(d.energy, null);
  assert.equal(d.energyPerHour, null);
  assert.equal(d.energyPerMinute, null);
});

test('indoor bike data: truncated packet keeps what it has', () => {
  const d = FTMS.parseIndoorBikeData(view([0x54, 0x0b, 0xb8, 0x0b, 0xb4]));
  assert.equal(d.speed, 30);
  assert.equal(d.present.cadence, undefined);
  assert.equal(d.truncated, false);
  // A trailing byte that no flag explains is reported, not consumed.
  const extra = FTMS.parseIndoorBikeData(view([0x00, 0x00, 0xc4, 0x09, 0xff]));
  assert.equal(extra.speed, 25);
  assert.equal(extra.truncated, true);
});

test('indoor bike data: packets shorter than the flags', () => {
  assert.equal(FTMS.parseIndoorBikeData(view([])), null);
  assert.equal(FTMS.parseIndoorBikeData(view([0x00])), null);
});

test('indoor bike data: accepts ArrayBuffer and typed arrays', () => {
  const bytes = Uint8Array.from(FULL);
  assert.equal(FTMS.parseIndoorBikeData(bytes).power, 250);
  assert.equal(FTMS.parseIndoorBikeData(bytes.buffer).power, 250);
  // A view into a larger buffer must only read its own bytes.
  const padded = new Uint8Array(FULL.length + 4);
  padded.set(FULL, 2);
  const slice = padded.subarray(2, 2 + FULL.length);
  const d = FTMS.parseIndoorBikeData(slice);
  assert.equal(d.power, 250);
  assert.equal(d.truncated, false);
});

test('indoor bike flags description', () => {
  const names = FTMS.describeIndoorBikeFlags(FULL_FLAGS);
  assert.deepEqual(names.sort(), [
    'instantaneous speed', 'instantaneous cadence', 'total distance', 'instantaneous power',
    'expended energy', 'heart rate', 'elapsed time',
  ].sort());
  assert.deepEqual(FTMS.describeIndoorBikeFlags(0x01), []);
});

test('heart rate: 8-bit value', () => {
  const d = FTMS.parseHeartRate(view([0x00, 0x48]));
  assert.equal(d.heartRate, 72);
  assert.equal(d.contactSupported, false);
  assert.equal(d.contact, null);
  assert.equal(d.energyExpended, null);
  assert.deepEqual(d.rr, []);
});

test('heart rate: 16-bit value', () => {
  const d = FTMS.parseHeartRate(view([0x01, 0x2c, 0x01]));
  assert.equal(d.heartRate, 300);
});

test('heart rate: sensor contact', () => {
  assert.equal(FTMS.parseHeartRate(view([0x06, 0x48])).contact, true);
  assert.equal(FTMS.parseHeartRate(view([0x04, 0x48])).contact, false);
});

test('heart rate: energy and RR intervals', () => {
  const d = FTMS.parseHeartRate(view([0x18, 0x80, 0x2c, 0x01, 0x00, 0x04, 0x80, 0x03]));
  assert.equal(d.heartRate, 128);
  assert.equal(d.energyExpended, 300);
  assert.deepEqual(d.rr, [1, 0.875]);
});

test('heart rate: malformed packets', () => {
  assert.equal(FTMS.parseHeartRate(view([0x00])), null);
  assert.equal(FTMS.parseHeartRate(view([0x01, 0x2c])), null);
});

test('csc: crank only, wheel and crank', () => {
  const crank = FTMS.parseCSC(view([0x02, 0xe8, 0x03, 0x00, 0x02]));
  assert.equal(crank.wheelRevs, null);
  assert.equal(crank.crankRevs, 1000);
  assert.equal(crank.crankTime, 512);

  const both = FTMS.parseCSC(view([0x03, 0x70, 0x11, 0x01, 0x00, 0x00, 0x04, 0x0a, 0x00, 0x00, 0x08]));
  assert.equal(both.wheelRevs, 70000);
  assert.equal(both.wheelTime, 1024);
  assert.equal(both.crankRevs, 10);
  assert.equal(both.crankTime, 2048);

  assert.equal(FTMS.parseCSC(view([0x03, 0x00])), null);
  assert.equal(FTMS.parseCSC(view([])), null);
});

test('cycling power: instantaneous power only', () => {
  const d = FTMS.parseCyclingPower(view([0x00, 0x00, 0xfa, 0x00]));
  assert.equal(d.flags, 0);
  assert.equal(d.power, 250);
  assert.equal(d.length, 4);
  assert.equal(d.truncated, false);
});

test('cycling power: negative power and every optional field in flag order', () => {
  const neg = FTMS.parseCyclingPower(view([0x00, 0x00, 0xce, 0xff]));
  assert.equal(neg.power, -50);

  // Flags 0x0001 | 0x0004 | 0x0010 | 0x0020 | 0x0040 | 0x0080 | 0x0100 | 0x0200 | 0x0400 | 0x0800.
  const flags = 0x0FF5;
  const bytes = [flags & 0xff, flags >> 8, 0x2c, 0x01] // power 300 W
    .concat([0x32]) // pedal power balance
    .concat([0x00, 0x10]) // accumulated torque
    .concat([0x70, 0x11, 0x01, 0x00, 0x00, 0x04]) // wheel revs and event time
    .concat([0x0a, 0x00, 0x00, 0x08]) // crank revs and event time
    .concat([0xd0, 0x07, 0x00, 0x00]) // extreme force magnitudes
    .concat([0x20, 0x00, 0x00, 0x00]) // extreme torque magnitudes
    .concat([0x01, 0x20, 0x03]) // extreme angles
    .concat([0x5a, 0x00]) // top dead spot angle
    .concat([0x2c, 0x01]) // bottom dead spot angle
    .concat([0x88, 0x13]); // accumulated energy
  const d = FTMS.parseCyclingPower(view(bytes));
  assert.equal(d.power, 300);
  assert.equal(d.length, bytes.length);
  assert.equal(d.truncated, false);

  // A crank-only packet (the common pedal meter shape) skips nothing.
  const crank = FTMS.parseCyclingPower(view([0x20, 0x00, 0xf4, 0x01, 0x0a, 0x00, 0x00, 0x08]));
  assert.equal(crank.power, 500);
  assert.equal(crank.length, 8);
  assert.equal(crank.truncated, false);

  // A packet with extra bytes no flag explains is reported, not consumed.
  const extra = FTMS.parseCyclingPower(view([0x00, 0x00, 0xfa, 0x00, 0xff]));
  assert.equal(extra.power, 250);
  assert.equal(extra.truncated, true);

  // Short packets have no power to read.
  assert.equal(FTMS.parseCyclingPower(view([])), null);
  assert.equal(FTMS.parseCyclingPower(view([0x00, 0x00, 0xfa])), null);
  // Optional fields cut short still keep the power and the declared length.
  const cut = FTMS.parseCyclingPower(view([0x10, 0x00, 0xfa, 0x00, 0x01]));
  assert.equal(cut.power, 250);
  assert.equal(cut.length, 5);
});

test('csc: cadence from crank revolutions', () => {
  // One revolution in 510/1024 s is 120.47 rpm.
  const rpm = FTMS.crankCadence({ crankRevs: 100, crankTime: 1000 }, { crankRevs: 101, crankTime: 1510 });
  assert.ok(Math.abs(rpm - 120.47) < 0.01, 'got ' + rpm);
  // Counter wrap-around: 65535 -> 0 is one revolution in 535/1024 s.
  const wrapped = FTMS.crankCadence({ crankRevs: 65535, crankTime: 65000 }, { crankRevs: 0, crankTime: 65535 });
  assert.ok(Math.abs(wrapped - 114.84) < 0.01, 'got ' + wrapped);
  assert.equal(FTMS.crankCadence({ crankRevs: 1, crankTime: 5 }, { crankRevs: 1, crankTime: 5 }), null);
  assert.equal(FTMS.crankCadence(null, { crankRevs: 1, crankTime: 5 }), null);
  assert.equal(FTMS.crankCadence({ crankRevs: 1, crankTime: 5 }, { crankRevs: null, crankTime: 5 }), null);
});

test('features: machine and target bits', () => {
  const f = FTMS.parseFeatures(view([0x02, 0x40, 0x00, 0x00, 0x0c, 0x20, 0x00, 0x00]));
  assert.equal(f.machine.cadence, true);
  assert.equal(f.machine['power measurement'], true);
  assert.equal(f.machine['average speed'], false);
  assert.equal(f.target['resistance target'], true);
  assert.equal(f.target['power target'], true);
  assert.equal(f.target['indoor bike simulation'], true);
  assert.equal(f.target['speed target'], false);
});

test('features: short reads', () => {
  const none = FTMS.parseFeatures(view([]));
  assert.equal(none.machineRaw, 0);
  assert.equal(none.targetRaw, 0);
  const machineOnly = FTMS.parseFeatures(view([0x02, 0x00, 0x00, 0x00]));
  assert.equal(machineOnly.machine.cadence, true);
  assert.equal(machineOnly.targetRaw, 0);
});

test('supported ranges', () => {
  assert.deepEqual(FTMS.parseInclinationRange(view([0x9c, 0xff, 0x3c, 0x00, 0x01, 0x00])), { min: -10, max: 6, inc: 0.1 });
  assert.deepEqual(FTMS.parsePowerRange(view([0x00, 0x00, 0xd0, 0x07, 0x01, 0x00])), { min: 0, max: 2000, inc: 1 });
  assert.deepEqual(FTMS.parseSpeedRange(view([0x00, 0x00, 0x40, 0x1f, 0x0a, 0x00])), { min: 0, max: 80, inc: 0.1 });
  assert.deepEqual(FTMS.parseResistanceRange(view([0x00, 0x64, 0x01])), { min: 0, max: 100, inc: 1 });
  assert.equal(FTMS.parseInclinationRange(view([0x00, 0x00])), null);
  assert.equal(FTMS.parsePowerRange(view([0x00, 0x00, 0x00])), null);
  assert.equal(FTMS.parseSpeedRange(view([])), null);
  assert.equal(FTMS.parseResistanceRange(view([0x00, 0x01])), null);
});

test('fitness machine status', () => {
  const pause = FTMS.parseStatus(view([0x02, 0x02]));
  assert.equal(pause.name, 'stopped or paused by the user');
  assert.equal(pause.param.controlName, 'pause');
  assert.equal(FTMS.parseStatus(view([0x02, 0x01])).param.controlName, 'stop');

  assert.equal(FTMS.parseStatus(view([0x04])).name, 'started or resumed by the user');
  assert.equal(FTMS.parseStatus(view([0x06, 0x32, 0x00])).param.incline, 5);
  assert.equal(FTMS.parseStatus(view([0x07, 0x32])).param.resistance, 5);
  assert.equal(FTMS.parseStatus(view([0x08, 0xc8, 0x00])).param.power, 200);
  assert.equal(FTMS.parseStatus(view([0x05, 0xb8, 0x0b])).param.speed, 30);

  const sim = FTMS.parseStatus(view([0x12, 0x00, 0x00, 0xe8, 0x03, 0x28, 0x21]));
  assert.deepEqual(sim.param, { windSpeed: 0, grade: 10, crr: 0.004, cw: 0.33 });

  assert.equal(FTMS.parseStatus(view([0xff])).name, 'control permission lost');
  assert.equal(FTMS.parseStatus(view([0x77, 0x01, 0x02])).name, 'unknown status');
  assert.equal(FTMS.parseStatus(view([])), null);
});

test('training status', () => {
  const withString = FTMS.parseTrainingStatus(view([0x01, 0x02, 0x57, 0x61, 0x72, 0x6d, 0x00]));
  assert.equal(withString.name, 'warming up');
  assert.equal(withString.string, 'Warm');
  const plain = FTMS.parseTrainingStatus(view([0x00, 0x0d]));
  assert.equal(plain.name, 'manual mode (quick start)');
  assert.equal(plain.string, null);
  assert.equal(FTMS.parseTrainingStatus(view([0x00, 0x20])).name, 'reserved');
  assert.equal(FTMS.parseTrainingStatus(view([0x00])), null);
});

test('control point responses', () => {
  const ok = FTMS.parseControlResponse(view([0x80, 0x11, 0x01]));
  assert.equal(ok.ok, true);
  assert.equal(ok.requestOp, 0x11);
  assert.equal(ok.requestName, 'set indoor bike simulation parameters');

  const unsupported = FTMS.parseControlResponse(view([0x80, 0x05, 0x02]));
  assert.equal(unsupported.ok, false);
  assert.equal(unsupported.resultName, 'opcode not supported');

  const denied = FTMS.parseControlResponse(view([0x80, 0x00, 0x05]));
  assert.equal(denied.resultName, 'control not permitted');

  assert.equal(FTMS.parseControlResponse(view([0x80, 0x11])), null);
  assert.equal(FTMS.parseControlResponse(view([0x11, 0x11, 0x01])), null);
});

test('control point commands', () => {
  assert.deepEqual(Array.from(FTMS.requestControl()), [0x00]);
  assert.deepEqual(Array.from(FTMS.reset()), [0x01]);
  assert.deepEqual(Array.from(FTMS.startResume()), [0x07]);
  assert.deepEqual(Array.from(FTMS.stopPause('pause')), [0x08, 0x02]);
  assert.deepEqual(Array.from(FTMS.stopPause('stop')), [0x08, 0x01]);

  assert.deepEqual(Array.from(FTMS.setTargetPower(200)), [0x05, 0xc8, 0x00]);
  assert.deepEqual(Array.from(FTMS.setTargetPower(-5)), [0x05, 0xfb, 0xff]);
  assert.deepEqual(Array.from(FTMS.setTargetPower(40000)), [0x05, 0xff, 0x7f]);

  assert.deepEqual(Array.from(FTMS.setTargetResistance(5)), [0x04, 0x32]);
  assert.deepEqual(Array.from(FTMS.setTargetResistance(2.54)), [0x04, 0x19]);
  assert.deepEqual(Array.from(FTMS.setTargetResistance(30)), [0x04, 0xff]);
  assert.deepEqual(Array.from(FTMS.setTargetResistance(-1)), [0x04, 0x00]);
});

test('simulation parameters', () => {
  assert.deepEqual(Array.from(FTMS.setSimulationParameters(0, 3.25, 0.004, 0.33)),
    [0x11, 0x00, 0x00, 0x45, 0x01, 0x28, 0x21]);
  // -2500 and -250 as little-endian two's complement.
  assert.deepEqual(Array.from(FTMS.setSimulationParameters(-2.5, -2.5, 0.004, 0.33)),
    [0x11, 0x3c, 0xf6, 0x06, 0xff, 0x28, 0x21]);
  // Out-of-range values clamp to what the fields can carry.
  assert.deepEqual(Array.from(FTMS.setSimulationParameters(100, 400, 1, 10)),
    [0x11, 0xff, 0x7f, 0xff, 0x7f, 0xff, 0xff]);
  assert.deepEqual(Array.from(FTMS.setSimulationParameters(NaN, NaN, NaN, NaN)),
    [0x11, 0x00, 0x80, 0x00, 0x80, 0x00, 0x00]);
});

test('hex dump', () => {
  assert.equal(FTMS.hex(view([0x0e, 0x10, 0x00, 0xff])), '0e 10 00 ff');
  assert.equal(FTMS.hex(view([0x0e, 0x10, 0x00, 0xff]), 2), '00 ff');
  assert.equal(FTMS.hex(view([])), '');
});

test('uuid constants', () => {
  assert.equal(FTMS.SERVICE.FTMS, 0x1826);
  assert.equal(FTMS.SERVICE.HEART_RATE, 0x180d);
  assert.equal(FTMS.SERVICE.CSC, 0x1816);
  assert.equal(FTMS.SERVICE.POWER, 0x1818);
  assert.equal(FTMS.CHAR.INDOOR_BIKE_DATA, 0x2ad2);
  assert.equal(FTMS.CHAR.CONTROL_POINT, 0x2ad9);
  assert.equal(FTMS.CHAR.STATUS, 0x2ada);
  assert.equal(FTMS.CHAR.RESISTANCE_RANGE, 0x2ad6);
  assert.equal(FTMS.CHAR.HEART_RATE_MEASUREMENT, 0x2a37);
  assert.equal(FTMS.CHAR.CSC_MEASUREMENT, 0x2a5b);
  assert.equal(FTMS.CHAR.POWER_MEASUREMENT, 0x2a63);
});

test('spin down control and status', () => {
  assert.deepEqual(Array.from(FTMS.spinDown('start')), [0x13, 0x01]);
  assert.deepEqual(Array.from(FTMS.spinDown('cancel')), [0x13, 0x02]);

  const requested = FTMS.parseStatus(view([0x14, 0x01]));
  assert.equal(requested.name, 'spin down status');
  assert.equal(requested.param.spinDown, 1);
  assert.equal(requested.param.spinDownState, 'requested');
  assert.equal(FTMS.parseStatus(view([0x14, 0x02])).param.spinDownState, 'success');
  assert.equal(FTMS.parseStatus(view([0x14, 0x03])).param.spinDownState, 'error');
  assert.equal(FTMS.parseStatus(view([0x14, 0x04])).param.spinDownState, 'intervention required');
  assert.equal(FTMS.parseStatus(view([0x14, 0x09])).param.spinDownState, 'unknown');

  const bit = 1 << FTMS.TARGET_FEATURES.indexOf('spin down');
  const raw = new Uint8Array(8);
  raw[4] = bit & 0xff;
  raw[5] = (bit >> 8) & 0xff;
  raw[6] = (bit >> 16) & 0xff;
  raw[7] = (bit >> 24) & 0xff;
  assert.equal(FTMS.parseFeatures(view(Array.from(raw))).target['spin down'], true);
});
