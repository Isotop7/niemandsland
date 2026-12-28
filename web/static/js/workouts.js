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

  /*
   * Workout builder: turn the modal's rows into a stored workout and back.
   * The limits mirror internal/workout so the modal can refuse bad input
   * before saving; the server validates again and stays authoritative.
   */
  var LIMITS = {
    maxBlocks: 200,
    maxExpandedSteps: 1000,
    maxRepeat: 100,
    maxDurationSec: 12 * 3600,
    minWatts: 20,
    maxWatts: 1000,
    minFTP: 50,
    maxFTP: 1000,
    minGrade: -40,
    maxGrade: 40,
    maxNameRunes: 100,
  };

  // The name rules of fsutil.CleanName and the step-name check.
  function cleanName(raw, what) {
    var name = String(raw == null ? '' : raw).trim();
    if (!name) return { error: what + ' is required' };
    // unicode.IsControl: C0 and C1 control codes are not plain text.
    for (var i = 0; i < name.length; i++) {
      var code = name.codePointAt(i);
      if (code <= 0x1f || (code >= 0x7f && code <= 0x9f)) {
        return { error: what + ' must be plain single-line text' };
      }
      if (code > 0xffff) i++;
    }
    if (Array.from(name).length > LIMITS.maxNameRunes) {
      return { error: what + ' is limited to ' + LIMITS.maxNameRunes + ' characters' };
    }
    return { name: name };
  }

  function inRange(v, lo, hi) {
    return isFinite(v) && v >= lo && v <= hi;
  }

  /*
   * buildWorkout(name, blocks, opts) validates builder rows and resolves
   * them into a workout ready for the store. blocks is [{repeat, steps:
   * [{name, seconds, target, from, to}]}] with target 'watt', 'percent'
   * or 'grade'; a missing to repeats from, so a row is steady unless it
   * ramps. opts.ftpW is the settings FTP that percent rows resolve
   * against (the parser rounds the same way); opts.keepFTPW is the FTP a
   * workout being edited already carries and keeps when no row uses
   * percent. Returns {workout} or {error}.
   */
  function buildWorkout(name, blocks, opts) {
    opts = opts || {};
    var cleaned = cleanName(name, 'The workout name');
    if (cleaned.error) return { error: cleaned.error };
    if (!Array.isArray(blocks) || blocks.length === 0) return { error: 'The workout has no steps' };
    if (blocks.length > LIMITS.maxBlocks) {
      return { error: 'The workout has ' + blocks.length + ' blocks, the limit is ' + LIMITS.maxBlocks };
    }
    var ftp = Number(opts.ftpW) || 0;
    var outBlocks = [];
    var total = 0;
    var steps = 0;
    var usesPercent = false;
    for (var bi = 0; bi < blocks.length; bi++) {
      var block = blocks[bi] || {};
      var where = 'Block ' + (bi + 1);
      var repeat = Math.floor(Number(block.repeat));
      if (!inRange(repeat, 1, LIMITS.maxRepeat)) {
        return { error: where + ': repeat must be between 1 and ' + LIMITS.maxRepeat };
      }
      var rows = block.steps;
      if (!Array.isArray(rows) || rows.length === 0) return { error: where + ' has no steps' };
      var outSteps = [];
      for (var si = 0; si < rows.length; si++) {
        var row = rows[si] || {};
        var at = where + ' step ' + (si + 1);
        var stepName = cleanName(row.name, at + ' name');
        if (stepName.error) return { error: stepName.error };
        var seconds = Math.floor(Number(row.seconds));
        if (!inRange(seconds, 1, LIMITS.maxDurationSec)) return { error: at + ': duration out of range' };
        var target = row.target === 'grade' ? 'grade' : row.target === 'percent' ? 'percent' : 'watt';
        var from = Number(row.from);
        var to = row.to === '' || row.to == null ? from : Number(row.to);
        if (!isFinite(from) || !isFinite(to)) return { error: at + ': the target must be a number' };
        var askedPercent = target === 'percent';
        if (target === 'percent') {
          usesPercent = true;
          if (!inRange(ftp, LIMITS.minFTP, LIMITS.maxFTP)) {
            return { error: 'Set an FTP in Settings to use % FTP targets' };
          }
          from = Math.round((from / 100) * ftp);
          to = Math.round((to / 100) * ftp);
          target = 'watt';
        }
        if (target === 'watt') {
          if (!inRange(from, LIMITS.minWatts, LIMITS.maxWatts) || !inRange(to, LIMITS.minWatts, LIMITS.maxWatts)) {
            return {
              error: at + (askedPercent ? ': % FTP target resolves outside ' : ': watt target is outside ')
                + LIMITS.minWatts + ' to ' + LIMITS.maxWatts + ' W',
            };
          }
        } else if (!inRange(from, LIMITS.minGrade, LIMITS.maxGrade) || !inRange(to, LIMITS.minGrade, LIMITS.maxGrade)) {
          return { error: at + ': grade target is outside ' + LIMITS.minGrade + ' to ' + LIMITS.maxGrade + ' %' };
        }
        outSteps.push({ name: stepName.name, seconds: seconds, target: target, from: from, to: to });
        total += repeat * seconds;
        steps += repeat;
      }
      outBlocks.push({ repeat: repeat, steps: outSteps });
    }
    if (steps > LIMITS.maxExpandedSteps) {
      return { error: 'The workout has ' + steps + ' steps, the limit is ' + LIMITS.maxExpandedSteps };
    }
    if (total > LIMITS.maxDurationSec) {
      return { error: 'The workout lasts more than ' + LIMITS.maxDurationSec / 3600 + ' h, the limit' };
    }
    var keepFTPW = Number(opts.keepFTPW) || 0;
    return {
      workout: {
        name: cleaned.name,
        ftpW: usesPercent ? ftp : keepFTPW,
        blocks: outBlocks,
      },
    };
  }

  /*
   * rows(workout) converts a stored workout back into builder rows for
   * editing. Percentages are already resolved in the store, so watt steps
   * come back as absolute watts; a step whose from and to differ ramps.
   */
  function rows(workout) {
    var blocks = [];
    var source = workout && Array.isArray(workout.blocks) ? workout.blocks : [];
    for (var bi = 0; bi < source.length; bi++) {
      var block = source[bi] || {};
      var steps = [];
      var raw = Array.isArray(block.steps) ? block.steps : [];
      for (var si = 0; si < raw.length; si++) {
        var step = raw[si] || {};
        var from = Number(step.from) || 0;
        var to = Number(step.to);
        steps.push({
          name: String(step.name || ''),
          seconds: Math.floor(Number(step.seconds)) || 0,
          target: step.target === 'grade' ? 'grade' : 'watt',
          from: from,
          to: isFinite(to) ? to : from,
          ramp: isFinite(to) && to !== from,
        });
      }
      blocks.push({ repeat: Math.floor(Number(block.repeat)) || 1, steps: steps });
    }
    return blocks;
  }

  return {
    build: build,
    at: at,
    targetAt: targetAt,
    label: label,
    builder: buildWorkout,
    rows: rows,
    LIMITS: LIMITS,
  };
});
