// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const WORKOUTS = require('./workouts.js');

// A small library workout: 2 min warm-up ramp, 3 x 1 min at 200 W / 30 s at 100 W,
// then a flat free-ride step.
function sample() {
  return {
    id: '20260101-120000-abcd',
    name: 'Test intervals',
    ftpW: 200,
    blocks: [
      { repeat: 1, steps: [{ name: 'Warm-up', seconds: 120, target: 'watt', from: 100, to: 150 }] },
      { repeat: 3, steps: [
        { name: 'On', seconds: 60, target: 'watt', from: 200, to: 200 },
        { name: 'Off', seconds: 30, target: 'watt', from: 100, to: 100 },
      ] },
      { repeat: 1, steps: [{ name: 'Free ride', seconds: 60, target: 'grade', from: 0, to: 0 }] },
    ],
  };
}

test('build expands repeats into timed steps with starts and total', () => {
  const w = WORKOUTS.build(sample());
  assert.equal(w.name, 'Test intervals');
  assert.equal(w.ftpW, 200);
  assert.equal(w.segments.length, 8);
  assert.equal(w.total, 120 + 3 * 90 + 60);
  assert.deepEqual(w.starts, [0, 120, 180, 210, 270, 300, 360, 390]);
  assert.deepEqual(w.segments.map((s) => s.name), [
    'Warm-up', 'On', 'Off', 'On', 'Off', 'On', 'Off', 'Free ride',
  ]);
  assert.deepEqual(w.segments.map((s) => s.round), [0, 1, 1, 2, 2, 3, 3, 0]);
  assert.equal(w.segments[1].rounds, 3);
  assert.equal(w.maxWatt, 200);
  // Heights scale the strip: the 200 W steps are the tallest, 100 W half.
  assert.equal(w.segments[1].height, 1);
  assert.equal(w.segments[2].height, 0.5);
});

test('build refuses empty or malformed input', () => {
  assert.equal(WORKOUTS.build(null), null);
  assert.equal(WORKOUTS.build({}), null);
  assert.equal(WORKOUTS.build({ blocks: [] }), null);
  assert.equal(WORKOUTS.build({ blocks: [{ repeat: 1, steps: [] }] }), null);
  assert.equal(WORKOUTS.build({ blocks: [{ repeat: 1, steps: [{ seconds: 0, from: 1, to: 1 }] }] }), null);
  // A malformed repeat falls back to one round instead of blanking the workout.
  const odd = WORKOUTS.build({ blocks: [{ repeat: 'many', steps: [{ seconds: 30, from: 100, to: 100 }] }] });
  assert.equal(odd.segments.length, 1);
});

test('at finds the segment, offset and time left', () => {
  const w = WORKOUTS.build(sample());
  let at = WORKOUTS.at(w, 0);
  assert.equal(at.index, 0);
  assert.equal(at.segment.name, 'Warm-up');
  assert.equal(at.offset, 0);
  assert.equal(at.left, 120);

  at = WORKOUTS.at(w, 60);
  assert.equal(at.index, 0);
  assert.equal(at.offset, 60);
  assert.equal(at.left, 60);

  // The start boundary belongs to the next step.
  at = WORKOUTS.at(w, 120);
  assert.equal(at.index, 1);
  assert.equal(at.segment.name, 'On');
  assert.equal(at.offset, 0);
  assert.equal(at.left, 60);

  // Inside a later round.
  at = WORKOUTS.at(w, 200);
  assert.equal(at.index, 2);
  assert.equal(at.segment.name, 'Off');
  assert.equal(at.left, 10);

  // Past the end clamps to the last step with nothing left.
  at = WORKOUTS.at(w, w.total + 10);
  assert.equal(at.index, 7);
  assert.equal(at.left, 0);
  assert.equal(WORKOUTS.at(null, 10), null);
});

test('targetAt interpolates a ramp and keeps a steady step', () => {
  const w = WORKOUTS.build(sample());
  const ramp = w.segments[0];
  assert.deepEqual(WORKOUTS.targetAt(ramp, 0), { target: 'watt', value: 100 });
  assert.deepEqual(WORKOUTS.targetAt(ramp, 60), { target: 'watt', value: 125 });
  assert.deepEqual(WORKOUTS.targetAt(ramp, 120), { target: 'watt', value: 150 });
  // Beyond the step the ramp stops at its end.
  assert.equal(WORKOUTS.targetAt(ramp, 999).value, 150);

  const steady = w.segments[1];
  assert.equal(WORKOUTS.targetAt(steady, 10).value, 200);
  const free = w.segments[7];
  assert.deepEqual(WORKOUTS.targetAt(free, 10), { target: 'grade', value: 0 });
  assert.equal(WORKOUTS.targetAt(null, 10), null);
});

test('label returns the step name', () => {
  assert.equal(WORKOUTS.label({ name: 'On' }), 'On');
  assert.equal(WORKOUTS.label(null), '');
});
