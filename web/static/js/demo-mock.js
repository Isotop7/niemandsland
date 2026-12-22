/*
 * Demo stand-in for Web Bluetooth.
 *
 * Loaded before the other scripts only in demo mode: defines a fake
 * navigator.bluetooth with a Van Rysel D100 trainer, a heart rate strap and
 * two Zwift Click pucks, so Connect and a ride work without hardware. The
 * mock mirrors e2e/mock-bluetooth.js; keep the two in step.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.DemoMock = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  function install() {
    const SVC = {
      FTMS: 0x1826, HRS: 0x180d, DIS: 0x180a,
      CLICK_PRIMARY: '0000fc82-0000-1000-8000-00805f9b34fb',
    };
    const CLICK = {
      ASYNC: '00000002-19ca-4651-86e5-fa29dcdd09d1',
      SYNC_RX: '00000003-19ca-4651-86e5-fa29dcdd09d1',
      SYNC_TX: '00000004-19ca-4651-86e5-fa29dcdd09d1',
    };
    const CH = {
      FEATURE: 0x2acc, BIKE: 0x2ad2, TRAINING: 0x2ad3, INCL: 0x2ad5, POWER_RANGE: 0x2ad8,
      CP: 0x2ad9, STATUS: 0x2ada, HRM: 0x2a37, MANUF: 0x2a29, MODEL: 0x2a24, FW: 0x2a26,
    };
    const state = { writes: [], devices: [], errors: [], faults: { dropResponse: {} } };
    window.__mock = state;

    function dv(bytes) { return new DataView(Uint8Array.from(bytes).buffer); }
    function text(s) { return new DataView(new TextEncoder().encode(s).buffer); }
    function u16(v) { return [v & 0xff, (v >> 8) & 0xff]; }

    function makeChar(uuid, opts) {
      const listeners = [];
      return {
        uuid: uuid,
        value: null,
        readValue: async function () { return opts.read ? opts.read() : dv([]); },
        startNotifications: async function () { if (opts.notify) opts.notify(this); },
        stopNotifications: async function () { if (opts.stopNotify) opts.stopNotify(this); },
        addEventListener: function (type, fn) { if (type === 'characteristicvaluechanged') listeners.push(fn); },
        removeEventListener: function (type, fn) {
          if (type !== 'characteristicvaluechanged') return;
          const idx = listeners.indexOf(fn);
          if (idx >= 0) listeners.splice(idx, 1);
        },
        writeValueWithResponse: async function (bytes) { if (opts.write) opts.write(bytes, this); },
        writeValueWithoutResponse: async function (bytes) { if (opts.write) opts.write(bytes, this); },
        writeValue: async function (bytes) { if (opts.write) opts.write(bytes, this); },
        _emit: function (view) { this.value = view; listeners.forEach(function (fn) { fn({ target: this }); }.bind(this)); },
      };
    }

    function trainerDevice() {
      const t = { grade: 0, crr: 0.004, cw: 0.374, running: false, distance: 0, elapsed: 0, energy: 0, power: 230, timer: null, maxGrade: 10 };
      const chars = {};
      chars[CH.FEATURE] = makeChar(CH.FEATURE, { read: function () {
        const machine = (1 << 1) | (1 << 2) | (1 << 3) | (1 << 7) | (1 << 9) | (1 << 14);
        const target = (1 << 2) | (1 << 3) | (1 << 13) | (1 << 15);
        return dv([].concat(u16(machine), u16(machine >> 16), u16(target), u16(target >> 16)));
      } });
      chars[CH.INCL] = makeChar(CH.INCL, { read: function () { return dv([].concat(u16(0xff9c), u16(100), u16(1))); } });
      chars[CH.POWER_RANGE] = makeChar(CH.POWER_RANGE, { read: function () { return dv([].concat(u16(0), u16(2000), u16(1))); } });
      chars[CH.BIKE] = makeChar(CH.BIKE, { notify: function (ch) {
        if (t.timer) return;
        t.timer = setInterval(function () {
          if (t.running) {
            const speed = (window.SIM && window.SIM.virtualSpeed) ? window.SIM.virtualSpeed(t.power, t.grade, 85, t.crr, t.cw) : 0;
            t.distance += speed * 0.25;
            t.elapsed += 0.25;
            t.energy += t.power * 0.25 / 1000;
            t.speed = speed;
          } else {
            t.speed = 0;
          }
          const kmh = Math.round((t.speed || 0) * 3.6 * 100);
          const dist = Math.round(t.distance);
          const energy = Math.round(t.energy);
          const packet = [0x74, 0x09]
            .concat(u16(kmh), u16(172), [dist & 0xff, (dist >> 8) & 0xff, (dist >> 16) & 0xff], [20],
              u16(t.running ? t.power : 0), u16(energy), u16(700), [12], u16(Math.round(t.elapsed)));
          ch._emit(dv(packet));
        }, 250);
      }, stopNotify: function () {
        if (t.timer) { clearInterval(t.timer); t.timer = null; }
      } });
      chars[CH.STATUS] = makeChar(CH.STATUS, {});
      chars[CH.TRAINING] = makeChar(CH.TRAINING, {});
      chars[CH.CP] = makeChar(CH.CP, { write: function (bytes, ch) {
        const b = Array.from(bytes);
        const op = b[0];
        state.writes.push({ op: op, bytes: b, at: Date.now() });
        let result = 0x01;
        if (op === 0x11) {
          const grade = ((b[3] | (b[4] << 8)) << 16 >> 16) / 100;
          if (Math.abs(grade) > t.maxGrade) result = 0x03;
          else { t.grade = grade; t.crr = b[5] / 10000; t.cw = b[6] / 100; }
        } else if (op === 0x07) { t.running = true; chars[CH.STATUS]._emit(dv([0x04])); }
        else if (op === 0x08) { t.running = false; chars[CH.STATUS]._emit(dv([0x02, b[1]])); }
        else if (op === 0x01) { t.running = false; t.grade = 0; }
        else if (op === 0x13 && b[1] === 0x01) {
          setTimeout(function () { chars[CH.STATUS]._emit(dv([0x14, 0x01])); }, 20);
          setTimeout(function () { chars[CH.STATUS]._emit(dv([0x14, 0x04])); }, 40);
          setTimeout(function () { chars[CH.STATUS]._emit(dv([0x14, 0x02])); }, 60);
        }
        setTimeout(function () {
          // A dropped indication stays swallowed, so the page hits its timeout.
          if (state.faults.dropResponse[op]) return;
          ch._emit(dv([0x80, op, result]));
        }, 5);
      } });
      const dis = {};
      dis[CH.MANUF] = makeChar(CH.MANUF, { read: function () { return text('Van Rysel'); } });
      dis[CH.MODEL] = makeChar(CH.MODEL, { read: function () { return text('D100'); } });
      dis[CH.FW] = makeChar(CH.FW, { read: function () { return text('1.2.3'); } });
      return makeDevice('VAN RYSEL D100', function (uuid) {
        if (uuid === SVC.FTMS) return chars;
        if (uuid === SVC.DIS) return dis;
        throw new Error('service ' + uuid.toString(16) + ' not found');
      }, t);
    }

    function hrDevice() {
      let timer = null;
      const chars = {};
      chars[CH.HRM] = makeChar(CH.HRM, { notify: function (ch) {
        if (timer) return;
        let n = 0;
        timer = setInterval(function () { n++; ch._emit(dv([0x00, Math.round(141 + 8 * Math.sin(n / 9))])); }, 1000);
      }, stopNotify: function () {
        if (timer) { clearInterval(timer); timer = null; }
      } });
      return makeDevice('HRM-Dual', function (uuid) {
        if (uuid === SVC.HRS) return chars;
        throw new Error('service not found');
      }, null);
    }

    function clickDevice(second) {
      const chars = {};
      let map = 0xffffffff;
      const label = second ? 'click2' : 'click';
      function varint(n) {
        const out = [];
        do {
          let b = n & 0x7f;
          n >>>= 7;
          if (n) b |= 0x80;
          out.push(b);
        } while (n);
        return out;
      }
      function send() {
        chars[CLICK.ASYNC]._emit(dv([0x23, 0x08].concat(varint(map))));
      }
      chars[CLICK.SYNC_RX] = makeChar(CLICK.SYNC_RX, { write: function (bytes) {
        const b = Array.from(bytes);
        if (b.length === 6 && b[0] === 0x52 && b[1] === 0x69) {
          setTimeout(function () {
            chars[CLICK.SYNC_TX]._emit(dv([0x52, 0x69, 0x64, 0x65, 0x4f, 0x6e, 0x02, 0x03]));
          }, 5);
        }
      } });
      chars[CLICK.SYNC_TX] = makeChar(CLICK.SYNC_TX, {});
      chars[CLICK.ASYNC] = makeChar(CLICK.ASYNC, {});
      const handle = {
        press: function (button) {
          map &= ~(button === 'plus' ? 0x1000 : 0x100);
          send();
        },
        release: function (button) {
          map |= (button === 'plus' ? 0x1000 : 0x100);
          send();
        },
        reset: function () {
          map = 0xffffffff;
          send();
        },
        battery: function (percent) {
          chars[CLICK.ASYNC]._emit(dv([0x19, 0x10, percent]));
        },
        // Per-puck grip of the button map: a press on the other puck starts
        // from whatever it had before, so both can be held independently.
        device: null,
      };
      handle.device = makeDevice(second ? 'Zwift Click 2' : 'Zwift Click', function (uuid) {
        if (uuid === SVC.CLICK_PRIMARY) return chars;
        throw new Error('service ' + uuid + ' not found');
      }, null);
      if (!state[label]) state[label] = handle;
      state.clickDevices = state.clickDevices || {};
      const clickKey = second ? 'click-2' : 'click';
      if (!state.clickDevices[clickKey]) state.clickDevices[clickKey] = handle;
      if (!second && !state.click) state.click = handle;
      return handle.device;
    }

    function makeDevice(name, services, model) {
      const handlers = {};
      const server = {
        connected: false,
        connect: async function () { this.connected = true; return this; },
        disconnect: function () { this.connected = false; (handlers.gattserverdisconnected || []).forEach(function (fn) { fn(); }); },
        getPrimaryService: async function (uuid) {
          const chars = services(uuid);
          return { getCharacteristic: async function (cuuid) {
            if (!chars[cuuid]) throw new Error('characteristic ' + cuuid.toString(16) + ' not found');
            return chars[cuuid];
          } };
        },
      };
      const device = {
        id: 'mock-' + name,
        name: name,
        gatt: server,
        model: model,
        addEventListener: function (type, fn) { (handlers[type] = handlers[type] || []).push(fn); },
        removeEventListener: function (type, fn) {
          const arr = handlers[type];
          if (!arr) return;
          const idx = arr.indexOf(fn);
          if (idx >= 0) arr.splice(idx, 1);
        },
      };
      state.devices.push(device);
      if (state.devices.length > 50) state.devices.shift();
      return device;
    }

    const deviceCache = {};

    Object.defineProperty(navigator, 'bluetooth', {
      configurable: true,
      value: {
        requestDevice: async function (options) {
          const service = options.filters && options.filters[0] && options.filters[0].services[0];
          if (service === SVC.FTMS) {
            if (!deviceCache.ftms) deviceCache.ftms = trainerDevice();
            return deviceCache.ftms;
          }
          if (service === SVC.HRS) {
            if (!deviceCache.hrs) deviceCache.hrs = hrDevice();
            return deviceCache.hrs;
          }
          if (service === SVC.CLICK_PRIMARY) {
            const count = deviceCache.clickCount || 0;
            deviceCache.clickCount = count + 1;
            return clickDevice(count > 0);
          }
          throw new DOMException('No device found', 'NotFoundError');
        },
      },
    });
  }

  return { install: install };
});
