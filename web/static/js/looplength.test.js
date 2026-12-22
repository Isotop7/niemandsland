// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const LoopLength = require('./looplength.js');

test('the default is 20 km and the range is 5 to 100 km in 5 km steps', () => {
  assert.equal(LoopLength.DEFAULT, 20000);
  assert.equal(LoopLength.MIN, 5000);
  assert.equal(LoopLength.MAX, 100000);
  assert.equal(LoopLength.STEP, 5000);
});

test('step moves by 5 km and stops at the bounds', () => {
  assert.equal(LoopLength.step(20000, 1), 25000);
  assert.equal(LoopLength.step(20000, -1), 15000);
  assert.equal(LoopLength.step(5000, -1), 5000);
  assert.equal(LoopLength.step(100000, 1), 100000);
  assert.equal(LoopLength.step(100000, -1), 95000);
  assert.equal(LoopLength.step(15000, 1), 20000);
});

test('values snap to the step and bad input falls back to 20 km', () => {
  assert.equal(LoopLength.clamp(15000), 15000);
  assert.equal(LoopLength.clamp(12000), 10000);
  assert.equal(LoopLength.clamp(12500), 15000);
  assert.equal(LoopLength.clamp(1000), 20000);
  assert.equal(LoopLength.clamp(250000), 20000);
  assert.equal(LoopLength.clamp(''), 20000);
  assert.equal(LoopLength.clamp('abc'), 20000);
  assert.equal(LoopLength.clamp(undefined), 20000);
  assert.equal(LoopLength.clamp(NaN), 20000);
  assert.equal(LoopLength.clamp(Infinity), 20000);
});

test('label formats metres as whole kilometres, snapping first', () => {
  assert.equal(LoopLength.label(20000), '20 km');
  assert.equal(LoopLength.label(5000), '5 km');
  assert.equal(LoopLength.label(100000), '100 km');
  assert.equal(LoopLength.label(12000), '10 km');
  assert.equal(LoopLength.label('nope'), '20 km');
});

test('label shows miles with one decimal in imperial', () => {
  assert.equal(LoopLength.label(20000, 'imperial'), '12.4 mi');
  assert.equal(LoopLength.label(5000, 'imperial'), '3.1 mi');
  assert.equal(LoopLength.label(100000, 'imperial'), '62.1 mi');
  // The stored length stays metres and snaps to the metric 5 km step.
  assert.equal(LoopLength.label(12000, 'imperial'), '6.2 mi');
  assert.equal(LoopLength.label('nope', 'imperial'), '12.4 mi');
});
