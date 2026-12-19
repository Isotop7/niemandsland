/*
 * Bluetooth debug log: an opt-in, bounded capture of the GATT traffic that
 * ble.js sees. Notifications go into one ring and everything else (control
 * point, reads, connection lifecycle, errors) into a second, smaller one,
 * so packet spam can never push a timeout or a reconnect failure out.
 *
 * Pure and DOM-free, so it runs under node --test.
 */
(function (root, factory) {
  'use strict';
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.BLELog = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  const KEY = 'niemandsland.bleDebug';
  const STREAM_CAP = 60000;
  const EVENT_CAP = 10000;
  const STREAM_KINDS = ['bike', 'hr', 'csc', 'power', 'status', 'training'];
  const HEX_KEYS = ['flags', 'op', 'result', 'requestOp'];
  const STREAM_GROUP = STREAM_KINDS.slice();

  function pad2(n) {
    return String(n).padStart(2, '0');
  }

  function ring(cap) {
    return { items: new Array(cap), start: 0, count: 0, cap: cap, dropped: 0 };
  }

  // Oldest is at items[start]; a full ring overwrites it and moves start.
  function push(r, entry) {
    if (r.count < r.cap) {
      r.items[(r.start + r.count) % r.cap] = entry;
      r.count += 1;
      return;
    }
    r.items[r.start] = entry;
    r.start = (r.start + 1) % r.cap;
    r.dropped += 1;
  }

  // k is 0 for the oldest entry, count - 1 for the newest.
  function at(r, k) {
    return r.items[(r.start + k) % r.cap];
  }

  function each(r, fn) {
    for (let k = 0; k < r.count; k++) fn(at(r, k));
  }

  function bytesOf(value) {
    if (ArrayBuffer.isView(value)) {
      return new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
    }
    if (value && typeof value.byteLength === 'number') return new Uint8Array(value);
    return null;
  }

  function toHex(value) {
    if (value == null) return '';
    if (typeof value === 'string') return value.trim(); // already hex, as from FTMS.hex
    const bytes = bytesOf(value);
    if (!bytes) return '';
    let s = '';
    for (let i = 0; i < bytes.length; i++) {
      if (i) s += ' ';
      s += pad2(bytes[i].toString(16));
    }
    return s;
  }

  function field(key, value) {
    if (value === undefined) return null;
    if (value === null) return key + '=null';
    if (typeof value === 'boolean') return key + '=' + value;
    if (typeof value === 'number') {
      if (!Number.isFinite(value)) return key + '=' + value;
      if (HEX_KEYS.indexOf(key) >= 0) return key + '=0x' + value.toString(16).padStart(4, '0');
      if (Number.isInteger(value)) return key + '=' + value;
      return key + '=' + (Math.round(value * 100) / 100);
    }
    if (typeof value === 'string') {
      return key + '=' + (/\s/.test(value) ? "'" + value + "'" : value);
    }
    return null; // objects and arrays stay out of the line
  }

  function fieldsText(fields) {
    if (!fields) return '';
    let out = '';
    const keys = Object.keys(fields);
    for (let i = 0; i < keys.length; i++) {
      const pair = field(keys[i], fields[keys[i]]);
      if (pair) out += ' ' + pair;
    }
    return out;
  }

  function matches(entry, filter) {
    if (!filter) return true;
    if (filter.dir && entry.dir !== filter.dir) return false;
    const group = filter.group || 'all';
    if (group === 'all') return true;
    if (group === 'notify') return STREAM_GROUP.indexOf(entry.kind) >= 0;
    if (group === 'control') return entry.kind === 'control';
    return STREAM_GROUP.indexOf(entry.kind) < 0 && entry.kind !== 'control';
  }

  function defaultStorage() {
    try {
      return typeof globalThis !== 'undefined' ? globalThis.localStorage : null;
    } catch (err) {
      return null;
    }
  }

  function readStorage(storage) {
    try {
      return storage ? storage.getItem(KEY) : null;
    } catch (err) {
      return null;
    }
  }

  function writeStorage(storage, value) {
    try {
      if (storage) storage.setItem(KEY, value);
    } catch (err) {
      // Private mode or blocked storage: logging still works for this page.
    }
  }

  function create(opts) {
    const options = opts || {};
    const storage = options.storage === undefined ? defaultStorage() : options.storage;
    const now = options.now || function () { return Date.now(); };
    const stream = ring(options.streamCap || STREAM_CAP);
    const events = ring(options.eventCap || EVENT_CAP);
    const listeners = [];
    let enabled = readStorage(storage) === '1';
    let seq = 0;

    function notify() {
      for (let i = 0; i < listeners.length; i++) {
        try {
          listeners[i]();
        } catch (err) {
          // A broken listener must not break the log.
        }
      }
    }

    function add(kind, dir, value, text, fields) {
      if (!enabled) return false;
      const hex = toHex(value);
      let line = String(kind || '').padEnd(9) + ' ' + (dir || '--').padEnd(2);
      if (hex) line += ' ' + hex;
      if (text) line += ' ' + text;
      line += fieldsText(fields);
      seq += 1;
      const entry = { seq: seq, t: now(), kind: kind, dir: dir || '', line: line };
      push(STREAM_KINDS.indexOf(kind) >= 0 ? stream : events, entry);
      notify();
      return true;
    }

    function entries(filter) {
      const out = [];
      each(stream, function (e) { if (matches(e, filter)) out.push(e); });
      each(events, function (e) { if (matches(e, filter)) out.push(e); });
      out.sort(function (a, b) { return a.seq - b.seq; });
      return out;
    }

    // Newest first, walking both rings backwards; stops once n matches exist.
    function tail(filter, n) {
      const out = [];
      let s = stream.count - 1;
      let e = events.count - 1;
      while (out.length < (n || 0) && (s >= 0 || e >= 0)) {
        let fromStream;
        if (s < 0) fromStream = false;
        else if (e < 0) fromStream = true;
        else fromStream = at(stream, s).seq > at(events, e).seq;
        const entry = fromStream ? at(stream, s--) : at(events, e--);
        if (matches(entry, filter)) out.push(entry);
      }
      out.reverse();
      return out;
    }

    function format(entry, prevT) {
      const t = new Date(entry.t);
      const stamp = pad2(t.getHours()) + ':' + pad2(t.getMinutes()) + ':' + pad2(t.getSeconds()) + '.' + String(t.getMilliseconds()).padStart(3, '0');
      const delta = prevT == null ? '' : '+' + Math.max(0, entry.t - prevT);
      return stamp + ' ' + delta.padEnd(6) + ' ' + entry.line;
    }

    function toText(filter) {
      const list = entries(filter);
      const dropped = stream.dropped + events.dropped;
      const lines = [
        '# niemandsland bluetooth log',
        '# exported ' + new Date(now()).toISOString(),
        '# entries ' + list.length + ' (dropped ' + dropped + ')',
        '# columns: time delta kind dir hex text fields',
      ];
      let prev = null;
      for (let i = 0; i < list.length; i++) {
        lines.push(format(list[i], prev));
        prev = list[i].t;
      }
      return lines.join('\n') + '\n';
    }

    function toJSON(filter) {
      const list = entries(filter);
      const lines = [JSON.stringify({
        app: 'niemandsland',
        exported: new Date(now()).toISOString(),
        entries: list.length,
        dropped: stream.dropped + events.dropped,
      })];
      for (let i = 0; i < list.length; i++) lines.push(JSON.stringify(list[i]));
      return lines.join('\n') + '\n';
    }

    function setEnabled(on) {
      const next = !!on;
      if (next === enabled) return enabled;
      enabled = next;
      writeStorage(storage, next ? '1' : '0');
      notify();
      return enabled;
    }

    return {
      KEY: KEY,
      enabled: function () {
        return enabled;
      },
      setEnabled: setEnabled,
      add: add,
      on: function (fn) {
        if (typeof fn === 'function') listeners.push(fn);
      },
      entries: entries,
      tail: tail,
      format: format,
      toText: toText,
      toJSON: toJSON,
      clear: function () {
        stream.items = new Array(stream.cap);
        stream.start = 0;
        stream.count = 0;
        stream.dropped = 0;
        events.items = new Array(events.cap);
        events.start = 0;
        events.count = 0;
        events.dropped = 0;
        notify();
      },
      size: function () {
        return stream.count + events.count;
      },
      dropped: function () {
        return { stream: stream.dropped, events: events.dropped };
      },
      stats: function () {
        return {
          enabled: enabled,
          entries: stream.count + events.count,
          droppedStream: stream.dropped,
          droppedEvents: events.dropped,
          streamCap: stream.cap,
          eventCap: events.cap,
        };
      },
    };
  }

  // ble.js and the panel use one shared instance; create() stays available
  // for the tests. The instance is lazy so node never touches localStorage.
  let singleton = null;

  function instance() {
    if (!singleton) singleton = create({});
    return singleton;
  }

  const api = { KEY: KEY, create: create };
  ['enabled', 'setEnabled', 'add', 'on', 'entries', 'tail', 'format', 'toText', 'toJSON', 'clear', 'size', 'dropped', 'stats'].forEach(function (name) {
    api[name] = function () {
      return instance()[name].apply(instance(), arguments);
    };
  });
  return api;
});
