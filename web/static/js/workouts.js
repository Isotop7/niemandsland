/*
 * Workout runner maths: the pure expansion of a stored workout into timed
 * segments, the segment at a time and the interpolated target of a ramp.
 * No DOM and no Bluetooth, so the file also runs under Node for tests.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.WORKOUTS = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  function clamp(v, lo, hi) {
    return Math.min(hi, Math.max(lo, v));
  }

  /*
   * Expand the blocks of a stored workout into timed segments, with the
   * start time of every segment, the total length and the peak target, so
   * the preview strip can scale its heights.
   */
  function build(workout) {
    if (!workout || !Array.isArray(workout.blocks)) return null;
    const segments = [];
    let total = 0;
    let maxWatt = 0;
    let maxGradeAbs = 0;
    for (let bi = 0; bi < workout.blocks.length; bi++) {
      const block = workout.blocks[bi];
      if (!block || !Array.isArray(block.steps)) continue;
      // The repeat is floored; a malformed or missing value falls back
      // to one round so an edited autosave cannot blank the workout.
      const rawRepeat = Number(block.repeat);
      const repeat = Number.isFinite(rawRepeat) && rawRepeat > 0 ? Math.floor(rawRepeat) : 1;
      for (let r = 1; r <= repeat; r++) {
        for (let si = 0; si < block.steps.length; si++) {
          const step = block.steps[si];
          const seconds = Number(step.seconds);
          if (!(seconds > 0)) continue;
          const from = Number(step.from);
          const to = Number(step.to);
          const target = step.target === 'grade' ? 'grade' : 'watt';
          if (!isFinite(from) || !isFinite(to)) continue;
          if (target === 'watt') maxWatt = Math.max(maxWatt, from, to);
          else maxGradeAbs = Math.max(maxGradeAbs, Math.abs(from), Math.abs(to));
          segments.push({
            index: segments.length,
            block: bi,
            round: repeat > 1 ? r : 0,
            rounds: repeat > 1 ? repeat : 0,
            step: si + 1,
            steps: block.steps.length,
            name: String(step.name || 'Step'),
            seconds: seconds,
            target: target,
            from: from,
            to: to,
          });
        }
      }
    }
    if (segments.length === 0) return null;
    const starts = [];
    for (let i = 0; i < segments.length; i++) {
      const seg = segments[i];
      starts.push(total);
      total += seg.seconds;
      // The block's height in the preview strip: peak watt as a fraction of
      // the workout's peak, or |grade| of the steepest grade in it.
      if (seg.target === 'watt') {
        seg.height = clamp(Math.max(seg.from, seg.to) / (maxWatt > 0 ? maxWatt : 1), 0.04, 1);
      } else {
        seg.height = clamp(Math.max(Math.abs(seg.from), Math.abs(seg.to)) / (maxGradeAbs > 0 ? maxGradeAbs : 1), 0.04, 1);
      }
    }
    return {
      id: workout.id || '',
      name: workout.name || 'Workout',
      ftpW: Number(workout.ftpW) || 0,
      isWorkout: true,
      segments: segments,
      starts: starts,
      total: total,
      steps: segments.length,
      maxWatt: maxWatt,
      maxGrade: maxGradeAbs,
    };
  }

  // The segment at a moving time in seconds, the offset into it and the
  // time left in it.
  function at(workout, seconds) {
    const segs = workout && workout.segments;
    if (!segs || segs.length === 0) return null;
    if (!(seconds > 0)) return { index: 0, segment: segs[0], offset: 0, left: segs[0].seconds };
    if (seconds >= workout.total) {
      const last = segs.length - 1;
      return { index: last, segment: segs[last], offset: segs[last].seconds, left: 0 };
    }
    let lo = 0;
    let hi = segs.length - 1;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (workout.starts[mid] <= seconds) lo = mid;
      else hi = mid - 1;
    }
    const offset = seconds - workout.starts[lo];
    return {
      index: lo,
      segment: segs[lo],
      offset: offset,
      left: Math.max(0, segs[lo].seconds - offset),
    };
  }

  // The target of a segment at an offset in seconds: a ramp interpolates
  // from its start to its end target over the step's duration.
  function targetAt(segment, offset) {
    if (!segment) return null;
    const t = segment.seconds > 0 ? clamp(offset / segment.seconds, 0, 1) : 1;
    const value = segment.from + (segment.to - segment.from) * t;
    return { target: segment.target, value: value };
  }

  function label(segment) {
    return segment && segment.name ? segment.name : '';
  }

  return {
    build: build,
    at: at,
    targetAt: targetAt,
    label: label,
  };
});
