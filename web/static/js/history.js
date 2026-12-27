/*
 * History page wiring: theme, the settings dialog and inline row rename.
 * The history page does not load the ride engine or Bluetooth layer.
 */
(function () {
  'use strict';

  const $ = function (sel, root) { return (root || document).querySelector(sel); };
  const $$ = function (sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); };
  const RideFilter = window.RideFilter;
  const STRAVA_UPLOAD_URL = 'https://www.strava.com/upload/select';

  function toast(message, kind) {
    const box = $('#toasts');
    if (!box) return;
    const el = document.createElement('div');
    el.className = 'toast is-' + (kind || 'info');
    el.setAttribute('role', kind === 'danger' ? 'alert' : 'status');
    const text = document.createElement('span');
    text.textContent = message;
    const close = document.createElement('button');
    close.type = 'button';
    close.className = 'toast-close';
    close.setAttribute('aria-label', 'Dismiss');
    close.innerHTML = '<svg class="icon" aria-hidden="true"><use href="#i-x"/></svg>';
    close.addEventListener('click', function () {
      el.remove();
    });
    el.append(text, close);
    box.append(el);
    while (box.children.length > 3) box.firstElementChild.remove();
    setTimeout(function () {
      el.remove();
    }, kind === 'danger' ? 8000 : 5000);
  }

  // --- theme ---------------------------------------------------------------

  const themeButton = $('[data-action="toggle-theme"]');
  if (themeButton) {
    themeButton.addEventListener('click', function () {
      const root = document.documentElement;
      const next = root.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
      root.setAttribute('data-theme', next);
      const scheme = document.querySelector('meta[name="color-scheme"]');
      if (scheme) scheme.setAttribute('content', next);
      const color = document.querySelector('meta[name="theme-color"]');
      if (color) color.setAttribute('content', next === 'light' ? '#f1f4f8' : '#0b0d10');
      document.cookie = 'nl_theme=' + next + '; path=/; max-age=31536000; samesite=lax';
      themeButton.setAttribute('aria-label', 'Switch to ' + (next === 'dark' ? 'light' : 'dark') + ' mode');
      themeButton.setAttribute('title', 'Switch to ' + (next === 'dark' ? 'light' : 'dark') + ' mode');
    });
  }

  // --- settings dialog -----------------------------------------------------

  const modal = $('#settings-modal');
  const settingsBody = $('#settings-body');
  let modalOpener = null;
  // Everything behind the dialog, made inert while it is open.
  const pageShell = $$('body > *:not(.sprite):not(#boot):not(#toasts):not(.modal)');

  function openSettings() {
    if (!modal) return;
    modalOpener = document.activeElement;
    modal.hidden = false;
    modal.classList.add('is-active');
    // Tab is trapped by script; inert also keeps a screen reader's virtual
    // cursor inside the dialog.
    pageShell.forEach(function (el) { el.inert = true; });
    if (settingsBody) {
      const close = $('[data-action="close-settings"]', modal);
      if (close) close.focus();
      window.htmx.ajax('GET', '/settings', { target: '#settings-body', swap: 'innerHTML' }).then(function () {
        const first = $('#settings-body input');
        if (first) first.focus();
      }, function () {
        if (close && close.isConnected) close.focus();
      });
    }
  }

  function closeSettings() {
    if (!modal || modal.hidden) return;
    modal.hidden = true;
    modal.classList.remove('is-active');
    pageShell.forEach(function (el) { el.inert = false; });
    if (modalOpener && modalOpener.isConnected) modalOpener.focus();
    modalOpener = null;
  }

  // Keep Tab inside the dialog while it is open, like the main page.
  function trapTab(event) {
    if (event.key !== 'Tab') return;
    const container = event.currentTarget;
    const focusable = $$('button, input, select, a[href]', container).filter(function (el) {
      return !el.disabled && (el.checkVisibility ? el.checkVisibility({ visibilityProperty: true }) : el.offsetParent !== null);
    });
    if (focusable.length === 0) return;
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  }

  if (modal) modal.addEventListener('keydown', trapTab);

  const openButton = $('[data-action="open-settings"]');
  if (openButton) openButton.addEventListener('click', openSettings);
  $('.modal-background', modal || document).addEventListener('click', closeSettings);

  document.addEventListener('click', function (event) {
    if (event.target.closest('[data-action="close-settings"]')) closeSettings();
  });

  // --- saved ride filter ---------------------------------------------------

  const rideFilter = $('[data-ride-filter]');
  const rideFilterName = $('[data-ride-filter-name]', rideFilter);
  const rideFilterMonth = $('[data-ride-filter-month]', rideFilter);
  const rideFilterEmpty = $('[data-ride-filter-empty]');

  function applyRideFilter() {
    const list = $('#rides-list');
    if (!list || !rideFilterName || !rideFilterMonth) return;
    const rows = $$('.ride-item', list);
    const result = RideFilter.evaluate(rows.map(function (row) {
      const time = $('time[datetime]', row);
      return {
        name: row.dataset.name,
        datetime: time ? time.getAttribute('datetime') : '',
        editing: row.dataset.editing === 'on' || !!$('.rename-form', row),
      };
    }), rideFilterName.value, rideFilterMonth.value);

    const selected = rideFilterMonth.value;
    rideFilterMonth.replaceChildren(new window.Option('All months', ''));
    result.months.forEach(function (month) {
      rideFilterMonth.add(new window.Option(month.label, month.value));
    });
    rideFilterMonth.value = selected;
    rows.forEach(function (row, index) {
      row.hidden = !result.visibility[index];
    });
    if (rideFilterEmpty) rideFilterEmpty.hidden = !result.empty;
  }

  if (rideFilter && rideFilterName && rideFilterMonth) {
    rideFilter.hidden = false;
    rideFilterName.addEventListener('input', applyRideFilter);
    rideFilterMonth.addEventListener('change', applyRideFilter);
    document.body.addEventListener('htmx:afterSettle', applyRideFilter);
    document.body.addEventListener('htmx:oobAfterSwap', applyRideFilter);
    applyRideFilter();
  }

  // --- inline row rename ---------------------------------------------------

  function startRowRename(button) {
    const row = button.closest('[data-row]');
    if (!row || row.dataset.editing === 'on') return;
    const kind = row.dataset.kind;
    const id = row.dataset.id;
    const name = row.dataset.name || '';
    row._renameOriginal = row.innerHTML;
    row._renameDone = false;
    row.dataset.editing = 'on';
    const form = document.createElement('form');
    form.className = 'rename-form';
    form.setAttribute('hx-patch', (kind === 'route' ? '/routes/' : '/rides/') + encodeURIComponent(id));
    form.setAttribute('hx-target', 'closest li');
    form.setAttribute('hx-swap', 'outerHTML');
    const input = document.createElement('input');
    input.className = 'input is-small rename-input';
    input.name = 'name';
    input.value = name;
    input.maxLength = 100;
    input.setAttribute('aria-label', kind === 'route' ? 'Route name' : 'Ride name');
    const save = document.createElement('button');
    save.type = 'submit';
    save.className = 'button is-small';
    save.textContent = 'Save';
    const cancel = document.createElement('button');
    cancel.type = 'button';
    cancel.className = 'button is-small';
    cancel.dataset.action = 'rename-cancel';
    cancel.textContent = 'Cancel';
    form.append(input, save, cancel);
    row.replaceChildren(form);
    if (window.htmx) window.htmx.process(form);
    input.focus();
    input.select();
  }

  function cancelRowRename(row) {
    if (!row) return;
    row._renameDone = true;
    if (row._renameOriginal) {
      row.innerHTML = row._renameOriginal;
      row._renameOriginal = null;
      delete row.dataset.editing;
      applyRideFilter();
      const pencil = row.querySelector('[data-action="rename-row"]');
      if (pencil) pencil.focus();
      return;
    }
    const kind = row.dataset.kind;
    window.htmx.ajax('GET', kind === 'route' ? '/partials/routes' : '/partials/rides', {
      target: kind === 'route' ? '#routes-list' : '#rides-list',
      swap: 'outerHTML',
    });
  }

  document.addEventListener('submit', function (event) {
    const form = event.target.closest ? event.target.closest('.rename-form') : null;
    if (!form) return;
    const row = form.closest('[data-row]');
    if (row) row._renameDone = true;
  });

  document.addEventListener('focusout', function (event) {
    const input = event.target;
    if (!input || !input.matches || !input.matches('.rename-input')) return;
    const form = input.closest('.rename-form');
    const row = form && form.closest('[data-row]');
    if (!form || !row) return;
    setTimeout(function () {
      if (!form.isConnected || row._renameDone) return;
      if (input.value.trim() === (row.dataset.name || '')) {
        cancelRowRename(row);
        return;
      }
      row._renameDone = true;
      if (typeof form.requestSubmit === 'function') form.requestSubmit();
    }, 0);
  });

  document.addEventListener('click', function (event) {
    const strava = event.target.closest('[data-action="strava-upload"]');
    if (strava) {
      const win = window.open(STRAVA_UPLOAD_URL, '_blank');
      if (win) win.opener = null;
      else toast('Strava upload page was blocked. The FIT file is downloading; open strava.com/upload/select.', 'danger');
      return;
    }
    const rename = event.target.closest('[data-action="rename-row"]');
    if (rename) {
      startRowRename(rename);
      return;
    }
    const cancel = event.target.closest('[data-action="rename-cancel"]');
    if (cancel) {
      cancelRowRename(cancel.closest('[data-row]'));
      return;
    }
  });

  document.addEventListener('keydown', function (event) {
    if (event.key !== 'Escape') return;
    const input = event.target;
    if (input && input.matches && input.matches('.rename-input')) {
      const row = input.closest('[data-row]');
      if (row) {
        event.preventDefault();
        cancelRowRename(row);
        return;
      }
    }
    if (modal && !modal.hidden) {
      event.preventDefault();
      closeSettings();
    }
  });

  document.body.addEventListener('htmx:afterSwap', function (event) {
    const target = event.detail.target;
    const renameInput = target && target.querySelector ? target.querySelector('.rename-input') : null;
    if (renameInput) {
      renameInput.focus();
      if (renameInput.select) renameInput.select();
    }
  });

  // A successful reset answers with the restored settings form and the OOB
  // #boot; clear the stale warning banner the same way the main page does.
  document.body.addEventListener('htmx:afterRequest', function (event) {
    const source = event.detail.requestConfig && event.detail.requestConfig.elt;
    if (!event.detail.successful || !source || source.id !== 'settings-reset') return;
    const body = $('#settings-body');
    if (!body || !body.querySelector('.notice.is-success')) return;
    const warning = $('#settings-warning');
    if (warning) warning.remove();
  });

  // This page is rendered on the server, units included: a saved unit change
  // only shows after a reload, so reload once the save succeeded.
  document.body.addEventListener('htmx:afterRequest', function (event) {
    const source = event.detail.requestConfig && event.detail.requestConfig.elt;
    if (!event.detail.successful || !source || source.id !== 'settings-form') return;
    const body = $('#settings-body');
    if (!body || !body.querySelector('.notice.is-success')) return;
    const boot = $('#boot');
    let next;
    try {
      next = boot ? JSON.parse(boot.dataset.boot).units : '';
    } catch (err) {
      next = '';
    }
    if (next && next !== document.body.dataset.units) window.location.reload();
  });
})();
