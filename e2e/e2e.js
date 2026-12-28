// End-to-end check of the app with a simulated FTMS trainer and heart rate strap.
'use strict';
const fs = require('fs');
const path = require('path');
const https = require('https');
const { spawn } = require('child_process');
const { chromium } = require('playwright');
const SIM = require('../web/static/js/sim.js');
const mockBluetooth = require('./mock-bluetooth.js');

const BASE = process.env.NL_BASE || 'https://127.0.0.1:8443';
const SHOTS = process.env.NL_SHOTS || 'e2e/screenshots';
fs.mkdirSync(SHOTS, { recursive: true });

// With NL_START set to the binary, the test starts and stops the app itself.
function startServer() {
  const bin = process.env.NL_START;
  if (!bin) return Promise.resolve(null);
  const data = process.env.NL_E2E_DATA || '.e2e-data';
  fs.rmSync(data, { recursive: true, force: true });
  const child = spawn(bin, ['--addr', new URL(BASE).host, '--data', data], { stdio: ['ignore', 'inherit', 'inherit'] });
  // The child must not outlive this process, whatever happens below.
  process.on('exit', function () { child.kill(); });
  const deadline = Date.now() + 20000;
  return new Promise(function (resolve, reject) {
    const retry = function () {
      if (child.exitCode !== null) reject(new Error('the app exited with code ' + child.exitCode));
      else if (Date.now() > deadline) reject(new Error('the app did not become ready'));
      else setTimeout(attempt, 200);
    };
    const attempt = function () {
      https.get(BASE + '/healthz', { rejectUnauthorized: false }, function (res) {
        res.resume();
        if (res.statusCode === 200) resolve(child);
        else retry();
      }).on('error', retry);
    };
    attempt();
  });
}

// Stop the app the test started and wait for it to exit.
function stopServer(child) {
  if (!child || child.exitCode !== null) return Promise.resolve();
  return new Promise(function (resolve) {
    child.once('exit', function () { resolve(); });
    child.kill('SIGTERM');
    setTimeout(function () {
      if (child.exitCode === null) child.kill('SIGKILL');
      resolve();
    }, 5000).unref();
  });
}

// The page's own origin, without a trailing slash.
function locationOrigin() {
  return BASE.replace(/\/$/, '');
}

function scaleLabel(scale) {
  if (scale === 'route') return 'Route';
  return scale < 1000 ? scale + ' m' : scale / 1000 + ' km';
}

const failures = [];
function check(cond, what) {
  if (!cond) { failures.push(what); console.log('  FAIL: ' + what); }
  else console.log('  ok: ' + what);
}

// htmx processes swapped content after its settle delay, so new buttons have
// no htmx listener yet while they still carry the htmx-added class.
async function htmxReady(page, selector) {
  await page.waitForFunction(function (sel) {
    const el = document.querySelector(sel);
    if (!el) return false;
    if (el.closest('.htmx-added, .htmx-settling, .htmx-swapping')) return false;
    return !el.querySelector('.htmx-added, .htmx-settling, .htmx-swapping');
  }, selector, { timeout: 5000 });
}

// Set a range input and fire the event the page listens for.
async function setRange(page, selector, value) {
  await page.locator(selector).evaluate(function (el, v) {
    el.value = String(v);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  }, value);
}

// The last three control point writes once the reset has gone out. A finished
// ride must leave the bike at its defaults: flat (0 % grade), stop, reset.
async function finishTail(page) {
  await page.waitForFunction(function () {
    const w = window.__mock.writes;
    return w.length >= 3 && w[w.length - 1].op === 0x01;
  }, null, { timeout: 10000 });
  return page.evaluate(function () {
    return window.__mock.writes.slice(-3).map(function (w) {
      return { op: w.op, grade: w.op === 0x11 ? ((w.bytes[3] | (w.bytes[4] << 8)) << 16 >> 16) / 100 : null };
    });
  });
}

// Every ride ending waits in the summary dialog; nothing is posted before Save.
async function openSummary(page, title, timeout) {
  await page.waitForSelector('#ride-summary-modal.is-active', { timeout: timeout || 60000 });
  if (title) {
    const got = await page.locator('#ride-summary-title').textContent();
    check(got === title, 'the summary is titled "' + title + '": ' + got);
  }
}

async function saveRide(page, title) {
  await openSummary(page, title);
  await page.click('#ride-summary-save');
}

// The desk opens the Rides sheet itself after a save, and a sheet covers the
// workspace: close them before touching the page behind.
async function closeSheets(page) {
  await page.evaluate(function () {
    document.querySelectorAll('[data-sheet][open]').forEach(function (el) { el.open = false; });
  });
}

async function rideFilterState(page) {
  return page.evaluate(function () {
    const name = document.querySelector('[data-ride-filter-name]');
    const month = document.querySelector('[data-ride-filter-month]');
    const empty = document.querySelector('[data-ride-filter-empty]');
    return {
      name: name.value,
      month: month.value,
      rows: Array.from(document.querySelectorAll('#rides-list .ride-item')).map(function (row) {
        return { name: row.dataset.name, hidden: row.hidden };
      }),
      empty: !empty.hidden,
    };
  });
}

async function clearRideFilter(page) {
  await page.fill('[data-ride-filter-name]', '');
  await page.selectOption('[data-ride-filter-month]', '');
}

// The six device rows live in the Devices popover in the header. Open it
// before touching a row, close it before clicking anything it could cover.
async function openDevices(page) {
  if (await page.locator('#devices-toggle').getAttribute('aria-expanded') !== 'true') {
    await page.click('#devices-toggle');
  }
  await page.waitForSelector('#devices-panel:not([hidden])');
}

async function closeDevices(page) {
  if (await page.locator('#devices-toggle').getAttribute('aria-expanded') === 'true') {
    await page.click('#devices-toggle');
  }
  await page.waitForFunction(function () {
    const panel = document.querySelector('#devices-panel');
    return panel && panel.hidden;
  });
}

// The public BRouter instance occasionally drops a request (for example when
// its watchdog kills a route calculation). Retry the form submission until
// the server returns a card instead of an error partial.
async function planRoute(page, attempts) {
  const max = attempts || 4;
  for (let attempt = 1; attempt <= max; attempt++) {
    const pair = await Promise.all([
      page.waitForResponse(function (r) {
        return r.request().method() === 'POST' && new URL(r.url()).pathname === '/routes';
      }, { timeout: 90000 }),
      page.click('#route-form button[type=submit]'),
    ]);
    const body = await pair[0].text();
    if (body.indexOf('route-card') >= 0) {
      await page.waitForSelector('#route-result .route-card', { timeout: 10000 });
      return;
    }
    console.log('  route attempt ' + attempt + ' failed: ' + body.replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ').trim());
    await page.waitForTimeout(1500);
  }
  throw new Error('route planning failed after ' + max + ' attempts');
}

async function suggestLoops(page, attempts) {
  const max = attempts || 3;
  for (let attempt = 1; attempt <= max; attempt++) {
    const pair = await Promise.all([
      page.waitForResponse(function (r) {
        return r.request().method() === 'POST' && new URL(r.url()).pathname === '/suggestions';
      }, { timeout: 150000 }),
      page.click('#suggest-button'),
    ]);
    const body = await pair[0].text();
    if (body.indexOf('suggestion-card') >= 0) {
      await page.waitForSelector('#suggestions .suggestion-card', { timeout: 10000 });
      return;
    }
    console.log('  suggestion attempt ' + attempt + ' failed: ' + body.replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ').trim());
    await page.waitForTimeout(1500);
  }
  throw new Error('loop suggestions failed after ' + max + ' attempts');
}

async function layoutAudit(page, label) {
  const result = await page.evaluate(function () {
    const out = { small: [], unnamed: [], overflow: document.documentElement.scrollWidth > window.innerWidth + 1, tiny: [], wide: [] };
    if (out.overflow) {
      for (const el of document.querySelectorAll('body *')) {
        const r = el.getBoundingClientRect();
        if (r.width > 0 && (r.right > window.innerWidth + 1 || r.left < -1) && !el.closest('.leaflet-container')) {
          out.wide.push((el.id || el.className || el.tagName) + ' ' + Math.round(r.left) + '-' + Math.round(r.right));
          if (out.wide.length >= 5) break;
        }
      }
    }
    const els = Array.from(document.querySelectorAll('button, a[href], input:not([type=hidden]), select'))
      // Map attribution links are credits, not controls, and stay small.
      .filter(function (el) { return !el.closest('.leaflet-control-attribution'); });
    for (const el of els) {
      const r = el.getBoundingClientRect();
      if (r.width === 0 || r.height === 0 || el.closest('[hidden]')) continue;
      const labelled = el.labels && el.labels.length ? el.labels[0].textContent : '';
      const name = (el.getAttribute('aria-label') || labelled || el.textContent || el.getAttribute('title') || '').trim();
      const id = el.id || el.className || el.tagName;
      if (!name) out.unnamed.push(id);
      if (r.height < 43.5 || r.width < 43.5) out.small.push(id + ' ' + Math.round(r.width) + 'x' + Math.round(r.height));
    }
    for (const el of document.querySelectorAll('body *')) {
      const cs = getComputedStyle(el);
      const size = parseFloat(cs.fontSize);
      if (size > 0 && size < 12 && el.textContent.trim() && el.children.length === 0 && el.offsetParent !== null) {
        out.tiny.push((el.className || el.tagName) + ' ' + size + 'px "' + el.textContent.trim().slice(0, 20) + '"');
      }
    }
    // An icon that sits on top of the text next to it.
    out.overlap = [];
    for (const btn of document.querySelectorAll('.button')) {
      const icon = btn.querySelector(':scope > .icon');
      if (!icon || btn.closest('[hidden]')) continue;
      const ir = icon.getBoundingClientRect();
      if (ir.width === 0) continue;
      const range = document.createRange();
      range.selectNodeContents(btn);
      for (const tr of range.getClientRects()) {
        const isIcon = Math.abs(tr.left - ir.left) < 0.5 && Math.abs(tr.right - ir.right) < 0.5 && Math.abs(tr.top - ir.top) < 0.5;
        if (isIcon) continue;
        const x = Math.min(tr.right, ir.right) - Math.max(tr.left, ir.left);
        const y = Math.min(tr.bottom, ir.bottom) - Math.max(tr.top, ir.top);
        if (x > 0.5 && y > 0.5) out.overlap.push('"' + btn.textContent.trim() + '" ' + x.toFixed(1) + 'px');
      }
    }
    return out;
  });
  check(!result.overflow, label + ': no horizontal overflow ' + JSON.stringify(result.wide));
  check(result.unnamed.length === 0, label + ': every control has a name ' + JSON.stringify(result.unnamed));
  check(result.small.length === 0, label + ': touch targets >= 44px ' + JSON.stringify(result.small));
  check(result.tiny.length === 0, label + ': no text below 12px ' + JSON.stringify(result.tiny.slice(0, 5)));
  check(result.overlap.length === 0, label + ': icons do not cover their labels ' + JSON.stringify(result.overlap));
}

// A ride in progress on a wide screen is a cockpit that fits the viewport:
// the page does not scroll, the height profile and the map share one row,
// and nothing is cut off at the bottom.
async function rideFit(page, label, want) {
  want = want || {};
  const result = await page.evaluate(function () {
    const box = function (sel) { const el = document.querySelector(sel); return el ? el.getBoundingClientRect() : null; };
    const shown = function (el) {
      return !!(el && !el.closest('[hidden]') && el.getClientRects().length && getComputedStyle(el).display !== 'none');
    };
    const liveEl = document.querySelector('#live-chart');
    const profileEl = document.querySelector('#route-result .chart');
    const chartEl = shown(liveEl) ? liveEl : (shown(profileEl) ? profileEl : null);
    const chart = chartEl ? chartEl.getBoundingClientRect() : null;
    const map = box('#route-map');
    const cut = [];
    // An element inside a scroll container can reach past the viewport and
    // still be reachable: the container clips it and scrolls to it.
    const scrolls = function (el) {
      for (let p = el.parentElement; p; p = p.parentElement) {
        const s = getComputedStyle(p);
        if ((s.overflowY === 'auto' || s.overflowY === 'scroll') && p.scrollHeight > p.clientHeight + 1) return true;
      }
      return false;
    };
    for (const el of document.querySelectorAll('.page *')) {
      // Map tiles are placed by Leaflet and may sit outside its box.
      if (el.closest('[hidden]') || el.closest('.leaflet-container') || scrolls(el)) continue;
      const r = el.getBoundingClientRect();
      if (r.height > 0 && r.bottom > window.innerHeight + 1) cut.push((el.id || el.className || el.tagName) + ' +' + Math.round(r.bottom - window.innerHeight));
    }
    const panes = Array.from(document.querySelectorAll('.control .mode-pane')).filter(function (el) { return !el.hidden; });
    // The cockpit must not scroll anywhere: not the page, and not the
    // control panel trading a scrollbar for its live numbers.
    const panel = document.querySelector('#control');
    const scrollers = [panel].concat(panes, [document.querySelector('#power-trim')]);
    const innerScroll = scrollers.filter(function (el) {
      return el && el.scrollHeight > el.clientHeight + 1;
    }).map(function (el) { return (el.id || el.className) + ' ' + (el.scrollHeight - el.clientHeight); });
    // Every live number has to be readable without scrolling.
    const out = [];
    for (const el of document.querySelectorAll('[data-metric]')) {
      if (el.closest('[hidden]') || !el.getClientRects().length || scrolls(el)) continue;
      const r = el.getBoundingClientRect();
      if (r.bottom > window.innerHeight + 1 || r.top < -1) out.push((el.dataset.metric || el.className) + ' top ' + Math.round(r.top) + ' bottom ' + Math.round(r.bottom));
    }
    // The visible chart (profile or live) fills its cell instead of keeping
    // a width-derived height.
    const chartSvgEl = chartEl ? chartEl.querySelector('svg') : null;
    const chartSvg = chartSvgEl ? chartSvgEl.getBoundingClientRect() : null;
    const chartCs = chartEl ? getComputedStyle(chartEl) : null;
    const chartInner = chartEl
      ? chartEl.clientHeight - parseFloat(chartCs.paddingTop) - parseFloat(chartCs.paddingBottom)
      : null;
    const dot = shown(profileEl) ? box('#chart-dot') : null;
    const raw = document.querySelector('#raw');
    const logDocked = !!(raw && raw.open && getComputedStyle(raw).display !== 'none');
    return {
      scroll: document.documentElement.scrollHeight - window.innerHeight,
      scrollY: window.scrollY,
      sideBySide: !!chart && !!map && chart.right <= map.left + 1 && chart.top < map.bottom && map.top < chart.bottom,
      lowest: Math.max(box('#control').bottom, box('.route').bottom) - window.innerHeight,
      bottomGap: Math.round(Math.abs(box('#control').bottom - box('.route').bottom)),
      logDocked: logDocked,
      mapHeight: map ? Math.round(map.height) : null,
      paneScroll: panes.map(function (el) { return el.scrollHeight - el.clientHeight; }),
      innerScroll: innerScroll,
      readoutsOut: out,
      chartFill: chartInner !== null && chartSvg ? Math.round(chartInner - chartSvg.height) : null,
      dotRound: dot ? Math.round(dot.width * 10) / 10 + 'x' + Math.round(dot.height * 10) / 10 : null,
      cut: cut.slice(0, 6),
    };
  });
  check(result.scroll <= 1 && result.scrollY === 0, label + ': the page does not scroll ' + JSON.stringify(result));
  if (want.map !== false) check(result.sideBySide, label + ': the profile and the map share one row');
  check(result.lowest <= 1 && result.cut.length === 0, label + ': nothing is cut off ' + JSON.stringify(result.cut));
  check(result.logDocked || result.bottomGap <= 1, label + ': the route and the control end together ' + result.bottomGap);
  check(result.innerScroll.length === 0, label + ': the control panel does not scroll ' + JSON.stringify(result.innerScroll));
  check(result.readoutsOut.length === 0, label + ': every live readout is in view ' + JSON.stringify(result.readoutsOut));
  check(result.chartFill !== null && Math.abs(result.chartFill) <= 1, label + ': the profile fills its cell ' + JSON.stringify(result.chartFill));
  check(result.dotRound === null || Math.abs(parseFloat(result.dotRound) - parseFloat(result.dotRound.split('x')[1])) <= 1, label + ': the cursor dot stays round ' + result.dotRound);
}

// A ride that is not a route ride hides the map for the whole cockpit and
// lets the visible chart (live or profile) span the route panel, even while
// a route card is still loaded.
async function noMapCockpit(page, label) {
  check(await page.locator('#map-panel').isHidden(), label + ': the map is hidden');
  const span = await page.evaluate(function () {
    const map = document.querySelector('#map-panel');
    const live = document.querySelector('#live-chart');
    const profile = document.querySelector('#route-result .chart');
    const visible = function (el) {
      return !!(el && !el.closest('[hidden]') && el.getClientRects().length && getComputedStyle(el).display !== 'none');
    };
    const chartEl = visible(live) ? live : (visible(profile) ? profile : null);
    const panelEl = document.querySelector('#route-panel');
    const panelRect = panelEl.getBoundingClientRect();
    const ps = getComputedStyle(panelEl);
    const panel = panelRect.width - parseFloat(ps.paddingLeft) - parseFloat(ps.paddingRight)
      - parseFloat(ps.borderLeftWidth) - parseFloat(ps.borderRightWidth);
    const chart = chartEl ? chartEl.getBoundingClientRect() : null;
    return { mapShown: visible(map), chart: !!chart, gap: chart ? panel - chart.width : null };
  });
  check(!span.mapShown, label + ': the map leaves the grid');
  check(span.chart && Math.abs(span.gap) <= 1, label + ': the chart spans the route panel ' + JSON.stringify(span));
}

// A landscape phone keeps the metrics with a value in one row, filling the
// strip, with the profile and map beside each other and the Control panel
// reachable above the fixed ride bar.
async function landscapeRide(page, label) {
  const result = await page.evaluate(function () {
    const shown = function (el) {
      return !!(el && !el.closest('[hidden]') && el.getClientRects().length && getComputedStyle(el).display !== 'none');
    };
    const tiles = Array.from(document.querySelectorAll('.tiles .tile')).filter(shown);
    const tops = tiles.map(function (el) { return Math.round(el.getBoundingClientRect().top); });
    const metrics = Array.from(document.querySelectorAll('.tiles [data-metric]')).filter(shown);
    // Every shown tile carries a primary value, not a placeholder dash.
    const blanks = tiles.filter(function (tile) {
      const num = tile.querySelector('.tile-value .num');
      const text = num ? num.textContent.trim() : '';
      return !text || text === '–';
    }).map(function (tile) {
      const num = tile.querySelector('.tile-value .num');
      return num ? num.dataset.metric : 'tile';
    });
    // The shown tiles fill the strip flush to its right edge.
    const strip = document.querySelector('.tiles').getBoundingClientRect();
    const rightGap = tiles.length ? strip.right - tiles[tiles.length - 1].getBoundingClientRect().right : null;
    const out = [];
    for (const el of metrics) {
      const r = el.getBoundingClientRect();
      if (r.top < -1 || r.bottom > window.innerHeight + 1 || r.left < -1 || r.right > window.innerWidth + 1) {
        out.push((el.dataset.metric || el.className) + ' ' + Math.round(r.top) + '-' + Math.round(r.bottom));
      }
    }
    const liveEl = document.querySelector('#live-chart');
    const profileEl = document.querySelector('#route-result .chart');
    const chartEl = shown(liveEl) ? liveEl : (shown(profileEl) ? profileEl : null);
    const chart = chartEl ? chartEl.getBoundingClientRect() : null;
    const map = shown(document.querySelector('#route-map')) ? document.querySelector('#route-map').getBoundingClientRect() : null;
    window.scrollTo(0, document.documentElement.scrollHeight);
    const control = document.querySelector('#control').getBoundingClientRect();
    const bar = document.querySelector('.ride-actions').getBoundingClientRect();
    return {
      tiles: tiles.length,
      blanks: blanks,
      rightGap: rightGap,
      oneRow: tops.length > 0 && Math.max.apply(null, tops) - Math.min.apply(null, tops) <= 1,
      metricsOut: out,
      sideBySide: !!chart && !!map && chart.right <= map.left + 1 && chart.width > 0 && map.height > 0,
      mapHeight: map ? Math.round(map.height) : 0,
      controlUnderBar: control.bottom - bar.top,
    };
  });
  check(result.tiles === 8 && result.blanks.length === 0, label + ': all eight metrics are shown with values ' + JSON.stringify(result));
  check(result.rightGap != null && Math.abs(result.rightGap) <= 1, label + ': the shown tiles fill the strip ' + JSON.stringify(result));
  check(result.oneRow, label + ': the metrics share one row ' + JSON.stringify(result));
  check(result.metricsOut.length === 0, label + ': every metric is in view ' + JSON.stringify(result));
  check(result.sideBySide && result.mapHeight >= 100, label + ': the chart and map share one row ' + JSON.stringify(result));
  check(result.controlUnderBar <= 1, label + ': the ride bar does not cover the Control panel ' + JSON.stringify(result));
}

// A portrait phone or tablet wraps the eight metrics four per row, with each
// row filling the strip.
async function portraitRide(page, label) {
  const result = await page.evaluate(function () {
    const shown = function (el) {
      return !!(el && !el.closest('[hidden]') && el.getClientRects().length && getComputedStyle(el).display !== 'none');
    };
    const strip = document.querySelector('.tiles').getBoundingClientRect();
    const tiles = Array.from(document.querySelectorAll('.tiles .tile')).filter(shown);
    const rows = {};
    tiles.forEach(function (tile) {
      const r = tile.getBoundingClientRect();
      const key = Math.round(r.top);
      (rows[key] = rows[key] || []).push(r);
    });
    const list = Object.keys(rows).map(Number).sort(function (a, b) { return a - b; })
      .map(function (key) { return rows[key]; });
    return {
      tiles: tiles.length,
      rows: list.map(function (row) {
        const widths = row.map(function (r) { return r.width; });
        return {
          count: row.length,
          left: Math.round(row[0].left - strip.left),
          right: Math.round(strip.right - row[row.length - 1].right),
          spread: Math.round(Math.max.apply(null, widths) - Math.min.apply(null, widths)),
        };
      }),
    };
  });
  check(result.tiles === 8, label + ': all eight metrics are shown ' + JSON.stringify(result));
  check(result.rows.length === 2 && result.rows.every(function (row) { return row.count === 4; }),
    label + ': the metrics wrap four per row ' + JSON.stringify(result));
  check(result.rows.every(function (row) {
    return Math.abs(row.left - 1) <= 1 && Math.abs(row.right - 1) <= 1;
  }), label + ': each row fills the strip ' + JSON.stringify(result));
  check(result.rows.every(function (row) { return row.spread <= 1; }),
    label + ': tiles in a row share one width ' + JSON.stringify(result));
}

// The summary dialog's actions must be reachable on a short viewport,
// either inside the viewport or through an internal scroller.
async function summaryReachable(page, label) {
  const result = await page.evaluate(function () {
    const modal = document.querySelector('#ride-summary-modal .modal-card');
    if (!modal) return { missing: true };
    const buttons = ['#ride-summary-save', '#ride-summary-keep', '#ride-summary-discard'].map(function (sel) {
      const el = document.querySelector(sel);
      if (!el || !el.getClientRects().length) return { sel: sel, missing: true };
      const r = el.getBoundingClientRect();
      let scroller = null;
      for (let p = el.parentElement; p; p = p.parentElement) {
        const s = getComputedStyle(p);
        if ((s.overflowY === 'auto' || s.overflowY === 'scroll') && p.scrollHeight > p.clientHeight + 1) {
          scroller = p;
          break;
        }
      }
      return {
        sel: sel,
        inView: r.top >= -1 && r.bottom <= window.innerHeight + 1 && r.left >= -1 && r.right <= window.innerWidth + 1,
        scroller: !!scroller,
      };
    });
    return { missing: false, buttons: buttons, modalH: Math.round(modal.getBoundingClientRect().height) };
  });
  check(!result.missing, label + ': the summary card is present ' + JSON.stringify(result));
  for (const b of result.buttons) {
    check(!b.missing && (b.inView || b.scroller), label + ': ' + b.sel + ' is reachable ' + JSON.stringify(result));
  }
}

// The stacked page below 1024px reads Control, the loaded route, the
// planner, and only then the tray of saved routes, rides and Bluetooth.
async function checkMobileOrder(page, label) {
  const tops = await page.evaluate(function () {
    const at = function (sel) {
      const el = document.querySelector(sel);
      return el && el.getClientRects().length ? Math.round(el.getBoundingClientRect().top + window.scrollY) : null;
    };
    return {
      control: at('#control'),
      route: at('#route-panel'),
      planner: at('#planner'),
      tray: at('.desk-tray'),
      sheets: Array.from(document.querySelectorAll('.desk-tray > details'))
        .map(function (el) { return Math.round(el.getBoundingClientRect().top + window.scrollY); }),
    };
  });
  check(tops.control != null && tops.control < tops.route && tops.route < tops.planner,
    label + ': Control, then the route, then the planner ' + JSON.stringify(tops));
  check(tops.tray != null && tops.planner < tops.tray,
    label + ': the tray follows the planner ' + JSON.stringify(tops));
  check(tops.sheets.every(function (t, i) { return i === 0 || tops.sheets[i - 1] < t; }),
    label + ': saved routes, rides and Bluetooth keep their order ' + JSON.stringify(tops.sheets));
}

// The idle planning desk fits the viewport: no page scroll, the workspace
// and tray inside it, the profile filling its cell, nothing cut off.
async function deskFit(page, label, want) {
  want = want || {};
  const result = await page.evaluate(function () {
    const box = function (sel) { const el = document.querySelector(sel); return el ? el.getBoundingClientRect() : null; };
    const scrolls = function (el) {
      for (let p = el.parentElement; p; p = p.parentElement) {
        const s = getComputedStyle(p);
        if ((s.overflowY === 'auto' || s.overflowY === 'scroll') && p.scrollHeight > p.clientHeight + 1) return true;
      }
      return false;
    };
    const cut = [];
    for (const el of document.querySelectorAll('.page *')) {
      if (el.closest('[hidden]') || el.closest('.leaflet-container') || scrolls(el)) continue;
      if (!el.getClientRects().length) continue;
      const r = el.getBoundingClientRect();
      if (r.height > 0 && r.bottom > window.innerHeight + 1) cut.push((el.id || el.className || el.tagName) + ' +' + Math.round(r.bottom - window.innerHeight));
    }
    const metricsOut = [];
    for (const el of document.querySelectorAll('[data-metric]')) {
      if (el.closest('[hidden]') || !el.getClientRects().length || scrolls(el)) continue;
      const r = el.getBoundingClientRect();
      if (r.bottom > window.innerHeight + 1 || r.top < -1) metricsOut.push(el.dataset.metric);
    }
    const chartEl = document.querySelector('#route-result .chart');
    let chartFill = null;
    if (chartEl) {
      const cs = getComputedStyle(chartEl);
      const inner = chartEl.clientHeight - parseFloat(cs.paddingTop) - parseFloat(cs.paddingBottom);
      const svg = chartEl.querySelector('svg');
      chartFill = svg ? Math.round(inner - svg.getBoundingClientRect().height) : null;
    }
    const tiles = Array.from(document.querySelectorAll('.tiles .tile'))
      .filter(function (el) {
        return !el.closest('[hidden]') && el.getClientRects().length && getComputedStyle(el).display !== 'none';
      })
      .map(function (el) {
        const num = el.querySelector('.tile-value .num');
        return num ? num.dataset.metric : 'tile';
      });
    const map = box('#route-map');
    const heads = Array.from(document.querySelectorAll('[data-sheet] > summary'))
      .filter(function (el) { return el.getClientRects().length; })
      .map(function (el) { return Math.round(el.getBoundingClientRect().height); });
    const inside = function (sel) { const r = box(sel); return r ? Math.round(r.bottom - window.innerHeight) : null; };
    return {
      scroll: document.documentElement.scrollHeight - window.innerHeight,
      scrollY: window.scrollY,
      route: inside('#route-panel'),
      planner: inside('.planner'),
      control: inside('#control'),
      tray: inside('.desk-tray'),
      heads: heads,
      tiles: tiles,
      metricsOut: metricsOut,
      chartFill: chartFill,
      mapHeight: map ? Math.round(map.height) : null,
      cut: cut.slice(0, 6),
    };
  });
  check(result.scroll <= 1 && result.scrollY === 0, label + ': the desk does not scroll ' + JSON.stringify(result));
  check([result.route, result.planner, result.control, result.tray].every(function (v) { return v === null || v <= 1; }), label + ': the workspace is inside the viewport ' + JSON.stringify(result));
  check(result.heads.every(function (h) { return h >= 43.5; }), label + ': every tray header is a touch target');
  check(result.tiles.join(',') === 'power,heartRate,cadence,speed', label + ': the idle desk shows the sensor cells alone ' + JSON.stringify(result.tiles));
  check(result.metricsOut.length === 0, label + ': every live readout is in view ' + JSON.stringify(result.metricsOut));
  check(result.cut.length === 0, label + ': nothing is cut off ' + JSON.stringify(result.cut));
  if (want.chart) check(result.chartFill !== null && Math.abs(result.chartFill) <= 1, label + ': the profile fills its cell ' + JSON.stringify(result.chartFill));
  if (want.map) check(result.mapHeight > 20, label + ': the map has height ' + result.mapHeight);
}

async function run() {
  const server = await startServer();
  // The context's ignoreHTTPSErrors only covers page targets; Chromium fetches
  // the service worker script through the network service's own certificate
  // verifier, which honors only the browser-wide flag. Without it the SW
  // registration fails against the self-signed certificate.
  // PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH lets a Nix shell point Playwright at
  // the nixpkgs Chromium (RPATHs baked in, no system libraries needed);
  // shell.nix sets it. Without it Playwright uses its own downloaded build.
  const browser = await chromium.launch({
    args: ['--ignore-certificate-errors'],
    executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH || undefined,
  });
  // Every map tile the browser asks for; the app proxies them. The status
  // of each answer decides whether the map really loaded.
  const tileRequests = [];
  const tileResponses = [];
  // Ride saves; nothing may reach the server before the dialog's Save.
  const ridePosts = [];
  // The app serves a self-signed certificate, which the browser would
  // otherwise refuse.
  const context = await browser.newContext({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 1,
    ignoreHTTPSErrors: true,
    permissions: ['clipboard-read', 'clipboard-write'],
  });
  await context.addInitScript(mockBluetooth);
  const page = await context.newPage();
  const consoleErrors = [];
  page.on('console', function (m) { if (m.type() === 'error' || m.type() === 'warning') consoleErrors.push(m.type() + ': ' + m.text()); });
  page.on('pageerror', function (e) { consoleErrors.push('pageerror: ' + e.message); });
  page.on('dialog', function (d) { d.accept(); });
  page.on('request', function (request) {
    if (request.url().indexOf('/tiles/') >= 0) tileRequests.push(request.url());
    if (request.method() === 'POST' && request.url().indexOf('/api/rides') >= 0) ridePosts.push(request.postData());
  });
  page.on('response', function (response) {
    if (response.url().indexOf('/tiles/') >= 0) tileResponses.push({ url: response.url(), status: response.status() });
  });

  console.log('== desktop: first load');
  await page.goto(BASE, { waitUntil: 'networkidle' });
  check(await page.locator('#ble-warning').isHidden(), 'Web Bluetooth warning is hidden when supported');
  check(await page.locator('#dev-trainer .device-state').textContent() === 'not connected', 'trainer starts disconnected');
  check(await page.locator('#devices-panel').isHidden(), 'the device rows start collapsed behind the Devices button');
  check(await page.locator('#devices-toggle').getAttribute('aria-expanded') === 'false', 'the Devices button starts collapsed');
  check(await page.locator('#devices-toggle .devices-count').isHidden(), 'no count shows while nothing is connected');
  check(await page.locator('#btn-start').isDisabled(), 'Start is disabled without a trainer');
  check(await page.evaluate(function () { return document.fonts.check('700 16px "Fira Sans"'); }), 'Fira Sans is loaded');
  check(await page.locator('#ble-log-toggle').getAttribute('aria-pressed') === 'false', 'debug logging starts off');
  check(await page.locator('#ble-log-ride').isHidden(), 'no ride log button while idle');
  check(await page.locator('#ride-tools').isHidden(), 'no ride tools drawer while idle');
  check(await page.locator('#key-hints').isHidden(), 'no keyboard shortcut line while idle');
  check(await page.evaluate(function () { return localStorage.getItem('niemandsland.bleDebug') === null; }), 'no stored logging choice on first load');
  check(await page.locator('#ble-debug-log').textContent() === 'Logging is off.', 'the debug log says it is off');

  console.log('== web app manifest');
  check(await page.locator('link[rel="manifest"]').count() === 1, 'the page links a manifest');
  const manifestResp = await page.request.get(BASE + '/manifest.webmanifest');
  const manifestBody = await manifestResp.text();
  check(manifestResp.status() === 200, 'the manifest is served');
  check((manifestResp.headers()['content-type'] || '').indexOf('application/manifest+json') >= 0, 'the manifest has the manifest content type');
  let manifest = null;
  try {
    manifest = JSON.parse(manifestBody);
  } catch (err) {
    check(false, 'the manifest is valid JSON: ' + err.message);
  }
  check(manifest?.display === 'standalone', 'the manifest asks for a standalone window');
  check(manifest?.start_url === '/' && manifest?.scope === '/', 'the manifest covers the whole app');
  check(Array.isArray(manifest?.icons) && manifest.icons.length >= 2, 'the manifest names icons');

  console.log('== service worker');
  const swResp = await page.request.get(BASE + '/sw.js');
  check(swResp.status() === 200, 'the service worker is served');
  check((swResp.headers()['content-type'] || '').indexOf('javascript') >= 0, 'the service worker has a javascript content type');
  check(swResp.headers()['service-worker-allowed'] === '/', 'the service worker scope covers the whole app');
  const swBody = await swResp.text();
  check(/const CACHE = 'niemandsland-shell-[0-9a-f]{16}';/.test(swBody), 'the service worker cache name carries the asset hash');
  check(swBody.indexOf('__SHELL_HASH__') < 0, 'the worker serves no unreplaced hash placeholder');
  check(swBody.indexOf("'/static/js/serverble.js'") >= 0, 'the service worker precaches serverble.js');
  check(swBody.indexOf("'/static/js/demo.js'") >= 0 && swBody.indexOf("'/static/js/demo-mock.js'") >= 0, 'the service worker precaches the demo scripts');
  // navigator.serviceWorker.ready never rejects — if the SW fails to install
  // (e.g. cache.addAll rejects on a failed asset fetch), the promise stays
  // pending forever. Race it against a timeout and surface console errors so
  // a broken SW fails the test instead of hanging the CI job.
  const swReady = await page.evaluate(function () {
    if (!('serviceWorker' in navigator)) return 'unsupported';
    return Promise.race([
      navigator.serviceWorker.ready.then(function () { return 'ready'; }),
      new Promise(function (resolve) {
        setTimeout(function () { resolve('timeout'); }, 10000);
      }),
    ]);
  });
  if (swReady === 'timeout') {
    const regs = await page.evaluate(function () {
      return navigator.serviceWorker.getRegistrations().then(function (rs) {
        return rs.map(function (r) {
          return {
            scope: r.scope,
            active: r.active ? r.active.state : null,
            installing: r.installing ? r.installing.state : null,
            waiting: r.waiting ? r.waiting.state : null,
          };
        });
      });
    });
    console.log('  SW registrations at timeout: ' + JSON.stringify(regs));
    console.log('  Console errors: ' + JSON.stringify(consoleErrors));
  }
  check(swReady === 'ready' || swReady === 'unsupported', 'the service worker registers: ' + swReady);

  const offlineResp = await page.request.get(BASE + '/offline');
  check(offlineResp.status() === 200, 'the offline page is served');
  check((offlineResp.headers()['content-type'] || '').indexOf('text/html') >= 0, 'the offline page has an html content type');

  await page.screenshot({ path: path.join(SHOTS, '01-desktop-empty.png'), fullPage: true });
  await layoutAudit(page, 'desktop empty');
  await deskFit(page, 'desktop empty', {});
  // The plan form is one row: From beside Via, To, the bike profile and the
  // button, so the tested geometry still holds.
  const plannerRows = await page.evaluate(function () {
    const box = function (sel) { return document.querySelector(sel).getBoundingClientRect(); };
    const submit = document.querySelector('#route-form button[type=submit]').getBoundingClientRect();
    return {
      from: box('#from-label').top,
      via: box('#via-label').top,
      to: box('#to-label').top,
      submitBottom: submit.bottom,
      toBottom: box('#to-label').bottom,
    };
  });
  check(Math.abs(plannerRows.from - plannerRows.via) < 1, 'From and Via share a row');
  check(Math.abs(plannerRows.toBottom - plannerRows.submitBottom) < 1, 'Plan route sits in the To row');

  console.log('== devices');
  await page.click('#raw > summary');
  await page.click('#ble-log-toggle');
  check(await page.locator('#ble-log-toggle').getAttribute('aria-pressed') === 'true', 'debug logging turns on');
  check(await page.evaluate(function () { return localStorage.getItem('niemandsland.bleDebug'); }) === '1', 'the logging choice is stored');
  check(await page.locator('#ble-log-badge').isVisible(), 'the panel shows that logging is on');
  await openDevices(page);
  check(await page.locator('#devices-panel').isVisible(), 'the Devices button opens the device rows');
  check(await page.locator('#dev-trainer .device-state').isVisible(), 'the desk shows the trainer state inside the panel');
  await page.click('[data-action="trainer-details"]');
  await page.waitForSelector('#trainer-modal.is-active');
  check(await page.locator('#trainer-empty').isVisible(), 'trainer details show the empty state without a trainer');
  check(await page.locator('#trainer-empty').textContent() === 'No trainer connected.', 'trainer details say no trainer is connected');
  check(await page.locator('#trainer-facts').isHidden(), 'trainer facts stay hidden without a trainer');
  await page.keyboard.press('Escape');
  check(await page.locator('#trainer-modal').isHidden(), 'Escape closes the trainer details dialog');
  check(await page.evaluate(function () { return document.activeElement && document.activeElement.id; }) === 'devices-toggle', 'focus returns to the Devices button');
  await openDevices(page);
  await page.click('#dev-trainer button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-trainer').dataset.state === 'on'; }, null, { timeout: 10000 });
  check(await page.locator('#dev-trainer .device-state').textContent() === 'VAN RYSEL D100', 'trainer shows its name');
  await page.waitForFunction(function () { return document.querySelector('#status-line').textContent.indexOf('control held') >= 0; }, null, { timeout: 10000 });
  check(true, 'control point granted');
  await page.click('#dev-hr button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-hr').dataset.state === 'on'; }, null, { timeout: 10000 });
  check(await page.locator('#dev-hr .device-state').textContent() === 'HRM-Dual', 'heart rate strap shows its name');
  await page.waitForFunction(function () { return document.querySelector('[data-metric="heartRate"]').textContent !== '–'; }, null, { timeout: 10000 });
  check(true, 'heart rate value arrives');
  await page.waitForFunction(function () { return document.querySelector('[data-metric="power"]').textContent !== '–'; }, null, { timeout: 10000 });
  check(await page.locator('[data-metric="power"]').textContent() === '0', 'power reads 0 while the trainer is stopped');
  await page.click('#dev-click button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-click').dataset.state === 'on'; }, null, { timeout: 10000 });
  await page.evaluate(function () { window.__mock.click.battery(87); });
  await page.waitForFunction(function () { return document.querySelector('#dev-click .device-state').textContent.indexOf('87%') >= 0; });
  check(await page.locator('#dev-click .device-state').textContent() === 'Zwift Click · 87%', 'Click connects and shows its battery');
  await page.click('#dev-click-2 button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-click-2').dataset.state === 'on'; }, null, { timeout: 10000 });
  await page.evaluate(function () { window.__mock.clickDevices['click-2'].battery(64); });
  await page.waitForFunction(function () { return document.querySelector('#dev-click-2 .device-state').textContent.indexOf('64%') >= 0; });
  check(await page.locator('#dev-click-2 .device-state').textContent() === 'Zwift Click 2 · 64%', 'the second Click puck connects as its own slot');
  check(await page.locator('#devices-count').textContent() === '4/6', 'the Devices button counts the connected devices');
  check(await page.evaluate(function () { return document.querySelector('#devices-menu').dataset.state; }) === 'on', 'the Devices button takes the connected colour');
  await page.click('[data-action="trainer-details"]');
  await page.waitForSelector('#trainer-modal.is-active');
  const facts = await page.evaluate(function () {
    const out = {};
    document.querySelectorAll('#trainer-facts [data-trainer-row]').forEach(function (row) {
      out[row.dataset.trainerRow] = row.hidden ? null : row.querySelector('dd').textContent;
    });
    return out;
  });
  check(facts.connection === 'connected', 'trainer details show the connection: ' + JSON.stringify(facts.connection));
  check(facts.device === 'VAN RYSEL D100', 'trainer details show the device name: ' + facts.device);
  check(facts.manufacturer === 'Van Rysel', 'trainer details show the manufacturer: ' + facts.manufacturer);
  check(facts.model === 'D100', 'trainer details show the model: ' + facts.model);
  check(facts.firmware === '1.2.3', 'trainer details show the firmware: ' + facts.firmware);
  check(facts.battery === null, 'trainer details hide the battery when no level was read: ' + facts.battery);
  check(facts.targets === 'resistance target, power target, indoor bike simulation, spin down', 'trainer details list the supported targets: ' + facts.targets);
  check(facts.machine === 'cadence, total distance, inclination, resistance level, expended energy, power measurement', 'trainer details list the machine data: ' + facts.machine);
  check(facts.power === '0 – 2000 W · step 1 W', 'trainer details show the power range: ' + facts.power);
  check(facts.inclination === '-10 – 10 % · step 0.1 %', 'trainer details show the inclination range: ' + facts.inclination);
  check(facts.resistance === null && facts.speed === null, 'trainer details hide ranges the trainer does not advertise');
  check(facts.control === 'control held', 'trainer details show the control state: ' + facts.control);
  check(facts.spindown === null, 'trainer details hide the spin-down row before a calibration: ' + facts.spindown);
  await page.keyboard.press('Escape');
  check(await page.locator('#trainer-modal').isHidden(), 'Escape closes the trainer details dialog after connect');
  check(await page.evaluate(function () { return document.activeElement && document.activeElement.id; }) === 'devices-toggle', 'focus returns to the Devices button after connect');
  await closeDevices(page);
  await page.evaluate(function () { window.__mock.click.press('plus'); window.__mock.clickDevices['click-2'].press('minus'); });
  await page.waitForFunction(function () { return document.querySelector('#click-readout').textContent.indexOf('press 2') >= 0; });
  const clickTest = await page.locator('#click-readout').textContent();
  check(clickTest === '−10 · Click 2 · press 2 · not applied', 'the Click test readout shows the press regardless of ride state: ' + clickTest);
  await page.evaluate(function () { window.__mock.click.release('plus'); window.__mock.clickDevices['click-2'].release('minus'); });
  check(await page.locator('#raw-packet').textContent().then(function (t) { return t.indexOf('flags 0x0974') >= 0; }), 'raw view shows the packet flags');
  check(await page.locator('#btn-start').isEnabled(), 'Start is enabled with a trainer');

  console.log('== debug log');
  const debugLog = function () { return page.locator('#ble-debug-log').textContent(); };
  await page.waitForFunction(function () {
    return document.querySelector('#ble-debug-log').textContent.indexOf('bike') >= 0;
  }, null, { timeout: 10000 });
  check((await debugLog()).indexOf('bike      rx 74 09') >= 0, 'the debug log keeps the raw bike packet');
  check((await debugLog()).indexOf('flags=0x0974') >= 0, 'the debug log decodes the packet fields');
  check((await debugLog()).indexOf('fitness machine feature') >= 0, 'the feature read is logged');
  check((await debugLog()).indexOf('inclination range') >= 0 && (await debugLog()).indexOf('power range') >= 0, 'the range reads are logged');
  check((await debugLog()).indexOf("Van Rysel") >= 0 && (await debugLog()).indexOf('D100') >= 0, 'device info is logged');
  check((await debugLog()).indexOf('control   tx 00') >= 0 && (await debugLog()).indexOf('control   rx 80 00 01') >= 0, 'control point traffic is logged');
  check(await page.locator('#ble-log-count').textContent().then(function (t) { return /^[1-9]\d* entries?/.test(t); }), 'the panel counts the entries');

  await page.selectOption('#ble-log-group', 'control');
  check((await debugLog()).indexOf('bike ') < 0, 'the filter hides notifications');
  await page.selectOption('#ble-log-group', 'all');
  check((await debugLog()).indexOf('bike ') >= 0, 'the filter restores everything');

  await page.click('[data-action="ble-log-copy"]');
  const clipboard = await page.evaluate(function () { return navigator.clipboard.readText(); });
  check(clipboard.indexOf('# niemandsland bluetooth log') === 0 && clipboard.indexOf('74 09') >= 0, 'the log is copied as text');

  const [download] = await Promise.all([
    page.waitForEvent('download'),
    page.click('[data-action="ble-log-download"]'),
  ]);
  const downloadBody = fs.readFileSync(await download.path(), 'utf8');
  check(/^niemandsland-ble-\d{8}-\d{6}\.log$/.test(download.suggestedFilename()), 'the download is named after the time');
  check(/^# niemandsland bluetooth log/.test(downloadBody) && downloadBody.indexOf('74 09') >= 0 && downloadBody.split('\n').length > 20, 'the log downloads as text');

  await page.click('[data-action="ble-log-clear"]');
  check(await page.locator('#ble-log-count').textContent() === '0 entries', 'Clear empties the log');
  check(await debugLog() === 'No entries yet.', 'the empty log says so');

  // A dropped indication keeps the app working, but the command is a
  // failure after the 4 s timeout rather than a silent success.
  const timedOut = await page.evaluate(async function () {
    window.__mock.faults.dropResponse[0x04] = true;
    const started = Date.now();
    let failure = '';
    try {
      await window.BLE.control.setResistance(5);
    } catch (err) {
      failure = err.message;
    } finally {
      window.__mock.faults.dropResponse[0x04] = false;
    }
    return { failure: failure, elapsed: Date.now() - started };
  });
  check(timedOut.failure === 'no response' && timedOut.elapsed >= 3800, 'a missing indication fails after the timeout: ' + JSON.stringify(timedOut));
  await page.waitForFunction(function () {
    return document.querySelector('#ble-debug-log').textContent.indexOf('no response after 4000 ms') >= 0;
  }, null, { timeout: 5000 });
  check(true, 'the debug log records the timeout');
  await page.waitForFunction(function () {
    return document.querySelector('#dev-trainer').dataset.state === 'on'
      && document.querySelector('#status-line').textContent.indexOf('control held') >= 0;
  }, null, { timeout: 10000 });
  check(true, 'a quarantined link reconnects and reacquires control');

  // The wide desk lifts the Bluetooth panel over the workspace; it must be
  // closed again before planning.
  await page.evaluate(function () { document.getElementById('raw').open = false; });

  console.log('== calibration');
  check(await page.locator('#calibration-start').isEnabled(), 'calibration is enabled when spin down is advertised');
  await page.click('#calibration > summary');
  await page.click('#calibration-start');
  await page.waitForFunction(function () {
    return document.querySelector('#calibration-status').textContent === 'Calibration succeeded.';
  }, null, { timeout: 5000 });
  const calibration = await page.evaluate(function () {
    const writes = window.__mock.writes.filter(function (w) { return w.op === 0x13; });
    return {
      writes: writes.map(function (w) { return w.bytes; }),
      record: localStorage.getItem('niemandsland.calibration.v1'),
    };
  });
  check(calibration.writes.length === 1 && calibration.writes[0][1] === 0x01, 'calibration sends spin down start: ' + JSON.stringify(calibration.writes));
  check(calibration.record && calibration.record.indexOf('"result":"success"') >= 0 && calibration.record.indexOf('VAN RYSEL D100') >= 0,
    'calibration success is remembered per trainer: ' + calibration.record);
  check(/^Last: success/.test(await page.locator('#calibration-last').textContent()), 'the control shows the last calibration');
  await page.click('#calibration > summary');
  await openDevices(page);
  await page.click('[data-action="trainer-details"]');
  await page.waitForSelector('#trainer-modal.is-active');
  const spinDown = await page.locator('[data-trainer-row="spindown"] dd').textContent();
  check(/^passed · .* · .+/.test(spinDown), 'trainer details show the last spin-down result with its date: ' + spinDown);
  await page.keyboard.press('Escape');

  console.log('== route planning');
  await page.click('#from-label');
  await page.keyboard.type('Heidelberg Hauptbahnhof');
  await page.waitForSelector('#from-suggest [data-pick]', { timeout: 20000 });
  check(await page.evaluate(function () { return document.activeElement && document.activeElement.id === 'from-label'; }), 'the address field keeps focus while suggestions load');
  const first = page.locator('#from-suggest [data-pick]').first();
  check((await first.textContent()).indexOf('Heidelberg') >= 0, 'geocoder suggests Heidelberg');
  await first.click();
  check(await page.inputValue('#from-lat') !== '', 'picking a suggestion stores coordinates');
  await page.fill('#to-label', 'Königstuhl Heidelberg');
  await page.waitForSelector('#to-suggest [data-pick]', { timeout: 20000 });
  await page.locator('#to-suggest [data-pick]').first().click();
  await page.selectOption('#profile', 'trekking');
  await planRoute(page);
  const routeName = await page.locator('.route-name').textContent();
  check(/Heidelberg.*→.*Königstuhl/.test(routeName), 'route card shows the name: ' + routeName);
  await deskFit(page, 'desktop route', { chart: true, map: true });

  // Each tray sheet lifts over the workspace and must still fit.
  for (const sheetId of ['routes-sheet', 'rides', 'raw']) {
    await page.click('#' + sheetId + ' > summary');
    await page.waitForTimeout(150);
    await layoutAudit(page, 'desktop sheet ' + sheetId);
    await deskFit(page, 'desktop sheet ' + sheetId, {});
    await page.keyboard.press('Escape');
    await page.waitForFunction(function (id) { return !document.getElementById(id).open; }, sheetId);
  }
  const chartInfo = await page.evaluate(function () {
    const svg = document.querySelector('#route-result .chart svg');
    const lines = Array.from(svg.querySelectorAll('.chart-line'));
    return {
      paths: svg.querySelectorAll('path').length,
      bars: svg.querySelectorAll('.chart-strip path').length,
      grid: svg.querySelectorAll('.chart-grid line').length,
      ticks: svg.querySelectorAll('.chart-ticks text').length,
      desc: svg.querySelector('desc').textContent,
      lines: lines.length,
      up: svg.querySelectorAll('.chart-line.is-up').length,
      down: svg.querySelectorAll('.chart-line.is-down').length,
      flat: svg.querySelectorAll('.chart-line.is-flat').length,
    };
  });
  check(chartInfo.paths > 100 && chartInfo.bars > 50 && chartInfo.grid >= 3 && chartInfo.ticks >= 3, 'chart has line, area and grade strip ' + JSON.stringify(chartInfo));
  check(chartInfo.lines > 0 && chartInfo.lines === chartInfo.up + chartInfo.down + chartInfo.flat, 'every stretch of the profile has a class ' + JSON.stringify(chartInfo));
  check(chartInfo.up > 0, 'climbs are drawn in the climb colour');
  check(await page.locator('#routes-list .route-item').count() === 1, 'route is saved in the list');
  check(await page.locator('#route-hint, #control-hint').first().textContent().then(function (t) { return t.indexOf('No route loaded') < 0; }), 'hint no longer says no route');

  console.log('== favourites');
  const star = function (field) { return page.locator('[data-action="toggle-favourites"][data-field="' + field + '"]'); };
  const fromLabel = await page.inputValue('#from-label');
  const fromLat = await page.inputValue('#from-lat');
  const fromLon = await page.inputValue('#from-lon');
  await star('from').click();
  await page.waitForSelector('#from-fav .fav-panel', { timeout: 10000 });
  await htmxReady(page, '#from-fav');
  check((await page.locator('#from-fav').textContent()).indexOf('No favourites yet.') >= 0, 'the list starts empty');
  check(await star('from').getAttribute('aria-expanded') === 'true', 'the star reports the open list');
  await page.fill('#fav-name-from', 'Home');
  await page.click('#fav-save-from');
  await page.waitForSelector('#from-fav [data-pick]', { timeout: 10000 });
  await htmxReady(page, '#from-fav');
  check((await page.locator('#from-fav .suggest-note').first().textContent()).indexOf('Saved as Home.') >= 0, 'saving reports the name');
  check(await star('from').getAttribute('aria-pressed') === 'true', 'the star is filled for a saved place');
  const saved = page.locator('#from-fav [data-pick]').first();
  check(await saved.getAttribute('data-label') === fromLabel && await saved.getAttribute('data-lat') === fromLat && await saved.getAttribute('data-lon') === fromLon, 'the favourite keeps the picked address and coordinates');
  // Enter in the name box saves again instead of submitting the route form.
  await page.fill('#fav-name-from', 'Home again');
  await page.keyboard.press('Enter');
  await page.waitForFunction(function () { return document.querySelector('#from-fav .suggest-note').textContent.indexOf('Already saved as Home.') >= 0; }, null, { timeout: 10000 });
  check(await page.locator('#from-fav [data-pick]').count() === 1, 'the same place is not stored twice');
  check(await page.locator('#routes-list .route-item').count() === 1, 'Enter in the name box does not plan a route');
  await page.keyboard.press('Escape');
  check(await page.locator('#from-fav > *').count() === 0 && await star('from').getAttribute('aria-expanded') === 'false', 'Escape closes the list');
  await star('from').click();
  await page.waitForSelector('#from-fav .fav-panel', { timeout: 10000 });
  await htmxReady(page, '#from-fav');
  check(await page.locator('#from-fav .fav-panel').isVisible(), 'the star opens the list again');
  await page.click('#from-label');
  check(await page.locator('#from-fav > *').count() === 1, 'the field that owns the list keeps it open');
  await page.click('#control-title');
  check(await page.locator('#from-fav > *').count() === 0, 'a click outside closes the list');
  // Picking a favourite fills the field and its coordinates.
  await star('to').click();
  await page.waitForSelector('#to-fav [data-pick]', { timeout: 10000 });
  await page.locator('#to-fav [data-pick]').first().click();
  check(await page.inputValue('#to-label') === fromLabel && await page.inputValue('#to-lat') === fromLat && await page.inputValue('#to-lon') === fromLon, 'picking a favourite fills label and coordinates');
  check(await star('to').getAttribute('aria-pressed') === 'true' && await star('from').getAttribute('aria-pressed') === 'true', 'both stars show their saved place');
  check(await page.locator('#to-fav > *').count() === 0 && await page.evaluate(function () { return document.activeElement.id === 'to-label'; }), 'the list closes and the field keeps the focus');
  await page.keyboard.type('x');
  check(await page.inputValue('#to-lat') === '' && await page.inputValue('#to-lon') === '', 'typing after a pick clears the coordinates');
  check(await star('to').getAttribute('aria-pressed') === 'false', 'typing leaves the favourite');

  console.log('== time estimate');
  await page.waitForFunction(function () { return /\d+:\d\d/.test(document.querySelector('[data-route-estimate]').textContent); }, null, { timeout: 5000 }).catch(function () {});
  const estimate = await page.locator('[data-route-estimate]').textContent();
  check(/^\d+:\d\d(:\d\d)?$/.test(estimate), 'the route card shows a time estimate: ' + estimate);
  check(await page.locator('[data-route-power]').textContent() === '150', 'the estimate names the assumed power');

  console.log('== map');
  await page.waitForSelector('#map-panel:not([hidden]) .leaflet-container', { timeout: 10000 });
  check(await page.locator('#map-panel').isVisible(), 'the map appears with the route');
  check(await page.locator('#route-map .map-line').count() === 2 && await page.locator('#route-map .map-pos').count() === 1 && await page.locator('#route-map .map-pin').count() === 2, 'route line, start, finish and position are drawn');
  const mapState = function () { return page.evaluate(function () { return window.RouteMap.current(); }); };
  const shownScale = async function () {
    // The zoom is animated; the level only counts once it has settled.
    await page.waitForTimeout(450);
    const c = await mapState();
    const measured = await page.evaluate(function (a) {
      const el = document.getElementById('route-map');
      return window.RouteMap.scaleForZoom(a.zoom, a.lat, Math.min(el.clientWidth, el.clientHeight));
    }, { zoom: c.zoom, lat: c.lat });
    return { scale: c.scale, label: await page.locator('#map-scale').textContent(), measured: measured };
  };
  check((await mapState()).scale === 'route' && await page.locator('#map-scale').textContent() === 'Route', 'the map starts with the whole route');
  check(await page.locator('[data-action="map-zoom-out"]').isDisabled(), 'zooming out is off at the whole route');
  const fitted = (await shownScale()).measured;
  const steps = [100, 200, 500, 1000, 2000, 5000, 10000, 20000, 50000];
  const below = steps.filter(function (s) { return s < fitted; }).pop() || steps[0];
  await page.click('[data-action="map-zoom-in"]');
  const firstStep = await shownScale();
  check(firstStep.scale !== 'route' && firstStep.label === scaleLabel(firstStep.scale), 'zooming in leaves the whole-route view: ' + firstStep.label);
  check(firstStep.scale === below, 'the first step is the next one below the route view (' + Math.round(fitted) + ' m): ' + firstStep.label);
  // Step to 500 m: the shorter side of the map must span that distance.
  for (let i = 0; i < 9 && (await mapState()).scale !== 500; i++) await page.click('[data-action="map-zoom-in"]');
  const at500 = await shownScale();
  check(at500.scale === 500 && at500.label === '500 m', 'the step is shown: ' + at500.label);
  check(Math.abs(at500.measured - 500) < 1, 'the map really spans 500 m: ' + at500.measured.toFixed(1) + ' m');
  for (let i = 0; i < 9 && !(await page.locator('[data-action="map-zoom-in"]').isDisabled()); i++) await page.click('[data-action="map-zoom-in"]');
  const at100 = await shownScale();
  check(at100.scale === 100 && at100.label === '100 m', 'the closest step is 100 m');
  check(Math.abs(at100.measured - 100) < 0.5, 'the map really spans 100 m: ' + at100.measured.toFixed(1) + ' m');
  await page.click('[data-action="map-zoom-out"]');
  await page.click('[data-action="map-zoom-out"]');
  check((await mapState()).scale === 500, 'zooming out goes back to 500 m');
  await page.waitForTimeout(450);
  // Looking around stops the follow; Recentre brings it back.
  await page.locator('#route-map').scrollIntoViewIfNeeded();
  const mapBox = await page.locator('#route-map').boundingBox();
  await page.mouse.move(mapBox.x + mapBox.width / 2, mapBox.y + mapBox.height / 2);
  await page.mouse.down();
  await page.mouse.move(mapBox.x + mapBox.width / 2 + 90, mapBox.y + mapBox.height / 2 + 50, { steps: 6 });
  await page.mouse.up();
  check((await mapState()).follow === false && await page.locator('#map-recenter').isVisible(), 'dragging the map stops the follow and offers Recentre');
  await page.click('#map-recenter');
  check((await mapState()).follow === true && await page.locator('#map-recenter').isHidden(), 'Recentre follows again');
  for (let i = 0; i < 10 && (await mapState()).scale !== 'route'; i++) await page.click('[data-action="map-zoom-out"]');
  const whole = await shownScale();
  check(whole.scale === 'route' && whole.label === 'Route', 'zooming out step by step reaches the whole route');
  check(Math.abs(whole.measured - fitted) < 1, 'the whole-route view is back at the same scale: ' + whole.measured.toFixed(1) + ' m');
  // The Route button does that from any step, and is always there.
  check(await page.locator('[data-action="map-route"]').isVisible() && await page.locator('[data-action="map-route"]').getAttribute('aria-pressed') === 'true', 'the Route button shows as active in the whole-route view');
  for (const want of [50000, 5000, 1000, 200, 100]) {
    for (let i = 0; i < 12 && (await mapState()).scale !== want; i++) {
      await page.click((await mapState()).scale === 'route' ? '[data-action="map-zoom-in"]' : ((await mapState()).scale > want ? '[data-action="map-zoom-in"]' : '[data-action="map-zoom-out"]'));
    }
    check((await mapState()).scale === want && await page.locator('[data-action="map-route"]').getAttribute('aria-pressed') === 'false', 'the Whole route button is offered at ' + scaleLabel(want));
    await page.click('[data-action="map-route"]');
    const back = await shownScale();
    check(back.scale === 'route' && Math.abs(back.measured - fitted) < 1, 'the Whole route button shows the whole route from ' + scaleLabel(want) + ': ' + back.measured.toFixed(1) + ' m');
  }
  for (let i = 0; i < 9 && (await mapState()).scale !== 500; i++) await page.click('[data-action="map-zoom-in"]');
  check((await mapState()).scale === 500, 'back at 500 m for the ride');
  // Quick successive steps must end at the last one.
  await page.click('[data-action="map-zoom-out"]');
  await page.click('[data-action="map-zoom-out"]');
  await page.click('[data-action="map-zoom-in"]');
  await page.click('[data-action="map-zoom-in"]');
  const rapid = await shownScale();
  check(rapid.scale === 500 && Math.abs(rapid.measured - 500) < 1, 'quick successive steps end at 500 m: ' + rapid.measured.toFixed(1) + ' m');
  await page.evaluate(function () { window.scrollTo(0, 0); });

  // Tooltip by pointer and keyboard.
  const box = await page.locator('#route-result .chart svg').boundingBox();
  await page.mouse.move(box.x + box.width * 0.4, box.y + box.height * 0.5);
  check(await page.locator('.chart-tip').isVisible(), 'pointer shows the chart tooltip');
  const tip = await page.locator('.chart-tip').textContent();
  check(/km · \d+ m · [-+]\d+\.\d %/.test(tip), 'tooltip format: ' + tip);
  await page.locator('#route-result .chart svg').focus();
  await page.keyboard.press('ArrowRight');
  check((await page.locator('.chart-tip').textContent()) !== tip, 'arrow keys move the tooltip');

  console.log('== suggested loops');
  check(await page.inputValue('#from-lat') !== '', 'the start point of the suggestions is stored');
  await page.click('#tab-suggest');
  check(await page.locator('#pane-suggest').isVisible() && await page.locator('#pane-plan').isHidden(), 'the Suggest tab shows its own controls');
  check(await page.locator('#tab-suggest').getAttribute('aria-selected') === 'true', 'the Suggest tab is selected');
  await page.click('[data-suggest-step="-1"]');
  await page.click('[data-suggest-step="-1"]');
  check(await page.locator('#suggest-length-value').textContent() === '10 km', 'the minus button steps the loop length to 10 km');
  check(await page.inputValue('#suggest-length') === '10000', 'the stepper writes the length in metres');
  await page.click('[data-suggest-step="-1"]');
  check(await page.locator('[data-suggest-step="-1"]').isDisabled(), 'the minus button disables at the lower bound');
  check(await page.locator('#suggest-length-value').textContent() === '5 km', 'the readout stops at 5 km');
  await page.click('[data-suggest-step="1"]');
  check(await page.inputValue('#suggest-length') === '10000' && !(await page.locator('[data-suggest-step="-1"]').isDisabled()), 'the plus button steps back up to 10 km');
  await page.click('[data-suggest-level="moderate"]');
  await suggestLoops(page);
  await deskFit(page, 'desktop suggestions', { chart: true, map: true });
  const cardCount = await page.locator('#suggestions .suggestion-card').count();
  check(cardCount >= 1 && cardCount <= 3, 'loops are suggested: ' + cardCount);
  check(await page.locator('#suggestions .level-badge').count() === cardCount, 'each loop has an intensity badge');
  check(await page.locator('#suggestions .mini-chart').count() === cardCount, 'each loop has a height profile');
  check(await page.locator('#suggestions .suggestion-swatch').count() === cardCount, 'each loop has its map colour');
  check(await page.locator('#suggestions [data-route-estimate]').first().textContent().then(function (t) { return /\d+:\d\d/.test(t); }), 'each loop shows a time estimate');
  check(await page.locator('#route-map .map-line.is-alt').count() === cardCount && await page.locator('#route-map .map-pin').count() === 1, 'the map shows the candidate loops');
  const swatchColors = await page.evaluate(function () {
    return Array.from(document.querySelectorAll('#suggestions .suggestion-swatch')).map(function (el) { return getComputedStyle(el).backgroundColor; });
  });
  const lineStroke = await page.evaluate(function () {
    return Array.from(document.querySelectorAll('#route-map .map-line.is-alt')).map(function (el) { return getComputedStyle(el).stroke; });
  });
  check(swatchColors.length === lineStroke.length && swatchColors.every(function (c, i) { return c === lineStroke[i]; }), 'card colours match the map lines: ' + JSON.stringify(swatchColors) + ' vs ' + JSON.stringify(lineStroke));
  check(await page.locator('#route-result .route-card').count() === 1, 'the active route stays loaded while suggestions are shown');
  await page.locator('#suggestions .suggestion-card').first().hover();
  check(await page.locator('#route-map .map-line.is-highlighted').count() === 1, 'hovering a card highlights its loop');
  await page.click('[data-action="dismiss-suggestions"]');
  await page.waitForFunction(function () { return document.querySelectorAll('#route-map .map-line.is-alt').length === 0; });
  check(await page.locator('#route-map .map-line').count() === 2 && await page.locator('#route-map .map-pin').count() === 2, 'dismiss restores the active route on the map');
  await page.click('#tab-plan');
  check(await page.locator('#pane-plan').isVisible() && await page.locator('#pane-suggest').isHidden(), 'the Plan tab shows the destination controls again');
  check(await page.locator('#to-label').getAttribute('required') !== null, 'To is required again in the Plan tab');

  console.log('== ride');
  const simWritesBeforeRide = await page.evaluate(function () {
    return window.__mock.writes.filter(function (w) { return w.op === 0x11; }).length;
  });
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  check(await page.locator('#btn-pause').isEnabled() && await page.locator('#btn-start').isDisabled(), 'running: Pause enabled, Start disabled');
  await page.waitForFunction(function () { return Number(document.querySelector('[data-metric="distance"]').textContent) > 0.05; }, null, { timeout: 15000 });
  const metrics = await page.evaluate(function () {
    const g = function (n) { return document.querySelector('[data-metric="' + n + '"]').textContent; };
    return { power: g('power'), hr: g('heartRate'), cadence: g('cadence'), speed: g('speed'), distance: g('distance'), time: g('time'), grade: g('grade'), ele: g('ele'), remaining: g('remaining'), climb: g('climbLeft'), progress: g('progress') };
  });
  console.log('  metrics', JSON.stringify(metrics));
  check(Number(metrics.power) > 150, 'power is live');
  check(Number(metrics.hr) > 120, 'heart rate is live');
  check(Number(metrics.cadence) > 60, 'cadence is live');
  check(Number(metrics.speed) > 10, 'speed is live');
  check(metrics.grade !== '–' && metrics.ele !== '–' && Number(metrics.remaining) > 0 && Number(metrics.climb) > 0, 'route readouts are filled');
  await page.waitForFunction(function () { return document.querySelector('#chart-cursor').getAttribute('visibility') === 'visible'; });
  const cursorBefore = await page.locator('#chart-cursor').getAttribute('transform');
  const simWrites = await page.evaluate(function (from) {
    return window.__mock.writes.filter(function (w) { return w.op === 0x11; })
      .map(function (w) { return ((w.bytes[3] | (w.bytes[4] << 8)) << 16 >> 16) / 100; })
      .slice(from);
  }, simWritesBeforeRide);
  // An unchanged grade is not re-sent: one write is enough until the road
  // changes, and no two consecutive writes repeat a value.
  check(simWrites.length >= 1 && new Set(simWrites).size === simWrites.length,
    'simulation parameters are sent once per distinct grade: ' + JSON.stringify(simWrites));
  check(simWrites.every(function (g) { return Math.abs(g) <= 10; }), 'grades stay inside the trainer range: ' + JSON.stringify(simWrites));
  check(await page.evaluate(function () { return window.__mock.writes.some(function (w) { return w.op === 0x07; }); }), 'start or resume was sent');
  await page.waitForTimeout(6000);
  const cursorAfter = await page.locator('#chart-cursor').getAttribute('transform');
  check(cursorAfter !== cursorBefore, 'chart cursor advances');
  const mapRide = await page.evaluate(function () {
    const box = document.getElementById('route-map').getBoundingClientRect();
    const pos = document.querySelector('#route-map .map-pos').getBoundingClientRect();
    return {
      dx: pos.left + pos.width / 2 - (box.left + box.width / 2),
      dy: pos.top + pos.height / 2 - (box.top + box.height / 2),
      done: document.querySelector('#route-map .map-line.is-done').getAttribute('d'),
    };
  });
  check(mapRide.done && mapRide.done.length > 20, 'the ridden part of the route is drawn');
  check(Math.abs(mapRide.dx) < 20 && Math.abs(mapRide.dy) < 20, 'the map keeps the rider near the centre: ' + mapRide.dx.toFixed(0) + ', ' + mapRide.dy.toFixed(0) + ' px');
  check((await mapState()).scale === 500, 'the zoom step stays at 500 m while the map follows');

  // The power adjustment eases the grade without leaving the route.
  const routeJSON = await page.evaluate(function () { return JSON.parse(document.querySelector('.route-card').dataset.route); });
  await page.click('[data-action="power-minus"]');
  await page.click('[data-action="power-minus"]');
  check(await page.locator('[data-metric="powerTrim"]').textContent() === '-20', 'power falls by 20 W');
  await page.waitForTimeout(3500);
  const trimRead = await page.evaluate(function () {
    const s = window.Ride.getState();
    const w = window.__mock.writes.filter(function (x) { return x.op === 0x11; });
    const bytes = w[w.length - 1].bytes;
    return {
      sent: ((bytes[3] | (bytes[4] << 8)) << 16 >> 16) / 100,
      grade: s.targetGrade,
      speed: s.live.speed / 3.6,
      trim: s.powerTrim,
      line: document.querySelector('#trim-line').textContent,
      lineShown: !document.querySelector('#trim-line').hidden,
    };
  });
  const wantTrim = Math.max(-10, Math.min(10, SIM.trimmedGrade(Math.max(-10, Math.min(10, trimRead.grade)), -20, trimRead.speed, 85, 0.004)));
  check(trimRead.trim === -20, 'the engine holds the trim');
  check(Math.abs(trimRead.sent - wantTrim) < 0.4, 'the trainer gets the trimmed grade: ' + trimRead.sent + ' vs ' + wantTrim.toFixed(2));
  check(trimRead.sent < trimRead.grade + 0.05, 'the trimmed grade is below the profile: ' + trimRead.sent + ' at ' + trimRead.grade);
  check(trimRead.lineShown && /Grade [+-]?\d+\.\d % → [+-]?\d+\.\d %/.test(trimRead.line), 'the row shows both grades: ' + trimRead.line);
  await page.click('[data-action="power-reset"]');
  check(await page.locator('[data-metric="powerTrim"]').textContent() === '0', 'Reset clears the adjustment');
  // Keep one step on for the layout audits: the trim line is part of the row.
  await page.click('[data-action="power-minus"]');
  // The log is a drawer during a ride: closed when the ride starts, opened
  // from the Control panel head, and it never pushes the controls.
  check(await page.locator('#raw').isHidden(), 'the log drawer starts closed during a ride');
  check(await page.locator('#ble-log-ride').isVisible(), 'the Control panel offers the log while recording');
  check((await page.locator('#ble-log-ride').textContent()).indexOf('Logging') >= 0, 'the ride button says capture is on');
  check(await page.locator('#key-hints').isVisible(), 'the cockpit shows the keyboard shortcut line');
  check((await page.locator('#key-hints').textContent()).indexOf('lap') >= 0, 'the shortcut line names the lap key');
  await page.click('#ble-log-ride');
  check(await page.locator('#raw').isVisible(), 'the Control panel opens the log drawer');
  await layoutAudit(page, 'desktop riding, log open');
  await rideFit(page, 'desktop riding, log open');
  check((await debugLog()).indexOf('control   tx 11') >= 0, 'simulation writes reach the debug log during a ride');
  await page.keyboard.press('Escape');
  check(await page.locator('#raw').isHidden(), 'Escape closes the log drawer');
  await layoutAudit(page, 'desktop riding, log closed');
  await rideFit(page, 'desktop riding, log closed');
  // Capture off hides the drawer too; the Control panel head still offers
  // the way back in.
  await page.click('#ble-log-ride');
  await page.evaluate(function () { document.getElementById('ble-log-toggle').click(); });
  check(await page.evaluate(function () { return document.body.dataset.bleLog; }) === 'off', 'the panel toggle stops capture');
  check(await page.locator('#raw').isHidden(), 'capture off hides the Bluetooth drawer mid-ride');
  check(await page.locator('#ble-log-ride').isVisible(), 'the Control panel offers to start the log again');
  await layoutAudit(page, 'desktop riding, log off');
  await rideFit(page, 'desktop riding, log off');
  await page.click('#ble-log-ride');
  check(await page.evaluate(function () { return document.body.dataset.bleLog; }) === 'on', 'the ride button turns capture back on');
  check(await page.locator('#raw').isVisible(), 'the log drawer comes back with capture');
  check(await page.locator('#ble-log-toggle').getAttribute('aria-pressed') === 'true', 'the panel toggle reads on again');
  check((await debugLog()).indexOf('capture started') >= 0, 'the new capture marks its start');
  await layoutAudit(page, 'desktop riding, log back on');
  await rideFit(page, 'desktop riding, log back on');
  await page.evaluate(function () { document.getElementById('raw').open = false; });
  await page.screenshot({ path: path.join(SHOTS, '02-desktop-riding.png'), fullPage: true });
  await layoutAudit(page, 'desktop riding');
  await rideFit(page, 'desktop riding');

  console.log('== live chart');
  check(await page.locator('[data-chart-switch]').isVisible(), 'the route ride offers the Profile/Live switch');
  await page.click('[data-chart-mode="live"]');
  await page.waitForSelector('#live-chart:not([hidden]) .live-lane');
  check(await page.locator('#route-result .chart').isHidden(), 'Live hides the elevation profile');
  const liveBefore = await page.evaluate(function () {
    const lanes = Array.from(document.querySelectorAll('#live-chart .live-lane'));
    return {
      keys: lanes.map(function (el) { return el.className; }),
      paths: document.querySelectorAll('#live-chart .live-line').length,
      d: (document.querySelector('#live-chart .live-line') || {}).getAttribute
        ? document.querySelector('#live-chart .live-line').getAttribute('d')
        : '',
      samples: window.Ride.getState().samples,
      now: (document.querySelector('#live-chart .live-lane.is-power .live-lane-now') || {}).textContent || '',
      top: document.querySelector('[data-metric="power"]').textContent,
    };
  });
  check(liveBefore.keys.length === 5, 'all five topbar series have a lane: ' + JSON.stringify(liveBefore.keys));
  check(liveBefore.paths >= 4 && liveBefore.d.length > 10, 'live lanes carry drawn paths');
  check(/\d W/.test(liveBefore.now) && liveBefore.now.indexOf(liveBefore.top) >= 0, 'the power lane shows the live watts: ' + liveBefore.now);
  await page.waitForFunction(function (n) { return window.Ride.getState().samples > n; }, liveBefore.samples, { timeout: 5000 });
  // The path redraws on the next 250 ms state read after the sample lands,
  // not synchronously; wait for the redraw itself instead of a fixed sleep,
  // which raced the render cadence and failed at random.
  await page.waitForFunction(function (d) {
    const el = document.querySelector('#live-chart .live-line');
    return el && el.getAttribute('d') !== d;
  }, liveBefore.d, { timeout: 5000 });
  const liveAfter = await page.evaluate(function () {
    return {
      d: document.querySelector('#live-chart .live-line').getAttribute('d'),
      samples: window.Ride.getState().samples,
    };
  });
  check(liveAfter.d !== liveBefore.d, 'the live chart grows with the ride');
  const motion = await page.evaluate(function () {
    return new Promise(function (resolve) {
      const dot = function () { return document.querySelector('#live-chart .live-dot.is-power'); };
      const before = dot() ? dot().getAttribute('cx') : null;
      setTimeout(function () {
        resolve({ before: before, after: dot() ? dot().getAttribute('cx') : null });
      }, 140);
    });
  });
  check(motion.before != null && motion.after != null && motion.before !== motion.after,
    'the live tip glides between samples: ' + JSON.stringify(motion));
  await layoutAudit(page, 'desktop riding, live chart');
  await rideFit(page, 'desktop riding, live chart');
  const liveBox = await page.locator('#live-chart svg').boundingBox();
  await page.mouse.move(liveBox.x + liveBox.width * 0.6, liveBox.y + liveBox.height * 0.5);
  check(await page.locator('.live-chart-tip').isVisible(), 'pointing at the live chart shows the time tooltip');
  check(await page.locator('.live-chart-tip').textContent().then(function (t) { return t.indexOf('W') >= 0 && t.indexOf('·') >= 0; }), 'the tooltip lists the series at that moment');
  await page.mouse.move(2, 2);
  await page.screenshot({ path: path.join(SHOTS, '08-live-chart.png'), fullPage: true });
  await page.click('[data-chart-mode="profile"]');
  check(await page.locator('#route-result .chart').isVisible() && await page.locator('#live-chart').isHidden(), 'Profile brings the elevation chart back');

  // The cockpit drops the header from the layout and keeps it as an overlay
  // drawer, so the profile and the map take the height. The chips are the
  // same nodes, full size, one click away.
  check(await page.locator('.topbar').isHidden(), 'the cockpit hides the topbar while riding');
  check(await page.locator('#ride-tools').isVisible(), 'the Control head offers devices and settings');
  const chartBefore = await page.evaluate(function () {
    return document.querySelector('#route-result .chart').getBoundingClientRect().toJSON();
  });
  await page.click('#ride-tools');
  check(await page.locator('.topbar').isVisible(), 'the ride tools drawer opens');
  await openDevices(page);
  check(await page.locator('#dev-trainer .device-name').isVisible(), 'the drawer keeps the trainer name');
  check(await page.locator('#dev-trainer .device-state').isVisible(), 'the drawer keeps the trainer state');
  check(await page.locator('#dev-trainer button[data-action="connect"]').isVisible(), 'the drawer keeps Connect');
  check(await page.locator('.topbar .theme-toggle').isVisible(), 'the drawer keeps the theme switch');
  check(await page.locator('.topbar [data-action="open-settings"]').isVisible(), 'the drawer keeps Settings');
  const chartAfter = await page.evaluate(function () {
    return document.querySelector('#route-result .chart').getBoundingClientRect().toJSON();
  });
  check(chartBefore.top === chartAfter.top && chartBefore.height === chartAfter.height,
    'opening the drawer does not reflow the profile');
  await layoutAudit(page, 'desktop riding, tools open');
  await rideFit(page, 'desktop riding, tools open');
  // One Escape closes Settings, the next closes the drawer; focus comes back.
  await page.click('.topbar [data-action="open-settings"]');
  await page.waitForSelector('#settings-modal.is-active #settings-form');
  await page.keyboard.press('Escape');
  check(await page.locator('#settings-modal').isHidden(), 'Escape closes Settings first');
  check(await page.locator('.topbar').isVisible(), 'the drawer stays open under Settings');
  await page.keyboard.press('Escape');
  check(await page.locator('.topbar').isHidden(), 'the second Escape closes the drawer');
  check(await page.evaluate(function () { return document.activeElement.id; }) === 'ride-tools', 'focus returns to the drawer trigger');

  // A narrow cockpit keeps the full chips in the drawer instead of hiding
  // names to squeeze an in-flow header.
  await page.setViewportSize({ width: 1200, height: 700 });
  await page.waitForTimeout(300);
  await page.click('#ride-tools');
  await openDevices(page);
  check(await page.locator('#dev-trainer .device-name').isVisible(), 'a narrow cockpit keeps the trainer name');
  check(await page.locator('#dev-trainer .device-state').isVisible(), 'a narrow cockpit keeps the trainer state');
  check(await page.evaluate(function () {
    const r = document.querySelector('.topbar').getBoundingClientRect();
    return r.bottom <= window.innerHeight + 1;
  }), 'the drawer fits a narrow cockpit');
  await closeDevices(page);
  await page.keyboard.press('Escape');
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.waitForTimeout(300);

  // A route request that resolves mid-ride must not replace the profile and
  // the map under the engine.
  const ridingRouteId = await page.locator('#route-result .route-card').getAttribute('data-route-id');
  await page.evaluate(function () {
    return window.htmx.ajax('GET', '/partials/route-empty', { target: '#route-result', swap: 'innerHTML' });
  });
  await page.waitForTimeout(500);
  check(await page.locator('#route-result .route-card').getAttribute('data-route-id') === ridingRouteId, 'the route cannot change during a ride');
  check(await page.evaluate(function () { return document.body.dataset.ride; }) === 'running', 'the ride keeps running after a refused route swap');

  await page.click('#btn-lap');
  check(await page.locator('[data-metric="lapCount"]').textContent() === '2', 'the Lap button starts the next lap');
  check(await page.locator('[data-metric="lastLapPower"]').textContent() !== '–', 'the last lap shows its averages');
  await page.waitForFunction(function () { return document.querySelectorAll('#route-result .chart-lap').length === 1; }, null, { timeout: 5000 });
  const profileLap = await page.evaluate(function () {
    const lap = document.querySelector('#route-result .chart-lap');
    return {
      title: lap ? lap.querySelector('title').textContent : '',
      transform: lap ? lap.getAttribute('transform') : '',
    };
  });
  check(profileLap.title === 'Lap 1' && /translate\(/.test(profileLap.transform),
    'one lap draws one rule on the route profile: ' + JSON.stringify(profileLap));
  await page.click('[data-chart-mode="live"]');
  await page.waitForFunction(function () {
    const lap = document.querySelector('#live-chart .live-lap');
    return !!lap && lap.getAttribute('visibility') === 'visible';
  }, null, { timeout: 5000 });
  const liveLap = await page.evaluate(function () {
    return {
      count: document.querySelectorAll('#live-chart .live-lap').length,
      title: document.querySelector('#live-chart .live-lap title').textContent,
    };
  });
  check(liveLap.count === 1 && liveLap.title === 'Lap 1',
    'one lap draws one rule on the live chart: ' + JSON.stringify(liveLap));
  await page.click('[data-chart-mode="profile"]');
  await page.waitForSelector('#route-result .chart', { state: 'visible' });
  await page.evaluate(function () {
    if (document.activeElement && document.activeElement.blur) document.activeElement.blur();
  });
  await page.keyboard.press('l');
  check(await page.locator('[data-metric="lapCount"]').textContent() === '3', 'L starts a new lap from the keyboard');
  await page.waitForFunction(function () { return document.querySelectorAll('#route-result .chart-lap').length === 2; }, null, { timeout: 5000 });
  check(await page.locator('#route-result .chart-lap title').last().textContent() === 'Lap 2',
    'the second lap adds a second rule');
  await page.click('#btn-pause');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'paused'; });
  check(await page.locator('#btn-start').textContent() === 'Resume', 'paused: Start becomes Resume');
  // Keyboard shortcuts: Space toggles pause/resume, the arrows step the
  // power adjustment, E opens the finish dialog and F asks for fullscreen.
  // Shortcuts need no focused control; a focused button keeps its own keys.
  await page.evaluate(function () {
    if (document.activeElement && document.activeElement.blur) document.activeElement.blur();
  });
  await page.keyboard.press('Space');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  check(await page.locator('#btn-start').isDisabled(), 'Space resumes a paused ride');
  await page.keyboard.press('Space');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'paused'; });
  check(await page.locator('#btn-pause').isDisabled(), 'Space pauses a running ride');
  const trimBeforeKeys = await page.locator('[data-metric="powerTrim"]').textContent();
  await page.keyboard.press('ArrowUp');
  const trimPlus = await page.locator('[data-metric="powerTrim"]').textContent();
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  const trimMinus = await page.locator('[data-metric="powerTrim"]').textContent();
  check(Number(trimPlus) === Number(trimBeforeKeys) + 10 && Number(trimMinus) === Number(trimBeforeKeys) - 10,
    'ArrowUp and ArrowDown step the power adjustment by 10 W: ' + trimBeforeKeys + ' -> ' + trimPlus + ' -> ' + trimMinus);
  await page.click('[data-action="power-reset"]');
  check(await page.locator('[data-metric="powerTrim"]').textContent() === '0', 'Reset clears the keyboard adjustment');
  await page.locator('[data-action="power-plus"]').focus();
  await page.keyboard.press('Space');
  check(await page.locator('[data-metric="powerTrim"]').textContent() === '+10',
    'Space on a focused power button activates the button, not pause');
  await page.click('[data-action="power-reset"]');
  await page.evaluate(function () {
    if (document.activeElement && document.activeElement.blur) document.activeElement.blur();
  });
  await page.evaluate(function () {
    window.__fsCalls = 0;
    document.documentElement.requestFullscreen = function () { window.__fsCalls++; return Promise.resolve(); };
  });
  await page.keyboard.press('f');
  check(await page.evaluate(function () { return window.__fsCalls; }) === 1, 'F asks the browser for fullscreen');
  await page.evaluate(function () { delete document.documentElement.requestFullscreen; });
  // Shortcut help dialog: ? and h open it, the ? button in the Control head
  // opens it for touch, the list matches the handler and Escape returns focus.
  const handlerKeys = (function () {
    const src = fs.readFileSync(path.join(__dirname, '..', 'web', 'static', 'js', 'app.js'), 'utf8');
    const block = src.match(/const SHORTCUT_KEYS = \[([\s\S]*?)\n\s*\];/);
    if (!block) return [];
    return Array.from(block[1].matchAll(/^\s*\[\s*['"]([^'"]+)['"]/gm), function (m) { return m[1]; });
  })();
  check(await page.locator('#shortcuts-help').isVisible(), 'the Control head has a shortcut help button');
  await page.keyboard.press('?');
  check(await page.locator('#shortcuts-modal').isVisible(), '? opens the shortcut dialog');
  const dialogKeys = await page.$$eval('#shortcut-list [data-shortcut]', function (els) {
    return els.map(function (el) { return el.dataset.shortcut; });
  });
  check(handlerKeys.length > 0 && handlerKeys.slice().sort().join(',') === dialogKeys.slice().sort().join(','),
    'the dialog lists every key the handler implements: ' + dialogKeys.join(',') + ' vs ' + handlerKeys.join(','));
  check(await page.evaluate(function () { return document.querySelector('#main').inert; }),
    'the page behind the shortcut dialog is inert');
  const lapsBeforeHelp = await page.locator('[data-metric="lapCount"]').textContent();
  await page.keyboard.press('l');
  check(await page.locator('[data-metric="lapCount"]').textContent() === lapsBeforeHelp,
    'shortcuts stay silent while the shortcut dialog is open');
  await page.keyboard.press('Escape');
  check(await page.locator('#shortcuts-modal').isHidden(), 'Escape closes the shortcut dialog');
  await page.click('#shortcuts-help');
  check(await page.locator('#shortcuts-modal').isVisible(), 'the Control head button opens the shortcut dialog');
  await page.keyboard.press('Escape');
  check(await page.evaluate(function () { return document.activeElement && document.activeElement.id; }) === 'shortcuts-help',
    'Escape returns focus to the shortcut help button');
  await page.evaluate(function () {
    if (document.activeElement && document.activeElement.blur) document.activeElement.blur();
  });
  await page.keyboard.press('h');
  check(await page.locator('#shortcuts-modal').isVisible(), 'h opens the shortcut dialog');
  await page.keyboard.press('Escape');
  check(await page.locator('#shortcuts-modal').isHidden(), 'Escape closes the dialog opened with h');
  await page.keyboard.press('Shift+KeyH');
  check(await page.locator('#shortcuts-modal').isVisible(), 'the help key H works with Shift');
  await page.keyboard.press('Escape');
  check(await page.locator('#shortcuts-modal').isHidden(), 'Escape closes the dialog opened with H');
  await page.keyboard.press('Space');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  check(await page.locator('#btn-start').isDisabled(), 'shortcuts still work after the dialog closes');
  await page.keyboard.press('Space');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'paused'; });
  await page.keyboard.press('e');
  await openSummary(page, 'Ride finished');
  check(await page.evaluate(function () { return document.body.dataset.ride; }) === 'finished', 'E ends the ride like Finish');
  await page.keyboard.press('Escape');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'paused'; });
  check(await page.locator('#ride-summary-modal').isHidden(), 'Escape still returns to the paused ride');
  await page.click('[data-chart-mode="live"]');
  await page.waitForSelector('#live-chart:not([hidden]) .live-lane');
  const pausedBefore = await page.evaluate(function () {
    return {
      samples: window.Ride.getState().samples,
      d: (document.querySelector('#live-chart .live-line') || {}).getAttribute
        ? document.querySelector('#live-chart .live-line').getAttribute('d')
        : '',
    };
  });
  await rideFit(page, 'desktop paused');
  await layoutAudit(page, 'desktop paused, live chart');
  const gradeAtPause = await page.evaluate(function () { return window.__mock.devices[0].model.grade; });
  await page.waitForTimeout(1500);
  const pausedAfter = await page.evaluate(function () {
    return {
      samples: window.Ride.getState().samples,
      d: (document.querySelector('#live-chart .live-line') || {}).getAttribute
        ? document.querySelector('#live-chart .live-line').getAttribute('d')
        : '',
    };
  });
  check(pausedAfter.samples === pausedBefore.samples && pausedAfter.d === pausedBefore.d, 'a pause stops the live chart growing');
  check(await page.evaluate(function () { return window.__mock.devices[0].model.running === false; }), 'trainer paused');
  console.log('  grade at pause', gradeAtPause);
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.click('[data-chart-mode="profile"]');
  await page.waitForTimeout(2500);
  const postsBeforeFinish = ridePosts.length;
  await page.click('#btn-finish');
  await openSummary(page, 'Ride finished');
  check(await page.locator('#ride-summary-keep').isVisible(), 'a manual finish offers Keep riding');
  check(await page.locator('#ride-summary-actions #ride-summary-discard').isVisible(), 'the summary offers Discard');
  check((await page.locator('#ride-summary-name').textContent()).length > 0, 'the summary names the ride');
  check(await page.evaluate(function () {
    return document.activeElement === document.querySelector('#ride-summary-modal .modal-card');
  }), 'focus goes to the dialog, not to Save');
  await layoutAudit(page, 'desktop summary');
  await rideFit(page, 'desktop finished');
  // A held Enter must not save either: the dialog, not the button, has focus.
  await page.keyboard.press('Enter');
  await page.waitForTimeout(300);
  check(ridePosts.length === postsBeforeFinish, 'Enter on the dialog does not save');
  check(await page.evaluate(function () { return document.body.dataset.ride; }) === 'finished', 'the ride waits for the decision');
  // The page behind the dialog cannot start anything.
  await page.evaluate(function () {
    document.querySelector('#btn-start').click();
    document.querySelector('[data-action="open-settings"]').click();
  });
  await page.waitForTimeout(200);
  check(await page.evaluate(function () { return document.body.dataset.ride; }) === 'finished', 'Start does nothing behind the summary');
  check(await page.locator('#settings-modal').isHidden(), 'Settings does not stack on the summary');
  // Escape takes a manual finish back to the paused ride.
  await page.keyboard.press('Escape');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'paused'; });
  check(await page.locator('#ride-summary-modal').isHidden(), 'Escape returns to the paused ride');
  check(ridePosts.length === postsBeforeFinish, 'nothing was posted');
  check(await page.evaluate(function () {
    return localStorage.getItem('niemandsland.autosave.v1') !== null;
  }), 'the ride stays autosaved');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(1500);
  await page.click('#btn-finish');
  await saveRide(page, 'Ride finished');
  await page.waitForSelector('#ride-result .ride-saved', { timeout: 15000 });
  check(true, 'ride is saved and the card appears');
  check(await page.locator('#rides').evaluate(function (el) { return el.open; }), 'the Rides sheet opens after a save');
  check(await page.locator('[data-sheet-count="rides"]').textContent() === '1', 'the tray counts the saved ride');
  check(await page.locator('[data-sheet-count="routes"]').textContent() === '1', 'the tray counts the saved route');
  // The trim changes what the trainer is told, never what the route recorded.
  const ridePayload = JSON.parse(ridePosts[ridePosts.length - 1]);
  check(ridePayload.events.filter(function (e) { return e.type === 'lap'; }).length === 2,
    'the ride payload carries both lap marks');
  const offTrack = ridePayload.samples.filter(function (s) {
    return s.grade != null && Math.abs(s.grade - Math.round(SIM.at(routeJSON, s.dist).grade * 100) / 100) > 0.02;
  });
  check(offTrack.length === 0, 'samples keep the true route grade: ' + JSON.stringify(offTrack.slice(0, 3)));
  await page.waitForFunction(function () { return document.querySelectorAll('#rides-list .ride-item').length === 1; }, null, { timeout: 10000 }).then(function () { check(true, 'ride appears in the list'); }, function () { check(false, 'ride appears in the list (count ' + document.querySelectorAll('#rides-list .ride-item').length + ')'); });
  const fitHref = await page.locator('#ride-result a[download]').first().getAttribute('href');
  const fit = await page.request.get(BASE + fitHref);
  const fitBody = await fit.body();
  check(fit.status() === 200 && fitBody.slice(8, 12).toString() === '.FIT', 'FIT file downloads');
  const fitChecks = await finishTail(page);
  check(fitChecks.length === 3 && fitChecks[0].op === 0x11 && fitChecks[0].grade === 0 && fitChecks[1].op === 0x08 && fitChecks[2].op === 0x01,
    'finish sends flat, stop and reset in that order: ' + JSON.stringify(fitChecks));
  await closeSheets(page);

  console.log('== ride filter');
  await page.click('#rides > summary');
  const savedName = await page.locator('#rides-list .ride-item').first().getAttribute('data-name');
  await page.fill('[data-ride-filter-name]', savedName.slice(0, 8).toUpperCase());
  let filtered = await rideFilterState(page);
  check(filtered.rows.length === 1 && filtered.rows[0].hidden === false && filtered.rows[0].name === savedName,
    'the saved-ride name filter shows its matching row: ' + JSON.stringify(filtered));
  await page.fill('[data-ride-filter-name]', 'no ride has this name');
  filtered = await rideFilterState(page);
  check(filtered.rows.every(function (row) { return row.hidden; }) && filtered.empty,
    'a ride filter without matches hides every row and shows the empty state');
  await page.fill('[data-ride-filter-name]', savedName.slice(0, 8));
  const savedMonth = await page.locator('#rides-list .ride-item time').first().evaluate(function (el) {
    return el.getAttribute('datetime').slice(0, 7);
  });
  await page.selectOption('[data-ride-filter-month]', savedMonth);
  filtered = await rideFilterState(page);
  check(filtered.month === savedMonth && filtered.rows.some(function (row) { return !row.hidden; }),
    'the month select combines with the name filter: ' + JSON.stringify(filtered));
  await closeSheets(page);
  await page.waitForTimeout(150);
  await deskFit(page, 'desktop saved', { chart: true, map: true });
  check(await page.locator('.topbar').isVisible(), 'the desk gets the topbar back after a save');
  check(await page.locator('#ride-tools').isHidden(), 'the drawer trigger belongs to the cockpit');
  check(await page.evaluate(function () { return document.body.dataset.rideTools !== 'on'; }), 'the drawer flag clears when the ride ends');
  await page.screenshot({ path: path.join(SHOTS, '03-desktop-saved.png'), fullPage: true });

  console.log('== modes');
  await page.click('#tab-erg');
  check(await page.locator('#pane-erg').isVisible() && await page.locator('#pane-route').isHidden(), 'ERG pane shows');
  await page.click('[data-action="power-plus"]');
  check(await page.locator('[data-metric="ergTarget"]').textContent() === '160', 'ERG target steps by 10 W');
  await page.evaluate(function () { window.__mock.click.press('plus'); window.__mock.click.press('plus'); });
  check(await page.locator('[data-metric="ergTarget"]').textContent() === '170', 'Click plus steps ERG by 10 W once while held');
  await page.evaluate(function () { window.__mock.click.release('plus'); window.__mock.click.press('minus'); });
  check(await page.locator('[data-metric="ergTarget"]').textContent() === '160', 'Click minus steps ERG down');
  await page.evaluate(function () { window.__mock.click.release('minus'); });
  await page.click('#tab-free');
  check(await page.locator('#pane-free').isVisible(), 'Free pane shows');
  await page.evaluate(function () { window.__mock.click.press('plus'); });
  check(await page.evaluate(function () { return window.Ride.getState().powerTrim; }) === 0, 'Click is ignored in manual resistance');
  await page.evaluate(function () { window.__mock.click.release('plus'); });

  console.log('== free profile');
  await page.click('[data-profile="intervals"]');
  check(await page.locator('#intervals-knobs').isVisible() && await page.locator('#manual-knobs').isHidden(), 'interval knobs replace the resistance slider');
  await setRange(page, '#pf-intervals-rounds', 1);
  await setRange(page, '#pf-intervals-on', 30);
  await setRange(page, '#pf-intervals-off', 30);
  check(await page.locator('#profile-total').textContent() === 'Total 1:00 · 2 segments', 'the workout totals one minute: ' + await page.locator('#profile-total').textContent());
  check(await page.locator('#profile-strip .strip-seg').count() === 2, 'the strip draws one block per segment');
  await page.screenshot({ path: path.join(SHOTS, '06-free-profile.png'), fullPage: true });
  await layoutAudit(page, 'free profile');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(4000);
  check(await page.locator('#live-chart').isVisible() && await page.locator('#route-result .chart').isHidden(), 'a free ride opens the live chart');
  check(await page.locator('#live-chart .live-lane').count() >= 1, 'the free ride live chart has lanes');
  await noMapCockpit(page, 'free profile riding');
  await rideFit(page, 'free profile riding', { map: false });
  const sentGrade = await page.evaluate(function () {
    const w = window.__mock.writes.filter(function (x) { return x.op === 0x11; });
    if (!w.length) return null;
    const bytes = w[w.length - 1].bytes;
    return ((bytes[3] | (bytes[4] << 8)) << 16 >> 16) / 100;
  });
  check(sentGrade != null && Math.abs(sentGrade - 6) < 1.5, 'the work block sends its grade: ' + sentGrade);
  const profileLine = await page.locator('#profile-line').textContent();
  check(/^On · 6\.0 % · \d+:\d\d left · Round 1 of 1$/.test(profileLine), 'the line names the current block: ' + profileLine);
  check(await page.locator('#profile-strip .strip-seg.is-current').count() === 1, 'the current block is highlighted');
  // The same control eases a free-mode workout.
  await page.click('[data-action="power-minus"]');
  await page.click('[data-action="power-minus"]');
  await page.waitForTimeout(3500);
  const freeTrim = await page.evaluate(function () {
    const w = window.__mock.writes.filter(function (x) { return x.op === 0x11; });
    const bytes = w[w.length - 1].bytes;
    const s = window.Ride.getState();
    return {
      sent: ((bytes[3] | (bytes[4] << 8)) << 16 >> 16) / 100,
      grade: s.targetGrade,
      trim: s.powerTrim,
      line: document.querySelector('#profile-line').textContent,
    };
  });
  check(freeTrim.trim === -20 && freeTrim.sent < freeTrim.grade - 0.2, 'the workout is eased: ' + freeTrim.sent + ' vs ' + freeTrim.grade);
  check(/^On · 6\.0 %/.test(freeTrim.line), 'the workout still reports its own grade: ' + freeTrim.line);
  await page.click('[data-action="power-reset"]');
  // The workout ends by itself and waits in the summary, without Finish.
  await openSummary(page, 'Workout complete');
  check(await page.locator('#ride-summary-keep').isHidden(), 'a completed workout offers no way back');
  check(await page.locator('#ride-summary-actions').evaluate(function (el) { return el.classList.contains('is-single'); }), 'Save takes the full row without Keep riding');
  // Escape and the backdrop cannot dismiss it: there is nothing left to ride.
  await page.keyboard.press('Escape');
  await page.click('#ride-summary-modal .modal-background', { position: { x: 4, y: 4 } });
  await page.waitForTimeout(200);
  check(await page.locator('#ride-summary-modal').isVisible(), 'Escape and the backdrop do not dismiss a completed workout');
  check(await page.evaluate(function () {
    return document.activeElement === document.querySelector('#ride-summary-modal .modal-card');
  }), 'focus stays in the dialog');
  await page.click('#ride-summary-save');
  await page.waitForFunction(function (state) {
    const name = document.querySelector('[data-ride-filter-name]');
    const month = document.querySelector('[data-ride-filter-month]');
    const visible = Array.from(document.querySelectorAll('#rides-list .ride-item:not([hidden])'));
    return document.querySelectorAll('#rides-list .ride-item').length === 2
      && name.value === state.query && month.value === state.month
      && visible.length === 1 && visible[0].dataset.name === state.name;
  }, { query: savedName.slice(0, 8), month: savedMonth, name: savedName }, { timeout: 30000 });
  filtered = await rideFilterState(page);
  check(filtered.name === savedName.slice(0, 8) && filtered.month === savedMonth
    && filtered.rows.filter(function (row) { return !row.hidden; }).length === 1
    && filtered.rows.some(function (row) { return !row.hidden && row.name === savedName; }),
  'a save swap preserves the ride filter and reapplies it: ' + JSON.stringify(filtered));
  await clearRideFilter(page);
  const savedWorkout = await page.locator('#rides-list .ride-item .ride-name').first().textContent();
  check(/^Staged intervals · 1 × 0\.5\/0\.5 min · 6 %$/.test(savedWorkout), 'the finished workout saves under its name: ' + savedWorkout);
  const workoutTail = await finishTail(page);
  check(workoutTail.length === 3 && workoutTail[0].op === 0x11 && workoutTail[0].grade === 0 && workoutTail[1].op === 0x08 && workoutTail[2].op === 0x01,
    'a workout that ends by itself resets the bike: ' + JSON.stringify(workoutTail));
  await closeSheets(page);

  console.log('== workout builder');
  // The library is empty in this run; the builder creates its first entry.
  await page.click('#tab-free');
  await page.click('#workout-new');
  check(await page.locator('#workout-modal').isVisible(), 'New workout opens the builder');
  check(await page.locator('#workout-modal-title').textContent() === 'New workout', 'the builder title says New workout');
  check(await page.locator('#workout-builder-blocks [data-block]').count() === 1
    && await page.locator('#workout-builder-blocks [data-step]').count() === 1,
  'a new workout starts with one block and one step');
  // A name is required before anything is stored.
  await page.click('#workout-builder-save');
  check(await page.locator('#workout-builder-error').isVisible(), 'saving without a name shows the error');
  check(await page.locator('#workout-modal').isVisible(), 'the builder stays open on a validation error');
  // 3 x (1 min at 200 W + 30 s at 100 W).
  await page.fill('#workout-builder-name', 'Built intervals');
  const builtBlock = page.locator('#workout-builder-blocks [data-block]').first();
  await builtBlock.locator('[data-field="repeat"]').fill('3');
  const builtOn = builtBlock.locator('[data-step]').first();
  await builtOn.locator('[data-field="name"]').fill('On');
  await builtOn.locator('[data-field="seconds"]').fill('60');
  await builtOn.locator('[data-field="from"]').fill('200');
  await builtBlock.locator('[data-action="workout-step-add"]').click();
  const builtOff = builtBlock.locator('[data-step]').nth(1);
  await builtOff.locator('[data-field="name"]').fill('Off');
  await builtOff.locator('[data-field="seconds"]').fill('30');
  await builtOff.locator('[data-field="from"]').fill('100');
  check(/Workout · 4:30 · 6 steps/.test(await page.locator('#workout-builder-total').textContent()),
    'the preview totals the built workout: ' + await page.locator('#workout-builder-total').textContent());
  check(await page.locator('#workout-builder-error').isHidden(), 'the error clears once the draft is valid');
  // % FTP needs the FTP setting, which this run has not set.
  await builtOff.locator('[data-field="target"]').selectOption('percent');
  await page.click('#workout-builder-save');
  check(/FTP/.test(await page.locator('#workout-builder-error-text').textContent()),
    'percent targets without an FTP are refused: ' + await page.locator('#workout-builder-error-text').textContent());
  await builtOff.locator('[data-field="target"]').selectOption('watt');
  // A ramp step keeps its end target through save and edit.
  await builtOff.locator('[data-action="workout-step-ramp"]').click();
  check(await builtOff.locator('[data-field="ramp"]').getAttribute('aria-pressed') === 'true', 'the ramp toggle presses');
  check(await builtOff.locator('[data-field="to"]').isVisible(), 'the ramp reveals the end target');
  await builtOff.locator('[data-field="to"]').fill('50');
  await layoutAudit(page, 'workout builder');
  await page.click('#workout-builder-save');
  await page.waitForSelector('#workout-modal', { state: 'hidden' });
  await page.waitForFunction(function () {
    const el = document.querySelector('#workouts-list .workout-item-name');
    return el && el.textContent === 'Built intervals';
  });
  check(await page.locator('#workouts-list .workout-item').count() === 1, 'the create stored exactly one workout');
  const builtMeta = await page.locator('#workouts-list [data-workout-row]', { hasText: 'Built intervals' })
    .locator('.workout-item-meta').textContent();
  check(/4:30/.test(builtMeta) && /6 steps/.test(builtMeta) && /peak 200 W/.test(builtMeta),
    'the library row describes the built workout: ' + builtMeta);
  // Edit keeps the ID and brings the steps back.
  await page.locator('#workouts-list [data-workout-row]', { hasText: 'Built intervals' }).locator('.workout-edit').click();
  check(await page.locator('#workout-modal-title').textContent() === 'Edit workout', 'Edit opens the builder with its own title');
  check(await page.inputValue('#workout-builder-name') === 'Built intervals', 'the edit fills the name');
  const editBlock = page.locator('#workout-builder-blocks [data-block]').first();
  check(await editBlock.locator('[data-field="repeat"]').inputValue() === '3'
    && await editBlock.locator('[data-step]').count() === 2
    && await editBlock.locator('[data-step]').first().locator('[data-field="from"]').inputValue() === '200',
  'the edit brings the blocks and steps back');
  const editOff = editBlock.locator('[data-step]').nth(1);
  check(await editOff.locator('[data-field="ramp"]').getAttribute('aria-pressed') === 'true'
    && await editOff.locator('[data-field="to"]').inputValue() === '50',
  'the edit brings the ramp and its end target back');
  await page.fill('#workout-builder-name', 'Built edited');
  await page.click('#workout-builder-save');
  await page.waitForSelector('#workout-modal', { state: 'hidden' });
  await page.waitForFunction(function () {
    const el = document.querySelector('#workouts-list .workout-item-name');
    return el && el.textContent === 'Built edited';
  });
  check(await page.locator('#workouts-list .workout-item').count() === 1, 'the edit renames instead of duplicating');
  // Escape closes the builder without saving.
  await page.click('#workout-new');
  await page.keyboard.press('Escape');
  check(await page.locator('#workout-modal').isHidden(), 'Escape closes the builder');
  // The built workout rides like an imported one: pick it and start.
  await page.click('#workouts-list [data-action="pick-workout"]');
  check(await page.getAttribute('#workouts-list [data-action="pick-workout"]', 'aria-pressed') === 'true', 'the built workout can be picked');
  check(/Workout · 4:30 · 6 steps/.test(await page.locator('#profile-total').textContent()),
    'the strip shows the built workout: ' + await page.locator('#profile-total').textContent());
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(2500);
  const builtRide = await page.evaluate(function () {
    const s = window.Ride.getState();
    return {
      target: s.workout && s.workout.target,
      ergTarget: s.ergTarget,
      line: document.querySelector('#profile-line').textContent,
    };
  });
  check(builtRide.target === 'watt' && builtRide.ergTarget === 200, 'the built workout drives ERG at 200 W: ' + JSON.stringify(builtRide));
  check(/^On · 200 W · \d+:\d\d left/.test(builtRide.line), 'the cockpit line names the built step: ' + builtRide.line);
  const builtTargetW = await page.evaluate(function () {
    const tagged = window.Ride.getSamples().filter(function (s) { return s.targetW != null; });
    return tagged.length ? tagged[tagged.length - 1].targetW : null;
  });
  check(builtTargetW === 200, 'the built workout records targetW in samples: ' + builtTargetW);
  // Finish and discard, so the later sections find a clean idle desk.
  await page.click('#btn-finish');
  await openSummary(page, 'Ride finished');
  await page.click('#ride-summary-discard');
  await page.waitForTimeout(500);
  await page.click('#ride-summary-discard');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; });
  if (await page.getAttribute('#workouts-list [data-action="pick-workout"]', 'aria-pressed') === 'true') {
    await page.click('#workouts-list [data-action="pick-workout"]');
  }
  check(await page.getAttribute('#workouts-list [data-action="pick-workout"]', 'aria-pressed') === 'false', 'the builder leaves nothing picked');
  // The discard toast must expire before the settings section counts toasts.
  await page.waitForFunction(function () {
    return document.querySelectorAll('#toasts .toast').length === 0;
  }, null, { timeout: 15000 });

  console.log('== settings');
  await page.click('[data-action="open-settings"]');
  await page.waitForSelector('#settings-modal.is-active #settings-form');
  check(await page.locator('#settings-form').isVisible(), 'settings dialog opens');
  await page.fill('#set-rider', '5');
  await page.click('#settings-form button[type=submit]');
  await page.waitForTimeout(300);
  check(await page.locator('#set-rider:invalid').count() === 1, 'the browser blocks an out-of-range weight');
  check(await page.locator('#settings-body .notice.is-success').count() === 0, 'nothing was saved');
  // Bypass the browser check to exercise the server-side message.
  await page.evaluate(function () { document.querySelector('#set-rider').removeAttribute('min'); });
  await page.click('#settings-form button[type=submit]');
  await page.waitForSelector('#set-rider-error');
  check(await page.locator('#set-rider').getAttribute('aria-invalid') === 'true', 'invalid weight is flagged by the server');
  check(await page.evaluate(function () { return document.activeElement && document.activeElement.id === 'set-rider'; }), 'focus moves to the invalid field');
  check(await page.locator('#toasts .toast').count() === 0, 'a rejected save shows no success toast');
  await page.fill('#set-rider', '82');
  await page.fill('#set-bike', '9');
  await page.click('#settings-form button[type=submit]');
  await page.waitForSelector('#settings-body .notice.is-success');
  check(await page.evaluate(function () { return JSON.parse(document.querySelector('#boot').dataset.boot).riderKg === 82; }), 'saved settings reach the page');

  // The map has no settings of its own.
  check(await page.locator('#settings-form [name^="map"]').count() === 0, 'the settings dialog has no map tile fields');

  await page.keyboard.press('Escape');
  check(await page.locator('#settings-modal').isHidden(), 'Escape closes the dialog');

  // The form was replaced by htmx, so its Close button must still work.
  await page.click('[data-action="open-settings"]');
  await page.waitForSelector('#settings-modal.is-active #settings-form');
  await page.click('#settings-form [data-action="close-settings"]');
  check(await page.locator('#settings-modal').isHidden(), 'the Close button in the form closes the dialog');
  await page.click('[data-action="open-settings"]');
  await page.waitForSelector('#settings-modal.is-active #settings-form');
  await page.click('#settings-modal .modal-card-head [data-action="close-settings"]');
  check(await page.locator('#settings-modal').isHidden(), 'the header close button closes the dialog');
  check(await page.evaluate(function () { return document.activeElement && document.activeElement.dataset.action === 'open-settings'; }), 'focus returns to the Settings button');

  console.log('== reference power');
  // Back to the route pane, then drop the trainer: the route is played on a
  // simulated speed at the power setting instead.
  await page.click('#tab-route');
  await openDevices(page);
  await page.click('#dev-trainer button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-trainer').dataset.state === 'off'; });
  await closeDevices(page);
  check(await page.locator('#btn-start').isDisabled(), 'without a trainer Start still waits');
  check((await page.locator('#control-hint').textContent()).indexOf('Reference power') >= 0, 'the hint offers reference power: ' + await page.locator('#control-hint').textContent());
  check(await page.locator('#source-picker [data-source="trainer"]').getAttribute('aria-pressed') === 'true', 'the source starts as trainer');
  await page.click('#source-picker [data-source="reference"]');
  check(await page.locator('#source-picker [data-source="reference"]').getAttribute('aria-pressed') === 'true', 'reference power is selected');
  check(await page.locator('#source-note').isVisible(), 'the pane says the ride is simulated');
  check((await page.locator('#source-note').textContent()).indexOf('150 W') >= 0, 'the note names the reference power');
  check(await page.locator('#btn-start').isEnabled(), 'Start is enabled without a trainer on reference power');
  // The plan screen already sets the power the ride will play at.
  await page.click('[data-action="power-plus"]');
  check(await page.locator('[data-metric="refPowerW"]').textContent() === '160', 'reference power rises by 10 W while planning');
  check((await page.locator('#source-note').textContent()).indexOf('160 W') >= 0, 'the note follows the plan-screen reference power');
  await page.click('[data-action="power-reset"]');
  check(await page.locator('[data-metric="refPowerW"]').textContent() === '150', 'Reset restores the reference power while planning');

  const refWrites = await page.evaluate(function () { return window.__mock.writes.length; });
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForFunction(function () { return Number(document.querySelector('[data-metric="distance"]').textContent) > 0.05; }, null, { timeout: 15000 });
  const refMetrics = await page.evaluate(function () {
    const g = function (n) { return document.querySelector('[data-metric="' + n + '"]').textContent; };
    return {
      power: g('power'), hr: g('heartRate'), cadence: g('cadence'), speed: g('speed'),
      grade: g('grade'), ele: g('ele'), remaining: g('remaining'),
      writes: window.__mock.writes.length,
      source: document.body.dataset.source,
    };
  });
  console.log('  metrics', JSON.stringify(refMetrics));
  check(refMetrics.power === '150', 'power reads the reference value: ' + refMetrics.power);
  check(Number(refMetrics.speed) > 0, 'the simulated speed advances');
  check(Number(refMetrics.hr) > 120, 'the heart rate strap still records');
  check(refMetrics.cadence === '–', 'no cadence without a trainer or sensor');
  check(refMetrics.grade !== '–' && refMetrics.ele !== '–' && Number(refMetrics.remaining) > 0, 'route readouts are filled');
  check(refMetrics.writes === refWrites, 'no trainer commands are sent');
  // On a reference ride the control steps the power it plays at.
  await page.click('[data-action="power-minus"]');
  check(await page.locator('[data-metric="refPowerW"]').textContent() === '140', 'reference power falls by 10 W');
  check((await page.locator('#source-note').textContent()).indexOf('140 W') >= 0, 'the note follows the reference power');
  check(await page.evaluate(function () { return window.__mock.writes.length; }) === refWrites, 'the step sends no trainer command');
  await page.click('[data-action="power-reset"]');
  check(await page.locator('[data-metric="refPowerW"]').textContent() === '150', 'Reset restores the reference power');
  check(refMetrics.source === 'reference', 'the page marks the source');
  check(await page.locator('#source-picker [data-source="reference"]').isDisabled(), 'the source is locked during the ride');
  check(await page.locator('#tab-erg').isDisabled(), 'the ride mode is locked during the ride');
  await layoutAudit(page, 'desktop riding at reference power');
  await rideFit(page, 'desktop riding at reference power');

  await page.click('#btn-pause');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'paused'; });
  check((await page.locator('#control-hint').textContent()) === '', 'a pause sends no trainer command and reports no error');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  check(await page.evaluate(function () { return window.__mock.writes.length; }) === refWrites, 'resume sends no trainer commands');

  // Let the reference player fly along the route: 140 m/s stays inside the
  // server's speed limit, so the saved ride passes validation.
  await page.evaluate(function () {
    window.__realRefSpeed = window.SIM.referenceSpeed;
    window.SIM.referenceSpeed = function () { return 140; };
  });
  await openSummary(page, 'Route complete', 200000);
  check(await page.locator('#ride-summary-keep').isHidden(), 'a completed route offers no way back');
  await page.evaluate(function () { window.SIM.referenceSpeed = window.__realRefSpeed; });
  await page.click('#ride-summary-save');
  await page.waitForFunction(function () { return document.querySelectorAll('#rides-list .ride-item').length === 3; }, null, { timeout: 90000 });
  await page.waitForSelector('#ride-result .ride-saved', { timeout: 15000 });
  const refSavedName = await page.locator('#rides-list .ride-item .ride-name').first().textContent();
  check(/\(reference power 150 W\)$/.test(refSavedName), 'the saved ride is marked as simulated: ' + refSavedName);
  check(await page.evaluate(function () { return window.__mock.writes.length; }) === refWrites, 'the whole ride sent no trainer commands');
  const refFitHref = await page.locator('#ride-result a[download]').first().getAttribute('href');
  const refFit = await page.request.get(BASE + refFitHref);
  const refFitBody = await refFit.body();
  check(refFit.status() === 200 && refFitBody.slice(8, 12).toString() === '.FIT', 'the simulated ride downloads as FIT');
  check(await page.locator('#source-picker [data-source="trainer"]').getAttribute('aria-pressed') === 'true', 'the source returns to trainer after a save');
  check(await page.locator('#btn-start').isDisabled(), 'Start waits for a trainer again');
  await closeSheets(page);
  await page.waitForTimeout(150);
  await deskFit(page, 'desktop reference saved', { chart: true, map: true });
  await page.screenshot({ path: path.join(SHOTS, '07-desktop-reference.png'), fullPage: true });

  // A trainer that connects mid-ride must stay inert.
  await page.click('#source-picker [data-source="reference"]');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForFunction(function () { return Number(document.querySelector('[data-metric="distance"]').textContent) > 0.02; }, null, { timeout: 15000 });
  const inertWrites = await page.evaluate(function () { return window.__mock.writes.length; });
  // The chips live in the ride drawer now.
  await page.click('#ride-tools');
  await openDevices(page);
  await page.click('#dev-trainer button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-trainer').dataset.state === 'on'; }, null, { timeout: 10000 });
  await page.waitForTimeout(3000);
  const inert = await page.evaluate(function (n) {
    const after = window.__mock.writes.slice(n);
    return {
      running: document.body.dataset.ride,
      power: document.querySelector('[data-metric="power"]').textContent,
      gradeWrites: after.filter(function (w) { return w.op === 0x11 || w.op === 0x07; }).length,
      total: after.length,
    };
  }, inertWrites);
  console.log('  inert', JSON.stringify(inert));
  check(inert.running === 'running', 'a trainer that connects mid-ride does not stop the ride');
  check(inert.power === '150', 'the reference power does not change');
  check(inert.gradeWrites === 0, 'no grade or start command reaches the late trainer: ' + JSON.stringify(inert));
  await page.click('#dev-trainer button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-trainer').dataset.state === 'off'; });
  await page.waitForTimeout(1500);
  check(await page.evaluate(function () { return document.body.dataset.ride; }) === 'running', 'a trainer drop does not pause the reference ride');
  await page.keyboard.press('Escape');
  check(await page.locator('#devices-panel').isHidden(), 'Escape closes the devices panel before the drawer');
  await page.keyboard.press('Escape');
  check(await page.locator('.topbar').isHidden(), 'the drawer closes before the finish');
  await page.click('#btn-finish');
  await saveRide(page, 'Ride finished');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; }, null, { timeout: 15000 });
  await page.waitForFunction(function () { return document.querySelectorAll('#rides-list .ride-item').length === 4; }, null, { timeout: 15000 });
  await closeSheets(page);

  // A reload in the middle of a reference ride restores it paused.
  await page.click('#source-picker [data-source="reference"]');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return Number(document.querySelector('[data-metric="distance"]').textContent) > 0.05; }, null, { timeout: 15000 });
  await page.click('#btn-pause');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'paused'; });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForSelector('#resume-banner:not([hidden])', { timeout: 10000 });
  check((await page.locator('#resume-text').textContent()).indexOf('reference power') >= 0, 'the banner says the ride was simulated');
  await page.click('#resume-ride');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'paused'; });
  await page.waitForSelector('#route-result .route-card', { timeout: 15000 });
  check(await page.evaluate(function () { return window.Ride.getState().source; }) === 'reference', 'the restored ride keeps its source');
  // In the cockpit the long note gives way to the source chip.
  check(await page.locator('#source-chip').isVisible()
    && (await page.locator('#source-chip').textContent()).indexOf('Reference power') === 0,
  'the restored ride shows the simulated source');
  await page.waitForFunction(function () { return !document.querySelector('#btn-start').disabled; }, null, { timeout: 15000 });
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(2000);
  await page.click('#btn-finish');
  await saveRide(page, 'Ride finished');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; }, null, { timeout: 15000 });
  await page.waitForFunction(function () { return document.querySelectorAll('#rides-list .ride-item').length === 5; }, null, { timeout: 15000 });
  await closeSheets(page);

  // The sections below need the trainer again.
  await openDevices(page);
  await page.click('#dev-trainer button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-trainer').dataset.state === 'on'; }, null, { timeout: 10000 });
  await closeDevices(page);

  console.log('== theme and hover');
  check((await page.locator('#route-map .leaflet-control-attribution').textContent()).indexOf('OpenStreetMap') >= 0, 'the map credits OpenStreetMap');
  check(await page.locator('#route-map .leaflet-control-attribution a[href="https://www.openstreetmap.org/copyright"]').count() === 1, 'the credit links to the OSM copyright page');
  check(tileRequests.every(function (u) {
    return u.indexOf(locationOrigin() + '/tiles/') === 0 && /\/tiles\/osm\/\d+\/\d+\/\d+\.png$/.test(u);
  }), 'tile URLs name the one set on this origin: ' + tileRequests.length);
  // A tile element alone proves nothing: Leaflet hides a tile that failed
  // to load. Demand real pixels and no failed answer.
  await page.waitForFunction(function () {
    const t = document.querySelector('#route-map .leaflet-tile');
    return !!t && t.complete && t.naturalWidth > 0;
  }, null, { timeout: 20000 });
  check(tileResponses.length > 0 && tileResponses.every(function (r) { return r.status === 200; }), 'every tile answer is 200: ' + JSON.stringify(tileResponses.slice(0, 4)));
  const tilesLoaded = await page.evaluate(function () {
    const tiles = Array.prototype.slice.call(document.querySelectorAll('#route-map .leaflet-tile'));
    return {
      total: tiles.length,
      loaded: tiles.filter(function (t) { return t.complete && t.naturalWidth > 0; }).length,
      broken: tiles.filter(function (t) { return t.complete && t.naturalWidth === 0; }).length,
    };
  });
  check(tilesLoaded.loaded > 0 && tilesLoaded.broken === 0, 'map tiles carry pixels: ' + JSON.stringify(tilesLoaded));
  // One tile set: the theme changes the filter on the tile pane, not the URLs.
  const tilesBeforeTheme = tileRequests.length;
  await page.click('[data-action="toggle-theme"]');
  await page.waitForFunction(function () { return document.documentElement.getAttribute('data-theme') === 'light'; });
  check((await mapState()).theme === 'light', 'the light theme is recorded on the map');
  const lightFilter = await page.evaluate(function () {
    return getComputedStyle(document.querySelector('#route-map .leaflet-tile-pane')).filter;
  });
  check(lightFilter === 'none', 'the light theme leaves the tiles unfiltered: ' + lightFilter);
  await page.click('[data-action="toggle-theme"]');
  await page.waitForFunction(function () { return document.documentElement.getAttribute('data-theme') === 'dark'; });
  check((await mapState()).theme === 'dark', 'switching back records the dark theme');
  const darkFilter = await page.evaluate(function () {
    return getComputedStyle(document.querySelector('#route-map .leaflet-tile-pane')).filter;
  });
  check(darkFilter.indexOf('invert') >= 0, 'the dark theme inverts the tile pane: ' + darkFilter);
  check(tileRequests.slice(tilesBeforeTheme).every(function (u) {
    return /\/tiles\/osm\/\d+\/\d+\/\d+\.png$/.test(u);
  }), 'the theme does not change the tile set');

  // The pointer over the map puts a circle on the route line and moves the
  // circle on the height profile with it. The map is zoomed in on the rider,
  // so look for a stretch of the route that is actually on screen. Bring the
  // map into the viewport first: mouse coordinates are viewport-relative.
  await page.locator('#route-map').scrollIntoViewIfNeeded();
  const onRoute = await page.evaluate(function () {
    const route = JSON.parse(document.querySelector('#route-result .route-card').dataset.route);
    const box = document.getElementById('route-map').getBoundingClientRect();
    const inside = function (p) {
      return p && p.x > box.left + 40 && p.x < box.right - 40 && p.y > box.top + 40 && p.y < box.bottom - 40;
    };
    const step = route.length / 60;
    for (let d = route.length / 2; d >= 0; d -= step) {
      const p = window.RouteMap.pointOf(d);
      if (inside(p)) return p;
    }
    for (let d = route.length / 2; d <= route.length; d += step) {
      const p = window.RouteMap.pointOf(d);
      if (inside(p)) return p;
    }
    return null;
  });
  check(!!onRoute, 'a stretch of the route is on screen at the current zoom');
  await page.mouse.move(onRoute.x, onRoute.y, { steps: 4 });
  await page.waitForFunction(function () { return document.querySelector('#chart-hover').getAttribute('visibility') === 'visible'; });
  check(await page.locator('#route-map .map-hover').count() === 1, 'hovering the map draws a circle on the route line');
  const chartHover = await page.locator('#chart-hover').getAttribute('transform');

  // The pointer over the profile moves the circle on the map too.
  await page.mouse.move(0, 0);
  await page.waitForFunction(function () { return document.querySelector('#chart-hover').getAttribute('visibility') === 'hidden'; });
  await page.locator('#route-result .chart svg').scrollIntoViewIfNeeded();
  const svgBox = await page.locator('#route-result .chart svg').boundingBox();
  await page.mouse.move(svgBox.x + svgBox.width * 0.6, svgBox.y + svgBox.height * 0.5);
  await page.waitForFunction(function () { return !!document.querySelector('#route-map .map-hover'); });
  const movedChartHover = await page.locator('#chart-hover').getAttribute('transform');
  check(movedChartHover !== chartHover, 'hovering the profile moves the circle on both views');
  await page.mouse.move(0, 0);
  await page.waitForFunction(function () { return !document.querySelector('#route-map .map-hover'); });
  check(true, 'leaving the profile clears the hover circles');

  console.log('== grade tracking');
  // Let the simulated rider fly along the route so the grade changes.
  await page.evaluate(function () {
    window.__realSpeed = window.SIM.virtualSpeed;
    window.__mock.writes.length = 0;
    window.SIM.virtualSpeed = function () { return 90; };
  });
  await page.click('#tab-route');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return Number(document.querySelector('[data-metric="distance"]').textContent) > 2.5; }, null, { timeout: 60000 });
  const tracking = await page.evaluate(function () {
    const card = document.querySelector('#route-result .route-card');
    const route = JSON.parse(card.dataset.route);
    const dist = Number(document.querySelector('[data-metric="distance"]').textContent) * 1000;
    const wanted = window.SIM.at(route, dist).grade;
    const grades = window.__mock.writes.filter(function (w) { return w.op === 0x11; }).map(function (w) { return ((w.bytes[3] | (w.bytes[4] << 8)) << 16 >> 16) / 100; });
    const max = JSON.parse(document.querySelector('#boot').dataset.boot).maxGrade;
    return { dist: dist, wanted: wanted, limit: max, sent: grades[grades.length - 1], n: grades.length, shown: document.querySelector('[data-metric="grade"]').textContent };
  });
  console.log('  tracking', JSON.stringify(tracking));
  const expected = Math.max(-tracking.limit, Math.min(tracking.limit, tracking.wanted));
  check(tracking.n >= 10 && Math.abs(tracking.sent - expected) < 1.0, 'the sent grade follows the route profile, clamped to the limit');
  check(Math.abs(parseFloat(tracking.shown) - tracking.wanted) <= 0.15, 'the grade readout matches the profile: ' + tracking.shown + ' vs ' + tracking.wanted.toFixed(2));
  await page.evaluate(function () { window.SIM.virtualSpeed = window.__realSpeed; });
  await page.click('#btn-finish');
  await saveRide(page, 'Ride finished');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; }, null, { timeout: 15000 });

  console.log('== discard');
  // Let the last saved card reach the list before the count is taken.
  await page.waitForFunction(function () { return document.querySelectorAll('#rides-list .ride-item').length === 6; }, null, { timeout: 15000 });
  await closeSheets(page);
  const ridesBeforeDiscard = await page.locator('#rides-list .ride-item').count();
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(1500);
  await page.click('#btn-finish');
  await openSummary(page, 'Ride finished');
  await page.click('#ride-summary-discard');
  check((await page.locator('#ride-summary-discard span').textContent()).indexOf('Really discard') === 0, 'the first Discard click only arms the button');
  check(await page.evaluate(function () { return document.body.dataset.ride; }) === 'finished', 'an armed discard has not dropped the ride');
  await page.waitForTimeout(500);
  await page.click('#ride-summary-discard');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; });
  check(await page.locator('#ride-summary-modal').isHidden(), 'the second Discard closes the dialog');
  check(await page.evaluate(function () {
    return localStorage.getItem('niemandsland.autosave.v1');
  }) === null, 'a discarded ride is not offered for restore');
  await page.waitForTimeout(300);
  check(await page.locator('#rides-list .ride-item').count() === ridesBeforeDiscard, 'a discarded ride never reaches the list');
  const discardTail = await finishTail(page);
  check(discardTail.length === 3 && discardTail[0].op === 0x11 && discardTail[0].grade === 0
    && discardTail[1].op === 0x08 && discardTail[2].op === 0x01,
    'discarding still resets the bike: ' + JSON.stringify(discardTail));

  console.log('== ride filter after delete and import');
  await page.click('#rides > summary');
  const filterRide = page.locator('#rides-list .ride-item').first();
  await filterRide.locator('[data-action="rename-row"]').click();
  await filterRide.locator('.rename-input').fill('Filter target');
  await filterRide.locator('.rename-input').press('Enter');
  await page.waitForFunction(function () {
    const row = document.querySelector('#rides-list .ride-item');
    return row && row.dataset.name === 'Filter target' && !row.classList.contains('htmx-settling');
  }, null, { timeout: 10000 });
  const filterRideName = await filterRide.getAttribute('data-name');
  const filterRideMonth = await filterRide.locator('time').evaluate(function (el) {
    return el.getAttribute('datetime').slice(0, 7);
  });
  const backup = await page.request.get(BASE + '/rides/export.zip');
  check(backup.status() === 200, 'the ride filter test exports a backup');
  await page.fill('[data-ride-filter-name]', filterRideName);
  await page.selectOption('[data-ride-filter-month]', filterRideMonth);
  filtered = await rideFilterState(page);
  check(filtered.rows.filter(function (row) { return !row.hidden; }).length === 1
    && filtered.rows.some(function (row) { return !row.hidden && row.name === filterRideName; }),
  'the ride sheet filters to one named ride in its month: ' + JSON.stringify(filtered));
  await page.locator('#rides-list .ride-item:not([hidden]) [hx-delete]').click();
  await page.waitForFunction(function (state) {
    const name = document.querySelector('[data-ride-filter-name]');
    const month = document.querySelector('[data-ride-filter-month]');
    const rows = Array.from(document.querySelectorAll('#rides-list .ride-item'));
    const empty = document.querySelector('[data-ride-filter-empty]');
    return !rows.some(function (row) { return row.dataset.name === state.name; })
      && name.value === state.name && month.value === state.month
      && rows.length > 0 && rows.every(function (row) { return row.hidden; }) && !empty.hidden;
  }, { name: filterRideName, month: filterRideMonth }, { timeout: 10000 });
  filtered = await rideFilterState(page);
  check(filtered.name === filterRideName && filtered.month === filterRideMonth && filtered.empty,
    'a delete swap preserves the filter values and its empty state: ' + JSON.stringify(filtered));
  await page.setInputFiles('#backup-file', {
    name: 'ride-filter-backup.zip', mimeType: 'application/zip', buffer: await backup.body(),
  });
  await page.click('#backup-form button[type=submit]');
  await page.waitForFunction(function (state) {
    const report = document.querySelector('#backup-report');
    const restored = Array.from(document.querySelectorAll('#rides-list .ride-item')).some(function (row) {
      return row.dataset.name === state.name;
    });
    const visible = Array.from(document.querySelectorAll('#rides-list .ride-item:not([hidden])')).some(function (row) {
      return row.dataset.name === state.name;
    });
    return restored && visible && report && report.textContent.indexOf('Imported') >= 0
      && !report.classList.contains('htmx-settling')
      && document.querySelector('[data-ride-filter-name]').value === state.name
      && document.querySelector('[data-ride-filter-month]').value === state.month;
  }, { name: filterRideName, month: filterRideMonth }, { timeout: 15000 });
  filtered = await rideFilterState(page);
  check(filtered.name === filterRideName && filtered.month === filterRideMonth
    && filtered.rows.some(function (row) { return !row.hidden && row.name === filterRideName; }),
  'a backup import OOB swap preserves and reapplies the ride filter: ' + JSON.stringify(filtered));
  await clearRideFilter(page);
  await closeSheets(page);

  console.log('== reload keeps the route');
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForSelector('#route-result .route-card', { timeout: 15000 });
  check(true, 'active route is restored after a reload');
  await page.waitForSelector('#map-panel:not([hidden]) .leaflet-container', { timeout: 10000 });
  check((await mapState()).scale === 500 && await page.locator('#map-scale').textContent() === '500 m', 'the zoom step is the same after a reload');
  check(/\d+:\d\d/.test(await page.locator('[data-route-estimate]').textContent()), 'the time estimate is shown after a reload');
  check(await page.locator('#ble-log-toggle').getAttribute('aria-pressed') === 'true', 'the logging choice survives a reload');

  for (const vp of [{ name: 'laptop', width: 1366, height: 650 }, { name: 'tablet', width: 768, height: 1024 }, { name: 'mobile', width: 375, height: 812 }, { name: 'nexus4', width: 384, height: 640 }, { name: 'nexus4-landscape', width: 640, height: 384 }, { name: 'phone-landscape', width: 812, height: 375 }]) {
    console.log('== ' + vp.name);
    await page.setViewportSize({ width: vp.width, height: vp.height });
    // A reload must not inherit a scroll offset from the last step: only the
    // page's own boot may move it.
    await page.evaluate(function () { window.scrollTo(0, 0); });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForSelector('#route-result .route-card', { timeout: 15000 });
    const top = await page.evaluate(function () { return Math.round(window.scrollY); });
    check(top === 0, vp.name + ': loading the active route leaves the page at the top, scrollY=' + top);
    await openDevices(page);
    const panel = await page.evaluate(function () {
      const r = document.querySelector('#devices-panel').getBoundingClientRect();
      return { left: Math.round(r.left), right: Math.round(r.right), width: window.innerWidth };
    });
    check(panel.left >= 0 && panel.right <= panel.width + 1, vp.name + ': the devices panel stays inside the viewport ' + JSON.stringify(panel));
    await page.click('#dev-trainer button[data-action="connect"]');
    await page.waitForFunction(function () { return document.querySelector('#dev-trainer').dataset.state === 'on'; });
    await page.click('#dev-hr button[data-action="connect"]');
    await page.waitForFunction(function () { return document.querySelector('#dev-hr').dataset.state === 'on'; });
    await closeDevices(page);
    await page.click('#btn-start');
    await page.waitForFunction(function () { return Number(document.querySelector('[data-metric="distance"]').textContent) > 0.03; }, null, { timeout: 15000 });
    await page.waitForTimeout(3000);
    await page.screenshot({ path: path.join(SHOTS, '04-' + vp.name + '-riding.png'), fullPage: true });
    await page.screenshot({ path: path.join(SHOTS, '05-' + vp.name + '-viewport.png') });
    await layoutAudit(page, vp.name);
    if (vp.name === 'nexus4-landscape') await landscapeRide(page, vp.name + ' riding');
    else if (vp.width < 1024 && vp.height > 480) await portraitRide(page, vp.name + ' riding');
    // Only the two-column layout promises to fit the screen.
    await page.evaluate(function () { document.getElementById('ble-log-toggle').click(); });
    if (vp.width >= 1024) {
      check(await page.locator('#raw').isHidden() && await page.locator('#ble-log-ride').isVisible(), vp.name + ': capture off hides the panel and offers the log');
      await layoutAudit(page, vp.name + ' log off');
      await rideFit(page, vp.name + ' log off');
      await page.click('#ble-log-ride');
    } else {
      check(await page.locator('#raw').isVisible() && await page.locator('#ble-log-ride').isHidden(), vp.name + ': the stacked page keeps the panel and hides the ride button');
      await layoutAudit(page, vp.name + ' log off');
      await page.evaluate(function () { document.getElementById('ble-log-toggle').click(); });
    }
    await page.click('#btn-finish');
    await openSummary(page);
    await layoutAudit(page, vp.name + ' summary');
    if (vp.name === 'nexus4' || vp.name === 'nexus4-landscape') await summaryReachable(page, vp.name + ' summary');
    await page.click('#ride-summary-save');
    await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; }, null, { timeout: 15000 });
    await page.waitForTimeout(500);
  }

  // The Free pane is the tallest one, so it is checked at the shortest
  // laptop the cockpit promises to fit.
  console.log('== laptop free at 600');
  await page.setViewportSize({ width: 1280, height: 600 });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForSelector('#route-result .route-card', { timeout: 15000 });
  await openDevices(page);
  await page.click('#dev-trainer button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-trainer').dataset.state === 'on'; });
  await closeDevices(page);
  await page.click('#tab-free');
  await page.click('#pane-free [data-profile="intervals"]');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(2500);
  await page.screenshot({ path: path.join(SHOTS, '04-laptop-free-short.png'), fullPage: true });
  await layoutAudit(page, 'laptop free short');
  await noMapCockpit(page, 'laptop free short');
  await rideFit(page, 'laptop free short', { map: false });
  await page.click('#btn-finish');
  await openSummary(page);
  await page.click('#ride-summary-discard');
  await page.waitForTimeout(500);
  await page.click('#ride-summary-discard');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; });

  console.log('== desk sizes');
  for (const vp of [
    { name: 'laptop', width: 1366, height: 650 },
    { name: 'small', width: 1280, height: 600 },
    { name: 'min', width: 1024, height: 650 },
    { name: 'min-short', width: 1024, height: 600 },
  ]) {
    await page.setViewportSize({ width: vp.width, height: vp.height });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForSelector('#route-result .route-card', { timeout: 15000 });
    await closeSheets(page);
    await layoutAudit(page, 'desk ' + vp.name);
    await deskFit(page, 'desk ' + vp.name, { chart: true, map: true });
    const topbar = await page.evaluate(function () {
      const box = function (sel) { const el = document.querySelector(sel); return el ? el.getBoundingClientRect() : null; };
      const brand = box('.brand');
      const toggle = box('#devices-toggle');
      const lastAction = box('.topbar-actions .button:last-child');
      const labels = Array.from(document.querySelectorAll('.topbar-actions .topbar-label'))
        .some(function (el) { return el.getClientRects().length > 0; });
      return {
        oneRow: !!brand && !!toggle && !!lastAction
          && Math.abs(brand.top - toggle.top) < 2 && Math.abs(toggle.top - lastAction.top) < 2,
        labels: labels,
      };
    });
    check(topbar.oneRow && topbar.labels, vp.name + ': the topbar is one row with action labels ' + JSON.stringify(topbar));
    if (vp.name === 'min-short') {
      await openDevices(page);
      const panel = await page.evaluate(function () {
        const r = document.querySelector('#devices-panel').getBoundingClientRect();
        return { bottom: Math.round(r.bottom), right: Math.round(r.right),
          fits: r.bottom <= window.innerHeight + 1 && r.right <= window.innerWidth + 1 };
      });
      check(panel.fits, 'min-short: the devices panel fits the viewport ' + JSON.stringify(panel));
      await closeDevices(page);
    }
    await page.click('#routes-sheet > summary');
    await page.waitForTimeout(150);
    await deskFit(page, 'desk ' + vp.name + ' saved routes', {});
    await page.keyboard.press('Escape');
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForSelector('#route-result .route-card', { timeout: 15000 });

  console.log('== free ride with a route loaded');
  check(await page.locator('#map-panel').isVisible(), 'the desk shows the map of the loaded route');
  await openDevices(page);
  await page.click('#dev-trainer button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-trainer').dataset.state === 'on'; });
  await closeDevices(page);
  await page.click('#tab-free');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(2500);
  check(await page.locator('#route-result .route-card').isVisible(), 'a free ride keeps the route card loaded');
  check(await page.locator('#live-chart').isVisible(), 'a free ride with a loaded route shows the live chart');
  await noMapCockpit(page, 'desktop free with route');
  await layoutAudit(page, 'desktop free with route');
  await rideFit(page, 'desktop free with route', { map: false });
  // The Profile view keeps its switch and also fills the panel without the map.
  await page.click('[data-chart-mode="profile"]');
  await page.waitForSelector('#route-result .chart:not([hidden]) svg');
  await noMapCockpit(page, 'desktop free with route, profile');
  await page.click('[data-chart-mode="live"]');
  await page.waitForSelector('#live-chart:not([hidden]) .live-lane');
  await page.click('#btn-finish');
  await openSummary(page);
  await page.click('#ride-summary-discard');
  await page.waitForTimeout(500);
  await page.click('#ride-summary-discard');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; });
  await page.waitForTimeout(200);
  check(await page.locator('#map-panel').isVisible(), 'the loaded route keeps its map on the desk after a free ride');

  console.log('== ERG ride with a route loaded');
  await page.click('#tab-erg');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(2500);
  check(await page.locator('#live-chart').isVisible() && await page.locator('#route-result .chart').isHidden(), 'an ERG ride with a loaded route shows the live chart');
  await noMapCockpit(page, 'desktop ERG with route');
  await layoutAudit(page, 'desktop ERG with route');
  await rideFit(page, 'desktop ERG with route', { map: false });
  await page.click('#btn-finish');
  await openSummary(page);
  await page.click('#ride-summary-discard');
  await page.waitForTimeout(500);
  await page.click('#ride-summary-discard');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; });
  await page.waitForTimeout(200);
  check(await page.locator('#map-panel').isVisible(), 'the loaded route keeps its map on the desk after an ERG ride');

  console.log('== landscape phone free ride with a route loaded');
  await page.setViewportSize({ width: 812, height: 375 });
  await page.waitForTimeout(150);
  await page.click('#tab-free');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(1500);
  await noMapCockpit(page, 'landscape free with route');
  await page.click('#btn-finish');
  await openSummary(page);
  await page.click('#ride-summary-discard');
  await page.waitForTimeout(500);
  await page.click('#ride-summary-discard');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; });
  await page.waitForTimeout(200);
  check(await page.locator('#map-panel').isVisible(), 'the loaded route keeps its map on the stacked desk after a free ride');

  console.log('== portrait phone free ride with a route loaded');
  await page.setViewportSize({ width: 375, height: 812 });
  await page.waitForTimeout(150);
  await page.click('#tab-free');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(1500);
  await noMapCockpit(page, 'portrait free with route');
  await page.click('#btn-finish');
  await openSummary(page);
  await page.click('#ride-summary-discard');
  await page.waitForTimeout(500);
  await page.click('#ride-summary-discard');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; });
  await page.waitForTimeout(200);
  check(await page.locator('#map-panel').isVisible(), 'the loaded route keeps its map on the portrait desk after a free ride');

  await page.setViewportSize({ width: 1440, height: 900 });
  await page.waitForTimeout(150);
  await page.click('#tab-route');

  console.log('== free ride without a route');
  await page.click('[data-action="clear-route"]');
  await page.waitForFunction(function () { return !document.querySelector('#route-result .route-card'); });
  check(await page.locator('#map-panel').isHidden(), 'clearing the route hides the map');
  check(await page.evaluate(function () { return document.querySelector('#dev-trainer').dataset.state; }) === 'on', 'the trainer stays connected across the discarded rides');
  await page.click('#tab-free');
  await page.click('#pane-free [data-profile="manual"]');
  await page.click('#btn-start');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'running'; });
  await page.waitForTimeout(2500);
  check(await page.locator('#live-chart').isVisible(), 'a free ride without a route shows the live chart');
  check(await page.locator('#route-result').isHidden(), 'the empty route placeholder gives way to the live chart');
  check(await page.locator('#live-chart .live-lane').count() >= 2, 'the no-route live chart has the available lanes');
  // No route and no heart rate strap: the tiles with no value drop out and
  // the shown ones widen to fill the strip.
  const stripFit = await page.evaluate(function () {
    const visible = function (el) {
      return !!(el && !el.closest('[hidden]') && el.getClientRects().length && getComputedStyle(el).display !== 'none');
    };
    const strip = document.querySelector('.tiles').getBoundingClientRect();
    const tiles = Array.from(document.querySelectorAll('.tiles .tile')).filter(visible);
    const blanks = [];
    for (const tile of tiles) {
      const num = tile.querySelector('.tile-value .num');
      const text = num ? num.textContent.trim() : '';
      if (!text || text === '–') blanks.push(num ? num.dataset.metric : 'tile');
    }
    const hidden = Array.from(document.querySelectorAll('.tiles .tile'))
      .filter(function (tile) { return !visible(tile); })
      .map(function (tile) { const num = tile.querySelector('.tile-value .num'); return num ? num.dataset.metric : 'tile'; });
    return {
      tiles: tiles.length,
      blanks: blanks,
      hidden: hidden,
      rightGap: tiles.length ? Math.round(strip.right - tiles[tiles.length - 1].getBoundingClientRect().right) : null,
    };
  });
  check(stripFit.tiles > 0 && stripFit.blanks.length === 0, 'no shown tile is empty: ' + JSON.stringify(stripFit));
  check(stripFit.hidden.indexOf('heartRate') >= 0 && stripFit.hidden.indexOf('grade') >= 0 && stripFit.hidden.indexOf('remaining') >= 0,
    'tiles without a value are hidden: ' + JSON.stringify(stripFit));
  check(stripFit.rightGap !== null && Math.abs(stripFit.rightGap) <= 1,
    'the shown tiles fill the strip flush right: ' + JSON.stringify(stripFit));
  const soloFit = await page.evaluate(function () {
    const live = document.querySelector('#live-chart').getBoundingClientRect();
    const panel = document.querySelector('#route-panel').getBoundingClientRect();
    return { width: panel.width - live.width };
  });
  check(Math.abs(soloFit.width) < 30, 'the no-route live chart spans the route panel: ' + JSON.stringify(soloFit));
  await layoutAudit(page, 'desktop free without route');
  await rideFit(page, 'desktop free without route', { map: false });
  await page.click('#btn-finish');
  await openSummary(page);
  await page.click('#ride-summary-discard');
  await page.waitForTimeout(500);
  await page.click('#ride-summary-discard');
  await page.waitForFunction(function () { return document.body.dataset.ride === 'idle'; });

  console.log('== favourites after reloads');
  await page.setViewportSize({ width: 375, height: 812 });
  await page.reload({ waitUntil: 'networkidle' });
  await checkMobileOrder(page, 'mobile stacked order');
  await star('from').click();
  await page.waitForSelector('#from-fav [data-pick]', { timeout: 10000 });
  await htmxReady(page, '#from-fav');
  check((await page.locator('#from-fav').textContent()).indexOf('Home') >= 0, 'the favourite survives reloads');
  await layoutAudit(page, 'mobile favourites open');
  await page.click('#from-fav .icon-button');
  await page.waitForFunction(function () { return document.querySelectorAll('#from-fav [data-pick]').length === 0; }, null, { timeout: 10000 });
  check((await page.locator('#from-fav').textContent()).indexOf('No favourites yet.') >= 0, 'deleting empties the list');

  await page.evaluate(function () { document.getElementById('ble-log-toggle').click(); });
  check(await page.locator('#ble-log-toggle').getAttribute('aria-pressed') === 'false', 'debug logging turns off again');
  check(await page.evaluate(function () { return localStorage.getItem('niemandsland.bleDebug'); }) === '0', 'the off choice is stored');

  console.log('== history page');
  const historyPage = await context.newPage();
  historyPage.on('console', function (m) { if (m.type() === 'error' || m.type() === 'warning') consoleErrors.push(m.type() + ': ' + m.text()); });
  historyPage.on('pageerror', function (e) { consoleErrors.push('pageerror: ' + e.message); });
  await historyPage.setViewportSize({ width: 1280, height: 900 });
  await historyPage.goto(BASE + '/history', { waitUntil: 'networkidle' });
  check(await historyPage.locator('.history-totals').isVisible(), 'history page shows totals');
  check(await historyPage.locator('.history-svg').count() >= 3, 'history page renders server SVG charts');
  check(await historyPage.locator('#rides-list .ride-item').count() >= 5, 'history page lists the saved rides');
  const historyFilterName = await historyPage.locator('#rides-list .ride-item').first().getAttribute('data-name');
  await historyPage.fill('[data-ride-filter-name]', historyFilterName);
  filtered = await rideFilterState(historyPage);
  check(filtered.rows.some(function (row) { return !row.hidden && row.name === historyFilterName; }),
    'the history page filters saved rides by name: ' + JSON.stringify(filtered));
  await historyPage.fill('[data-ride-filter-name]', 'no history ride has this name');
  filtered = await rideFilterState(historyPage);
  check(filtered.empty && filtered.rows.every(function (row) { return row.hidden; }),
    'the history filter shows its own empty state');
  await clearRideFilter(historyPage);
  const lapRideId = fitHref.split('/')[2];
  const detailPage = await context.newPage();
  await detailPage.setViewportSize({ width: 1280, height: 900 });
  await detailPage.goto(BASE + '/rides/' + encodeURIComponent(lapRideId), { waitUntil: 'networkidle' });
  const traceLaps = await detailPage.$$eval('.ride-chart .ride-lap', function (els) {
    return els.map(function (el) {
      const title = el.querySelector('title');
      return title ? title.textContent : '';
    });
  });
  check(traceLaps.length === 2 && traceLaps[0] === 'Lap 1' && traceLaps[1] === 'Lap 2',
    'the saved trace page draws one rule per lap: ' + JSON.stringify(traceLaps));
  await detailPage.close();
  await historyPage.locator('#rides-list .ride-open').first().click();
  await historyPage.waitForSelector('#ride-result .ride-saved', { timeout: 10000 });
  check(true, 'a history ride opens the saved card');
  const firstRow = historyPage.locator('#rides-list .ride-item').first();
  const oldName = await firstRow.getAttribute('data-name');
  await firstRow.locator('[data-action="rename-row"]').click();
  await firstRow.locator('.rename-input').fill('History rename');
  await firstRow.locator('.rename-input').press('Enter');
  await historyPage.waitForFunction(function (name) {
    const row = document.querySelector('#rides-list .ride-item');
    return row && row.getAttribute('data-name') === 'History rename' && name !== 'History rename';
  }, oldName, { timeout: 10000 });
  check(true, 'inline rename works from the history page');

  await historyPage.fill('[data-ride-filter-name]', 'History');
  await historyPage.locator('#rides-list .ride-item:not([hidden]) [data-action="rename-row"]').click();
  await historyPage.locator('#rides-list .rename-input').fill('History renamed again');
  await historyPage.locator('#rides-list .rename-input').press('Enter');
  await historyPage.waitForFunction(function () {
    const row = document.querySelector('#rides-list .ride-item');
    const visible = Array.from(document.querySelectorAll('#rides-list .ride-item:not([hidden])'));
    return row && row.dataset.name === 'History renamed again' && !row.classList.contains('htmx-settling')
      && document.querySelector('[data-ride-filter-name]').value === 'History'
      && visible.some(function (item) { return item.dataset.name === 'History renamed again'; });
  }, null, { timeout: 10000 });
  filtered = await rideFilterState(historyPage);
  check(filtered.name === 'History' && filtered.rows.some(function (row) {
    return !row.hidden && row.name === 'History renamed again';
  }), 'a history rename swap preserves and reapplies the name filter: ' + JSON.stringify(filtered));
  await historyPage.setViewportSize({ width: 375, height: 812 });
  const phoneFilter = await historyPage.evaluate(function () {
    const name = document.querySelector('[data-ride-filter-name]');
    const month = document.querySelector('[data-ride-filter-month]');
    const a = name.getBoundingClientRect();
    const b = month.getBoundingClientRect();
    name.focus();
    return {
      labelled: name.getAttribute('aria-label') === 'Filter rides by name'
        && month.getAttribute('aria-label') === 'Filter rides by month',
      keyboard: document.activeElement === name,
      fits: a.left >= 0 && b.right <= window.innerWidth + 1 && a.width >= 44 && b.width >= 44,
      heights: a.height >= 44 && b.height >= 44,
    };
  });
  check(phoneFilter.labelled && phoneFilter.keyboard && phoneFilter.fits && phoneFilter.heights,
    'the ride filters are labelled, keyboard reachable and usable at phone width: ' + JSON.stringify(phoneFilter));
  await clearRideFilter(historyPage);
  await historyPage.setViewportSize({ width: 1280, height: 900 });

  // The settings dialog on this page traps focus and makes the page behind it inert.
  await historyPage.click('[data-action="open-settings"]');
  await historyPage.waitForSelector('#settings-modal.is-active #settings-form');
  check(await historyPage.evaluate(function () {
    const main = document.querySelector('#main');
    return !!(main && main.inert);
  }), 'the history page behind the settings dialog is inert');
  await historyPage.keyboard.press('Tab');
  check(await historyPage.evaluate(function () {
    const modal = document.querySelector('#settings-modal');
    return !!(document.activeElement && modal.contains(document.activeElement));
  }), 'Tab stays inside the history settings dialog');
  await historyPage.keyboard.press('Escape');
  check(await historyPage.locator('#settings-modal').isHidden(), 'Escape closes the settings dialog on the history page');
  check(await historyPage.evaluate(function () {
    const main = document.querySelector('#main');
    return !!(main && !main.inert);
  }), 'closing the dialog releases the inert page');

  const gpxRoute = await page.evaluate(function () { return localStorage.getItem('niemandsland.activeRoute'); });
  if (gpxRoute) {
    const gpx = await historyPage.request.get(BASE + '/routes/' + encodeURIComponent(gpxRoute) + '/gpx');
    const gpxBody = await gpx.text();
    check(gpx.status() === 200 && gpxBody.indexOf('<gpx') >= 0, 'route GPX downloads');
  }
  await historyPage.close();

  console.log('== verify page');
  const verifyPage = await context.newPage();
  verifyPage.on('console', function (m) { if (m.type() === 'error' || m.type() === 'warning') consoleErrors.push(m.type() + ': ' + m.text()); });
  verifyPage.on('pageerror', function (e) { consoleErrors.push('pageerror: ' + e.message); });
  await verifyPage.setViewportSize({ width: 1280, height: 900 });
  await verifyPage.goto(BASE + '/verify', { waitUntil: 'networkidle' });

  // Page structure: step list, action button, no ride engine.
  check(await verifyPage.locator('#verify-steps .verify-step-item').count() === 8, 'verify page lists 8 steps');
  check(await verifyPage.locator('#verify-action').isVisible(), 'verify page shows the action button');
  check(await verifyPage.locator('#verify-warning').isHidden(), 'no Web Bluetooth warning when supported');
  check(await verifyPage.evaluate(function () {
    return !document.querySelector('script[src*="ride.js"]') && !document.querySelector('script[src*="app.js"]');
  }), 'verify page does not load the ride engine');

  // Prepare step: click Start test to advance to connect.
  check((await verifyPage.locator('#verify-step-title').textContent()) === 'Before starting', 'verify starts on the prepare step');
  await verifyPage.click('#verify-action');
  await verifyPage.waitForFunction(function () {
    return document.querySelector('#verify-step-title').textContent === 'Connect and inspect features';
  }, null, { timeout: 5000 });
  check(true, 'prepare advances to connect');

  // Connect the mock trainer through the wizard's own button.
  await verifyPage.click('#verify-action');
  await verifyPage.waitForFunction(function () {
    const checks = document.querySelectorAll('#verify-checks .verify-check.is-ok');
    return checks.length >= 6;
  }, null, { timeout: 15000 });
  check(true, 'connect step: all 6 checks pass against the mock trainer');

  // All checks green starts a 5 s countdown, then auto-advances to spindown.
  await verifyPage.waitForFunction(function () {
    return document.querySelector('#verify-step-title').textContent === 'Spin down calibration';
  }, null, { timeout: 10000 });
  check(true, 'connect auto-advances to spindown after the countdown');

  // Skip through the remaining steps to reach the report. Skip is offered on
  // spindown, erg, grade, resistance and reconnect.
  const skipable = ['Spin down calibration', 'ERG mode', 'Route grade simulation', 'Free resistance', 'Reconnect and power cycle'];
  for (const title of skipable) {
    await verifyPage.waitForFunction(function (t) {
      return document.querySelector('#verify-step-title').textContent === t;
    }, title, { timeout: 5000 });
    const skipVisible = await verifyPage.locator('#verify-skip').isVisible();
    check(skipVisible, 'skip offered on: ' + title);
    await verifyPage.click('#verify-skip');
  }

  // After the last skip the report section appears.
  await verifyPage.waitForSelector('#verify-finish:not([hidden])', { timeout: 5000 });
  check(true, 'skipping all steps reaches the report');
  check(await verifyPage.locator('#verify-download').isVisible(), 'report download button is visible');
  const summary = await verifyPage.locator('#verify-finish-summary').textContent();
  check(/passed/.test(summary) && /skipped/.test(summary), 'report summary counts passed and skipped: ' + summary);
  await verifyPage.close();

  // A failed tile is a real problem now: only the tile handler answers 502,
  // and the checks above demand that every tile loads.
  const unexpected = consoleErrors.filter(function (e) {
    return !/favicon/.test(e);
  });
  check(unexpected.length === 0, 'no console errors or warnings: ' + JSON.stringify(unexpected.slice(0, 6)));
  await browser.close();
  // The app process keeps this script alive; stop it before reporting.
  await stopServer(server);

  if (failures.length) {
    console.log('\n' + failures.length + ' check(s) failed');
    process.exit(1);
  }
  console.log('\nall checks passed');
}

run().catch(function (err) { console.error(err); process.exit(1); });
