/*
 * FTMS protocol helpers.
 *
 * Pure functions with no DOM access, so the same file runs in the browser
 * and under Node for the tests. Layouts follow the Bluetooth SIG Fitness
 * Machine Service 1.0 specification and the GATT characteristic
 * definitions: Indoor Bike Data (0x2AD2), Fitness Machine Control Point
 * (0x2AD9), Fitness Machine Status (0x2ADA), Heart Rate Measurement
 * (0x2A37), CSC Measurement (0x2A5B) and Cycling Power Measurement
 * (0x2A63).
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.FTMS = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  const SERVICE = {
    FTMS: 0x1826,
    HEART_RATE: 0x180d,
    CSC: 0x1816,
    POWER: 0x1818,
    DEVICE_INFO: 0x180a,
    BATTERY: 0x180f,
  };

  const CHAR = {
    FEATURE: 0x2acc,
    INDOOR_BIKE_DATA: 0x2ad2,
    TRAINING_STATUS: 0x2ad3,
    SPEED_RANGE: 0x2ad4,
    INCLINATION_RANGE: 0x2ad5,
    RESISTANCE_RANGE: 0x2ad6,
    HEART_RATE_RANGE: 0x2ad7,
    POWER_RANGE: 0x2ad8,
    CONTROL_POINT: 0x2ad9,
    STATUS: 0x2ada,
    HEART_RATE_MEASUREMENT: 0x2a37,
    CSC_MEASUREMENT: 0x2a5b,
    POWER_MEASUREMENT: 0x2a63,
    MANUFACTURER_NAME: 0x2a29,
    MODEL_NUMBER: 0x2a24,
    SERIAL_NUMBER: 0x2a25,
    FIRMWARE_REVISION: 0x2a26,
    BATTERY_LEVEL: 0x2a19,
  };

  const OPCODE = {
    REQUEST_CONTROL: 0x00,
    RESET: 0x01,
    SET_TARGET_RESISTANCE: 0x04,
    SET_TARGET_POWER: 0x05,
    START_RESUME: 0x07,
    STOP_PAUSE: 0x08,
    SET_SIM_PARAMS: 0x11,
    SPIN_DOWN: 0x13,
    RESPONSE: 0x80,
  };

  const RESULT = {
    SUCCESS: 0x01,
    OPCODE_NOT_SUPPORTED: 0x02,
    INVALID_PARAMETER: 0x03,
    OPERATION_FAILED: 0x04,
    CONTROL_NOT_PERMITTED: 0x05,
  };

  const RESULT_NAMES = {
    1: 'success',
    2: 'opcode not supported',
    3: 'invalid parameter',
    4: 'operation failed',
    5: 'control not permitted',
  };

  const OPCODE_NAMES = {
    0x00: 'request control',
    0x01: 'reset',
    0x02: 'set target speed',
    0x03: 'set target inclination',
    0x04: 'set target resistance',
    0x05: 'set target power',
    0x06: 'set target heart rate',
    0x07: 'start or resume',
    0x08: 'stop or pause',
    0x11: 'set indoor bike simulation parameters',
    0x12: 'set wheel circumference',
    0x13: 'spin down control',
    0x14: 'set targeted cadence',
  };

  // Fitness Machine Feature: bit -> name.
  const MACHINE_FEATURES = [
    'average speed', 'cadence', 'total distance', 'inclination', 'elevation gain', 'pace',
    'step count', 'resistance level', 'stride count', 'expended energy', 'heart rate',
    'metabolic equivalent', 'elapsed time', 'remaining time', 'power measurement',
    'force on belt', 'user data retention',
  ];

  const TARGET_FEATURES = [
    'speed target', 'inclination target', 'resistance target', 'power target',
    'heart rate target', 'expended energy target', 'step number target', 'stride number target',
    'distance target', 'training time target', 'two heart rate zones', 'three heart rate zones',
    'five heart rate zones', 'indoor bike simulation', 'wheel circumference', 'spin down',
    'targeted cadence',
  ];

  const STATUS_NAMES = {
    0x01: 'reset',
    0x02: 'stopped or paused by the user',
    0x03: 'stopped by the safety key',
    0x04: 'started or resumed by the user',
    0x05: 'target speed changed',
    0x06: 'target incline changed',
    0x07: 'target resistance level changed',
    0x08: 'target power changed',
    0x09: 'target heart rate changed',
    0x0a: 'targeted expended energy changed',
    0x0b: 'targeted number of steps changed',
    0x0c: 'targeted number of strides changed',
    0x0d: 'targeted distance changed',
    0x0e: 'targeted training time changed',
    0x0f: 'targeted time in two heart rate zones changed',
    0x10: 'targeted time in three heart rate zones changed',
    0x11: 'targeted time in five heart rate zones changed',
    0x12: 'indoor bike simulation parameters changed',
    0x13: 'wheel circumference changed',
    0x14: 'spin down status',
    0x15: 'targeted cadence changed',
    0xff: 'control permission lost',
  };

  // Fitness Machine Status 0x14 (Spin Down Status) parameter values.
  const SPIN_DOWN_STATES = {
    0x01: 'requested',
    0x02: 'success',
    0x03: 'error',
    0x04: 'intervention required',
  };

  const TRAINING_STATUS_NAMES = [
    'other', 'idle', 'warming up', 'low intensity interval', 'high intensity interval',
    'recovery interval', 'isometric', 'heart rate control', 'fitness test',
    'speed outside of control region (low)', 'speed outside of control region (high)',
    'cool down', 'watt control', 'manual mode (quick start)', 'pre-workout', 'post-workout',
  ];

  const INDOOR_BIKE_FLAGS = [
    [0, 'more data'],
    [1, 'average speed'],
    [2, 'instantaneous cadence'],
    [3, 'average cadence'],
    [4, 'total distance'],
    [5, 'resistance level'],
    [6, 'instantaneous power'],
    [7, 'average power'],
    [8, 'expended energy'],
    [9, 'heart rate'],
    [10, 'metabolic equivalent'],
    [11, 'elapsed time'],
    [12, 'remaining time'],
  ];

  function asView(data) {
    if (data instanceof DataView) return data;
    if (data instanceof ArrayBuffer) return new DataView(data);
    return new DataView(data.buffer, data.byteOffset, data.byteLength);
  }

  function clampInt(v, lo, hi) {
    v = Math.round(v);
    if (!Number.isFinite(v)) v = lo;
    return Math.min(hi, Math.max(lo, v));
  }

  /*
   * Indoor Bike Data. Fields appear in flag order; every field is optional
   * except the flags themselves. A packet that ends early is accepted: the
   * missing fields are simply not present.
   */
  function parseIndoorBikeData(data) {
    const dv = asView(data);
    if (dv.byteLength < 2) return null;
    const flags = dv.getUint16(0, true);
    const out = { flags: flags, present: {}, length: 2, truncated: false };
    let o = 2;
    const take = function (name, size, read) {
      if (o + size > dv.byteLength) return false;
      out[name] = read(o);
      out.present[name] = true;
      o += size;
      return true;
    };
    const u8 = function (p) { return dv.getUint8(p); };
    const u16 = function (p) { return dv.getUint16(p, true); };
    const i16 = function (p) { return dv.getInt16(p, true); };

    // Bit 0 is inverted: speed is present when the bit is clear.
    if (!(flags & 0x01)) take('speed', 2, function (p) { return u16(p) / 100; });
    if (flags & 0x02) take('avgSpeed', 2, function (p) { return u16(p) / 100; });
    if (flags & 0x04) take('cadence', 2, function (p) { return u16(p) / 2; });
    if (flags & 0x08) take('avgCadence', 2, function (p) { return u16(p) / 2; });
    if (flags & 0x10) take('distance', 3, function (p) { return u8(p) | (u8(p + 1) << 8) | (u8(p + 2) << 16); });
    if (flags & 0x20) take('resistance', 1, u8);
    if (flags & 0x40) take('power', 2, i16);
    if (flags & 0x80) take('avgPower', 2, i16);
    if (flags & 0x100) {
      // 0xFFFF (0xFF per minute) means the machine cannot calculate the value.
      take('energy', 2, function (p) { return u16(p) === 0xffff ? null : u16(p); });
      take('energyPerHour', 2, function (p) { return u16(p) === 0xffff ? null : u16(p); });
      take('energyPerMinute', 1, function (p) { return u8(p) === 0xff ? null : u8(p); });
    }
    if (flags & 0x200) take('heartRate', 1, u8);
    if (flags & 0x400) take('met', 1, function (p) { return u8(p) / 10; });
    if (flags & 0x800) take('elapsedTime', 2, u16);
    if (flags & 0x1000) take('remainingTime', 2, u16);

    out.length = o;
    out.truncated = o < dv.byteLength;
    return out;
  }

  // Names of the fields present in an Indoor Bike Data packet, for the raw
  // view. The speed is present when the more-data bit is clear.
  function describeIndoorBikeFlags(flags) {
    const names = [];
    if (!(flags & 0x01)) names.push('instantaneous speed');
    for (let i = 1; i < INDOOR_BIKE_FLAGS.length; i++) {
      const bit = INDOOR_BIKE_FLAGS[i][0];
      if (flags & (1 << bit)) names.push(INDOOR_BIKE_FLAGS[i][1]);
    }
    return names;
  }

  // Heart Rate Measurement.
  function parseHeartRate(data) {
    const dv = asView(data);
    if (dv.byteLength < 2) return null;
    const flags = dv.getUint8(0);
    const out = {
      flags: flags,
      heartRate: 0,
      contactSupported: !!(flags & 0x04),
      contact: null,
      energyExpended: null,
      rr: [],
      truncated: false,
    };
    let o = 1;
    if (flags & 0x01) {
      if (o + 2 > dv.byteLength) return null;
      out.heartRate = dv.getUint16(o, true);
      o += 2;
    } else {
      out.heartRate = dv.getUint8(o);
      o += 1;
    }
    if (out.contactSupported) out.contact = !!(flags & 0x02);
    if ((flags & 0x08) && o + 2 <= dv.byteLength) {
      out.energyExpended = dv.getUint16(o, true);
      o += 2;
    }
    if (flags & 0x10) {
      while (o + 2 <= dv.byteLength) {
        out.rr.push(dv.getUint16(o, true) / 1024);
        o += 2;
      }
    }
    out.truncated = o < dv.byteLength;
    return out;
  }

  // CSC Measurement: cumulative revolutions and event times in 1/1024 s.
  function parseCSC(data) {
    const dv = asView(data);
    if (dv.byteLength < 1) return null;
    const flags = dv.getUint8(0);
    const out = { flags: flags, wheelRevs: null, wheelTime: null, crankRevs: null, crankTime: null };
    let o = 1;
    if (flags & 0x01) {
      if (o + 6 > dv.byteLength) return null;
      out.wheelRevs = dv.getUint32(o, true);
      out.wheelTime = dv.getUint16(o + 4, true);
      o += 6;
    }
    if (flags & 0x02) {
      if (o + 4 > dv.byteLength) return null;
      out.crankRevs = dv.getUint16(o, true);
      out.crankTime = dv.getUint16(o + 2, true);
    }
    return out;
  }

  /*
   * Cycling Power Measurement: 16-bit flags, then instantaneous power as
   * sint16 watts. Every further field is present only when its flag bit is
   * set, in the order of the specification; bits 13-15 carry no field.
   */
  function parseCyclingPower(data) {
    const dv = asView(data);
    if (dv.byteLength < 4) return null;
    const flags = dv.getUint16(0, true);
    const out = { flags: flags, power: dv.getInt16(2, true), length: 4, truncated: false };
    let o = 4;
    if (flags & 0x0001) o += 1; // pedal power balance (uint8)
    if (flags & 0x0004) o += 2; // accumulated torque
    if (flags & 0x0010) o += 6; // wheel revolutions and event time
    if (flags & 0x0020) o += 4; // crank revolutions and event time
    if (flags & 0x0040) o += 4; // extreme force magnitudes
    if (flags & 0x0080) o += 4; // extreme torque magnitudes
    if (flags & 0x0100) o += 3; // extreme angles (two uint12)
    if (flags & 0x0200) o += 2; // top dead spot angle
    if (flags & 0x0400) o += 2; // bottom dead spot angle
    if (flags & 0x0800) o += 2; // accumulated energy
    out.length = Math.min(o, dv.byteLength);
    out.truncated = o < dv.byteLength;
    return out;
  }

  /*
   * Cadence from two consecutive crank samples. Both counters wrap, so the
   * difference is taken modulo their range.
   */
  function crankCadence(prev, next) {
    if (!prev || !next || prev.crankRevs == null || next.crankRevs == null) return null;
    const revs = (next.crankRevs - prev.crankRevs) & 0xffff;
    const ticks = (next.crankTime - prev.crankTime) & 0xffff;
    if (ticks === 0) return null;
    return revs / (ticks / 1024) * 60;
  }

  function bits(value, names) {
    const out = {};
    for (let i = 0; i < names.length; i++) out[names[i]] = !!(value & (1 << i));
    return out;
  }

  // Fitness Machine Feature: two 32-bit bit fields.
  function parseFeatures(data) {
    const dv = asView(data);
    const machineRaw = dv.byteLength >= 4 ? dv.getUint32(0, true) : 0;
    const targetRaw = dv.byteLength >= 8 ? dv.getUint32(4, true) : 0;
    return {
      machineRaw: machineRaw,
      targetRaw: targetRaw,
      machine: bits(machineRaw, MACHINE_FEATURES),
      target: bits(targetRaw, TARGET_FEATURES),
    };
  }

  function parseInclinationRange(data) {
    const dv = asView(data);
    if (dv.byteLength < 6) return null;
    return { min: dv.getInt16(0, true) / 10, max: dv.getInt16(2, true) / 10, inc: dv.getUint16(4, true) / 10 };
  }

  function parsePowerRange(data) {
    const dv = asView(data);
    if (dv.byteLength < 6) return null;
    return { min: dv.getInt16(0, true), max: dv.getInt16(2, true), inc: dv.getUint16(4, true) };
  }

  function parseSpeedRange(data) {
    const dv = asView(data);
    if (dv.byteLength < 6) return null;
    return { min: dv.getUint16(0, true) / 100, max: dv.getUint16(2, true) / 100, inc: dv.getUint16(4, true) / 100 };
  }

  function parseResistanceRange(data) {
    const dv = asView(data);
    if (dv.byteLength < 3) return null;
    return { min: dv.getUint8(0), max: dv.getUint8(1), inc: dv.getUint8(2) };
  }

  function readSimParams(dv, offset) {
    return {
      windSpeed: dv.getInt16(offset, true) / 1000, // m/s
      grade: dv.getInt16(offset + 2, true) / 100, // percent
      crr: dv.getUint8(offset + 4) / 10000,
      cw: dv.getUint8(offset + 5) / 100, // kg/m
    };
  }

  // Fitness Machine Status: an op code and an optional parameter.
  function parseStatus(data) {
    const dv = asView(data);
    if (dv.byteLength < 1) return null;
    const op = dv.getUint8(0);
    const out = { op: op, name: STATUS_NAMES[op] || 'unknown status', param: null };
    const rest = dv.byteLength - 1;
    switch (op) {
      case 0x02:
        if (rest >= 1) {
          const c = dv.getUint8(1);
          out.param = { control: c, controlName: c === 1 ? 'stop' : c === 2 ? 'pause' : 'unknown' };
        }
        break;
      case 0x05:
        if (rest >= 2) out.param = { speed: dv.getUint16(1, true) / 100 };
        break;
      case 0x06:
        if (rest >= 2) out.param = { incline: dv.getInt16(1, true) / 10 };
        break;
      case 0x07:
        if (rest >= 1) out.param = { resistance: dv.getUint8(1) / 10 };
        break;
      case 0x08:
        if (rest >= 2) out.param = { power: dv.getInt16(1, true) };
        break;
      case 0x09:
        if (rest >= 1) out.param = { heartRate: dv.getUint8(1) };
        break;
      case 0x12:
        if (rest >= 6) out.param = readSimParams(dv, 1);
        break;
      case 0x14:
        if (rest >= 1) {
          const value = dv.getUint8(1);
          out.param = {
            spinDown: value,
            spinDownState: SPIN_DOWN_STATES[value] || 'unknown',
          };
        }
        break;
      case 0x15:
        if (rest >= 2) out.param = { cadence: dv.getUint16(1, true) / 2 };
        break;
      default:
        if (rest > 0) out.param = { raw: hex(dv, 1) };
    }
    return out;
  }

  // Training Status: flags, a status byte and an optional string.
  function parseTrainingStatus(data) {
    const dv = asView(data);
    if (dv.byteLength < 2) return null;
    const flags = dv.getUint8(0);
    const status = dv.getUint8(1);
    const out = {
      flags: flags,
      status: status,
      name: TRAINING_STATUS_NAMES[status] || 'reserved',
      string: null,
    };
    if ((flags & 0x01) && dv.byteLength > 2) {
      const bytes = new Uint8Array(dv.buffer, dv.byteOffset + 2, dv.byteLength - 2);
      const end = bytes.indexOf(0);
      out.string = new TextDecoder().decode(end >= 0 ? bytes.subarray(0, end) : bytes);
    }
    return out;
  }

  // Indication on the control point: 0x80, request op code, result code.
  function parseControlResponse(data) {
    const dv = asView(data);
    if (dv.byteLength < 3 || dv.getUint8(0) !== OPCODE.RESPONSE) return null;
    const result = dv.getUint8(2);
    return {
      requestOp: dv.getUint8(1),
      requestName: OPCODE_NAMES[dv.getUint8(1)] || 'unknown',
      result: result,
      resultName: RESULT_NAMES[result] || 'unknown result',
      ok: result === RESULT.SUCCESS,
    };
  }

  function putInt16(bytes, offset, v) {
    const n = clampInt(v, -32768, 32767);
    bytes[offset] = n & 0xff;
    bytes[offset + 1] = (n >> 8) & 0xff;
  }

  function requestControl() {
    return new Uint8Array([OPCODE.REQUEST_CONTROL]);
  }

  function reset() {
    return new Uint8Array([OPCODE.RESET]);
  }

  function startResume() {
    return new Uint8Array([OPCODE.START_RESUME]);
  }

  // kind: 'stop' or 'pause'.
  function stopPause(kind) {
    return new Uint8Array([OPCODE.STOP_PAUSE, kind === 'stop' ? 0x01 : 0x02]);
  }

  // Target power in watts.
  function setTargetPower(watts) {
    const bytes = new Uint8Array(3);
    bytes[0] = OPCODE.SET_TARGET_POWER;
    putInt16(bytes, 1, watts);
    return bytes;
  }

  // Spin Down Control (0x13): 0x01 requests a spin down, 0x02 cancels one.
  // The result arrives on Fitness Machine Status 0x14, not as a value here.
  function spinDown(action) {
    return new Uint8Array([OPCODE.SPIN_DOWN, action === 'cancel' ? 0x02 : 0x01]);
  }

  // Target resistance level, unitless, 0 to 25.5 in steps of 0.1.
  function setTargetResistance(level) {
    return new Uint8Array([OPCODE.SET_TARGET_RESISTANCE, clampInt(level * 10, 0, 255)]);
  }

  /*
   * Indoor bike simulation: wind speed in m/s, grade in percent, rolling
   * resistance coefficient and wind resistance coefficient in kg/m.
   */
  function setSimulationParameters(windSpeed, grade, crr, cw) {
    const bytes = new Uint8Array(7);
    bytes[0] = OPCODE.SET_SIM_PARAMS;
    putInt16(bytes, 1, windSpeed * 1000);
    putInt16(bytes, 3, grade * 100);
    bytes[5] = clampInt(crr * 10000, 0, 255);
    bytes[6] = clampInt(cw * 100, 0, 255);
    return bytes;
  }

  // Hex dump of a packet, for the raw view.
  function hex(data, from) {
    const dv = asView(data);
    const start = from || 0;
    let s = '';
    for (let i = start; i < dv.byteLength; i++) {
      if (i > start) s += ' ';
      s += dv.getUint8(i).toString(16).padStart(2, '0');
    }
    return s;
  }

  return {
    SERVICE: SERVICE,
    CHAR: CHAR,
    OPCODE: OPCODE,
    OPCODE_NAMES: OPCODE_NAMES,
    RESULT: RESULT,
    MACHINE_FEATURES: MACHINE_FEATURES,
    TARGET_FEATURES: TARGET_FEATURES,
    SPIN_DOWN_STATES: SPIN_DOWN_STATES,
    parseIndoorBikeData: parseIndoorBikeData,
    describeIndoorBikeFlags: describeIndoorBikeFlags,
    parseHeartRate: parseHeartRate,
    parseCSC: parseCSC,
    parseCyclingPower: parseCyclingPower,
    crankCadence: crankCadence,
    parseFeatures: parseFeatures,
    parseInclinationRange: parseInclinationRange,
    parsePowerRange: parsePowerRange,
    parseSpeedRange: parseSpeedRange,
    parseResistanceRange: parseResistanceRange,
    parseStatus: parseStatus,
    parseTrainingStatus: parseTrainingStatus,
    parseControlResponse: parseControlResponse,
    requestControl: requestControl,
    reset: reset,
    startResume: startResume,
    stopPause: stopPause,
    setTargetPower: setTargetPower,
    spinDown: spinDown,
    setTargetResistance: setTargetResistance,
    setSimulationParameters: setSimulationParameters,
    hex: hex,
  };
});
