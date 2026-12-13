/*
 * Free-mode profiles: the preset catalogue and the pure segment maths.
 * A profile is a list of timed segments with a target grade. No DOM and no
 * Bluetooth, so the file also runs under Node for tests.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.PROFILES = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  // Editable parameters of each preset, with their defaults. Values are in
  // seconds, percent and counts.
  const DEFAULTS = {
    hills: { duration: 2700, flatGrade: 0, climbGrade: 5, flatLen: 180, climbLen: 120 },
    intervals: {
      shape: 'flat', rounds: 5, on: 180, off: 120,
      onGrade: 6, offGrade: 0, step: 1, warmup: 0, cooldown: 0,
    },
  };

  // Slider bounds. Grade maxima are narrowed to the maximum-grade setting.
  const LIMITS = {
    hills: {
      duration: [300, 10800], flatGrade: [0, 5], climbGrade: [0.5, 30],
      flatLen: [30, 600], climbLen: [30, 600],
    },
    intervals: {
      rounds: [1, 20], on: [30, 600], off: [30, 600],
      onGrade: [0.5, 30], offGrade: [0, 30], step: [0.5, 3],
      warmup: [0, 900], cooldown: [0, 900],
    },
  };

  const GRADE_KEYS = {
    hills: ['flatGrade', 'climbGrade'],
    intervals: ['onGrade', 'offGrade'],
  };

  const SHAPES = ['flat', 'rising', 'pyramid'];
  const LABELS = {
    warmup: 'Warm-up', on: 'On', off: 'Off', cooldown: 'Cool-down',
    flat: 'Flat', climb: 'Climb',
  };

  function clamp(v, lo, hi) {
    return Math.min(hi, Math.max(lo, v));
  }

  function gradeLimit(maxGrade) {
    const v = Number(maxGrade);
    return isFinite(v) ? v : 30;
  }

  // A fresh copy of the defaults, of one preset or of the whole catalogue.
  function defaults(preset) {
    if (preset !== undefined) {
      if (!DEFAULTS[preset]) return undefined;
      return Object.assign({}, DEFAULTS[preset]);
    }
    const all = {};
    Object.keys(DEFAULTS).forEach(function (key) {
      all[key] = Object.assign({}, DEFAULTS[key]);
    });
    return all;
  }

  /*
   * Keep every value inside its slider range and cap the grades at the
   * rider's maximum-grade setting, which is the slider maximum as well.
   */
  function clampParams(preset, raw, maxGrade) {
    const def = DEFAULTS[preset];
    const lim = LIMITS[preset];
    const grades = GRADE_KEYS[preset];
    const cap = gradeLimit(maxGrade);
    const out = {};
    Object.keys(def).forEach(function (key) {
      if (key === 'shape') {
        out.shape = raw && SHAPES.indexOf(raw.shape) >= 0 ? raw.shape : def.shape;
        return;
      }
      let v = raw && raw[key] != null ? Number(raw[key]) : def[key];
      if (!isFinite(v)) v = def[key];
      const lo = lim[key][0];
      let hi = lim[key][1];
      if (grades.indexOf(key) >= 0) hi = Math.min(hi, cap);
      // A grade cap below the slider minimum still wins: nothing steeper
      // than the rider's limit may be sent.
      out[key] = hi < lo ? hi : clamp(v, lo, hi);
    });
    return out;
  }

  // Rolling hills alternates flat and climb blocks until the duration is up;
  // the last block may be cut short.
  function hillsSegments(p) {
    const out = [];
    let t = 0;
    let climb = false;
    while (t < p.duration) {
      const seconds = Math.min(climb ? p.climbLen : p.flatLen, p.duration - t);
      out.push({
        kind: climb ? 'climb' : 'flat',
        grade: climb ? p.climbGrade : p.flatGrade,
        seconds: seconds,
      });
      t += seconds;
      climb = !climb;
    }
    return out;
  }

  // The grade of one work interval. Flat keeps the base grade; rising and
  // pyramid raise it per round, capped at the maximum grade.
  function roundGrade(p, round, maxGrade) {
    const cap = gradeLimit(maxGrade);
    let g = p.onGrade;
    if (p.shape === 'rising') g = p.onGrade + p.step * (round - 1);
    else if (p.shape === 'pyramid') g = p.onGrade + p.step * Math.min(round - 1, p.rounds - round);
    return g > cap ? cap : g;
  }

  function intervalSegments(p, maxGrade) {
    const out = [];
    if (p.warmup > 0) out.push({ kind: 'warmup', grade: p.offGrade, seconds: p.warmup });
    for (let i = 1; i <= p.rounds; i++) {
      out.push({ kind: 'on', grade: roundGrade(p, i, maxGrade), seconds: p.on, round: i });
      out.push({ kind: 'off', grade: p.offGrade, seconds: p.off, round: i });
    }
    if (p.cooldown > 0) out.push({ kind: 'cooldown', grade: p.offGrade, seconds: p.cooldown });
    return out;
  }

  /*
   * Build a profile: its clamped parameters, its segments, the start time of
   * every segment and the total length. Null for the manual resistance mode.
   */
  function build(preset, raw, maxGrade) {
    if (!DEFAULTS[preset]) return null;
    const params = clampParams(preset, raw, maxGrade);
    const segments = preset === 'hills'
      ? hillsSegments(params)
      : intervalSegments(params, maxGrade);
    const starts = [];
    let total = 0;
    for (let i = 0; i < segments.length; i++) {
      starts.push(total);
      total += segments[i].seconds;
    }
    return {
      preset: preset,
      params: params,
      segments: segments,
      starts: starts,
      total: total,
      name: name(preset, params),
    };
  }

  // The segment at a moving time in seconds, and the time left in it.
  function at(profile, seconds) {
    const segs = profile && profile.segments;
    if (!segs || segs.length === 0) return null;
    if (!(seconds > 0)) return { index: 0, segment: segs[0], left: segs[0].seconds };
    if (seconds >= profile.total) {
      const last = segs.length - 1;
      return { index: last, segment: segs[last], left: 0 };
    }
    let lo = 0;
    let hi = segs.length - 1;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (profile.starts[mid] <= seconds) lo = mid;
      else hi = mid - 1;
    }
    const end = profile.starts[lo] + segs[lo].seconds;
    return { index: lo, segment: segs[lo], left: Math.max(0, end - seconds) };
  }

  function label(segment) {
    return (segment && LABELS[segment.kind]) || '';
  }

  function num(v) {
    return String(Math.round(v * 10) / 10);
  }

  function mins(seconds) {
    return num(seconds / 60);
  }

  // The name a ride of this profile is saved under.
  function name(preset, params) {
    if (preset === 'hills') {
      return 'Rolling hills · ' + mins(params.duration) + ' min'
        + ' · ' + num(params.flatGrade) + '/' + num(params.climbGrade) + ' %'
        + ' · ' + mins(params.flatLen) + '/' + mins(params.climbLen) + ' min';
    }
    const parts = ['Staged intervals'];
    if (params.shape === 'rising') parts.push('Rising');
    else if (params.shape === 'pyramid') parts.push('Pyramid');
    parts.push(params.rounds + ' × ' + mins(params.on) + '/' + mins(params.off) + ' min');
    parts.push(num(params.onGrade) + ' %');
    return parts.join(' · ');
  }

  return {
    defaults: defaults,
    clampParams: clampParams,
    build: build,
    at: at,
    label: label,
    name: name,
  };
});
