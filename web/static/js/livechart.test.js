// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const LC = require('./livechart.js');

function sample(ts, extra) {
  return Object.assign({ ts: ts, dist: 0 }, extra);
}

test('timeline compresses pause gaps to one sample step', () => {
  const ts = 1700000000000;
  const times = LC.timeline([
    sample(ts),
    sample(ts + 1000),
    sample(ts + 2000),
    sample(ts + 62000),
    sample(ts + 63000),
  ]);
  assert.deepEqual(times, [0, 1, 2, 3, 4]);
});

test('build omits absent metrics and breaks the line on a missing reading', () => {
  const m = LC.build([
    sample(1700000000000, { power: 200, hr: 140, speed: 10 }),
    sample(1700000001000, { hr: 142, speed: 10 }),
    sample(1700000002000, { power: 220, hr: 145, speed: 10 }),
  ], 600, 300);
  assert.deepEqual(m.lanes.map(function (l) { return l.key; }), ['power', 'hr', 'speed']);
  const power = m.lanes[0];
  assert.equal((power.path.match(/M/g) || []).length, 2, 'the gap starts a new path section');
  assert.ok(Math.abs(power.lastValue - 220) < 1e-9);
  // Samples carry speed in m/s; the lane shows km/h.
  assert.ok(Math.abs(m.values.speed[0] - 36) < 1e-9);
});

test('the speed lane shows mph in imperial and keeps the stored m/s', () => {
  const samples = [
    sample(1700000000000, { power: 200, speed: 10 }),
    sample(1700000001000, { power: 210, speed: 10 }),
  ];
  const m = LC.build(samples, 600, 300, 'imperial');
  const speed = m.lanes.find(function (l) { return l.key === 'speed'; });
  assert.ok(speed);
  assert.equal(speed.unit, 'mph');
  assert.ok(Math.abs(m.values.speed[0] - 22.369362920544) < 1e-9);
  // The metric default still converts to km/h.
  const metric = LC.build(samples, 600, 300);
  const kmh = metric.lanes.find(function (l) { return l.key === 'speed'; });
  assert.equal(kmh.unit, 'km/h');
  assert.ok(Math.abs(metric.values.speed[0] - 36) < 1e-9);
});

test('grade is only drawn when samples carry it and its scale includes zero', () => {
  const without = LC.build([sample(1000, { power: 180 })], 600, 300);
  assert.deepEqual(without.lanes.map(function (l) { return l.key; }), ['power']);

  const withGrade = LC.build([
    sample(1000, { grade: -3 }),
    sample(2000, { grade: 5 }),
  ], 600, 300);
  const grade = withGrade.lanes.find(function (l) { return l.key === 'grade'; });
  assert.ok(grade);
  assert.ok(grade.lo <= -3 && grade.hi >= 5);
  assert.ok(grade.lo <= 0 && grade.hi >= 0);
});

test('yDomain uses nice bounds and does not jump for a small new peak', () => {
  const power = LC.SERIES[0];
  const a = LC.yDomain(power, [180, 220]);
  const b = LC.yDomain(power, [180, 220, 221]);
  assert.ok(a.lo <= 180 && a.hi >= 220);
  assert.equal(a.lo, b.lo);
  assert.equal(a.hi, b.hi);

  const grade = LC.SERIES[4];
  const g = LC.yDomain(grade, [2, 8]);
  assert.ok(g.lo <= 0 && g.hi >= 8);
});

test('decimation keeps the spike and the endpoints within a pixel budget', () => {
  const points = [];
  for (let i = 0; i < 1000; i++) {
    points.push({ t: i, v: i === 500 ? 500 : 100 });
  }
  const out = LC.decimate(points, 42, 942, 999);
  assert.ok(out.length <= 4 * 900);
  assert.equal(out[0].t, 0);
  assert.equal(out[out.length - 1].t, 999);
  assert.ok(out.some(function (p) { return p.v === 500; }), 'the spike survives');
});

test('the live axis scrolls continuously instead of jumping at round durations', () => {
  assert.equal(LC.chartXMax(0), 10);
  assert.equal(LC.chartXMax(8), 10);
  assert.ok(Math.abs(LC.chartXMax(8.1) - 10.1) < 1e-9);
  assert.ok(Math.abs(LC.chartXMax(9.9) - 11.9) < 1e-9);
  assert.deepEqual(LC.timeTicks(10), [0, 5, 10]);
  assert.deepEqual(LC.timeTicks(12), [0, 5, 10]);
  assert.deepEqual(LC.timeTicks(35), [0, 15, 30]);
});

test('build handles empty and single-sample rides with finite geometry', () => {
  const empty = LC.build([], 600, 300);
  assert.ok(empty.empty);
  assert.equal(empty.lanes.length, 0);

  const one = LC.build([sample(1700000000000, { power: 200, hr: 140, cadence: 85, speed: 8, grade: 4 })], 600, 300);
  assert.equal(one.lanes.length, 5);
  assert.ok(one.xMax >= 1);
  for (const lane of one.lanes) {
    assert.ok(lane.path.startsWith('M'));
    assert.ok(lane.plotTop < lane.plotBottom);
  }
  // Lanes stack without overlapping and stay inside the box.
  for (let i = 1; i < one.lanes.length; i++) {
    assert.ok(one.lanes[i].plotTop > one.lanes[i - 1].plotBottom);
  }
  assert.ok(one.lanes[one.lanes.length - 1].plotBottom < one.height);
});
