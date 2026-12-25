// Capture PWA manifest screenshots from a running instance.
// Run inside `nix-shell` so Playwright uses the nixpkgs Chromium.
//
// Usage:
//   nix-shell
//   go build -o niemandsland ./cmd/niemandsland
//   NL_START=./niemandsland node scripts/capture-pwa-screenshots.js
'use strict';
const fs = require('fs');
const path = require('path');
const https = require('https');
const { spawn } = require('child_process');
const { chromium } = require('playwright');

const BASE = 'https://127.0.0.1:' + (process.env.NL_SHOT_PORT || '8556');
const OUT = path.join(__dirname, '..', 'web', 'static', 'screenshots');
const DATA = '.pwa-screenshot-data';

fs.mkdirSync(OUT, { recursive: true });

function startServer() {
  const bin = process.env.NL_START;
  if (!bin) return Promise.reject(new Error('NL_START not set'));
  fs.rmSync(DATA, { recursive: true, force: true });
  const child = spawn(bin, ['--addr', new URL(BASE).host, '--data', DATA], {
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  process.on('exit', function () { child.kill(); });
  const deadline = Date.now() + 20000;
  return new Promise(function (resolve, reject) {
    const retry = function () {
      if (child.exitCode !== null) reject(new Error('app exited with code ' + child.exitCode));
      else if (Date.now() > deadline) reject(new Error('app did not become ready'));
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

async function main() {
  const child = await startServer();
  const launchOpts = {};
  if (process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH) {
    launchOpts.executablePath = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH;
  }
  const browser = await chromium.launch(launchOpts);

  try {
    // Desktop: 1280x720 (wide form factor for the manifest).
    const desktopCtx = await browser.newContext({
      viewport: { width: 1280, height: 720 },
      ignoreHTTPSErrors: true,
    });
    const desktop = await desktopCtx.newPage();
    // networkidle never fires: the app polls on a 250ms timer and loads map
    // tiles. Wait for the app shell to render instead.
    await desktop.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    await desktop.waitForSelector('#route-form', { timeout: 10000 });
    await desktop.screenshot({ path: path.join(OUT, 'desktop.png') });
    console.log('captured desktop.png (1280x720)');
    await desktopCtx.close();

    // Mobile: 540x720 (narrow form factor for the manifest).
    const mobileCtx = await browser.newContext({
      viewport: { width: 540, height: 720 },
      ignoreHTTPSErrors: true,
    });
    const mobile = await mobileCtx.newPage();
    await mobile.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    await mobile.waitForSelector('#route-form', { timeout: 10000 });
    await mobile.screenshot({ path: path.join(OUT, 'mobile.png') });
    console.log('captured mobile.png (540x720)');
    await mobileCtx.close();
  } finally {
    await browser.close();
    await stopServer(child);
    fs.rmSync(DATA, { recursive: true, force: true });
  }

  console.log('done — replace the placeholder screenshots with these real captures');
}

main().catch(function (err) {
  console.error(err);
  process.exit(1);
});
