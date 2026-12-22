/*
 * Map view of the route: a slippy map with the rider's position, a zoom
 * that is set in metres and kept between updates and reloads, and a hover
 * circle bound to the route line.
 * The maths at the top has no DOM, so the file also runs under Node for tests.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.RouteMap = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  // Zoom steps: the distance shown across the shorter side of the map, in
  // metres, and the whole route.
  const SCALES = [100, 200, 500, 1000, 2000, 5000, 10000, 20000, 50000];
  const ROUTE = 'route';
  const STORAGE_KEY = 'niemandsland.mapScale';
  const MAX_ZOOM = 19;
  const TILE_SIZE = 256;
  const EARTH_CIRCUMFERENCE = 40075016.686;
  // The map is only panned once the rider is this far from the centre.
  const FOLLOW_SLACK_PX = 12;
  // The ridden part of the line is redrawn every this many metres.
  const RIDDEN_STEP_M = 10;
  // The rider marker eases between the four updates a second the app gives
  // it. A tween lasts the observed gap between positions, within these bounds.
  const RIDER_MIN_MS = 60;
  const RIDER_MAX_MS = 350;
  // A larger step, a rewind, or a gap this long is a jump, not motion.
  const RIDER_SNAP_M = 40;
  const RIDER_GAP_MS = 1000;
  // Follow panning eases after the rider by at most this many pixels a frame.
  const FOLLOW_PAN_MAX_PX = 6;

  // Tiles are fetched by the app, cached on disk and served from here, so
  // no third-party address reaches the browser. There is one set; the dark
  // theme inverts its pane in CSS.
  const TILE_URL = '/tiles/osm/{z}/{x}/{y}.png';
  const ATTRIBUTION_TEXT = '© OpenStreetMap contributors';
  // A literal, never interpolated from data: it goes into Leaflet's HTML.
  const ATTRIBUTION_URL = 'https://www.openstreetmap.org/copyright';
  // The hint appears once this many tiles of a layer have failed.
  const TILE_ERROR_LIMIT = 3;
  const TILE_ERROR_HINT = 'Map tiles could not be loaded. The route line is still shown.';

  const POSITION_SVG = '<svg viewBox="0 0 40 40" width="40" height="40" aria-hidden="true">' +
    '<circle class="map-pos-ring" cx="20" cy="20" r="15"/>' +
    '<g class="map-pos-arrow"><path d="M20 7 L28 30 L20 25 L12 30 Z"/></g></svg>';

  // formatScale labels a zoom step in metres, kilometres or, with the
  // imperial display unit system, in feet or miles.
  function formatScale(scale, mode) {
    if (scale === ROUTE) return 'Route';
    if (mode === 'imperial') {
      if (scale < 1609.344) return Math.round(scale / 0.3048) + ' ft';
      return (scale / 1609.344).toFixed(1) + ' mi';
    }
    return scale < 1000 ? scale + ' m' : scale / 1000 + ' km';
  }

  // Leaflet zoom level at which minSide pixels span scale metres.
  function zoomForScale(scale, lat, minSide) {
    const metresPerPixel = scale / minSide;
    const zoom = Math.log2(EARTH_CIRCUMFERENCE * Math.cos(lat * Math.PI / 180) / (TILE_SIZE * metresPerPixel));
    return Math.min(MAX_ZOOM, Math.max(0, zoom));
  }

  // The distance minSide pixels span at a Leaflet zoom level.
  function scaleForZoom(zoom, lat, minSide) {
    return EARTH_CIRCUMFERENCE * Math.cos(lat * Math.PI / 180) / (TILE_SIZE * Math.pow(2, zoom)) * minSide;
  }

  // The closest step below a view scale.
  function scaleBelow(viewScale) {
    for (let i = SCALES.length - 1; i >= 0; i--) {
      if (SCALES[i] < viewScale) return SCALES[i];
    }
    return SCALES[0];
  }

  // The step next to scale: dir +1 zooms in, -1 zooms out. viewScale is
  // what the whole-route view currently shows.
  function nextScale(scale, dir, viewScale) {
    if (scale === ROUTE) return dir > 0 ? scaleBelow(viewScale) : ROUTE;
    const i = SCALES.indexOf(scale) - dir;
    if (i < 0) return scale;
    return i < SCALES.length ? SCALES[i] : ROUTE;
  }

  // Compass bearing in degrees from a to b.
  function bearing(a, b) {
    const rad = Math.PI / 180;
    const lat1 = a.lat * rad;
    const lat2 = b.lat * rad;
    const dLon = (b.lon - a.lon) * rad;
    const y = Math.sin(dLon) * Math.cos(lat2);
    const x = Math.cos(lat1) * Math.sin(lat2) - Math.sin(lat1) * Math.cos(lat2) * Math.cos(dLon);
    return (Math.atan2(y, x) / rad + 360) % 360;
  }

  /*
   * The closest point of a polyline to (px, py), all in pixel or layer
   * points. Returns the segment index i and the fraction t along it, so a
   * caller can turn it into a distance along the route.
   */
  function nearestOnPath(px, py, pts) {
    let best = { i: 0, t: 0, dist2: Infinity };
    for (let i = 0; i < pts.length - 1; i++) {
      const a = pts[i];
      const b = pts[i + 1];
      const dx = b.x - a.x;
      const dy = b.y - a.y;
      const len2 = dx * dx + dy * dy;
      let t = len2 > 0 ? ((px - a.x) * dx + (py - a.y) * dy) / len2 : 0;
      t = Math.min(1, Math.max(0, t));
      const qx = a.x + t * dx;
      const qy = a.y + t * dy;
      const d2 = (px - qx) * (px - qx) + (py - qy) * (py - qy);
      if (d2 < best.dist2) best = { i: i, t: t, dist2: d2 };
    }
    return best;
  }

  // Linear position between two targets over the tween duration.
  function riderTween(from, to, elapsed, duration) {
    if (!(duration > 0) || elapsed >= duration) return to;
    if (elapsed <= 0) return from;
    return from + (to - from) * (elapsed / duration);
  }

  // Whether a changed position is a step to animate or a jump to show at once.
  function riderSnap(hasPrev, prev, next, gapMs, riding) {
    return !riding || !hasPrev ||
      next < prev ||
      next - prev > RIDER_SNAP_M ||
      gapMs > RIDER_GAP_MS;
  }

  // Keep a numeric rotation continuous when the compass bearing crosses
  // 359 -> 0: turn along the short arc.
  function unwrapAngle(from, to) {
    let delta = (to - from) % 360;
    if (delta > 180) delta -= 360;
    else if (delta <= -180) delta += 360;
    return from + delta;
  }

  function nowMs() {
    return typeof performance !== 'undefined' && performance.now
      ? performance.now() : Date.now();
  }

  // --- map ------------------------------------------------------------------

  let view = null;
  // Display unit system for the scale label; the map geometry stays metric.
  let unitsMode = 'metric';
  let hoverListener = null;
  let riderListener = null;

  function escapeHtml(text) {
    return String(text).replace(/[&<>"']/g, function (ch) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch];
    });
  }

  function byId(id) {
    return document.getElementById(id);
  }

  // The credit the tile provider asks for, as a link to its copyright page.
  function attributionHTML() {
    return '<a href="' + ATTRIBUTION_URL + '" target="_blank" rel="noopener noreferrer">' +
      escapeHtml(ATTRIBUTION_TEXT) + '</a>';
  }

  // The theme the page is showing; the map follows it.
  function currentTheme() {
    const theme = document.documentElement.getAttribute('data-theme');
    return theme === 'light' ? 'light' : 'dark';
  }

  // Whether a tile layer with this many failures should say so. A few
  // missing tiles at the map's edge are normal; a provider that is down or
  // refusing us fails many.
  function tileHintVisible(errors) {
    return errors >= TILE_ERROR_LIMIT;
  }

  // A fresh tile layer with the error hint wired in. A new layer rather
  // than setUrl: Leaflet's setUrl leaves a fractional tile zoom behind,
  // which is not a tile address.
  function createTiles(map) {
    const L = window.L;
    const tiles = L.tileLayer(TILE_URL, {
      maxZoom: MAX_ZOOM,
      attribution: attributionHTML(),
    }).addTo(map);
    let errors = 0;
    const hint = byId('map-hint');
    hint.hidden = true;
    tiles.on('tileerror', function () {
      errors++;
      if (tileHintVisible(errors)) {
        hint.textContent = TILE_ERROR_HINT;
        hint.hidden = false;
      }
    });
    return tiles;
  }

  function readStoredScale() {
    try {
      const raw = localStorage.getItem(STORAGE_KEY);
      if (raw === ROUTE) return ROUTE;
      const n = Number(raw);
      return SCALES.indexOf(n) >= 0 ? n : null;
    } catch (err) {
      return null;
    }
  }

  function storeScale(scale) {
    try {
      localStorage.setItem(STORAGE_KEY, String(scale));
    } catch (err) {
      // Storage unavailable: the scale then lasts until the next reload.
    }
  }

  function minSide() {
    const size = view.map.getSize();
    return Math.max(1, Math.min(size.x, size.y));
  }

  function bar(action) {
    return document.querySelector('[data-action="' + action + '"]');
  }

  function updateBar() {
    byId('map-scale').textContent = formatScale(view.scale, unitsMode);
    bar('map-zoom-out').disabled = view.scale === ROUTE;
    bar('map-zoom-in').disabled = view.scale === SCALES[0];
    bar('map-recenter').hidden = view.follow || view.scale === ROUTE;
    bar('map-route').setAttribute('aria-pressed', view.scale === ROUTE ? 'true' : 'false');
  }

  // Put the map at the current step. The step itself never changes here.
  function applyView(animate) {
    if (!view) return;
    if (view.scale === ROUTE) {
      view.map.fitBounds(view.line.getBounds(), { padding: [40, 40], animate: !!animate });
      view.fitScale = scaleForZoom(view.map.getZoom(), view.map.getCenter().lat, minSide());
    } else {
      const centre = view.follow && view.marker ? view.marker.getLatLng() : view.map.getCenter();
      view.map.setView(centre, zoomForScale(view.scale, centre.lat, minSide()), { animate: !!animate });
    }
    updateBar();
  }

  // Change to another step. The step itself is set at once; the map follows
  // as soon as it can.
  function setScale(next) {
    if (!view || next === view.scale) return;
    view.scale = next;
    storeScale(next);
    if (view.animating) {
      // Leaflet ignores a zoom asked for while another one is still running.
      view.pending = true;
      updateBar();
      return;
    }
    applyView(true);
  }

  function zoom(dir) {
    if (view) setScale(nextScale(view.scale, dir, view.fitScale));
  }

  // Show the whole route, from any step.
  function showRoute() {
    setScale(ROUTE);
  }

  function recenter() {
    if (!view || !view.marker) return;
    view.follow = true;
    if (view.animating) {
      view.pending = true;
      updateBar();
      return;
    }
    applyView(true);
  }

  function onMapKey(event) {
    if (event.key === '+' || event.key === '=') {
      event.preventDefault();
      zoom(1);
    } else if (event.key === '-' || event.key === '_') {
      event.preventDefault();
      zoom(-1);
    }
  }

  // Route points in layer pixels, refreshed whenever the map moves: the
  // projection changes with zoom and pan, but not between two mouse moves.
  function projectPoints() {
    if (!view) return;
    const map = view.map;
    const L = view.L;
    view.projected = view.points.map(function (p) {
      return map.latLngToLayerPoint(L.latLng(p[0], p[1]));
    });
  }

  // Rebuild the projection if the map moved since the last hover. A smooth
  // follow pans every frame, so the move itself only clears it.
  function ensureProjected() {
    if (!view.projected) projectPoints();
    return view.projected;
  }

  function placeHover(dist) {
    const pos = window.SIM.at(view.route, dist);
    const latlng = [pos.lat, pos.lon];
    view.hover.setLatLng(latlng);
    if (!view.hoverOn) {
      view.hover.addTo(view.map);
      view.hoverOn = true;
    }
  }

  function clearHover() {
    if (!view || !view.hoverOn) return;
    view.hover.remove();
    view.hoverOn = false;
  }

  // Show the hover circle at a distance along the route, or hide it for
  // null. This does not notify the listener, so the chart can drive it
  // without a loop.
  function setHover(dist) {
    if (!view || view.multi) return;
    if (dist == null || !Number.isFinite(dist)) {
      clearHover();
      return;
    }
    placeHover(Math.max(0, Math.min(view.route.length, dist)));
  }

  function onHover(fn) {
    hoverListener = fn;
  }

  // Report the eased rider distance to a listener, so the chart cursor moves
  // in step with the marker.
  function onRiderMove(fn) {
    riderListener = fn;
  }

  // The pointer's position over the map, turned into a distance along the
  // route. Throttled to one update per frame: Leaflet fires moves fast.
  function hoverAt(point) {
    if (!view || view.multi) return;
    const projected = ensureProjected();
    if (!projected || projected.length < 2) return;
    const hit = nearestOnPath(point.x, point.y, projected);
    const dist = Math.min(view.route.length, (hit.i + hit.t) * view.route.step);
    placeHover(dist);
    if (hoverListener) hoverListener(dist);
  }

  function mapOptions() {
    return {
      // Zoom levels are fractions of a level, so each step is an exact
      // distance rather than whatever a whole level happens to show.
      zoomSnap: 0,
      zoomControl: false,
      // The page scrolls past the map; zooming is done with the buttons.
      scrollWheelZoom: false,
      doubleClickZoom: false,
      boxZoom: false,
      touchZoom: false,
      keyboard: false,
    };
  }

  function build(route) {
    const L = window.L;
    const mapEl = byId('route-map');
    const points = route.lat.map(function (lat, i) {
      return [lat, route.lon[i]];
    });
    const last = points[points.length - 1];
    const theme = currentTheme();

    const map = L.map(mapEl, mapOptions());
    // Leaflet only puts layers on the map once it has a view.
    map.setView(points[0], 12);
    const tiles = createTiles(map);

    const line = L.polyline(points, { className: 'map-line', interactive: false }).addTo(map);
    const done = L.polyline([points[0], points[0]], { className: 'map-line is-done', interactive: false }).addTo(map);
    const pin = function (at, cls, text) {
      return L.marker(at, {
        icon: L.divIcon({ className: 'map-pin ' + cls, html: text, iconSize: [24, 24], iconAnchor: [12, 12] }),
        interactive: false,
        keyboard: false,
      }).addTo(map);
    };
    pin(points[0], 'is-start', 'A');
    pin(last, 'is-finish', 'B');
    const marker = L.marker(points[0], {
      icon: L.divIcon({ className: 'map-pos', html: POSITION_SVG, iconSize: [40, 40], iconAnchor: [20, 20] }),
      interactive: false,
      keyboard: false,
    }).addTo(map);
    // A circle bound to the route line under the pointer.
    const hover = L.circleMarker(points[0], {
      radius: 8,
      className: 'map-hover',
      interactive: false,
      keyboard: false,
    });

    view = {
      map: map,
      L: L,
      route: route,
      points: points,
      line: line,
      done: done,
      marker: marker,
      hover: hover,
      hoverOn: false,
      projected: null,
      arrow: marker.getElement().querySelector('.map-pos-arrow'),
      scale: readStoredScale() || ROUTE,
      fitScale: Infinity,
      follow: true,
      riding: false,
      rider: {
        ready: false,
        shown: 0,
        from: 0,
        target: 0,
        start: 0,
        duration: 0,
        lastAt: 0,
        angle: null,
        raf: 0,
      },
      doneDist: 0,
      // The ridden line grows point by point instead of being re-sliced from
      // the whole route every ten metres.
      donePts: [points[0]],
      animating: false,
      pending: false,
      theme: theme,
      tiles: tiles,
    };

    // Dragging the map looks around; the Recentre button brings it back.
    map.on('dragstart', function () {
      view.follow = false;
      updateBar();
    });
    map.on('resize', function () {
      applyView(false);
    });
    // A view asked for during a zoom animation is applied when it ends.
    map.on('zoomanim', function () {
      view.animating = true;
    });
    map.on('zoomend', function () {
      view.animating = false;
      projectPoints();
      if (view.pending) {
        view.pending = false;
        applyView(false);
      }
    });
    // The layer-point origin moves with every pan, so the projection is stale
    // then. Follow pans every frame while riding, so it is rebuilt when a
    // hover needs it rather than on every move.
    map.on('moveend', function () {
      if (view) view.projected = null;
    });

    // Hover: one update per frame, aimed at the nearest point of the line.
    let frame = 0;
    let pending = null;
    map.on('mousemove', function (event) {
      pending = event.layerPoint;
      if (frame) return;
      frame = window.requestAnimationFrame(function () {
        frame = 0;
        if (pending) hoverAt(pending);
      });
    });
    map.on('mouseout', function () {
      // A frame may still be waiting with the last point: drop it, or it
      // would put the hover circle back after the pointer has left.
      pending = null;
      if (frame) {
        window.cancelAnimationFrame(frame);
        frame = 0;
      }
      clearHover();
      if (hoverListener) hoverListener(null);
    });

    projectPoints();
    mapEl.addEventListener('keydown', onMapKey);
    applyView(false);
  }

  function destroy() {
    if (!view) return;
    stopRiderLoop();
    byId('route-map').removeEventListener('keydown', onMapKey);
    view.map.remove();
    view = null;
    byId('map-hint').hidden = true;
  }

  // Show a route on the map, or hide the map when route is null.
  function setRoute(route) {
    destroy();
    const usable = !!route && !!window.L && Array.isArray(route.lat) && route.lat.length > 1 && Array.isArray(route.lon);
    byId('map-panel').hidden = !usable;
    if (!usable) return;
    try {
      build(route);
    } catch (err) {
      // A broken map must not take the rest of the page down with it.
      destroy();
      byId('map-panel').hidden = true;
      if (window.console) console.error('map: ' + err.message);
    }
  }

  // Show several candidate loops at once, each in its own colour. The map
  // has no rider and no hover circle in this mode: the cards drive the
  // highlight instead.
  function buildMany(routes) {
    const L = window.L;
    const mapEl = byId('route-map');
    const theme = currentTheme();
    const map = L.map(mapEl, mapOptions());
    const start = [routes[0].lat[0], routes[0].lon[0]];
    map.setView(start, 12);
    const tiles = createTiles(map);

    const lines = {};
    const group = L.featureGroup().addTo(map);
    routes.forEach(function (route, i) {
      const points = route.lat.map(function (lat, j) {
        return [lat, route.lon[j]];
      });
      const line = L.polyline(points, {
        className: 'map-line is-alt is-alt-' + (i % 3),
        interactive: false,
      }).addTo(map);
      group.addLayer(line);
      if (route.id) lines[route.id] = line;
    });
    L.marker(start, {
      icon: L.divIcon({ className: 'map-pin is-start', html: 'A', iconSize: [24, 24], iconAnchor: [12, 12] }),
      interactive: false,
      keyboard: false,
    }).addTo(map);

    view = {
      map: map,
      L: L,
      route: null,
      points: [],
      line: group,
      done: null,
      marker: null,
      hover: null,
      hoverOn: false,
      projected: null,
      arrow: null,
      scale: ROUTE,
      fitScale: Infinity,
      follow: true,
      riding: false,
      rider: null,
      doneDist: 0,
      donePts: [],
      animating: false,
      pending: false,
      theme: theme,
      tiles: tiles,
      multi: true,
      lines: lines,
    };

    map.on('resize', function () {
      applyView(false);
    });
    map.on('zoomanim', function () {
      view.animating = true;
    });
    map.on('zoomend', function () {
      view.animating = false;
      if (view.pending) {
        view.pending = false;
        applyView(false);
      }
    });
    mapEl.addEventListener('keydown', onMapKey);
    applyView(false);
  }

  // Show candidate loops, or hide the map when the list is empty.
  function setRoutes(routes) {
    destroy();
    const usable = (Array.isArray(routes) ? routes : []).filter(function (route) {
      return route && Array.isArray(route.lat) && route.lat.length > 1 && Array.isArray(route.lon);
    });
    const ok = !!window.L && usable.length > 0;
    byId('map-panel').hidden = !ok;
    if (!ok) return;
    try {
      buildMany(usable);
    } catch (err) {
      destroy();
      byId('map-panel').hidden = true;
      if (window.console) console.error('map: ' + err.message);
    }
  }

  // Emphasise one candidate loop; null restores every line to equal weight.
  function highlightRoute(id) {
    if (!view || !view.lines) return;
    Object.keys(view.lines).forEach(function (key) {
      const el = view.lines[key].getElement();
      if (el) el.classList.toggle('is-highlighted', key === id);
    });
  }

  // The theme decides only how the one tile set is shown: the dark theme
  // inverts the tile pane in CSS, so no layer changes and the route, the
  // rider and the hover circle stay where they are.
  function setTheme(theme) {
    if (!view || theme === view.theme) return;
    view.theme = theme;
  }

  // The map box changed size without the window doing so, for example when a
  // ride starts and the page rearranges itself. Leaflet 1.9 only watches the
  // window, so it has to be told; its resize event then refits the view.
  function refresh() {
    if (view) view.map.invalidateSize({ animate: false });
  }

  // Extend the ridden part of the line to a distance. Driven by the target
  // distance, not the eased one, so the polyline is not redrawn every frame.
  function extendDone(dist) {
    const route = view.route;
    if (dist < view.doneDist || dist - view.doneDist >= RIDDEN_STEP_M) {
      const pos = window.SIM.at(route, dist);
      const latlng = [pos.lat, pos.lon];
      const i = Math.min(view.points.length - 1, Math.floor(dist / route.step));
      if (i + 1 < view.donePts.length) view.donePts.length = i + 1;
      while (view.donePts.length < i + 1) view.donePts.push(view.points[view.donePts.length]);
      // The marker rides at the end of the line; it is popped again so the
      // next update replaces it instead of leaving a trail of duplicates.
      view.donePts.push(latlng);
      view.done.setLatLngs(view.donePts);
      view.donePts.pop();
      view.doneDist = dist;
    }
  }

  // Keep the rider on the dead-zone ring around the centre by moving the view
  // only the excess, capped per frame. A planar correction at a steady speed
  // is a fraction of a pixel a frame, so the camera glides.
  function followRider(latlng) {
    if (!view.follow || view.scale === ROUTE || view.animating) return;
    const map = view.map;
    const p = map.latLngToContainerPoint(latlng);
    const size = map.getSize();
    const cx = size.x / 2;
    const cy = size.y / 2;
    const dx = p.x - cx;
    const dy = p.y - cy;
    const d = Math.sqrt(dx * dx + dy * dy);
    if (d <= FOLLOW_SLACK_PX) return;
    const step = Math.min(d - FOLLOW_SLACK_PX, FOLLOW_PAN_MAX_PX);
    const next = view.L.point(cx + dx / d * step, cy + dy / d * step);
    map.panTo(map.containerPointToLatLng(next), { animate: false });
  }

  // Draw the marker, arrow and follow view at one distance. The heading is
  // derived from the same distance every frame, so bends ease and a 359 -> 0
  // bearing crossing has nothing to spin through.
  function placeRider(dist) {
    const route = view.route;
    const r = view.rider;
    const shown = Math.max(0, Math.min(route.length, dist));
    r.shown = shown;

    const pos = window.SIM.at(route, shown);
    const latlng = [pos.lat, pos.lon];
    view.marker.setLatLng(latlng);

    const from = window.SIM.at(route, Math.max(0, shown - 10));
    const to = window.SIM.at(route, Math.min(route.length, shown + 30));
    const raw = bearing(from, to);
    r.angle = r.angle == null ? raw : unwrapAngle(r.angle, raw);
    if (view.arrow) {
      view.arrow.setAttribute('transform', 'rotate(' + r.angle.toFixed(1) + ' 20 20)');
    }

    followRider(latlng);
    if (riderListener) riderListener(shown, view.riding);
  }

  function drawRider(now) {
    const r = view.rider;
    const elapsed = now - r.start;
    placeRider(riderTween(r.from, r.target, elapsed, r.duration));
    return elapsed < r.duration;
  }

  function riderFrame(now) {
    if (!view || !view.rider) return;
    const r = view.rider;
    r.raf = 0;
    if (drawRider(now)) {
      r.raf = window.requestAnimationFrame(riderFrame);
    } else {
      r.from = r.target;
      r.duration = 0;
    }
  }

  function startRiderLoop() {
    const r = view.rider;
    if (r.raf) return;
    if (typeof window === 'undefined' || !window.requestAnimationFrame) {
      // No animation clock: the old immediate behaviour.
      r.from = r.target;
      r.duration = 0;
      placeRider(r.target);
      return;
    }
    r.raf = window.requestAnimationFrame(riderFrame);
  }

  function stopRiderLoop() {
    const r = view && view.rider;
    if (!r) return;
    if (r.raf && typeof window !== 'undefined') window.cancelAnimationFrame(r.raf);
    r.raf = 0;
  }

  // Move the position marker toward a distance along the route. While riding,
  // the distance is tweened over the observed gap between calls; the first
  // call, idle previews and jumps snap straight there. Returns false when no
  // map view can draw it.
  function setPosition(dist, riding) {
    if (!view || view.multi) return false;
    const wasFollowing = view.follow;
    const wasRiding = view.riding;
    // A ride that starts is followed again, even after looking around.
    if (riding && !view.riding) view.follow = true;
    view.riding = !!riding;

    const route = view.route;
    const target = Math.max(0, Math.min(route.length, dist));
    const r = view.rider;
    const now = nowMs();
    const gap = r.lastAt ? now - r.lastAt : Infinity;
    const changed = !r.ready || target !== r.target || view.riding !== wasRiding;

    extendDone(target);

    if (changed) {
      if (riderSnap(r.ready, r.target, target, gap, view.riding)) {
        stopRiderLoop();
        r.ready = true;
        r.angle = null;
        r.target = r.from = r.shown = target;
        r.start = now;
        r.duration = 0;
        r.lastAt = now;
        placeRider(target);
      } else {
        r.ready = true;
        r.from = r.shown;
        r.target = target;
        r.start = now;
        r.duration = Math.min(RIDER_MAX_MS, Math.max(RIDER_MIN_MS, gap));
        r.lastAt = now;
        startRiderLoop();
      }
    }
    if (view.follow !== wasFollowing) updateBar();
    return true;
  }

  return {
    SCALES: SCALES,
    ROUTE: ROUTE,
    formatScale: formatScale,
    setUnits: function (mode) {
      unitsMode = mode === 'imperial' ? 'imperial' : 'metric';
      if (view) updateBar();
    },
    zoomForScale: zoomForScale,
    scaleForZoom: scaleForZoom,
    scaleBelow: scaleBelow,
    nextScale: nextScale,
    bearing: bearing,
    riderTween: riderTween,
    riderSnap: riderSnap,
    unwrapAngle: unwrapAngle,
    nearestOnPath: nearestOnPath,
    // The one tile set and how it reports a failure, for the tests.
    TILE_URL: TILE_URL,
    attributionHTML: attributionHTML,
    tileHintVisible: tileHintVisible,
    setRoute: setRoute,
    setRoutes: setRoutes,
    highlightRoute: highlightRoute,
    setPosition: setPosition,
    refresh: refresh,
    setTheme: setTheme,
    setHover: setHover,
    onHover: onHover,
    onRiderMove: onRiderMove,
    zoom: zoom,
    showRoute: showRoute,
    recenter: recenter,
    // Page coordinates of a distance along the route, for tests and tools.
    pointOf: function (dist) {
      if (!view) return null;
      const pos = window.SIM.at(view.route, dist);
      const p = view.map.latLngToContainerPoint([pos.lat, pos.lon]);
      const box = view.map.getContainer().getBoundingClientRect();
      return { x: box.left + p.x, y: box.top + p.y };
    },
    current: function () {
      return view ? { scale: view.scale, follow: view.follow, theme: view.theme, zoom: view.map.getZoom(), lat: view.map.getCenter().lat } : null;
    },
  };
});
