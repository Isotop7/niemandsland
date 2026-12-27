// Run with: node --test web/static/js/ridefilter.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const RideFilter = require('./ridefilter.js');

const rows = [
  { name: 'Morning ride', datetime: '2026-01-15T08:00:00+01:00' },
  { name: 'Evening ride', datetime: '2026-02-01T18:30:00+01:00' },
  { name: 'morning workout', datetime: '2025-12-31T23:30:00-05:00' },
];

test('name filtering returns case-insensitive row visibility and the empty state', () => {
  const result = RideFilter.evaluate(rows, '  MORNING ', '');
  assert.deepEqual(result.visibility, [true, false, true]);
  assert.equal(result.empty, false);

  const none = RideFilter.evaluate(rows, 'no such ride', '');
  assert.deepEqual(none.visibility, [false, false, false]);
  assert.equal(none.empty, true);

  const unfiltered = RideFilter.evaluate(rows, '', '');
  assert.deepEqual(unfiltered.visibility, [true, true, true]);
  assert.equal(unfiltered.empty, false);
});

test('month choices come from datetime and combine with the name filter', () => {
  const result = RideFilter.evaluate(rows, 'ride', '2026-02');
  assert.deepEqual(result.visibility, [false, true, false]);
  assert.deepEqual(result.months, [
    { value: '2026-02', label: 'February 2026' },
    { value: '2026-01', label: 'January 2026' },
    { value: '2025-12', label: 'December 2025' },
  ]);

  // The recorded offset, not a UTC conversion, decides the ride's month.
  assert.equal(RideFilter.monthKey('2026-01-01T00:30:00+14:00'), '2026-01');
  assert.equal(RideFilter.monthKey('not a timestamp'), '');
});

test('replacement rows keep the selected month available and reapply both filters', () => {
  const before = RideFilter.evaluate(rows, 'morning', '2026-01');
  assert.deepEqual(before.visibility, [true, false, false]);

  const replacement = [
    { name: 'Morning ride', datetime: '2026-03-01T08:00:00+01:00' },
    { name: 'Another ride', datetime: '2026-03-02T08:00:00+01:00' },
  ];
  const after = RideFilter.evaluate(replacement, 'morning', '2026-01');
  assert.deepEqual(after.visibility, [false, false]);
  assert.equal(after.empty, true);
  assert.equal(after.months.some(function (month) { return month.value === '2026-01'; }), true);

  const cleared = RideFilter.evaluate(replacement, '', '');
  assert.deepEqual(cleared.visibility, [true, true]);
  assert.equal(cleared.empty, false);
});

test('an editing row stays visible and an actually empty list is not a filter miss', () => {
  const editing = RideFilter.evaluate([
    { name: 'Morning ride', datetime: '', editing: true },
    { name: 'Evening ride', datetime: '2026-02-01T18:30:00+01:00' },
  ], 'no match', '2026-01');
  assert.deepEqual(editing.visibility, [true, false]);
  assert.equal(editing.empty, false);

  const empty = RideFilter.evaluate([], 'anything', '2026-01');
  assert.deepEqual(empty.visibility, []);
  assert.equal(empty.empty, false);
});
