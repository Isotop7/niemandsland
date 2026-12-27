/*
 * Saved-ride filtering: match names and derive month choices from ride
 * timestamps. No DOM, so the file also runs under Node for tests.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.RideFilter = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June',
    'July', 'August', 'September', 'October', 'November', 'December'];

  // The datetime keeps the ride's own offset; its leading year and month
  // therefore identify the month without moving it across a time-zone boundary.
  function monthKey(datetime) {
    const match = /^(\d{4})-(\d{2})-\d{2}T/.exec(datetime || '');
    if (!match || Number(match[2]) < 1 || Number(match[2]) > 12) return '';
    return match[1] + '-' + match[2];
  }

  function monthLabel(key) {
    const match = /^(\d{4})-(\d{2})$/.exec(key || '');
    if (!match || Number(match[2]) < 1 || Number(match[2]) > 12) return key;
    return MONTHS[Number(match[2]) - 1] + ' ' + match[1];
  }

  // evaluate returns the actual row visibility and month options for the DOM
  // adapters. Keeping a selected month in the options preserves that filter
  // when a swap temporarily removes all of its rows.
  function evaluate(rows, query, selectedMonth) {
    const needle = String(query || '').trim().toLowerCase();
    const months = {};
    const visibility = rows.map(function (row) {
      const key = monthKey(row.datetime);
      if (key) months[key] = monthLabel(key);
      const nameMatch = !needle || String(row.name || '').toLowerCase().indexOf(needle) !== -1;
      const monthMatch = !selectedMonth || key === selectedMonth;
      return row.editing || (nameMatch && monthMatch);
    });
    if (selectedMonth && !months[selectedMonth]) {
      months[selectedMonth] = monthLabel(selectedMonth);
    }
    return {
      visibility: visibility,
      months: Object.keys(months).sort().reverse().map(function (key) {
        return { value: key, label: months[key] };
      }),
      empty: rows.length > 0 && visibility.every(function (visible) { return !visible; }),
    };
  }

  return { monthKey: monthKey, monthLabel: monthLabel, evaluate: evaluate };
});
