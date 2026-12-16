/*
 * Zwift Click protocol helpers.
 *
 * Pure functions with no DOM or Bluetooth access, so the same file runs in
 * the browser and under Node. The Click v1 reports ClickKeyPadStatus (0x37:
 * field 1 plus, field 2 minus, 0 pressed). The Click v2 reports
 * RideKeyPadStatus (0x23: field 1 ButtonMap, active-low; plus 0x1000, minus
 * 0x100). Both repeat their full state several times a second, so presses
 * are derived from state changes rather than notifications.
 *
 * The left v2 puck is locked until Zwift signs its daily challenge; the
 * right puck works alone and relays the same button map. A Click and the
 * trainer cannot be connected to two hosts at once, and Web Bluetooth needs
 * one user gesture per page load.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.Click = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  const SERVICE = {
    PRIMARY: '0000fc82-0000-1000-8000-00805f9b34fb',
    FALLBACK: '00000001-19ca-4651-86e5-fa29dcdd09d1',
  };

  const CHAR = {
    ASYNC: '00000002-19ca-4651-86e5-fa29dcdd09d1',
    SYNC_RX: '00000003-19ca-4651-86e5-fa29dcdd09d1',
    SYNC_TX: '00000004-19ca-4651-86e5-fa29dcdd09d1',
  };

  const FRAME = {
    CLICK_V1: 0x37,
    RIDE: 0x23,
    BATTERY: 0x19,
  };

  const BUTTON_MASK = {
    PLUS: 0x1000,
    MINUS: 0x100,
  };

  const RIDE_ON = [0x52, 0x69, 0x64, 0x65, 0x4f, 0x6e];
  const V2_FINALIZE = [0xff, 0x04, 0x00];

  function toBytes(value) {
    if (value instanceof Uint8Array) return value;
    if (value instanceof DataView) return new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
    if (value instanceof ArrayBuffer) return new Uint8Array(value);
    if (Array.isArray(value)) return Uint8Array.from(value);
    return null;
  }

  function readVarint(bytes, pos) {
    let value = 0;
    let scale = 1;
    for (let i = 0; i < 5; i++) {
      if (pos >= bytes.length) return null;
      const byte = bytes[pos++];
      value += (byte & 0x7f) * scale;
      if ((byte & 0x80) === 0) return { value: value, next: pos };
      scale *= 128;
    }
    return null;
  }

  // Walk the protobuf fields and hand each varint to the caller. Returns
  // null for any field that leaves the packet or uses an unknown wire type.
  function fields(bytes, start, onVarint) {
    let pos = start;
    while (pos < bytes.length) {
      const tag = readVarint(bytes, pos);
      if (!tag) return false;
      pos = tag.next;
      const field = Math.floor(tag.value / 8);
      const wire = tag.value % 8;
      if (wire === 0) {
        const val = readVarint(bytes, pos);
        if (!val) return false;
        pos = val.next;
        if (field > 0) onVarint(field, val.value);
      } else if (wire === 1) {
        pos += 8;
      } else if (wire === 2) {
        const len = readVarint(bytes, pos);
        if (!len) return false;
        pos = len.next + len.value;
      } else if (wire === 5) {
        pos += 4;
      } else {
        return false;
      }
      if (pos > bytes.length) return false;
    }
    return true;
  }

  function parseV1(bytes) {
    // Protobuf default for the enum is ON (0), so an omitted field is pressed.
    const state = { 1: 0, 2: 0 };
    const ok = fields(bytes, 1, function (field, value) {
      if (field === 1 || field === 2) state[field] = value;
    });
    if (!ok) return null;
    return {
      version: 'v1',
      plus: state[1] === 0,
      minus: state[2] === 0,
    };
  }

  function parseRide(bytes) {
    let map = null;
    const ok = fields(bytes, 1, function (field, value) {
      if (field === 1 && map === null) map = value;
    });
    if (!ok || map === null) return null;
    return {
      version: 'v2',
      plus: (map & BUTTON_MASK.PLUS) === 0,
      minus: (map & BUTTON_MASK.MINUS) === 0,
    };
  }

  function parse(input) {
    const bytes = toBytes(input);
    if (!bytes || bytes.length < 1) return null;
    if (bytes[0] === FRAME.CLICK_V1) return parseV1(bytes);
    if (bytes[0] === FRAME.RIDE) return parseRide(bytes);
    return null;
  }

  function parseBattery(input) {
    const bytes = toBytes(input);
    if (!bytes || bytes.length < 1 || bytes[0] !== FRAME.BATTERY) return null;
    let level = null;
    const ok = fields(bytes, 1, function (field, value) {
      if (field === 2 && value <= 100) level = value;
    });
    return ok ? level : null;
  }

  function parseHandshakeReply(input) {
    const bytes = toBytes(input);
    if (!bytes || bytes.length < RIDE_ON.length + 2) return null;
    for (let i = 0; i < RIDE_ON.length; i++) {
      if (bytes[i] !== RIDE_ON[i]) return null;
    }
    const major = bytes[RIDE_ON.length];
    const minor = bytes[RIDE_ON.length + 1];
    if (minor !== 0x03) return null;
    if (major === 0x01) return 'v1';
    if (major === 0x02) return 'v2';
    return null;
  }

  /*
   * One press per released -> pressed edge. The first snapshot is compared
   * with the released state, so a press that wakes the device is delivered.
   * Keeping the tracker across an automatic reconnect suppresses a button
   * that is still held from firing again; a fresh manual connection resets it.
   */
  function createTracker() {
    let last = null;
    return {
      update: function (input) {
        const snapshot = parse(input);
        if (!snapshot) return [];
        const prev = last || { plus: false, minus: false };
        const presses = [];
        if (!prev.plus && snapshot.plus) presses.push('plus');
        if (!prev.minus && snapshot.minus) presses.push('minus');
        last = snapshot;
        return presses;
      },
      reset: function () {
        last = null;
      },
    };
  }

  return {
    SERVICE: SERVICE,
    CHAR: CHAR,
    FRAME: FRAME,
    BUTTON_MASK: BUTTON_MASK,
    RIDE_ON: RIDE_ON,
    V2_FINALIZE: V2_FINALIZE,
    parse: parse,
    parseBattery: parseBattery,
    parseHandshakeReply: parseHandshakeReply,
    createTracker: createTracker,
  };
});
