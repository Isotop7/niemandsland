// Run with: node --test web/static/js/
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const RouteMap = require('./map.js');

test('scale labels', () => {
  assert.equal(RouteMap.formatScale(100), '100 m');
  assert.equal(RouteMap.formatScale(500), '500 m');
  assert.equal(RouteMap.formatScale(1000), '1 km');
  assert.equal(RouteMap.formatScale(50000), '50 km');
  assert.equal(RouteMap.formatScale(RouteMap.ROUTE), 'Route');
});

test('imperial scale labels use feet and miles', () => {
  assert.equal(RouteMap.formatScale(100, 'imperial'), '328 ft');
  assert.equal(RouteMap.formatScale(500, 'imperial'), '1640 ft');
  assert.equal(RouteMap.formatScale(1000, 'imperial'), '3281 ft');
  assert.equal(RouteMap.formatScale(5000, 'imperial'), '3.1 mi');
  assert.equal(RouteMap.formatScale(50000, 'imperial'), '31.1 mi');
  assert.equal(RouteMap.formatScale(RouteMap.ROUTE, 'imperial'), 'Route');
});

test('zoom and scale are inverses', () => {
  for (const scale of RouteMap.SCALES) {
    for (const lat of [0, 49.4, -33.9]) {
      const zoom = RouteMap.zoomForScale(scale, lat, 320);
      assert.ok(Math.abs(RouteMap.scaleForZoom(zoom, lat, 320) - scale) < 1e-6, `${scale} m at ${lat}`);
    }
  }
});

test('zoom is fractional and clamped to the tile range', () => {
  const zoom = RouteMap.zoomForScale(500, 49.4, 320);
  assert.ok(zoom > 15 && zoom < 17 && zoom !== Math.round(zoom), 'got ' + zoom);
  assert.equal(RouteMap.zoomForScale(1, 49.4, 320), 19);
  assert.equal(RouteMap.zoomForScale(1e9, 49.4, 320), 0);
});

test('the same distance needs a lower zoom level closer to the poles', () => {
  // Mercator stretches the map by 1/cos(lat): at 60 degrees a level shows
  // half the ground, so the level below shows the same distance.
  const equator = RouteMap.zoomForScale(500, 0, 320);
  assert.ok(Math.abs(RouteMap.zoomForScale(500, 60, 320) - (equator - 1)) < 1e-9);
});

test('closest step below a view scale', () => {
  assert.equal(RouteMap.scaleBelow(3200), 2000);
  assert.equal(RouteMap.scaleBelow(500), 200);
  assert.equal(RouteMap.scaleBelow(100), 100);
  assert.equal(RouteMap.scaleBelow(50), 100);
});

test('zooming in walks down the steps', () => {
  assert.equal(RouteMap.nextScale(1000, 1, 3000), 500);
  assert.equal(RouteMap.nextScale(500, 1, 3000), 200);
  assert.equal(RouteMap.nextScale(200, 1, 3000), 100);
  // The closest step stays.
  assert.equal(RouteMap.nextScale(100, 1, 3000), 100);
});

test('zooming out walks up the steps and ends at the whole route', () => {
  assert.equal(RouteMap.nextScale(100, -1, 3000), 200);
  assert.equal(RouteMap.nextScale(50000, -1, 3000), RouteMap.ROUTE);
  assert.equal(RouteMap.nextScale(RouteMap.ROUTE, -1, 3000), RouteMap.ROUTE);
});

test('from the whole route, zooming in picks the step just below the view', () => {
  assert.equal(RouteMap.nextScale(RouteMap.ROUTE, 1, 3200), 2000);
  assert.equal(RouteMap.nextScale(RouteMap.ROUTE, 1, 60), 100);
});

test('nearest point on the path', () => {
  const path = [{ x: 0, y: 0 }, { x: 100, y: 0 }, { x: 100, y: 100 }];
  // On a vertex: either side of it is the same point on the line.
  let hit = RouteMap.nearestOnPath(100, 0, path);
  assert.equal(hit.i + hit.t, 1);
  // In the middle of a segment.
  hit = RouteMap.nearestOnPath(50, 5, path);
  assert.equal(hit.i, 0);
  assert.ok(Math.abs(hit.t - 0.5) < 1e-9);
  // Past the end: the closest point is the last vertex.
  hit = RouteMap.nearestOnPath(200, 140, path);
  assert.equal(hit.i, 1);
  assert.equal(hit.t, 1);
  // Before the start.
  hit = RouteMap.nearestOnPath(-20, -20, path);
  assert.equal(hit.i, 0);
  assert.equal(hit.t, 0);
  // A repeated point cannot be divided by zero.
  hit = RouteMap.nearestOnPath(5, 5, [{ x: 5, y: 5 }, { x: 5, y: 5 }]);
  assert.equal(hit.t, 0);
  assert.ok(Number.isFinite(hit.dist2));
});

test('bearing', () => {
  const a = { lat: 49.4, lon: 8.6 };
  const north = { lat: 49.5, lon: 8.6 };
  const east = { lat: 49.4, lon: 8.7 };
  assert.ok(Math.abs(RouteMap.bearing(a, north) - 0) < 0.01);
  // A point due east on the same latitude is a little north of 90 degrees
  // along a great circle: about 0.04 degrees at this latitude.
  assert.ok(Math.abs(RouteMap.bearing(a, east) - 90) < 0.1);
  assert.ok(Math.abs(RouteMap.bearing(north, a) - 180) < 0.01);
  assert.ok(Math.abs(RouteMap.bearing(east, a) - 270) < 0.1);
  // The same is true in the southern hemisphere, with the sign flipped.
  const s = { lat: -33.9, lon: 151.2 };
  assert.ok(Math.abs(RouteMap.bearing(s, { lat: -33.9, lon: 151.3 }) - 90) < 0.1);
  assert.ok(RouteMap.bearing(s, { lat: -33.9, lon: 151.3 }) > 90);
  assert.equal(RouteMap.bearing(a, a), 0);
});

test('rider tween is linear and bounded', () => {
  assert.equal(RouteMap.riderTween(100, 110, 0, 250), 100);
  assert.equal(RouteMap.riderTween(100, 110, 125, 250), 105);
  assert.equal(RouteMap.riderTween(100, 110, 250, 250), 110);
  assert.equal(RouteMap.riderTween(100, 110, 999, 250), 110);
  assert.equal(RouteMap.riderTween(100, 110, 10, 0), 110);
  assert.equal(RouteMap.riderTween(100, 110, -5, 250), 100);
});

test('rider steps animate but jumps snap', () => {
  assert.equal(RouteMap.riderSnap(false, 0, 0, Infinity, true), true);
  assert.equal(RouteMap.riderSnap(true, 0, 2, 250, true), false);
  assert.equal(RouteMap.riderSnap(true, 0, 2, 250, false), true);
  assert.equal(RouteMap.riderSnap(true, 10, 9, 250, true), true);
  assert.equal(RouteMap.riderSnap(true, 0, 40, 250, true), false);
  assert.equal(RouteMap.riderSnap(true, 0, 41, 250, true), true);
  assert.equal(RouteMap.riderSnap(true, 0, 2, 1001, true), true);
});

test('angle unwrap takes the short way round', () => {
  assert.equal(RouteMap.unwrapAngle(359, 1), 361);
  assert.equal(RouteMap.unwrapAngle(1, 359), -1);
  assert.equal(RouteMap.unwrapAngle(10, 190), 190);
  assert.equal(RouteMap.unwrapAngle(10, 190.5), -169.5);
  assert.ok(Math.abs(RouteMap.unwrapAngle(359, 1) - 359) <= 180);
});

test('tiles come from the app, one set', () => {
  assert.equal(RouteMap.TILE_URL, '/tiles/osm/{z}/{x}/{y}.png');
});

test('the hint follows the tile errors', () => {
  assert.equal(RouteMap.tileHintVisible(0), false);
  assert.equal(RouteMap.tileHintVisible(2), false);
  assert.equal(RouteMap.tileHintVisible(3), true);
  assert.equal(RouteMap.tileHintVisible(12), true);
});

test('the map credits OpenStreetMap with a link to its copyright page', () => {
  const html = RouteMap.attributionHTML();
  assert.ok(html.indexOf('href="https://www.openstreetmap.org/copyright"') >= 0);
  assert.ok(html.indexOf('target="_blank"') >= 0);
  assert.ok(html.indexOf('rel="noopener noreferrer"') >= 0);
  assert.ok(html.indexOf('© OpenStreetMap contributors') >= 0);
});
