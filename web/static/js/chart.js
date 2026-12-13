/*
 * Route chart: moves the cursor on the server-rendered SVG profile and
 * shows a tooltip for pointer and keyboard users.
 */
(function (root) {
  'use strict';

  const SIM = root.SIM;
  const VIEW_WIDTH = 960;

  let profile = null;
  let svg = null;
  let wrap = null;
  let tip = null;
  let els = null;
  let scale = null;
  let focusDist = 0;

  function x(dist) {
    return scale.x0 + SIM.clamp(dist / scale.length, 0, 1) * (scale.x1 - scale.x0);
  }

  function y(ele) {
    return scale.y0 + (scale.hi - ele) / (scale.hi - scale.lo) * (scale.y1 - scale.y0);
  }

  // Attach to the chart inside container (a route card).
  function attach(container, route) {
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
      clip: svg.querySelector('#chart-progress-rect'),
    };
    tip = wrap.querySelector('.chart-tip');
    focusDist = 0;
    svg.addEventListener('pointermove', onPointer);
    svg.addEventListener('pointerleave', hideTip);
    svg.addEventListener('keydown', onKey);
    svg.addEventListener('blur', hideTip);
    setCursor(0, false);
  }

  function detach() {
    profile = null;
    svg = null;
    wrap = null;
    tip = null;
    els = null;
    scale = null;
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

  function hideTip() {
    if (tip) tip.hidden = true;
  }

  function showTip(dist) {
    if (!tip || !svg) return;
    const p = SIM.at(profile, dist);
    const grade = (p.grade > 0 ? '+' : '') + p.grade.toFixed(1) + ' %';
    tip.textContent = (dist / 1000).toFixed(2) + ' km · ' + Math.round(p.ele) + ' m · ' + grade;
    tip.hidden = false;
    const box = svg.getBoundingClientRect();
    const wrapBox = wrap.getBoundingClientRect();
    const k = box.width / VIEW_WIDTH;
    const left = box.left - wrapBox.left + x(dist) * k;
    const top = box.top - wrapBox.top + y(p.ele) * k;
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
    showTip(dist);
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
    showTip(focusDist);
  }

  root.Chart = {
    attach: attach,
    detach: detach,
    setCursor: setCursor,
  };
})(typeof globalThis !== 'undefined' ? globalThis : this);
