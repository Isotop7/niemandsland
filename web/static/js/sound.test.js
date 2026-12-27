// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const SOUND_FILE = require.resolve('./sound.js');

function loadSound() {
  delete require.cache[SOUND_FILE];
  return require('./sound.js');
}

function fakeAudioContext(options) {
  const opts = options || {};
  const state = { instances: 0, oscillators: [], resumes: 0 };
  class FakeContext {
    constructor() {
      state.instances++;
      this.state = 'suspended';
      this.currentTime = 0;
      this.destination = {};
    }
    resume() {
      state.resumes++;
      if (!opts.frozen) this.state = 'running';
      return Promise.resolve();
    }
    createOscillator() {
      const osc = {
        type: '',
        frequency: { values: [], setValueAtTime(hz, at) { this.values.push({ hz, at }); } },
        connect() {},
        start() {},
        stop() {},
      };
      state.oscillators.push(osc);
      return osc;
    }
    createGain() {
      return {
        gain: {
          setValueAtTime() {},
          exponentialRampToValueAtTime() {},
        },
        connect() {},
      };
    }
  }
  return { FakeContext, state };
}

function withAudioContext(Ctor, fn) {
  const real = globalThis.AudioContext;
  if (Ctor === undefined) delete globalThis.AudioContext;
  else globalThis.AudioContext = Ctor;
  try {
    return fn();
  } finally {
    if (real === undefined) delete globalThis.AudioContext;
    else globalThis.AudioContext = real;
    delete globalThis.SoundCues;
    delete require.cache[SOUND_FILE];
  }
}

test('PATTERNS describes one warn beep, two change beeps and three end beeps', () => {
  const s = loadSound();
  const warn = s.PATTERNS.warn;
  const count = s.PATTERNS.count;
  const change = s.PATTERNS.change;
  const end = s.PATTERNS.end;
  assert.equal(warn.length, 1);
  assert.equal(count.length, 1);
  assert.equal(change.length, 2);
  assert.equal(end.length, 3);
  assert.ok(change[0].hz > warn[0].hz, 'change pitch ' + change[0].hz);
  assert.equal(end[0].hz, change[0].hz);
  for (let i = 1; i < change.length; i++) {
    assert.ok(change[i].at > change[i - 1].at, 'change tones ordered');
  }
  for (let i = 1; i < end.length; i++) {
    assert.ok(end[i].at > end[i - 1].at, 'end tones ordered');
  }
});

test('no context at load; unlock and play do not throw without Web Audio', () => {
  withAudioContext(undefined, () => {
    const s = loadSound();
    assert.equal(globalThis.AudioContext, undefined);
    s.unlock();
    s.play('warn');
    s.play('change');
    s.play('end');
  });
  // Neither load nor play creates a context on its own.
  const { FakeContext, state } = fakeAudioContext();
  withAudioContext(FakeContext, () => {
    const s = loadSound();
    assert.equal(state.instances, 0);
    s.play('warn');
    assert.equal(state.instances, 0);
  });
});

test('play is silent on a context that stays suspended', () => {
  const { FakeContext, state } = fakeAudioContext({ frozen: true });
  withAudioContext(FakeContext, () => {
    const s = loadSound();
    s.unlock();
    assert.equal(state.instances, 1);
    s.play('warn');
    s.play('change');
    assert.equal(state.oscillators.length, 0);
  });
});

test('unlock creates one context and play schedules each pattern once running', () => {
  const { FakeContext, state } = fakeAudioContext();
  withAudioContext(FakeContext, () => {
    const s = loadSound();
    assert.equal(state.instances, 0);
    s.unlock();
    assert.equal(state.instances, 1);
    assert.equal(state.resumes, 1);
    // A second unlock reuses the same context.
    s.play('warn');
    s.unlock();
    assert.equal(state.instances, 1);
    s.play('warn');
    s.play('change');
    s.play('end');
    assert.equal(state.oscillators.length, 1 + 1 + 2 + 3);
    s.play('unknown');
    assert.equal(state.oscillators.length, 7);
  });
});
