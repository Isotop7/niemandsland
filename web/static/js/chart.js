/*
 * Route chart: moves the cursor on the server-rendered SVG profile, shows a
 * tooltip and a hover circle for pointer and keyboard users, and reports the
 * hovered distance so the map can follow.
 */
(function (root) {
  'use strict';

  const SIM = root.SIM;
  const Units = root.Units;
  const VIEW_WIDTH = 960;
  const VIEW_HEIGHT = 300;
  const SVG_NS = 'http://www.w3.org/2000/svg';

  let profile = null;
  let svg = null;
  let wrap = null;
  let tip = null;
  let els = null;
  let scale = null;
  let focusDist = 0;
  let hoverListener = null;
  // Lap boundary marks on the profile, { n, dist }, with the signature of
  // the set last drawn so a repaint only happens when laps change.
  let lapMarks = [];
  let lapSig = '';
  let lapGroup = null;
  // The display unit system for the tooltip; the profile stays metric.
  let unitsMode = 'metric';
  // The listeners attached to the current SVG, so detach can remove them.
  let bound = null;

  function x(dist) {
    return scale.x0 + SIM.clamp(dist / scale.length, 0, 1) * (scale.x1 - scale.x0);
  }

  function y(ele) {
    return scale.y0 + (scale.hi - ele) / (scale.hi - scale.lo) * (scale.y1 - scale.y0);
  }

  // Attach to the chart inside container (a route card).
  function attach(container, route) {
    // A card replaced without an explicit detach must not keep the old SVG
    // listeners alive.
    detach();
    profile = route;
    svg = container.querySelector('svg[data-length]');
    wrap = container.querySelector('.chart');
    els = null;
    if (!svg || !wrap || !profile) return;
    const d = svg.dataset;
    scale = {
      x0: Number(d.x0),
      x1: Number(d.x1),
      y0: Number(d.y0),
      y1: Number(d.y1),
      lo: Number(d.lo),
      hi: Number(d.hi),
      length: Number(d.length),
    };
    els = {
      cursor: svg.querySelector('#chart-cursor'),
      dot: svg.querySelector('#chart-dot'),
      hover: svg.querySelector('#chart-hover'),
      hoverDot: svg.querySelector('#chart-hover-dot'),
      clip: svg.querySelector('#chart-progress-rect'),
    };
    tip = wrap.querySelector('.chart-tip');
    lapGroup = svg.querySelector('#chart-laps');
    lapSig = '';
    focusDist = 0;
    bound = { pointermove: onPointer, pointerleave: onLeave, keydown: onKey, blur: onLeave };
    Object.keys(bound).forEach(function (evt) {
      svg.addEventListener(evt, bound[evt]);
    });
    setCursor(0, false);
    drawLaps();
  }

  // Lap boundary rules span the profile like the ride cursor.
  function drawLaps() {
    if (!lapGroup) return;
    lapGroup.replaceChildren();
    if (!scale) return;
    for (let i = 0; i < lapMarks.length; i++) {
      const mark = lapMarks[i];
      const g = document.createElementNS(SVG_NS, 'g');
      g.setAttribute('class', 'chart-lap');
      g.setAttribute('transform', 'translate(' + x(mark.dist).toFixed(1) + ' 0)');
      const title = document.createElementNS(SVG_NS, 'title');
      title.textContent = 'Lap ' + mark.n;
      const line = document.createElementNS(SVG_NS, 'line');
      line.setAttribute('x1', '0');
      line.setAttribute('x2', '0');
      line.setAttribute('y1', '18');
      line.setAttribute('y2', '263');
      g.append(title, line);
      lapGroup.appendChild(g);
    }
  }

  function setLaps(marks) {
    const next = [];
    if (Array.isArray(marks)) {
      for (let i = 0; i < marks.length; i++) {
        const m = marks[i];
        if (!m || typeof m.dist !== 'number' || !Number.isFinite(m.dist)) continue;
        next.push({ n: m.n != null ? m.n : i + 1, dist: m.dist });
      }
    }
    const sig = next.map(function (m) { return m.n + ':' + m.dist.toFixed(1); }).join(',');
    if (sig === lapSig) return;
    lapSig = sig;
    lapMarks = next;
    drawLaps();
  }

  function detach() {
    if (svg && bound) {
      Object.keys(bound).forEach(function (evt) {
        svg.removeEventListener(evt, bound[evt]);
      });
    }
    bound = null;
    profile = null;
    svg = null;
    wrap = null;
    tip = null;
    els = null;
    scale = null;
    focusDist = 0;
    lapGroup = null;
    lapMarks = [];
    lapSig = '';
  }

  // Move the cursor and fill the ridden part of the profile.
  function setCursor(dist, visible) {
    if (!els) return;
    const px = x(dist);
    const ele = SIM.at(profile, dist).ele;
    els.cursor.setAttribute('transform', 'translate(' + px.toFixed(1) + ' 0)');
    els.cursor.setAttribute('visibility', visible ? 'visible' : 'hidden');
    els.dot.setAttribute('cy', y(ele).toFixed(1));
    els.clip.setAttribute('width', Math.max(0, px - scale.x0).toFixed(1));
  }

  // Put the hover circle on the line at a distance, with its tooltip.
  function showHover(dist) {
    if (!els || !profile) return;
    const px = x(dist);
    const ele = SIM.at(profile, dist).ele;
    els.hover.setAttribute('transform', 'translate(' + px.toFixed(1) + ' 0)');
    els.hoverDot.setAttribute('cy', y(ele).toFixed(1));
    els.hover.setAttribute('visibility', 'visible');
    showTip(dist);
  }

  function hideHover() {
    if (els) els.hover.setAttribute('visibility', 'hidden');
    hideTip();
  }

  // Report the hovered distance to a listener, or null when the pointer
  // leaves. The listener is how the map and the chart stay in step.
  function emitHover(dist) {
    if (hoverListener) hoverListener(dist);
  }

  function onHover(fn) {
    hoverListener = fn;
  }

  // setUnits switches the tooltip to the rider's display unit system.
  function setUnits(mode) {
    unitsMode = Units ? Units.mode(mode) : 'metric';
  }

  function hideTip() {
    if (tip) tip.hidden = true;
  }

  function showTip(dist) {
    if (!tip || !svg) return;
    const p = SIM.at(profile, dist);
    const grade = (p.grade > 0 ? '+' : '') + p.grade.toFixed(1) + ' %';
    const unit = Units || {
      distance: function (m, mode) { return mode === 'imperial' ? m / 1609.344 : m / 1000; },
      elevation: function (m, mode) { return mode === 'imperial' ? m / 0.3048 : m; },
      distanceUnit: function (mode) { return mode === 'imperial' ? 'mi' : 'km'; },
      elevationUnit: function (mode) { return mode === 'imperial' ? 'ft' : 'm'; },
    };
    tip.textContent = unit.distance(dist, unitsMode).toFixed(2) + ' ' + unit.distanceUnit(unitsMode)
      + ' · ' + Math.round(unit.elevation(p.ele, unitsMode)) + ' ' + unit.elevationUnit(unitsMode)
      + ' · ' + grade;
    tip.hidden = false;
    // The cockpit stretches the profile vertically, so x and y have their
    // own scales there. With the default aspect the two are equal.
    const box = svg.getBoundingClientRect();
    const wrapBox = wrap.getBoundingClientRect();
    const k = box.width / VIEW_WIDTH;
    const ky = box.height / VIEW_HEIGHT;
    const left = box.left - wrapBox.left + x(dist) * k;
    const top = box.top - wrapBox.top + y(p.ele) * ky;
    // Keep the tooltip inside the chart box.
    const half = tip.offsetWidth / 2;
    tip.style.left = SIM.clamp(left, half + 4, wrapBox.width - half - 4) + 'px';
    tip.style.top = Math.max(0, top - tip.offsetHeight - 12) + 'px';
  }

  function onPointer(event) {
    if (!svg || !profile) return;
    const box = svg.getBoundingClientRect();
    const vx = (event.clientX - box.left) / box.width * VIEW_WIDTH;
    const dist = SIM.clamp((vx - scale.x0) / (scale.x1 - scale.x0), 0, 1) * scale.length;
    focusDist = dist;
    showHover(dist);
    emitHover(dist);
  }

  function onLeave() {
    hideHover();
    emitHover(null);
  }

  function onKey(event) {
    if (!profile) return;
    const step = scale.length / 200;
    const big = step * 10;
    let dist = focusDist;
    switch (event.key) {
      case 'ArrowRight': dist += event.shiftKey ? big : step; break;
      case 'ArrowLeft': dist -= event.shiftKey ? big : step; break;
      case 'PageUp': dist += big; break;
      case 'PageDown': dist -= big; break;
      case 'Home': dist = 0; break;
      case 'End': dist = scale.length; break;
      default: return;
    }
    event.preventDefault();
    focusDist = SIM.clamp(dist, 0, scale.length);
    showHover(focusDist);
    emitHover(focusDist);
  }

  root.Chart = {
    attach: attach,
    detach: detach,
    setCursor: setCursor,
    setLaps: setLaps,
    showHover: showHover,
    hideHover: hideHover,
    onHover: onHover,
    setUnits: setUnits,
  };
})(typeof globalThis !== 'undefined' ? globalThis : this);
