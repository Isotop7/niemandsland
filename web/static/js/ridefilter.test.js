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

function fakeElement(dataset) {
  return {
    dataset: dataset || {},
    hidden: true,
    value: '',
    listeners: {},
    options: [],
    addEventListener: function (type, listener) { this.listeners[type] = listener; },
    replaceChildren: function (option) {
      this.options = [option];
      this.value = option.value;
    },
    add: function (option) { this.options.push(option); },
    querySelector: function () { return null; },
    querySelectorAll: function () { return []; },
  };
}

// Enough DOM for the shared adapter, including the filter markup that pages
// without ridefilter.js must be able to ignore safely.
function fakeDOM() {
  const filter = fakeElement();
  const name = fakeElement();
  const month = fakeElement();
  const empty = fakeElement();
  const body = fakeElement();
  const list = fakeElement();
  const rideRows = [
    { name: 'Morning ride', datetime: '2026-01-15T08:00:00+01:00' },
    { name: 'Evening ride', datetime: '2026-02-01T18:30:00+01:00' },
  ].map(function (ride) {
    const row = fakeElement({ name: ride.name });
    const time = fakeElement();
    time.getAttribute = function (attribute) {
      return attribute === 'datetime' ? ride.datetime : null;
    };
    row.querySelector = function (selector) {
      return selector === 'time[datetime]' ? time : null;
    };
    return row;
  });
  list.querySelectorAll = function (selector) {
    return selector === '.ride-item' ? rideRows : [];
  };
  filter.querySelector = function (selector) {
    if (selector === '[data-ride-filter-name]') return name;
    if (selector === '[data-ride-filter-month]') return month;
    return null;
  };
  const document = {
    body: body,
    querySelector: function (selector) {
      if (selector === '[data-ride-filter]') return filter;
      if (selector === '[data-ride-filter-empty]') return empty;
      if (selector === '#rides-list') return list;
      return null;
    },
    querySelectorAll: function () { return []; },
  };
  const window = {
    Option: function (label, value) {
      this.label = label;
      this.value = value;
    },
  };
  return {
    document: document,
    window: window,
    filter: filter,
    name: name,
    month: month,
    empty: empty,
    body: body,
    rows: rideRows,
  };
}

test('the DOM adapter ignores missing helpers without revealing or wiring the filter', () => {
  [undefined, {}].forEach(function (helper) {
    const dom = fakeDOM();
    const adapter = RideFilter.createAdapter(helper, dom.document, dom.window);
    assert.equal(dom.filter.hidden, true);
    assert.equal(dom.name.listeners.input, undefined);
    assert.equal(dom.month.listeners.change, undefined);
    assert.equal(dom.body.listeners['htmx:afterSettle'], undefined);
    assert.doesNotThrow(function () { adapter.apply(); });
    assert.deepEqual(dom.rows.map(function (row) { return row.hidden; }), [true, true]);
  });
});

test('apply tolerates the helper becoming unavailable after initialization', () => {
  const dom = fakeDOM();
  const helper = Object.assign({}, RideFilter);
  dom.name.value = 'morning';
  const adapter = RideFilter.createAdapter(helper, dom.document, dom.window);
  assert.deepEqual(dom.rows.map(function (row) { return row.hidden; }), [false, true]);

  delete helper.evaluate;
  dom.name.value = 'no match';
  assert.doesNotThrow(function () { adapter.apply(); });
  assert.deepEqual(dom.rows.map(function (row) { return row.hidden; }), [false, true]);
});

test('the DOM adapter initializes and reapplies normal filtering', () => {
  const dom = fakeDOM();
  dom.name.value = 'morning';
  const adapter = RideFilter.createAdapter(RideFilter, dom.document, dom.window);

  assert.equal(dom.filter.hidden, false);
  assert.equal(typeof dom.name.listeners.input, 'function');
  assert.equal(typeof dom.month.listeners.change, 'function');
  assert.equal(typeof dom.body.listeners['htmx:afterSettle'], 'function');
  assert.equal(typeof dom.body.listeners['htmx:oobAfterSwap'], 'function');
  assert.deepEqual(dom.rows.map(function (row) { return row.hidden; }), [false, true]);
  assert.deepEqual(dom.month.options.map(function (option) { return option.value; }), [
    '', '2026-02', '2026-01',
  ]);

  dom.name.value = 'no match';
  dom.name.listeners.input();
  assert.deepEqual(dom.rows.map(function (row) { return row.hidden; }), [true, true]);
  assert.equal(dom.empty.hidden, false);

  dom.name.value = '';
  dom.month.value = '2026-02';
  dom.month.listeners.change();
  assert.deepEqual(dom.rows.map(function (row) { return row.hidden; }), [true, false]);
  assert.equal(dom.month.value, '2026-02');
  assert.equal(dom.empty.hidden, true);

  // Rename cancellation calls apply directly, including after list swaps.
  assert.doesNotThrow(function () { adapter.apply(); });
});
