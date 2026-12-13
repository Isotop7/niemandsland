// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const PROFILES = require('./profiles.js');

test('defaults are copies, not shared state', () => {
  const a = PROFILES.defaults('intervals');
  a.rounds = 99;
  assert.equal(PROFILES.defaults('intervals').rounds, 5);
  const all = PROFILES.defaults();
  assert.equal(all.hills.duration, 2700);
  assert.equal(all.intervals.shape, 'flat');
  assert.equal(PROFILES.defaults('manual'), undefined);
  assert.equal(PROFILES.defaults('nope'), undefined);
});

test('parameters clamp to their ranges and the grade cap', () => {
  const p = PROFILES.clampParams('hills', {
    duration: 1, flatGrade: 9, climbGrade: 99, flatLen: 5000, climbLen: -1,
  }, 8);
  assert.equal(p.duration, 300);
  assert.equal(p.flatGrade, 5);
  assert.equal(p.climbGrade, 8);
  assert.equal(p.flatLen, 600);
  assert.equal(p.climbLen, 30);

  const q = PROFILES.clampParams('intervals', { rounds: 50, on: 30.4, step: 9, shape: 'spiral' }, 4);
  assert.equal(q.rounds, 20);
  assert.equal(q.on, 30.4);
  assert.equal(q.off, 120);
  assert.equal(q.step, 3);
  assert.equal(q.onGrade, 4);
  assert.equal(q.offGrade, 0);
  assert.equal(q.shape, 'flat');
});

test('a grade cap below a slider minimum still wins', () => {
  const p = PROFILES.clampParams('intervals', { onGrade: 6 }, 0);
  assert.equal(p.onGrade, 0);
});

test('rolling hills alternates and ends at the duration', () => {
  const p = PROFILES.build('hills', {
    duration: 400, flatGrade: 1, climbGrade: 6, flatLen: 120, climbLen: 90,
  }, 10);
  assert.equal(p.preset, 'hills');
  assert.equal(p.segments.length, 4);
  assert.deepEqual(p.segments.map(s => s.kind), ['flat', 'climb', 'flat', 'climb']);
  assert.deepEqual(p.segments.map(s => s.grade), [1, 6, 1, 6]);
  assert.deepEqual(p.segments.map(s => s.seconds), [120, 90, 120, 70]);
  assert.equal(p.total, 400);
  assert.deepEqual(p.starts, [0, 120, 210, 330]);
});

test('rolling hills with a duration shorter than the first block', () => {
  const p = PROFILES.build('hills', { duration: 300, flatLen: 600 }, 10);
  assert.equal(p.segments.length, 1);
  assert.equal(p.segments[0].seconds, 300);
});

test('intervals place warm-up, rounds and cool-down', () => {
  const p = PROFILES.build('intervals', {
    shape: 'flat', rounds: 2, on: 60, off: 30,
    onGrade: 6, offGrade: 1, warmup: 300, cooldown: 240,
  }, 10);
  assert.deepEqual(p.segments.map(s => s.kind), ['warmup', 'on', 'off', 'on', 'off', 'cooldown']);
  assert.deepEqual(p.segments.map(s => s.grade), [1, 6, 1, 6, 1, 1]);
  assert.deepEqual(p.segments.map(s => s.round), [undefined, 1, 1, 2, 2, undefined]);
  assert.equal(p.total, 300 + 2 * 90 + 240);
});

test('rising intervals raise the work grade each round', () => {
  const p = PROFILES.build('intervals', {
    shape: 'rising', rounds: 4, on: 30, off: 30, onGrade: 6, offGrade: 0, step: 0.5,
  }, 10);
  const on = p.segments.filter(s => s.kind === 'on').map(s => s.grade);
  assert.deepEqual(on, [6, 6.5, 7, 7.5]);
});

test('pyramid intervals rise then fall, with two peaks on an even count', () => {
  const p = PROFILES.build('intervals', {
    shape: 'pyramid', rounds: 5, on: 30, off: 30, onGrade: 5, offGrade: 0, step: 1,
  }, 10);
  assert.deepEqual(p.segments.filter(s => s.kind === 'on').map(s => s.grade), [5, 6, 7, 6, 5]);

  const even = PROFILES.build('intervals', {
    shape: 'pyramid', rounds: 4, on: 30, off: 30, onGrade: 5, offGrade: 0, step: 1,
  }, 10);
  assert.deepEqual(even.segments.filter(s => s.kind === 'on').map(s => s.grade), [5, 6, 6, 5]);
});

test('rising grades plateau at the maximum grade', () => {
  const p = PROFILES.build('intervals', {
    shape: 'rising', rounds: 5, on: 30, off: 30, onGrade: 6, offGrade: 0, step: 2,
  }, 9);
  assert.deepEqual(p.segments.filter(s => s.kind === 'on').map(s => s.grade), [6, 8, 9, 9, 9]);
});

test('manual has no profile', () => {
  assert.equal(PROFILES.build('manual', {}, 10), null);
  assert.equal(PROFILES.build('nope', {}, 10), null);
});

test('the segment at a time, and the time left in it', () => {
  const p = PROFILES.build('intervals', {
    rounds: 2, on: 60, off: 30, onGrade: 6, offGrade: 0,
  }, 10);
  let at = PROFILES.at(p, 0);
  assert.equal(at.index, 0);
  assert.equal(at.segment.kind, 'on');
  assert.equal(at.left, 60);

  at = PROFILES.at(p, 59.5);
  assert.equal(at.index, 0);
  assert.equal(at.left, 0.5);

  at = PROFILES.at(p, 60);
  assert.equal(at.index, 1);
  assert.equal(at.segment.kind, 'off');
  assert.equal(at.left, 30);

  at = PROFILES.at(p, 200);
  assert.equal(at.index, 3);
  assert.equal(at.left, 0);
});

test('labels and ride names', () => {
  const hills = PROFILES.build('hills', { duration: 2700, flatGrade: 0, climbGrade: 5, flatLen: 180, climbLen: 120 }, 10);
  assert.equal(hills.name, 'Rolling hills · 45 min · 0/5 % · 3/2 min');

  const flat = PROFILES.build('intervals', { rounds: 5, on: 180, off: 120, onGrade: 6, shape: 'flat' }, 10);
  assert.equal(flat.name, 'Staged intervals · 5 × 3/2 min · 6 %');
  assert.equal(PROFILES.name('intervals', { shape: 'rising', rounds: 5, on: 180, off: 120, onGrade: 6 }), 'Staged intervals · Rising · 5 × 3/2 min · 6 %');
  assert.equal(PROFILES.name('intervals', { shape: 'pyramid', rounds: 3, on: 90, off: 90, onGrade: 7 }), 'Staged intervals · Pyramid · 3 × 1.5/1.5 min · 7 %');

  assert.equal(PROFILES.label({ kind: 'climb' }), 'Climb');
  assert.equal(PROFILES.label({ kind: 'warmup' }), 'Warm-up');
  assert.equal(PROFILES.label(null), '');
});
