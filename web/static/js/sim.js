/*
 * Simulation helpers: pure functions shared by the ride engine and the UI.
 * No DOM and no Bluetooth, so the file also runs under Node for tests.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.SIM = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  const G = 9.81;
  const AIR_DENSITY = 1.225;

  // Climb still ahead of each point, cached per route.
  const ascentCache = new WeakMap();

  function lerp(a, b, t) {
    return a + (b - a) * t;
  }

  function clamp(v, lo, hi) {
    return Math.min(hi, Math.max(lo, v));
  }

  /*
   * Speed in m/s a rider reaches with the given power on a constant grade,
   * from P = v (m g (sin θ + crr cos θ) + ½ ρ cw v²).
   */
  function virtualSpeed(powerW, gradePct, massKg, crr, cw) {
    if (!(powerW > 0)) return 0;
    const theta = Math.atan(gradePct / 100);
    const a = massKg * G * (Math.sin(theta) + crr * Math.cos(theta));
    const k = 0.5 * AIR_DENSITY * cw;
    // k v³ + a v − P = 0 has exactly one positive root.
    let lo = 0;
    let hi = 40;
    for (let i = 0; i < 48; i++) {
      const mid = (lo + hi) / 2;
      if (k * mid * mid * mid + a * mid - powerW > 0) hi = mid;
      else lo = mid;
    }
    return (lo + hi) / 2;
  }

  /*
   * Grade at which a rider of the given mass spends trimW fewer watts at the
   * same speed. Negative watts ease the road, positive watts steepen it.
   * P = v (m g (sin θ + crr cos θ) + ½ ρ cw v²), so the aero term cancels at
   * a fixed speed and the result is closed form. Below a walking pace the
   * conversion is floored, which makes the trim stronger, not infinite.
   */
  const TRIM_MIN_SPEED = 1; // m/s
  function trimmedGrade(gradePct, trimW, speedMs, massKg, crr) {
    if (!trimW || !(speedMs > 0) || !(massKg > 0)) return gradePct;
    const v = speedMs > TRIM_MIN_SPEED ? speedMs : TRIM_MIN_SPEED;
    const theta = Math.atan(gradePct / 100);
    const s = Math.sin(theta) + crr * Math.cos(theta) + trimW / (v * massKg * G);
    const phi = Math.asin(clamp(s / Math.sqrt(1 + crr * crr), -1, 1)) - Math.atan(crr);
    return Math.tan(phi) * 100;
  }

  function segment(route, dist) {
    const n = route.ele.length;
    if (dist <= 0) return { i: 0, t: 0 };
    if (dist >= route.length) return { i: n - 2, t: 1 };
    const i = Math.min(Math.floor(dist / route.step), n - 2);
    const a = i * route.step;
    const b = i === n - 2 ? route.length : (i + 1) * route.step;
    return { i: i, t: b > a ? clamp((dist - a) / (b - a), 0, 1) : 0 };
  }

  // Position, elevation and grade at a distance along the route.
  function at(route, dist) {
    const n = route.ele.length;
    const s = segment(route, dist);
    const i = s.i;
    const j = Math.min(i + 1, n - 1);
    return {
      lat: lerp(route.lat[i], route.lat[j], s.t),
      lon: lerp(route.lon[i], route.lon[j], s.t),
      ele: lerp(route.ele[i], route.ele[j], s.t),
      grade: lerp(route.grade[i], route.grade[j], s.t),
    };
  }

  // Metres of climbing between dist and the finish.
  function climbLeft(route, dist) {
    let from = ascentCache.get(route);
    if (!from) {
      const n = route.ele.length;
      from = new Float64Array(n);
      for (let i = n - 2; i >= 0; i--) {
        const d = route.ele[i + 1] - route.ele[i];
        from[i] = from[i + 1] + (d > 0 ? d : 0);
      }
      ascentCache.set(route, from);
    }
    if (dist <= 0) return from[0];
    if (dist >= route.length) return 0;
    const s = segment(route, dist);
    return lerp(from[s.i], from[Math.min(s.i + 1, route.ele.length - 1)], s.t);
  }

  /*
   * Grade range the trainer may be given: the user's limit, narrowed by
   * the trainer's own supported inclination range when it reports one.
   */
  function gradeLimits(maxGrade, range) {
    let lo = -maxGrade;
    let hi = maxGrade;
    if (range) {
      lo = Math.max(lo, range.min);
      hi = Math.min(hi, range.max);
    }
    if (hi < lo) hi = lo;
    return { lo: lo, hi: hi };
  }

  // Resistance level for a grade when the trainer has no simulation mode.
  function resistanceForGrade(grade, limits, minLevel, maxLevel) {
    const span = limits.hi - limits.lo;
    const t = span > 0 ? clamp((grade - limits.lo) / span, 0, 1) : 0.5;
    return lerp(minLevel, maxLevel, t);
  }

  // Nobody keeps pedalling at full power down a long descent.
  const ESTIMATE_MAX_SPEED = 60 / 3.6;
  // Slower than a crawl means the rider has to get off and push.
  const ESTIMATE_MIN_SPEED = 1;

  /*
   * Speed in m/s of a ride at a fixed reference power on a constant grade:
   * the virtual speed, held between a walking pace and 60 km/h. A playback
   * on reference power therefore always finishes, and it lasts about as long
   * as the estimate on the route card, which uses the same clamp.
   */
  function referenceSpeed(powerW, gradePct, massKg, crr, cw) {
    return clamp(virtualSpeed(powerW, gradePct, massKg, crr, cw), ESTIMATE_MIN_SPEED, ESTIMATE_MAX_SPEED);
  }

  /*
   * Seconds to ride the whole route at a constant power. Every step is
   * ridden at the speed its gradient allows.
   */
  function estimateTime(route, powerW, massKg, crr, cw) {
    const n = route.ele.length;
    if (!(n > 1) || !(route.length > 0)) return null;
    let seconds = 0;
    for (let i = 0; i < n - 1; i++) {
      const from = i * route.step;
      const to = i === n - 2 ? route.length : (i + 1) * route.step;
      const len = to - from;
      if (len <= 0) continue;
      const grade = (route.grade[i] + route.grade[i + 1]) / 2;
      const v = referenceSpeed(powerW, grade, massKg, crr, cw);
      seconds += len / v;
    }
    return seconds;
  }

  function newStats() {
    return {
      power: { sum: 0, n: 0, max: null },
      hr: { sum: 0, n: 0, max: null },
      cadence: { sum: 0, n: 0, max: null },
      speed: { sum: 0, n: 0, max: null },
    };
  }

  function addSample(stats, s) {
    const groups = [
      ['power', s.power],
      ['hr', s.hr],
      ['cadence', s.cadence],
      ['speed', s.speed],
    ];
    for (let i = 0; i < groups.length; i++) {
      const v = groups[i][1];
      if (v == null || !Number.isFinite(v)) continue;
      const g = stats[groups[i][0]];
      g.sum += v;
      g.n += 1;
      if (g.max == null || v > g.max) g.max = v;
    }
    return stats;
  }

  function stat(stat) {
    return { avg: stat.n ? stat.sum / stat.n : null, max: stat.max };
  }

  // Metres climbed and descended between consecutive samples that both carry
  // an elevation and are at most ten seconds apart, as internal/ride counts
  // them. A pause therefore adds nothing to the climb.
  function climb(samples) {
    let ascent = 0;
    let descent = 0;
    let hasElevation = false;
    for (let i = 1; i < samples.length; i++) {
      const s = samples[i];
      const p = samples[i - 1];
      if (s.ele == null || p.ele == null || s.ts - p.ts > 10000) continue;
      hasElevation = true;
      const d = s.ele - p.ele;
      if (d > 0) ascent += d;
      else descent -= d;
    }
    return { ascent: ascent, descent: descent, hasElevation: hasElevation };
  }

  // Fixed seven-zone (Coggan) model. Boundaries are lower-inclusive, so
  // exactly 55 % of FTP is already zone 2.
  const POWER_ZONES = [
    { max: 0.55, zone: 1, name: 'Recovery' },
    { max: 0.75, zone: 2, name: 'Endurance' },
    { max: 0.90, zone: 3, name: 'Tempo' },
    { max: 1.05, zone: 4, name: 'Threshold' },
    { max: 1.20, zone: 5, name: 'VO2max' },
    { max: 1.50, zone: 6, name: 'Anaerobic' },
    { max: Infinity, zone: 7, name: 'Neuromuscular' },
  ];

  function powerZone(power, ftp) {
    if (!(ftp > 0) || !Number.isFinite(ftp)) return null;
    if (power == null || !Number.isFinite(power) || power < 0) return null;
    const pct = power / ftp;
    for (let i = 0; i < POWER_ZONES.length; i++) {
      if (pct < POWER_ZONES[i].max) {
        return { zone: POWER_ZONES[i].zone, name: POWER_ZONES[i].name };
      }
    }
    return null;
  }

  // h:mm:ss, or m:ss below an hour.
  function formatDuration(ms) {
    if (ms == null || !Number.isFinite(ms) || ms < 0) return '–';
    const total = Math.floor(ms / 1000);
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    const two = function (n) { return String(n).padStart(2, '0'); };
    return h > 0 ? h + ':' + two(m) + ':' + two(s) : m + ':' + two(s);
  }

  // The primary data-metric of each tile in the strip, in DOM order.
  const METRIC_TILES = ['power', 'heartRate', 'cadence', 'speed', 'grade', 'distance', 'remaining', 'time'];

  /*
   * Which tile in the strip has a value to show. A tile hides while its
   * primary metric is null or empty; Distance and Time carry a formatted
   * zero in every state, so they stay, and a tile returns as soon as the
   * state feeds it a value.
   */
  function tileVisibility(metrics) {
    const visible = {};
    for (let i = 0; i < METRIC_TILES.length; i++) {
      const name = METRIC_TILES[i];
      const value = metrics ? metrics[name] : null;
      visible[name] = value != null && value !== '';
    }
    return visible;
  }

  return {
    virtualSpeed: virtualSpeed,
    referenceSpeed: referenceSpeed,
    trimmedGrade: trimmedGrade,
    TRIM_MIN_SPEED: TRIM_MIN_SPEED,
    at: at,
    climbLeft: climbLeft,
    gradeLimits: gradeLimits,
    resistanceForGrade: resistanceForGrade,
    estimateTime: estimateTime,
    newStats: newStats,
    addSample: addSample,
    stat: stat,
    climb: climb,
    powerZone: powerZone,
    formatDuration: formatDuration,
    tileVisibility: tileVisibility,
    clamp: clamp,
    lerp: lerp,
  };
});
