// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const SIM = require('./sim.js');

// A 2 km route in 100 m steps: flat, 100 m climb, flat, 100 m descent.
function route() {
  const ele = [100, 100, 150, 200, 200, 200, 150, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100];
  const n = ele.length;
  return {
    id: 'r1',
    name: 'Test',
    length: 2000,
    step: 100,
    ascent: 100,
    descent: 100,
    lat: ele.map((_, i) => 49 + i * 0.001),
    lon: ele.map((_, i) => 8 + i * 0.001),
    ele: ele,
    grade: ele.map((_, i) => (i < n - 1 ? (ele[i + 1] - ele[i]) : 0)),
  };
}

test('virtual speed on the flat', () => {
  // 200 W, 85 kg, crr 0.004, cw 0.374: about 32.6 km/h.
  const v = SIM.virtualSpeed(200, 0, 85, 0.004, 0.374);
  assert.ok(v > 8.9 && v < 9.2, 'got ' + v);
  // Power at that speed must reproduce the input.
  const back = v * (85 * 9.81 * 0.004) + 0.5 * 1.225 * 0.374 * v * v * v;
  assert.ok(Math.abs(back - 200) < 0.01, 'got ' + back);
});

test('virtual speed is lower uphill and higher downhill', () => {
  const flat = SIM.virtualSpeed(200, 0, 85, 0.004, 0.374);
  const up = SIM.virtualSpeed(200, 5, 85, 0.004, 0.374);
  const down = SIM.virtualSpeed(200, -5, 85, 0.004, 0.374);
  assert.ok(up < flat && flat < down, `${up} < ${flat} < ${down}`);
  // A steep descent still has exactly one positive root: about 75 km/h.
  const steep = SIM.virtualSpeed(100, -12, 85, 0.004, 0.374);
  assert.ok(steep > 15 && steep < 30, 'got ' + steep);
});

test('virtual speed edge cases', () => {
  assert.equal(SIM.virtualSpeed(0, 0, 85, 0.004, 0.374), 0);
  assert.equal(SIM.virtualSpeed(-50, 0, 85, 0.004, 0.374), 0);
  assert.equal(SIM.virtualSpeed(NaN, 0, 85, 0.004, 0.374), 0);
});

test('reference speed is the virtual speed inside the clamp', () => {
  assert.equal(SIM.referenceSpeed(200, 0, 85, 0.004, 0.374), SIM.virtualSpeed(200, 0, 85, 0.004, 0.374));
  assert.equal(SIM.referenceSpeed(200, 5, 85, 0.004, 0.374), SIM.virtualSpeed(200, 5, 85, 0.004, 0.374));
});

test('reference speed caps descents and keeps a minimum speed', () => {
  assert.equal(SIM.referenceSpeed(300, -30, 85, 0.004, 0.374), 60 / 3.6);
  assert.equal(SIM.referenceSpeed(30, 30, 85, 0.004, 0.374), 1);
  assert.equal(SIM.referenceSpeed(0, 0, 85, 0.004, 0.374), 1);
});

// A gently rolling route: elevation from a sine, grade as the central
// difference the server derives, so both the estimate and the playback see
// the same slope.
function winding(lengthM) {
  const step = 100;
  const n = Math.round(lengthM / step) + 1;
  const ele = Array.from({ length: n }, (_, i) => 100 + i * 0.5 + 40 * Math.sin(i / 7));
  const grade = ele.map((_, i) => {
    const lo = Math.max(0, i - 1);
    const hi = Math.min(n - 1, i + 1);
    return (ele[hi] - ele[lo]) / ((hi - lo) * step) * 100;
  });
  return {
    length: lengthM,
    step: step,
    lat: Array.from({ length: n }, (_, i) => 49 + i * 0.001),
    lon: Array.from({ length: n }, () => 8),
    ele: ele,
    grade: grade,
  };
}

test('a reference playback lasts about as long as the estimate', () => {
  const r = winding(4000);
  const powerW = 150;
  const massKg = 85;
  const crr = 0.004;
  const cw = 0.374;
  const expected = SIM.estimateTime(r, powerW, massKg, crr, cw);
  let dist = 0;
  let seconds = 0;
  const dt = 0.25;
  while (dist < r.length && seconds < 10000) {
    const grade = SIM.at(r, dist).grade;
    dist += SIM.referenceSpeed(powerW, grade, massKg, crr, cw) * dt;
    seconds += dt;
  }
  assert.ok(Math.abs(seconds - expected) / expected < 0.03, `played ${seconds}s, estimated ${expected}s`);
});

test('position along the route', () => {
  const r = route();
  assert.deepEqual(SIM.at(r, 0), { lat: 49, lon: 8, ele: 100, grade: 0 });
  const mid = SIM.at(r, 150);
  assert.ok(Math.abs(mid.ele - 125) < 1e-9, 'ele ' + mid.ele);
  assert.ok(Math.abs(mid.grade - 50) < 1e-9, 'grade ' + mid.grade);
  assert.ok(Math.abs(mid.lat - 49.0015) < 1e-12);
  // Past the end clamps to the finish.
  const end = SIM.at(r, 99999);
  assert.equal(end.ele, 100);
  assert.equal(end.lat, r.lat[r.lat.length - 1]);
  // The last segment is shorter than a full step when length is not a multiple.
  const odd = Object.assign({}, r, { length: 1950 });
  const last = SIM.at(odd, 1925);
  assert.ok(Math.abs(last.ele - 100) < 1e-9);
});

test('climb left', () => {
  const r = route();
  assert.ok(Math.abs(SIM.climbLeft(r, 0) - 100) < 1e-9);
  assert.ok(Math.abs(SIM.climbLeft(r, 150) - 75) < 1e-9);
  assert.equal(SIM.climbLeft(r, 300), 0);
  assert.equal(SIM.climbLeft(r, 5000), 0);
  // The cache is per route object.
  const other = Object.assign({}, r, { ele: r.ele.map(() => 50) });
  assert.equal(SIM.climbLeft(other, 0), 0);
});

test('grade limits', () => {
  assert.deepEqual(SIM.gradeLimits(10, null), { lo: -10, hi: 10 });
  assert.deepEqual(SIM.gradeLimits(10, { min: -10, max: 6 }), { lo: -10, hi: 6 });
  assert.deepEqual(SIM.gradeLimits(4, { min: -10, max: 6 }), { lo: -4, hi: 4 });
  assert.deepEqual(SIM.gradeLimits(10, { min: 0, max: 0 }), { lo: 0, hi: 0 });
  // A range that does not overlap the limit collapses to the trainer's minimum.
  assert.deepEqual(SIM.gradeLimits(2, { min: 5, max: 6 }), { lo: 5, hi: 5 });
});

test('resistance for grade', () => {
  const limits = { lo: -10, hi: 10 };
  assert.equal(SIM.resistanceForGrade(-10, limits, 0, 10), 0);
  assert.equal(SIM.resistanceForGrade(0, limits, 0, 10), 5);
  assert.equal(SIM.resistanceForGrade(10, limits, 0, 10), 10);
  assert.equal(SIM.resistanceForGrade(99, limits, 0, 10), 10);
  assert.equal(SIM.resistanceForGrade(0, { lo: 0, hi: 0 }, 2, 8), 5);
});

test('running statistics', () => {
  const stats = SIM.newStats();
  assert.deepEqual(SIM.stat(stats.power), { avg: null, max: null });
  SIM.addSample(stats, { power: 200, hr: 140, cadence: 90, speed: 8 });
  SIM.addSample(stats, { power: 300, hr: 160, speed: 9 });
  SIM.addSample(stats, { power: null, hr: undefined, cadence: NaN, speed: null });
  assert.deepEqual(SIM.stat(stats.power), { avg: 250, max: 300 });
  assert.deepEqual(SIM.stat(stats.hr), { avg: 150, max: 160 });
  assert.deepEqual(SIM.stat(stats.cadence), { avg: 90, max: 90 });
  assert.deepEqual(SIM.stat(stats.speed), { avg: 8.5, max: 9 });
});

test('climb sums the elevation between adjacent samples', () => {
  const samples = [
    { ts: 1000, ele: 100 },
    { ts: 2000, ele: 105 },
    { ts: 3000, ele: 103 },
    { ts: 4000, ele: 110 },
    // A gap over ten seconds is a pause, not a climb.
    { ts: 20000, ele: 200 },
    // A sample without an elevation breaks the chain it starts.
    { ts: 21000 },
    { ts: 22000, ele: 50 },
  ];
  assert.deepEqual(SIM.climb(samples), { ascent: 12, descent: 2, hasElevation: true });
  assert.deepEqual(SIM.climb([]), { ascent: 0, descent: 0, hasElevation: false });
  assert.deepEqual(SIM.climb([{ ts: 1 }, { ts: 2 }]), { ascent: 0, descent: 0, hasElevation: false });
});

test('duration format', () => {
  assert.equal(SIM.formatDuration(0), '0:00');
  assert.equal(SIM.formatDuration(59000), '0:59');
  assert.equal(SIM.formatDuration(60000), '1:00');
  assert.equal(SIM.formatDuration(3599000), '59:59');
  assert.equal(SIM.formatDuration(3600000), '1:00:00');
  assert.equal(SIM.formatDuration(3723000), '1:02:03');
  assert.equal(SIM.formatDuration(null), '–');
  assert.equal(SIM.formatDuration(-1), '–');
  assert.equal(SIM.formatDuration(NaN), '–');
});

// A route of the given length in 100 m steps with a constant grade.
function steady(lengthM, gradePct) {
  const n = Math.round(lengthM / 100) + 1;
  return {
    length: lengthM,
    step: 100,
    lat: Array.from({ length: n }, (_, i) => 49 + i * 0.001),
    lon: Array.from({ length: n }, () => 8),
    ele: Array.from({ length: n }, (_, i) => 100 + i * gradePct),
    grade: Array.from({ length: n }, () => gradePct),
  };
}

test('time estimate on the flat equals distance over speed', () => {
  const v = SIM.virtualSpeed(200, 0, 85, 0.004, 0.374);
  const seconds = SIM.estimateTime(steady(5000, 0), 200, 85, 0.004, 0.374);
  assert.ok(Math.abs(seconds - 5000 / v) < 0.01, 'got ' + seconds);
});

test('time estimate is longer uphill and shorter downhill', () => {
  const flat = SIM.estimateTime(steady(5000, 0), 200, 85, 0.004, 0.374);
  const up = SIM.estimateTime(steady(5000, 4), 200, 85, 0.004, 0.374);
  const down = SIM.estimateTime(steady(5000, -4), 200, 85, 0.004, 0.374);
  assert.ok(up > flat && flat > down, `${up} > ${flat} > ${down}`);
});

test('time estimate falls with more power', () => {
  const slow = SIM.estimateTime(steady(5000, 2), 120, 85, 0.004, 0.374);
  const fast = SIM.estimateTime(steady(5000, 2), 260, 85, 0.004, 0.374);
  assert.ok(fast < slow, `${fast} < ${slow}`);
});

test('time estimate caps descents and keeps a minimum speed', () => {
  // 30 % down at 300 W would be far above 60 km/h.
  const seconds = SIM.estimateTime(steady(3000, -30), 300, 85, 0.004, 0.374);
  assert.ok(Math.abs(seconds - 3000 / (60 / 3.6)) < 0.01, 'got ' + seconds);
  // 30 % up at 30 W is slower than a walk.
  const push = SIM.estimateTime(steady(1000, 30), 30, 85, 0.004, 0.374);
  assert.equal(push, 1000);
});

test('time estimate uses the last, possibly shorter, step', () => {
  const r = steady(2000, 0);
  r.length = 1950;
  const v = SIM.virtualSpeed(200, 0, 85, 0.004, 0.374);
  assert.ok(Math.abs(SIM.estimateTime(r, 200, 85, 0.004, 0.374) - 1950 / v) < 0.01);
});

test('time estimate of an empty route', () => {
  assert.equal(SIM.estimateTime({ ele: [], length: 0, step: 20, grade: [] }, 200, 85, 0.004, 0.374), null);
  assert.equal(SIM.estimateTime(steady(2000, 0), 0, 85, 0.004, 0.374) > 0, true);
});

test('a grade trim without watts or speed leaves the grade alone', () => {
  assert.equal(SIM.trimmedGrade(8, 0, 2.5, 85, 0.004), 8);
  assert.equal(SIM.trimmedGrade(8, NaN, 2.5, 85, 0.004), 8);
  assert.equal(SIM.trimmedGrade(8, -10, 0, 85, 0.004), 8);
  assert.equal(SIM.trimmedGrade(8, -10, NaN, 85, 0.004), 8);
  assert.equal(SIM.trimmedGrade(-3, undefined, null, 85, 0.004), -3);
});

test('a trim of T watts changes the road term by T / (v m g)', () => {
  const mass = 85;
  const crr = 0.004;
  const g = 9.81;
  for (const grade of [-5, 0, 4, 8]) {
    for (const trim of [-100, -30, 10, 60]) {
      for (const v of [1.2, 2.5, 6, 10]) {
        const eff = SIM.trimmedGrade(grade, trim, v, mass, crr);
        const theta = Math.atan(grade / 100);
        const phi = Math.atan(eff / 100);
        const delta = Math.sin(phi) + crr * Math.cos(phi) - (Math.sin(theta) + crr * Math.cos(theta));
        assert.ok(Math.abs(delta - trim / (v * mass * g)) < 1e-9, `grade ${grade} trim ${trim} v ${v}: ${delta}`);
      }
    }
  }
});

test('the trimmed grade reproduces the same speed at T fewer watts', () => {
  for (const grade of [-4, 0, 6, 10]) {
    for (const trim of [-200, -50, -10, 20]) {
      for (const power of [120, 200, 300]) {
        if (power + trim <= 0) continue;
        const v = SIM.virtualSpeed(power, grade, 85, 0.004, 0.374);
        const eff = SIM.trimmedGrade(grade, trim, v, 85, 0.004);
        const back = SIM.virtualSpeed(power + trim, eff, 85, 0.004, 0.374);
        assert.ok(Math.abs(back - v) < 1e-4, `grade ${grade} trim ${trim} power ${power}: ${back} vs ${v}`);
      }
    }
  }
});

test('a trim at a fixed speed matches the measured relief', () => {
  // 85 kg, crr 0.004, cw 0.374. Measured with the power model.
  const cases = [
    [2.5, 8, -10, 7.516],
    [2.5, 8, -30, 6.549],
    [8, 0, -10, -0.150],
    [8, 0, -30, -0.450],
  ];
  for (const c of cases) {
    const eff = SIM.trimmedGrade(c[1], c[2], c[0], 85, 0.004);
    assert.ok(Math.abs(eff - c[3]) < 0.01, `${c.join(', ')}: got ${eff}`);
  }
});

test('a trim below a walking pace uses the floor, not division by zero', () => {
  const floor = SIM.trimmedGrade(8, -10, 1, 85, 0.004);
  assert.ok(Math.abs(floor - 6.791) < 0.01, 'got ' + floor);
  assert.equal(SIM.trimmedGrade(8, -10, 0.4, 85, 0.004), floor);
  // A negative speed is a reading error, not a crawl: the grade stays.
  assert.equal(SIM.trimmedGrade(8, -10, -3, 85, 0.004), 8);
});

test('a trim is monotone in watts and stays finite', () => {
  const easy = SIM.trimmedGrade(5, -50, 3, 85, 0.004);
  const none = SIM.trimmedGrade(5, 0, 3, 85, 0.004);
  const hard = SIM.trimmedGrade(5, 50, 3, 85, 0.004);
  assert.ok(easy < none && none < hard, `${easy} < ${none} < ${hard}`);
  for (const trim of [-1e6, 1e6]) {
    const eff = SIM.trimmedGrade(5, trim, 3, 85, 0.004);
    assert.ok(Number.isFinite(eff), 'got ' + eff);
  }
});

test('power zones use the fixed Coggan boundaries', () => {
  const ftp = 250;
  assert.equal(SIM.powerZone(0, ftp).zone, 1);
  assert.equal(SIM.powerZone(137.4, ftp).zone, 1);
  assert.equal(SIM.powerZone(137.5, ftp).zone, 2);
  assert.equal(SIM.powerZone(187.5, ftp).zone, 3);
  assert.equal(SIM.powerZone(225, ftp).zone, 4);
  assert.equal(SIM.powerZone(262.5, ftp).zone, 5);
  assert.equal(SIM.powerZone(300, ftp).zone, 6);
  assert.equal(SIM.powerZone(375, ftp).zone, 7);
  assert.equal(SIM.powerZone(375, ftp).name, 'Neuromuscular');
  assert.equal(SIM.powerZone(100, 0), null);
  assert.equal(SIM.powerZone(null, ftp), null);
  assert.equal(SIM.powerZone(-10, ftp), null);
});

test('tile visibility follows the primary metric', () => {
  // A free ride without a strap and without a route: grade and to-go have
  // no value, while distance and time carry a zero and stay.
  const free = SIM.tileVisibility({
    power: '0',
    heartRate: null,
    cadence: '0',
    speed: '0.0',
    grade: null,
    distance: '0.00',
    remaining: null,
    time: '0:00',
  });
  assert.equal(free.power, true);
  assert.equal(free.heartRate, false);
  assert.equal(free.cadence, true);
  assert.equal(free.speed, true);
  assert.equal(free.grade, false);
  assert.equal(free.distance, true);
  assert.equal(free.remaining, false);
  assert.equal(free.time, true);
  // A value that comes in brings its tile back; an empty string hides it.
  const tileNames = Object.keys(free);
  const riding = SIM.tileVisibility({
    heartRate: '142',
    grade: '+3.2',
    distance: '0.02',
    remaining: '12.0',
    time: '0:01',
  }, tileNames);
  assert.equal(riding.heartRate, true);
  assert.equal(riding.grade, true);
  assert.equal(riding.remaining, true);
  assert.equal(riding.time, true);
  assert.equal(riding.power, false);
  assert.equal(riding.cadence, false);
  assert.equal(riding.speed, false);
  assert.equal(SIM.tileVisibility({ time: '' }).time, false);
  assert.equal(SIM.tileVisibility(null).distance, undefined);
  assert.equal(SIM.tileVisibility(null, ['distance']).distance, false);
});
