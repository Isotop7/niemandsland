// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const Units = require('./units.js');

test('unknown modes fall back to metric', () => {
  assert.equal(Units.mode('furlongs'), 'metric');
  assert.equal(Units.mode(''), 'metric');
  assert.equal(Units.mode(undefined), 'metric');
  assert.equal(Units.mode('imperial'), 'imperial');
});

test('distance converts metres to kilometres or miles', () => {
  assert.equal(Units.distance(1000, 'metric'), 1);
  assert.ok(Math.abs(Units.distance(Units.METRES_PER_MILE, 'imperial') - 1) < 1e-12);
  assert.ok(Math.abs(Units.distance(5000, 'imperial') - 3.1068559611866697) < 1e-9);
  assert.equal(Units.distanceUnit('metric'), 'km');
  assert.equal(Units.distanceUnit('imperial'), 'mi');
});

test('elevation converts metres to metres or feet', () => {
  assert.equal(Units.elevation(40, 'metric'), 40);
  assert.ok(Math.abs(Units.elevation(Units.METRES_PER_FOOT, 'imperial') - 1) < 1e-12);
  assert.ok(Math.abs(Units.elevation(40, 'imperial') - 131.2335958) < 1e-6);
  assert.equal(Units.elevationUnit('metric'), 'm');
  assert.equal(Units.elevationUnit('imperial'), 'ft');
});

test('speed converts metres per second and km/h', () => {
  assert.equal(Units.speed(1, 'metric'), 3.6);
  assert.ok(Math.abs(Units.speed(10, 'imperial') - 22.369362920544) < 1e-9);
  assert.equal(Units.speedFromKmh(36, 'metric'), 36);
  assert.ok(Math.abs(Units.speedFromKmh(36, 'imperial') - 22.369362920544) < 1e-9);
  assert.equal(Units.speedUnit('metric'), 'km/h');
  assert.equal(Units.speedUnit('imperial'), 'mph');
  assert.equal(Units.unitText('speed', 'imperial'), 'mph');
  assert.equal(Units.unitText('distance', 'imperial'), 'mi');
  assert.equal(Units.unitText('elevation', 'metric'), 'm');
  assert.equal(Units.unitText('power', 'imperial'), '');
});
