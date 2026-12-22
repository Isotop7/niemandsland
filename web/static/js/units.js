/*
 * Display unit conversion: stored values stay metric (metres, metres per
 * second), and the interface converts at the point where it formats them.
 * The maths has no DOM, so the file also runs under Node for tests.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.Units = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  const METRIC = 'metric';
  const IMPERIAL = 'imperial';
  const METRES_PER_MILE = 1609.344;
  const METRES_PER_FOOT = 0.3048;
  const MPS_TO_KMH = 3.6;
  const MPS_TO_MPH = 2.2369362920544;

  // mode normalises anything unknown to metric.
  function mode(value) {
    return value === IMPERIAL ? IMPERIAL : METRIC;
  }

  // distance converts metres to kilometres or miles.
  function distance(metres, m) {
    if (mode(m) === IMPERIAL) return metres / METRES_PER_MILE;
    return metres / 1000;
  }

  // elevation converts metres to metres or feet.
  function elevation(metres, m) {
    if (mode(m) === IMPERIAL) return metres / METRES_PER_FOOT;
    return metres;
  }

  // speed converts metres per second to km/h or mph.
  function speed(metresPerSecond, m) {
    if (mode(m) === IMPERIAL) return metresPerSecond * MPS_TO_MPH;
    return metresPerSecond * MPS_TO_KMH;
  }

  // speedFromKmh converts a speed already in km/h (trainer readings) to the
  // display unit.
  function speedFromKmh(kmh, m) {
    if (mode(m) === IMPERIAL) return kmh / (METRES_PER_MILE / 1000);
    return kmh;
  }

  function distanceUnit(m) {
    return mode(m) === IMPERIAL ? 'mi' : 'km';
  }

  function elevationUnit(m) {
    return mode(m) === IMPERIAL ? 'ft' : 'm';
  }

  function speedUnit(m) {
    return mode(m) === IMPERIAL ? 'mph' : 'km/h';
  }

  // unitText returns the label for a data-unit attribute value.
  function unitText(kind, m) {
    if (kind === 'distance') return distanceUnit(m);
    if (kind === 'elevation') return elevationUnit(m);
    if (kind === 'speed') return speedUnit(m);
    return '';
  }

  return {
    METRIC: METRIC,
    IMPERIAL: IMPERIAL,
    METRES_PER_MILE: METRES_PER_MILE,
    METRES_PER_FOOT: METRES_PER_FOOT,
    MPS_TO_KMH: MPS_TO_KMH,
    MPS_TO_MPH: MPS_TO_MPH,
    mode: mode,
    distance: distance,
    elevation: elevation,
    speed: speed,
    speedFromKmh: speedFromKmh,
    distanceUnit: distanceUnit,
    elevationUnit: elevationUnit,
    speedUnit: speedUnit,
    unitText: unitText,
  };
});
