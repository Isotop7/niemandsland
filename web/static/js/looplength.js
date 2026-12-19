/*
 * The loop-length stepper maths: a value in metres, clamped to the allowed
 * range and snapped to the 5 km step. No DOM, so the file also runs under
 * Node for tests.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.LoopLength = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  const STEP = 5000;
  const MIN = 5000;
  const MAX = 100000;
  const DEFAULT = 20000;

  // clamp returns a value inside the range snapped to the step. Anything
  // missing, unparsable or out of range falls back to the default.
  function clamp(raw) {
    const n = Number(raw);
    if (!Number.isFinite(n) || n < MIN || n > MAX) return DEFAULT;
    return Math.min(MAX, Math.max(MIN, Math.round(n / STEP) * STEP));
  }

  // step moves a value one step down (dir < 0) or up and stops at the bounds.
  function step(raw, dir) {
    const base = clamp(raw);
    const delta = dir < 0 ? -STEP : STEP;
    return Math.min(MAX, Math.max(MIN, base + delta));
  }

  // label formats metres as the readout text, e.g. "20 km" or "12.4 mi".
  // The stored value stays metres; imperial shows one decimal of miles.
  function label(raw, mode) {
    const metres = clamp(raw);
    if (mode === 'imperial') return (metres / 1609.344).toFixed(1) + ' mi';
    return (metres / 1000) + ' km';
  }

  return { STEP: STEP, MIN: MIN, MAX: MAX, DEFAULT: DEFAULT, clamp: clamp, step: step, label: label };
});
