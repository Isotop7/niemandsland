/*
 * Short audio cues through the Web Audio API, no asset files. The pattern
 * table is pure so tests can inspect it; no AudioContext is created until
 * unlock() runs from a user gesture.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory(root);
  else root.SoundCues = factory(root);
})(typeof globalThis !== 'undefined' ? globalThis : this, function (root) {
  'use strict';

  // kind -> tones in order, each { hz, ms, at } with at in milliseconds from
  // the start of the cue.
  const PATTERNS = {
    warn: [{ hz: 880, ms: 120, at: 0 }],
    count: [{ hz: 880, ms: 120, at: 0 }],
    change: [{ hz: 1175, ms: 120, at: 0 }, { hz: 1175, ms: 120, at: 160 }],
    end: [
      { hz: 1175, ms: 140, at: 0 },
      { hz: 1175, ms: 140, at: 180 },
      { hz: 1175, ms: 140, at: 360 },
    ],
  };

  let ctx = null;

  function audioContext() {
    if (ctx) return ctx;
    const Ctor = root.AudioContext || root.webkitAudioContext;
    if (typeof Ctor !== 'function') return null;
    try {
      ctx = new Ctor();
    } catch (err) {
      ctx = null;
    }
    return ctx;
  }

  // Create the context or resume a suspended one; safe without Web Audio.
  function unlock() {
    try {
      const c = audioContext();
      if (c && c.state === 'suspended' && typeof c.resume === 'function') {
        const pending = c.resume();
        if (pending && typeof pending.catch === 'function') pending.catch(function () {});
      }
    } catch (err) {
      // No audio available; cues stay silent.
    }
  }

  function tone(c, spec, base) {
    const osc = c.createOscillator();
    const gain = c.createGain();
    const start = base + spec.at / 1000;
    const dur = spec.ms / 1000;
    osc.type = 'sine';
    osc.frequency.setValueAtTime(spec.hz, start);
    gain.gain.setValueAtTime(0.0001, start);
    gain.gain.exponentialRampToValueAtTime(0.2, start + 0.01);
    gain.gain.exponentialRampToValueAtTime(0.0001, start + dur);
    osc.connect(gain);
    gain.connect(c.destination);
    osc.start(start);
    osc.stop(start + dur + 0.02);
  }

  // Play a cue; a missing or suspended context is silently skipped.
  function play(kind) {
    const pattern = PATTERNS[kind];
    if (!pattern) return;
    try {
      const c = ctx;
      if (!c || c.state !== 'running') return;
      const base = c.currentTime + 0.01;
      for (let i = 0; i < pattern.length; i++) tone(c, pattern[i], base);
    } catch (err) {
      // A cue must never break the ride loop.
    }
  }

  return { PATTERNS: PATTERNS, unlock: unlock, play: play };
});
