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

test('builder resolves rows into a stored workout', () => {
  const blocks = [
    { repeat: 1, steps: [{ name: 'Warm-up', seconds: 600, target: 'percent', from: 50, to: 75 }] },
    { repeat: 3, steps: [
      { name: 'On', seconds: 180, target: 'percent', from: 120, to: '' },
      { name: 'Off', seconds: 120, target: 'watt', from: 100, to: 100 },
    ] },
    { repeat: 1, steps: [{ name: 'Cool-down', seconds: 300, target: 'grade', from: 0, to: -2 }] },
  ];
  const res = WORKOUTS.builder('Morning intervals', blocks, { ftpW: 250 });
  assert.equal(res.error, undefined);
  const w = res.workout;
  assert.equal(w.name, 'Morning intervals');
  // Percent rows resolve against the FTP and record it, like the parser.
  assert.equal(w.ftpW, 250);
  assert.deepEqual(w.blocks[0].steps[0], { name: 'Warm-up', seconds: 600, target: 'watt', from: 125, to: 188 });
  // A missing to repeats from: a steady step.
  assert.deepEqual(w.blocks[1].steps[0], { name: 'On', seconds: 180, target: 'watt', from: 300, to: 300 });
  assert.equal(w.blocks[1].repeat, 3);
  assert.deepEqual(w.blocks[2].steps[0], { name: 'Cool-down', seconds: 300, target: 'grade', from: 0, to: -2 });
  // The resolved workout rides through the normal expansion.
  const expanded = WORKOUTS.build(w);
  assert.equal(expanded.segments.length, 1 + 3 * 2 + 1);
  assert.equal(expanded.total, 600 + 3 * 300 + 300);
});

test('builder keeps the edited workout FTP without percent rows', () => {
  const blocks = [{ repeat: 1, steps: [{ name: 'Steady', seconds: 60, target: 'watt', from: 200, to: 200 }] }];
  const res = WORKOUTS.builder('Edit', blocks, { ftpW: 300, keepFTPW: 250 });
  assert.equal(res.workout.ftpW, 250);
  const fresh = WORKOUTS.builder('New', blocks, { ftpW: 300 });
  assert.equal(fresh.workout.ftpW, 0);
});

test('builder refuses bad rows with a readable error', () => {
  const step = (over) => Object.assign({ name: 'A', seconds: 60, target: 'watt', from: 100, to: 100 }, over);
  const one = (over) => [{ repeat: 1, steps: [step(over)] }];
  const cases = [
    ['  ', one({}), {}, 'name'],
    ['x'.repeat(101), one({}), {}, 'limited to 100'],
    ['Ok', [], {}, 'no steps'],
    ['Ok', one({ name: '' }), {}, 'name is required'],
    ['Ok', one({ name: 'two\nlines' }), {}, 'single-line'],
    ['Ok', one({ seconds: 0 }), {}, 'duration out of range'],
    ['Ok', one({ seconds: 12 * 3600 + 1 }), {}, 'duration out of range'],
    ['Ok', one({ from: 10 }), {}, 'outside 20 to 1000 W'],
    ['Ok', one({ from: 2000 }), {}, 'outside 20 to 1000 W'],
    ['Ok', one({ target: 'grade', from: 50 }), {}, 'outside -40 to 40 %'],
    ['Ok', one({ from: 'abc' }), {}, 'must be a number'],
    ['Ok', [{ repeat: 0, steps: [step({})] }], {}, 'repeat must be between 1 and 100'],
    ['Ok', [{ repeat: 101, steps: [step({})] }], {}, 'repeat must be between 1 and 100'],
    ['Ok', [{ repeat: 1, steps: [] }], {}, 'has no steps'],
    // Percent targets need a valid FTP setting.
    ['Ok', one({ target: 'percent', from: 80 }), {}, 'Set an FTP in Settings'],
    ['Ok', one({ target: 'percent', from: 80 }), { ftpW: 20 }, 'Set an FTP in Settings'],
    // A percent target that resolves outside the watt range says so in percent terms.
    ['Ok', one({ target: 'percent', from: 5 }), { ftpW: 100 }, '% FTP target resolves outside 20 to 1000 W'],
    ['Ok', one({ target: 'percent', from: 2000 }), { ftpW: 100 }, '% FTP target resolves outside 20 to 1000 W'],
    // Expanded steps and total length are capped.
    ['Ok', [{ repeat: 100, steps: Array.from({ length: 11 }, () => step({})) }], {}, 'the limit is 1000'],
    ['Ok', [{ repeat: 100, steps: [step({ seconds: 12 * 3600 })] }], {}, 'more than 12 h'],
  ];
  for (const [name, blocks, opts, want] of cases) {
    const res = WORKOUTS.builder(name, blocks, opts);
    assert.ok(res.error, 'expected an error for ' + want);
    assert.ok(res.error.includes(want), 'error "' + res.error + '" should mention ' + want);
    assert.equal(res.workout, undefined);
  }
  // Block count is capped too.
  const many = Array.from({ length: 201 }, () => ({ repeat: 1, steps: [step({})] }));
  assert.ok(WORKOUTS.builder('Ok', many, {}).error.includes('the limit is 200'));
});

test('rows converts a stored workout back into builder rows', () => {
  const blocks = WORKOUTS.rows(sample());
  assert.equal(blocks.length, 3);
  assert.equal(blocks[1].repeat, 3);
  assert.deepEqual(blocks[0].steps[0], {
    name: 'Warm-up', seconds: 120, target: 'watt', from: 100, to: 150, ramp: true,
  });
  assert.deepEqual(blocks[1].steps[0], {
    name: 'On', seconds: 60, target: 'watt', from: 200, to: 200, ramp: false,
  });
  assert.equal(blocks[2].steps[0].target, 'grade');
  // Round trip: rows build back into the same steps.
  const res = WORKOUTS.builder('Test intervals', blocks, { keepFTPW: 200 });
  assert.equal(res.error, undefined);
  assert.deepEqual(res.workout.blocks, sample().blocks);
  assert.equal(res.workout.ftpW, 200);
  assert.equal(WORKOUTS.rows(null).length, 0);
});
