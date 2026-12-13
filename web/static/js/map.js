/*
 * Map view of the route: a slippy map with the rider's position, and a zoom
 * that is set in metres and kept between updates and reloads.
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

  // The map that needs no key. The settings can point at another tile server
  // and add an API key.
  const DEFAULT_TILE_URL = 'https://{s}.basemaps.cartocdn.com/dark_all/{z}/{x}/{y}{r}.png';
  const DEFAULT_ATTRIBUTION = '© OpenStreetMap contributors, © CARTO';
  const DEFAULT_ATTRIBUTION_HTML = '&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> ' +
    '&copy; <a href="https://carto.com/attributions">CARTO</a>';
  const TILE_ERROR_HINT = 'Map tiles could not be loaded. The route line is still shown.';
  const KEY_HINT = 'This map needs an API key. Add one in Settings.';

  const POSITION_SVG = '<svg viewBox="0 0 40 40" width="40" height="40" aria-hidden="true">' +
    '<circle class="map-pos-ring" cx="20" cy="20" r="15"/>' +
    '<g class="map-pos-arrow"><path d="M20 7 L28 30 L20 25 L12 30 Z"/></g></svg>';

  function formatScale(scale) {
    if (scale === ROUTE) return 'Route';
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

  // --- map ------------------------------------------------------------------

  let view = null;
  let config = { tileUrl: DEFAULT_TILE_URL, apiKey: '', attribution: DEFAULT_ATTRIBUTION };

  // Set the tile server, the key for a tile URL that contains {key}, and the
  // attribution to show.
  function configure(next) {
    if (!next) return;
    config = {
      tileUrl: next.tileUrl || DEFAULT_TILE_URL,
      apiKey: next.apiKey || '',
      attribution: next.attribution || DEFAULT_ATTRIBUTION,
    };
  }

  function escapeHtml(text) {
    return String(text).replace(/[&<>"']/g, function (ch) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch];
    });
  }

  function showHint(text) {
    const hint = byId('map-hint');
    hint.textContent = text;
    hint.hidden = false;
  }

  function byId(id) {
    return document.getElementById(id);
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
    byId('map-scale').textContent = formatScale(view.scale);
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
      const centre = view.follow ? view.marker.getLatLng() : view.map.getCenter();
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
    if (!view) return;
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

  function build(route) {
    const L = window.L;
    const mapEl = byId('route-map');
    const points = route.lat.map(function (lat, i) {
      return [lat, route.lon[i]];
    });
    const last = points[points.length - 1];

    const map = L.map(mapEl, {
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
    });
    // Leaflet only puts layers on the map once it has a view.
    map.setView(points[0], 12);
    const needsKey = config.tileUrl.indexOf('{key}') >= 0 && !config.apiKey;
    if (needsKey) {
      // No point in asking for tiles that would be refused.
      showHint(KEY_HINT);
    } else {
      const attribution = config.tileUrl === DEFAULT_TILE_URL && config.attribution === DEFAULT_ATTRIBUTION
        ? DEFAULT_ATTRIBUTION_HTML
        : escapeHtml(config.attribution);
      const tiles = L.tileLayer(config.tileUrl.split('{key}').join(encodeURIComponent(config.apiKey)), {
        subdomains: 'abcd',
        maxZoom: MAX_ZOOM,
        attribution: attribution,
      }).addTo(map);
      let tileErrors = 0;
      tiles.on('tileerror', function () {
        if (++tileErrors === 6) showHint(TILE_ERROR_HINT);
      });
      tiles.on('tileload', function () {
        tileErrors = 0;
        byId('map-hint').hidden = true;
      });
    }
    L.control.scale({ imperial: false, position: 'bottomleft' }).addTo(map);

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

    view = {
      map: map,
      route: route,
      points: points,
      line: line,
      done: done,
      marker: marker,
      arrow: marker.getElement().querySelector('.map-pos-arrow'),
      scale: readStoredScale() || ROUTE,
      fitScale: Infinity,
      follow: true,
      riding: false,
      doneDist: 0,
      animating: false,
      pending: false,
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
      if (view.pending) {
        view.pending = false;
        applyView(false);
      }
    });

    mapEl.addEventListener('keydown', onMapKey);
    applyView(false);
  }

  function destroy() {
    if (!view) return;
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

  // Move the position marker to a distance along the route.
  function setPosition(dist, riding) {
    if (!view) return;
    const wasFollowing = view.follow;
    // A ride that starts is followed again, even after looking around.
    if (riding && !view.riding) view.follow = true;
    view.riding = !!riding;

    const route = view.route;
    const pos = window.SIM.at(route, dist);
    const latlng = [pos.lat, pos.lon];
    view.marker.setLatLng(latlng);

    // Heading from a short stretch around the rider, so it does not twitch.
    const from = window.SIM.at(route, Math.max(0, dist - 10));
    const to = window.SIM.at(route, Math.min(route.length, dist + 30));
    view.arrow.setAttribute('transform', 'rotate(' + bearing(from, to).toFixed(1) + ' 20 20)');

    if (dist < view.doneDist || dist - view.doneDist >= RIDDEN_STEP_M) {
      const i = Math.min(view.points.length - 1, Math.floor(dist / route.step));
      view.done.setLatLngs(view.points.slice(0, i + 1).concat([latlng]));
      view.doneDist = dist;
    }

    if (view.follow && view.scale !== ROUTE) {
      const p = view.map.latLngToContainerPoint(latlng);
      if (p.distanceTo(view.map.getSize().divideBy(2)) > FOLLOW_SLACK_PX) view.map.panTo(latlng, { animate: false });
    }
    if (view.follow !== wasFollowing) updateBar();
  }

  return {
    SCALES: SCALES,
    ROUTE: ROUTE,
    formatScale: formatScale,
    zoomForScale: zoomForScale,
    scaleForZoom: scaleForZoom,
    scaleBelow: scaleBelow,
    nextScale: nextScale,
    bearing: bearing,
    configure: configure,
    setRoute: setRoute,
    setPosition: setPosition,
    zoom: zoom,
    showRoute: showRoute,
    recenter: recenter,
    current: function () {
      return view ? { scale: view.scale, follow: view.follow, zoom: view.map.getZoom(), lat: view.map.getCenter().lat } : null;
    },
  };
});
