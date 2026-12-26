// Capture the README screenshots from a clean data directory with a seeded
// route and the simulated Bluetooth devices. Run through `task screenshots`.
'use strict';
const fs = require('fs');
const path = require('path');
const https = require('https');
const { spawn } = require('child_process');
const { chromium } = require('playwright');
const mockBluetooth = require('./mock-bluetooth.js');

const BASE = process.env.NL_BASE || 'https://127.0.0.1:8445';
const SHOTS = process.env.NL_SHOTS || 'docs/screenshots';
const DATA = process.env.NL_SHOTS_DATA || '.shots-data';
const FIXTURE = path.join(__dirname, 'fixtures', 'readme-route.json');

const VIEWPORTS = [
  { name: 'desktop', width: 1440, height: 900 },
  { name: 'mobile', width: 375, height: 812 },
];
const THEMES = ['dark', 'light'];

function startServer() {
  const bin = process.env.NL_START;
  if (!bin) throw new Error('set NL_START to the built binary, or use task screenshots');
  fs.rmSync(DATA, { recursive: true, force: true });
  const routes = path.join(DATA, 'routes');
  fs.mkdirSync(routes, { recursive: true });
  const route = JSON.parse(fs.readFileSync(FIXTURE, 'utf8'));
  fs.copyFileSync(FIXTURE, path.join(routes, route.id + '.json'));
  const summary = path.join(__dirname, 'fixtures', 'readme-route.summary.json');
  if (fs.existsSync(summary)) fs.copyFileSync(summary, path.join(routes, route.id + '.summary.json'));
  const child = spawn(bin, ['--addr', new URL(BASE).host, '--data', DATA], { stdio: ['ignore', 'inherit', 'inherit'] });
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
        if (res.statusCode === 200) resolve({ child: child, routeId: route.id });
        else retry();
      }).on('error', retry);
    };
    attempt();
  });
}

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

async function waitForMap(page) {
  await page.waitForFunction(function () {
    const tiles = Array.prototype.slice.call(document.querySelectorAll('#route-map .leaflet-tile'));
    return tiles.length > 0 && tiles.every(function (tile) {
      return tile.complete && tile.naturalWidth > 0;
    });
  }, null, { timeout: 30000 });
}

async function waitForToasts(page) {
  await page.waitForFunction(function () {
    return document.querySelectorAll('#toasts .toast').length === 0;
  }, null, { timeout: 15000 });
}

async function frameRoute(page, viewport) {
  if (viewport.width >= 1024) return;
  await page.evaluate(function () {
    document.querySelectorAll('[data-sheet][open]').forEach(function (el) { el.open = false; });
    document.getElementById('route-panel').scrollIntoView({ block: 'start' });
  });
  await page.waitForTimeout(400);
  await page.evaluate(function () { if (window.RouteMap) window.RouteMap.refresh(); });
  await waitForMap(page);
}

async function capture(routeId, viewport, theme) {
  const browser = await chromium.launch();
  const context = await browser.newContext({
    viewport: { width: viewport.width, height: viewport.height },
    deviceScaleFactor: 1,
    ignoreHTTPSErrors: true,
  });
  await context.addCookies([{ name: 'nl_theme', value: theme, url: BASE }]);
  await context.addInitScript(mockBluetooth);
  await context.addInitScript(function (id) {
    try {
      if (location.protocol === 'https:') localStorage.setItem('niemandsland.activeRoute', id);
    } catch (err) {
      // Storage unavailable.
    }
  }, routeId);
  const page = await context.newPage();
  page.on('dialog', function (dialog) { dialog.accept(); });

  await page.goto(BASE, { waitUntil: 'networkidle' });
  await page.waitForSelector('#route-result .route-card', { timeout: 15000 });
  await waitForMap(page);
  await waitForToasts(page);
  await frameRoute(page, viewport);
  await page.screenshot({ path: path.join(SHOTS, viewport.name + '-planning-' + theme + '.png') });

  await page.click('#devices-toggle');
  await page.click('#dev-trainer button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-trainer').dataset.state === 'on'; }, null, { timeout: 10000 });
  await page.click('#dev-hr button[data-action="connect"]');
  await page.waitForFunction(function () { return document.querySelector('#dev-hr').dataset.state === 'on'; }, null, { timeout: 10000 });
  await page.click('#devices-toggle');
  await page.click('#btn-start');
  await page.waitForFunction(function () {
    return document.body.dataset.ride === 'running' &&
      parseFloat(document.querySelector('[data-metric="distance"]').textContent) > 0.1;
  }, null, { timeout: 30000 });
  await page.waitForTimeout(1500);
  await waitForToasts(page);
  await frameRoute(page, viewport);
  await page.screenshot({ path: path.join(SHOTS, viewport.name + '-riding-' + theme + '.png') });
  await context.close();
  await browser.close();
}

async function composeHero() {
  const browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 });
  const dark = fs.readFileSync(path.join(SHOTS, 'desktop-riding-dark.png')).toString('base64');
  const light = fs.readFileSync(path.join(SHOTS, 'desktop-riding-light.png')).toString('base64');
  await page.setContent('<!doctype html><html><body style="margin:0;background:#0b0d10">' +
    '<div style="position:relative;width:1440px;height:900px;overflow:hidden">' +
    '<img src="data:image/png;base64,' + dark + '" style="position:absolute;inset:0;width:1440px;height:900px">' +
    '<img src="data:image/png;base64,' + light + '" style="position:absolute;inset:0;width:1440px;height:900px;' +
    '-webkit-mask-image:linear-gradient(115deg,transparent 45%,#000 55%);' +
    'mask-image:linear-gradient(115deg,transparent 45%,#000 55%)">' +
    '</div></body></html>');
  await page.waitForFunction(function () {
    return Array.prototype.slice.call(document.images).every(function (img) { return img.complete && img.naturalWidth > 0; });
  });
  await page.screenshot({ path: path.join(SHOTS, 'hero.png') });
  await browser.close();
}

async function main() {
  fs.mkdirSync(SHOTS, { recursive: true });
  const server = await startServer();
  try {
    for (const viewport of VIEWPORTS) {
      for (const theme of THEMES) {
        process.stdout.write('capturing ' + viewport.name + ' ' + theme + '...\n');
        await capture(server.routeId, viewport, theme);
      }
    }
    await composeHero();
  } finally {
    await stopServer(server.child);
    fs.rmSync(DATA, { recursive: true, force: true });
  }
}

main().catch(function (err) {
  console.error(err);
  process.exitCode = 1;
});
