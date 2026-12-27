/*
 * Saved-ride filtering: match names and derive month choices from ride
 * timestamps. The DOM adapter takes its document and window as arguments,
 * so the file also runs under Node for tests.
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

  // createAdapter owns the DOM shared by the app and history pages. It does
  // nothing without the filter markup or a usable helper, including when a
  // page loads the rename adapter without this script.
  function createAdapter(helper, doc, win) {
    const $ = function (sel, root) { return (root || doc).querySelector(sel); };
    const $$ = function (sel, root) { return Array.prototype.slice.call((root || doc).querySelectorAll(sel)); };
    const rideFilter = $('[data-ride-filter]');
    const name = $('[data-ride-filter-name]', rideFilter);
    const month = $('[data-ride-filter-month]', rideFilter);
    const empty = $('[data-ride-filter-empty]');

    function apply() {
      if (!helper || typeof helper.evaluate !== 'function') return;
      const list = $('#rides-list');
      if (!list || !name || !month) return;
      const rows = $$('.ride-item', list);
      const result = helper.evaluate(rows.map(function (row) {
        const time = $('time[datetime]', row);
        return {
          name: row.dataset.name,
          datetime: time ? time.getAttribute('datetime') : '',
          editing: row.dataset.editing === 'on' || !!$('.rename-form', row),
        };
      }), name.value, month.value);

      const selected = month.value;
      month.replaceChildren(new win.Option('All months', ''));
      result.months.forEach(function (choice) {
        month.add(new win.Option(choice.label, choice.value));
      });
      month.value = selected;

      rows.forEach(function (row, index) {
        row.hidden = !result.visibility[index];
      });
      if (empty) empty.hidden = !result.empty;
    }

    if (rideFilter && name && month && helper && typeof helper.evaluate === 'function') {
      rideFilter.hidden = false;
      name.addEventListener('input', apply);
      month.addEventListener('change', apply);
      // Settling covers row and list swaps as well as OOB list replacements;
      // the controls themselves sit outside #rides-list and keep their values.
      doc.body.addEventListener('htmx:afterSettle', apply);
      doc.body.addEventListener('htmx:oobAfterSwap', apply);
      apply();
    }
    return { apply: apply };
  }

  return {
    monthKey: monthKey,
    monthLabel: monthLabel,
    evaluate: evaluate,
    createAdapter: createAdapter,
  };
});
