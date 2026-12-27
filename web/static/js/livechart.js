/*
 * Live ride chart: small multiples of the recorded samples, one lane per
 * topbar metric on a shared moving-time axis. The maths at the top has no
 * DOM, so the file also runs under Node for tests.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory(root.Units || null);
  else root.LiveChart = factory(root.Units || null);
})(typeof globalThis !== 'undefined' ? globalThis : this, function (Units) {
  'use strict';

  const SVG_NS = 'http://www.w3.org/2000/svg';

  // Every topbar series that a recorded sample can carry, in lane order.
  // The speed unit here is the metric default; build() overrides it to mph
  // when the display unit system is imperial.
  const SERIES = [
    { key: 'power', label: 'Power', unit: 'W', digits: 0, cls: 'is-power', weight: 1.5, minSpan: 100, value: function (s) { return number(s.power); } },
    { key: 'hr', label: 'Heart rate', unit: 'bpm', digits: 0, cls: 'is-hr', weight: 1, minSpan: 40, value: function (s) { return number(s.hr); } },
    { key: 'cadence', label: 'Cadence', unit: 'rpm', digits: 0, cls: 'is-cadence', weight: 1, minSpan: 40, value: function (s) { return number(s.cadence); } },
    { key: 'speed', label: 'Speed', unit: 'km/h', digits: 1, cls: 'is-speed', weight: 1, minSpan: 10, value: function (s) {
      const v = number(s.speed);
      return v == null ? null : v * 3.6;
    } },
    { key: 'grade', label: 'Grade', unit: '%', digits: 1, cls: 'is-grade', weight: 1, minSpan: 4, signed: true, includeZero: true, value: function (s) { return number(s.grade); } },
  ];

  const PAD_LEFT = 42;
  const PAD_RIGHT = 8;
  const PAD_TOP = 2;
  const AXIS_HEIGHT = 18;
  const HEADER_HEIGHT = 16;
  const LANE_GAP = 6;
  // A pause stops sampling. A wall-clock jump larger than this is a pause,
  // not a missing tick, and the recording clock advances by one sample.
  const MAX_SAMPLE_GAP = 1.5;
  const MIN_WINDOW = 10;
  const NOW_LEAD = 2;
  const TIME_STEPS = [1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 10800, 14400, 21600, 43200, 86400];

  function number(v) {
    return typeof v === 'number' && Number.isFinite(v) ? v : null;
  }

  function clamp(v, lo, hi) {
    return Math.min(hi, Math.max(lo, v));
  }

  function pad2(v) {
    return v < 10 ? '0' + v : String(v);
  }

  function formatTime(seconds) {
    const total = Math.max(0, Math.round(seconds));
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    if (h > 0) return h + ':' + pad2(m) + ':' + pad2(s);
    return m + ':' + pad2(s);
  }

  function niceStep(raw) {
    if (!(raw > 0)) return 1;
    const exp = Math.floor(Math.log10(raw));
    const base = Math.pow(10, exp);
    const frac = raw / base;
    let nice;
    if (frac <= 1) nice = 1;
    else if (frac <= 2) nice = 2;
    else if (frac <= 2.5) nice = 2.5;
    else if (frac <= 5) nice = 5;
    else nice = 10;
    return nice * base;
  }

  function trimDecimals(text) {
    return text.indexOf('.') >= 0 ? text.replace(/0+$/, '').replace(/\.$/, '') : text;
  }

  function formatTick(v, digits, signed) {
    let text = (v === 0 ? 0 : v).toFixed(digits == null ? 0 : digits);
    text = trimDecimals(text);
    if (signed && v > 0) text = '+' + text;
    return text;
  }

  function formatCurrent(series, v) {
    const text = formatTick(v, series.digits, series.signed);
    return text + ' ' + series.unit;
  }

  /*
   * Moving-time clock for the samples. Recorded samples are one per second
   * of moving time; a wall-clock gap is a pause or a dropped tick and only
   * adds one sample step, so pauses leave no wide empty stretch.
   */
  function timeline(samples) {
    const out = new Array(samples.length);
    let t = 0;
    let prev = null;
    for (let i = 0; i < samples.length; i++) {
      const ts = number(samples[i] && samples[i].ts);
      if (i > 0) {
        if (prev != null && ts != null) {
          const dt = (ts - prev) / 1000;
          t += dt > MAX_SAMPLE_GAP ? 1 : clamp(dt, 0, MAX_SAMPLE_GAP);
        } else {
          t += 1;
        }
      }
      out[i] = t;
      prev = ts;
    }
    return out;
  }

  // Lap boundaries as Unix milliseconds; accepts lap records (endMs) or
  // bare timestamps.
  function lapEnds(laps) {
    if (!Array.isArray(laps)) return [];
    const out = [];
    for (let i = 0; i < laps.length; i++) {
      const item = laps[i];
      const ts = number(item && typeof item === 'object' ? item.endMs : item);
      if (ts != null) out.push(ts);
    }
    return out;
  }

  // Index of the recorded sample nearest to a timestamp.
  function nearestSample(samples, ts) {
    const list = Array.isArray(samples) ? samples : [];
    if (!list.length) return -1;
    let lo = 0;
    let hi = list.length - 1;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      const t = number(list[mid] && list[mid].ts);
      if (t == null || t < ts) lo = mid + 1;
      else hi = mid;
    }
    if (lo > 0) {
      const prev = number(list[lo - 1] && list[lo - 1].ts);
      const cur = number(list[lo] && list[lo].ts);
      if (prev != null && (cur == null || ts - prev < cur - ts)) return lo - 1;
    }
    return lo;
  }

  // Project the lap boundaries onto the compressed moving-time clock the
  // chart draws, numbered as the rider took them.
  function lapMarks(samples, laps) {
    const list = Array.isArray(samples) ? samples : [];
    const ends = lapEnds(laps);
    if (!list.length || !ends.length) return [];
    const times = timeline(list);
    const out = [];
    for (let i = 0; i < ends.length; i++) {
      const idx = nearestSample(list, ends[i]);
      if (idx < 0) continue;
      out.push({ n: i + 1, t: times[idx] });
    }
    return out;
  }

  // Distance of each lap boundary along the route: the closing sample's
  // recorded distance, clamped to the route length.
  function lapDistances(samples, laps, length) {
    const list = Array.isArray(samples) ? samples : [];
    const ends = lapEnds(laps);
    const max = number(length);
    const out = [];
    for (let i = 0; i < ends.length; i++) {
      const idx = nearestSample(list, ends[i]);
      if (idx < 0) continue;
      const dist = number(list[idx].dist);
      if (dist == null) continue;
      out.push({ n: i + 1, dist: max != null && max > 0 ? clamp(dist, 0, max) : Math.max(0, dist) });
    }
    return out;
  }

  function niceTimeMax(total) {
    if (!(total > 0)) return 10;
    const step = niceStep(Math.max(total / 2, 5));
    return Math.ceil(total / step) * step;
  }

  // The live axis scrolls continuously: the current moment sits near the
  // right edge with a small lead, and the window grows without stepping.
  function chartXMax(nowT) {
    return Math.max(MIN_WINDOW, Math.max(0, nowT) + NOW_LEAD);
  }

  function timeStep(raw) {
    for (let i = 0; i < TIME_STEPS.length; i++) {
      if (TIME_STEPS[i] >= raw) return TIME_STEPS[i];
    }
    return TIME_STEPS[TIME_STEPS.length - 1];
  }

  function timeTicks(xMax) {
    const step = timeStep(Math.max(xMax, 1) / 3);
    const out = [];
    for (let t = 0; t <= xMax + 1e-9; t += step) out.push(t);
    if (out.length < 2) out.push(xMax);
    return out;
  }

  function yDomain(series, values) {
    let lo = Infinity;
    let hi = -Infinity;
    for (let i = 0; i < values.length; i++) {
      const v = values[i];
      if (v == null) continue;
      if (v < lo) lo = v;
      if (v > hi) hi = v;
    }
    if (!Number.isFinite(lo)) return { lo: 0, hi: 1, step: 1 };
    if (series.includeZero) {
      lo = Math.min(lo, 0);
      hi = Math.max(hi, 0);
    }
    if (hi === lo) {
      const span = series.minSpan || 1;
      lo -= span / 2;
      hi += span / 2;
    } else {
      const pad = (hi - lo) * 0.08;
      lo -= pad;
      hi += pad;
      if (series.includeZero) {
        lo = Math.min(lo, 0);
        hi = Math.max(hi, 0);
      }
    }
    const step = niceStep((hi - lo) / 3);
    lo = Math.floor(lo / step) * step;
    hi = Math.ceil(hi / step) * step;
    if (!(hi > lo)) hi = lo + step;
    return { lo: lo, hi: hi, step: step };
  }

  /*
   * Min/max decimation per horizontal pixel. Keeping the first, lowest,
   * highest and last point of every bucket preserves sharp efforts and the
   * line's endpoints while bounding the path length.
   */
  function decimate(points, x0, x1, xMax) {
    if (!points.length) return [];
    const bins = Math.max(1, Math.round(x1 - x0));
    function bucket(t) {
      if (!(xMax > 0)) return 0;
      return clamp(Math.floor(t / xMax * bins), 0, bins - 1);
    }
    const out = [];
    let i = 0;
    while (i < points.length) {
      const b = bucket(points[i].t);
      let j = i;
      while (j + 1 < points.length && bucket(points[j + 1].t) === b) j++;
      if (j === i) {
        out.push(points[i]);
      } else {
        let minI = i;
        let maxI = i;
        for (let k = i + 1; k <= j; k++) {
          if (points[k].v < points[minI].v) minI = k;
          if (points[k].v > points[maxI].v) maxI = k;
        }
        const picks = [i, minI, maxI, j].sort(function (a, c) { return a - c; });
        let prev = -1;
        for (let k = 0; k < picks.length; k++) {
          if (picks[k] !== prev) {
            out.push(points[picks[k]]);
            prev = picks[k];
          }
        }
      }
      i = j + 1;
    }
    return out;
  }

  function segmentsOf(values, times) {
    const segments = [];
    let current = null;
    for (let i = 0; i < values.length; i++) {
      const v = values[i];
      if (v == null) {
        current = null;
        continue;
      }
      if (!current) {
        current = [];
        segments.push(current);
      }
      current.push({ t: times[i], v: v });
    }
    return segments;
  }

  function xAt(model, t, xMax) {
    const max = xMax == null ? model.xMax : xMax;
    if (!(max > 0)) return model.plotX0;
    return model.plotX0 + clamp(t / max, 0, 1) * (model.plotX1 - model.plotX0);
  }

  function yAt(lane, v) {
    const span = lane.hi - lane.lo;
    if (!(span > 0)) return (lane.plotTop + lane.plotBottom) / 2;
    return lane.plotBottom - (v - lane.lo) / span * (lane.plotBottom - lane.plotTop);
  }

  // Imperial speed lanes show mph; the stored samples stay in m/s and the
  // metric lane shows km/h.
  const KMH_PER_MPH = 1.609344;

  function isImperial(mode) {
    return mode === (Units ? Units.IMPERIAL : 'imperial');
  }

  function speedToMph(kmh) {
    return kmh / KMH_PER_MPH;
  }

  /*
   * Build the whole chart geometry for a pixel-sized box. Returns lanes in
   * lane order, the shared time axis, and the raw aligned values for hover.
   * mode selects the display unit system for the speed lane.
   */
  function build(samples, width, height, mode, laps) {
    const list = Array.isArray(samples) ? samples : [];
    const times = timeline(list);
    const values = {};
    const present = [];
    const imperial = isImperial(mode);
    for (let s = 0; s < SERIES.length; s++) {
      const base = SERIES[s];
      const series = imperial && base.key === 'speed'
        ? Object.assign({}, base, { unit: 'mph' })
        : base;
      const aligned = new Array(list.length);
      let has = false;
      for (let i = 0; i < list.length; i++) {
        let v = series.value(list[i] || {});
        if (v != null && imperial && series.key === 'speed') v = speedToMph(v);
        aligned[i] = v;
        if (v != null) has = true;
      }
      values[series.key] = aligned;
      if (has) present.push(series);
    }

    const model = {
      width: width,
      height: height,
      plotX0: PAD_LEFT,
      plotX1: Math.max(PAD_LEFT + 10, width - PAD_RIGHT),
      xMax: niceTimeMax(times.length ? times[times.length - 1] : 0),
      times: times,
      values: values,
      lanes: [],
      laps: lapMarks(list, laps),
      empty: present.length === 0,
    };
    if (!(width > 0) || !(height > 0) || model.empty) return model;

    const n = present.length;
    let weightSum = 0;
    for (let i = 0; i < n; i++) weightSum += present[i].weight;
    let plotAvail = height - AXIS_HEIGHT - 2 - PAD_TOP - n * HEADER_HEIGHT - (n - 1) * LANE_GAP;
    if (plotAvail < n * 10) plotAvail = n * 10;

    let top = PAD_TOP;
    let used = 0;
    for (let i = 0; i < n; i++) {
      const series = present[i];
      const plotH = i === n - 1
        ? Math.max(4, plotAvail - used)
        : Math.max(4, Math.round(plotAvail * series.weight / weightSum));
      used += plotH;
      const plotTop = top + HEADER_HEIGHT;
      const plotBottom = plotTop + plotH;
      const domain = yDomain(series, values[series.key]);
      const lane = {
        key: series.key,
        label: series.label,
        unit: series.unit,
        digits: series.digits,
        signed: !!series.signed,
        cls: series.cls,
        lo: domain.lo,
        hi: domain.hi,
        step: domain.step,
        plotTop: plotTop,
        plotBottom: plotBottom,
        headerY: top + 11,
        path: '',
        lastValue: null,
        lastTime: null,
      };
      const aligned = values[series.key];
      for (let q = aligned.length - 1; q >= 0; q--) {
        if (aligned[q] != null) {
          lane.lastValue = aligned[q];
          lane.lastTime = times[q];
          break;
        }
      }
      const segments = segmentsOf(aligned, times);
      let d = '';
      for (let s = 0; s < segments.length; s++) {
        const dec = decimate(segments[s], model.plotX0, model.plotX1, model.xMax);
        for (let q = 0; q < dec.length; q++) {
          const p = dec[q];
          // Paths are stored in time coordinates; the SVG group scale maps
          // them to pixels, so a moving axis only changes one transform.
          d += (q === 0 ? 'M' : 'L') + p.t.toFixed(2) + ' ' + yAt(lane, p.v).toFixed(1);
        }
      }
      lane.path = d;
      model.lanes.push(lane);
      top = plotBottom + LANE_GAP;
    }
    return model;
  }

  function nearestIndex(times, t) {
    if (!times.length) return -1;
    let lo = 0;
    let hi = times.length - 1;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (times[mid] < t) lo = mid + 1;
      else hi = mid;
    }
    if (lo > 0 && Math.abs(times[lo - 1] - t) < Math.abs(times[lo] - t)) return lo - 1;
    return lo;
  }

  // --- DOM -----------------------------------------------------------------

  let mount = null;
  let svg = null;
  let tip = null;
  let observer = null;
  let lastSamples = [];
  let lastLive = {};
  let lastLaps = [];
  let model = null;
  let modelSig = '';
  let dom = null;
  let hoverT = null;
  let pointerY = null;
  let bound = null;
  let active = false;
  let running = false;
  let timerMs = null;
  let renderTimerMs = 0;
  let renderWall = 0;
  let raf = null;
  let frameXMax = MIN_WINDOW;
  let displayMs = null;
  let unitsMode = 'metric';

  function svgEl(name, attrs) {
    const el = document.createElementNS(SVG_NS, name);
    Object.keys(attrs || {}).forEach(function (k) {
      if (attrs[k] != null) el.setAttribute(k, String(attrs[k]));
    });
    return el;
  }

  function nowWall() {
    return typeof performance !== 'undefined' && performance.now ? performance.now() : Date.now();
  }

  function measure() {
    if (!mount) return null;
    const cs = window.getComputedStyle(mount);
    const w = mount.clientWidth - parseFloat(cs.paddingLeft || 0) - parseFloat(cs.paddingRight || 0);
    const h = mount.clientHeight - parseFloat(cs.paddingTop || 0) - parseFloat(cs.paddingBottom || 0);
    if (!(w > 0) || !(h > 0)) return null;
    return { w: Math.round(w), h: Math.round(h) };
  }

  function currentValue(lane, live) {
    let v = live ? number(live[lane.key]) : null;
    // Live speed is reported in km/h; the lane values follow the display unit.
    if (v != null && lane.key === 'speed' && isImperial(unitsMode)) v = speedToMph(v);
    return v != null ? v : lane.lastValue;
  }

  // Moving time on the shared clock. Between the four-a-second state reads
  // the wall clock bridges the gap, so the axis and the live tip advance
  // every animation frame instead of stepping once per sample.
  function liveNow(extend) {
    const baseT = model && model.times.length ? model.times[model.times.length - 1] : 0;
    if (!running || timerMs == null) {
      displayMs = null;
      return baseT;
    }
    let target = renderTimerMs;
    if (extend) target += Math.min(Math.max(0, nowWall() - renderWall), 400);
    // Never step the axis backwards when the four-a-second state reads land
    // just before the ride tick that advances the moving clock.
    if (displayMs == null || target > displayMs) displayMs = target;
    return Math.max(baseT, displayMs / 1000);
  }

  function drawModel() {
    if (!svg) return;
    svg.setAttribute('viewBox', '0 0 ' + model.width + ' ' + model.height);
    svg.replaceChildren();
    dom = null;
    if (model.empty) {
      const text = svgEl('text', { class: 'live-empty', x: model.width / 2, y: model.height / 2, 'text-anchor': 'middle' });
      text.textContent = 'Riding data appears here.';
      svg.appendChild(text);
      return;
    }

    const lanes = svgEl('g', { class: 'live-lanes' });
    const laneEls = {};
    for (let i = 0; i < model.lanes.length; i++) {
      const lane = model.lanes[i];
      const g = svgEl('g', { class: 'live-lane ' + lane.cls });
      g.appendChild(svgEl('line', { class: 'live-grid', x1: model.plotX0, x2: model.plotX1, y1: lane.plotTop, y2: lane.plotTop }));
      g.appendChild(svgEl('line', { class: 'live-grid is-base', x1: model.plotX0, x2: model.plotX1, y1: lane.plotBottom, y2: lane.plotBottom }));
      const plotH = lane.plotBottom - lane.plotTop;
      if (plotH >= 26) {
        const hiLabel = svgEl('text', { class: 'live-tick', x: model.plotX0 - 5, y: lane.plotTop + 11, 'text-anchor': 'end' });
        hiLabel.textContent = formatTick(lane.hi, lane.digits, false);
        const loLabel = svgEl('text', { class: 'live-tick', x: model.plotX0 - 5, y: lane.plotBottom, 'text-anchor': 'end' });
        loLabel.textContent = formatTick(lane.lo, lane.digits, false);
        g.append(hiLabel, loLabel);
      }
      const name = svgEl('text', { class: 'live-lane-name', x: model.plotX0, y: lane.headerY });
      name.textContent = lane.label;
      const now = svgEl('text', { class: 'live-lane-now', x: model.plotX1, y: lane.headerY, 'text-anchor': 'end' });
      g.append(name, now);
      laneEls[lane.key] = now;
      lanes.appendChild(g);
    }
    svg.appendChild(lanes);

    // Lap boundary rules sit behind the data lines and span every lane.
    const lapEls = [];
    if (model.laps.length) {
      const lapGroup = svgEl('g', { class: 'live-laps' });
      const y1 = model.lanes[0].plotTop;
      const y2 = model.lanes[model.lanes.length - 1].plotBottom;
      for (let i = 0; i < model.laps.length; i++) {
        const g = svgEl('g', { class: 'live-lap', visibility: 'hidden' });
        const title = svgEl('title', {});
        title.textContent = 'Lap ' + model.laps[i].n;
        const line = svgEl('line', { x1: model.plotX0, x2: model.plotX0, y1: y1, y2: y2 });
        g.append(title, line);
        lapGroup.appendChild(g);
        lapEls.push({ g: g, line: line, t: model.laps[i].t });
      }
      svg.appendChild(lapGroup);
    }

    // History paths stay in time coordinates; this group's x scale moves
    // them as the axis scrolls without rebuilding the paths every frame.
    const plots = svgEl('g', { class: 'live-plots' });
    const tipEls = {};
    for (let i = 0; i < model.lanes.length; i++) {
      const lane = model.lanes[i];
      if (lane.path) plots.appendChild(svgEl('path', { class: 'live-line ' + lane.cls, d: lane.path }));
      const tipPath = svgEl('path', { class: 'live-tip-line ' + lane.cls, d: '' });
      tipEls[lane.key] = tipPath;
      plots.appendChild(tipPath);
    }
    svg.appendChild(plots);

    const dotGroup = svgEl('g', { class: 'live-dots' });
    const dotEls = {};
    for (let i = 0; i < model.lanes.length; i++) {
      const dot = svgEl('circle', { class: 'live-dot ' + model.lanes[i].cls, cx: 0, cy: 0, r: 3, visibility: 'hidden' });
      dotEls[model.lanes[i].key] = dot;
      dotGroup.appendChild(dot);
    }
    svg.appendChild(dotGroup);

    const axisY = model.height - AXIS_HEIGHT;
    const axis = svgEl('g', { class: 'live-axis' });
    axis.appendChild(svgEl('line', { x1: model.plotX0, x2: model.plotX1, y1: axisY, y2: axisY }));
    const ticksGroup = svgEl('g', { class: 'live-ticks' });
    axis.appendChild(ticksGroup);
    svg.appendChild(axis);

    const hover = svgEl('g', { class: 'live-hover', visibility: 'hidden' });
    const hline = svgEl('line', {
      x1: model.plotX0, x2: model.plotX0,
      y1: model.lanes[0].plotTop, y2: model.lanes[model.lanes.length - 1].plotBottom,
    });
    hover.appendChild(hline);
    const hoverDots = {};
    for (let i = 0; i < model.lanes.length; i++) {
      const dot = svgEl('circle', { class: 'live-hover-dot ' + model.lanes[i].cls, cx: 0, cy: 0, r: 4, visibility: 'hidden' });
      hoverDots[model.lanes[i].key] = dot;
      hover.appendChild(dot);
    }
    svg.appendChild(hover);

    dom = {
      laneEls: laneEls,
      plots: plots,
      tipEls: tipEls,
      dotEls: dotEls,
      ticksGroup: ticksGroup,
      tickPool: [],
      lapEls: lapEls,
      hover: hover,
      hline: hline,
      dots: hoverDots,
    };
  }

  function updateAxis(xMax) {
    if (!dom) return;
    const axisY = model.height - AXIS_HEIGHT;
    const ticks = timeTicks(xMax);
    for (let i = 0; i < ticks.length; i++) {
      let item = dom.tickPool[i];
      if (!item) {
        const g = svgEl('g', { class: 'live-tick-mark', visibility: 'hidden' });
        const line = svgEl('line', {});
        const text = svgEl('text', { class: 'live-axis-tick' });
        g.append(line, text);
        dom.ticksGroup.appendChild(g);
        item = dom.tickPool[i] = { g: g, line: line, text: text };
      }
      const x = xAt(model, ticks[i], xMax);
      item.g.setAttribute('visibility', 'visible');
      item.line.setAttribute('x1', x.toFixed(1));
      item.line.setAttribute('x2', x.toFixed(1));
      item.line.setAttribute('y1', axisY);
      item.line.setAttribute('y2', axisY + 3);
      item.text.setAttribute('x', x.toFixed(1));
      item.text.setAttribute('y', model.height - 4);
      item.text.setAttribute('text-anchor', i === 0 ? 'start' : (x > model.plotX1 - 28 ? 'end' : 'middle'));
      item.text.textContent = formatTime(ticks[i]);
    }
    for (let i = ticks.length; i < dom.tickPool.length; i++) {
      dom.tickPool[i].g.setAttribute('visibility', 'hidden');
    }
  }

  function applyFrame(nowT) {
    if (!dom || !model || model.empty) return;
    const xMax = chartXMax(nowT);
    frameXMax = xMax;
    const sx = (model.plotX1 - model.plotX0) / xMax;
    dom.plots.setAttribute('transform', 'translate(' + model.plotX0 + ' 0) scale(' + sx.toFixed(6) + ' 1)');

    for (let i = 0; i < dom.lapEls.length; i++) {
      const lap = dom.lapEls[i];
      if (lap.t > xMax + 1e-9) {
        lap.g.setAttribute('visibility', 'hidden');
        continue;
      }
      const lx = xAt(model, lap.t, xMax).toFixed(1);
      lap.g.setAttribute('visibility', 'visible');
      lap.line.setAttribute('x1', lx);
      lap.line.setAttribute('x2', lx);
    }

    for (let i = 0; i < model.lanes.length; i++) {
      const lane = model.lanes[i];
      const v = currentValue(lane, lastLive);
      const tipPath = dom.tipEls[lane.key];
      const dot = dom.dotEls[lane.key];
      if (v == null || lane.lastValue == null || lane.lastTime == null) {
        if (tipPath) tipPath.setAttribute('d', '');
        if (dot) dot.setAttribute('visibility', 'hidden');
        continue;
      }
      const py = clamp(yAt(lane, v), lane.plotTop, lane.plotBottom);
      if (nowT > lane.lastTime + 1e-4) {
        if (tipPath) {
          const fromY = clamp(yAt(lane, lane.lastValue), lane.plotTop, lane.plotBottom);
          tipPath.setAttribute('d', 'M' + lane.lastTime.toFixed(2) + ' ' + fromY.toFixed(1)
            + 'L' + nowT.toFixed(2) + ' ' + py.toFixed(1));
        }
      } else if (tipPath) {
        tipPath.setAttribute('d', '');
      }
      if (dot) {
        const at = Math.max(nowT, lane.lastTime);
        dot.setAttribute('cx', xAt(model, at, xMax).toFixed(1));
        dot.setAttribute('cy', py.toFixed(1));
        dot.setAttribute('visibility', 'visible');
      }
    }
    updateAxis(xMax);
    if (hoverT != null) updateHover();
  }

  function updateCurrent() {
    if (!dom) {
      if (model && model.empty && svg) {
        const text = 'Live ride metrics, waiting for samples.';
        if (svg.getAttribute('aria-label') !== text) svg.setAttribute('aria-label', text);
      }
      return;
    }
    const spoken = [];
    for (let i = 0; i < model.lanes.length; i++) {
      const lane = model.lanes[i];
      const v = currentValue(lane, lastLive);
      const el = dom.laneEls[lane.key];
      if (el) el.textContent = v == null ? '' : formatCurrent(lane, v);
      if (v != null) spoken.push(lane.label + ' ' + formatCurrent(lane, v));
    }
    const text = spoken.length
      ? 'Live ride metrics: ' + spoken.join(', ') + '.'
      : 'Live ride metrics, waiting for samples.';
    if (svg.getAttribute('aria-label') !== text) svg.setAttribute('aria-label', text);
  }

  function hideHover() {
    hoverT = null;
    pointerY = null;
    if (dom && dom.hover) dom.hover.setAttribute('visibility', 'hidden');
    if (tip) tip.hidden = true;
  }

  function placeTip(x) {
    if (!tip || !svg || !model) return;
    const svgBox = svg.getBoundingClientRect();
    const mountBox = mount.getBoundingClientRect();
    const k = svgBox.width / model.width;
    const left = svgBox.left - mountBox.left + x * k;
    const half = tip.offsetWidth / 2;
    const maxLeft = Math.max(half + 4, mount.clientWidth - half - 4);
    tip.style.left = clamp(left, half + 4, maxLeft) + 'px';
    let top = 4;
    if (pointerY != null) {
      top = clamp(pointerY - tip.offsetHeight - 12, 4, Math.max(4, mount.clientHeight - tip.offsetHeight - 4));
    }
    tip.style.top = top + 'px';
  }

  function updateHover() {
    if (!dom || !model || model.empty || !model.times.length) {
      hideHover();
      return;
    }
    const idx = nearestIndex(model.times, hoverT == null ? 0 : hoverT);
    if (idx < 0) {
      hideHover();
      return;
    }
    const t = model.times[idx];
    const x = xAt(model, t, frameXMax);
    dom.hover.setAttribute('visibility', 'visible');
    dom.hline.setAttribute('x1', x.toFixed(1));
    dom.hline.setAttribute('x2', x.toFixed(1));
    const parts = [formatTime(t)];
    for (let i = 0; i < model.lanes.length; i++) {
      const lane = model.lanes[i];
      const v = model.values[lane.key][idx];
      const dot = dom.dots[lane.key];
      if (v == null) {
        if (dot) dot.setAttribute('visibility', 'hidden');
        continue;
      }
      if (dot) {
        dot.setAttribute('cx', x.toFixed(1));
        dot.setAttribute('cy', yAt(lane, v).toFixed(1));
        dot.setAttribute('visibility', 'visible');
      }
      parts.push(formatCurrent(lane, v));
    }
    if (tip) {
      tip.textContent = parts.join(' · ');
      tip.hidden = false;
      placeTip(x);
    }
  }

  function pointerTime(event) {
    if (!model || model.empty) return null;
    const box = svg.getBoundingClientRect();
    if (!(box.width > 0)) return null;
    const vx = (event.clientX - box.left) / box.width * model.width;
    const frac = clamp((vx - model.plotX0) / (model.plotX1 - model.plotX0), 0, 1);
    return frac * frameXMax;
  }

  function onPointer(event) {
    const t = pointerTime(event);
    if (t == null) return;
    hoverT = t;
    pointerY = event.clientY - mount.getBoundingClientRect().top;
    updateHover();
  }

  function onLeave() {
    hideHover();
  }

  function onKey(event) {
    if (!model || model.empty) return;
    const step = Math.max(1, frameXMax / 100);
    const big = step * 10;
    let t = hoverT == null ? 0 : hoverT;
    switch (event.key) {
      case 'ArrowRight': t += event.shiftKey ? big : step; break;
      case 'ArrowLeft': t -= event.shiftKey ? big : step; break;
      case 'PageUp': t += big; break;
      case 'PageDown': t -= big; break;
      case 'Home': t = 0; break;
      case 'End': t = frameXMax; break;
      default: return;
    }
    event.preventDefault();
    hoverT = clamp(t, 0, frameXMax);
    pointerY = null;
    updateHover();
  }

  function bindSvg() {
    if (!svg || !bound) return;
    Object.keys(bound).forEach(function (evt) {
      svg.addEventListener(evt, bound[evt]);
    });
  }

  function cancelFrame() {
    if (raf != null && typeof cancelAnimationFrame === 'function') cancelAnimationFrame(raf);
    raf = null;
  }

  function onFrame() {
    raf = null;
    if (!active || !running || !svg || !model || model.empty) return;
    applyFrame(liveNow(true));
    if (typeof requestAnimationFrame === 'function') raf = requestAnimationFrame(onFrame);
  }

  function syncLoop() {
    const want = active && running && !!svg && !!model && !model.empty && typeof requestAnimationFrame === 'function';
    if (want) {
      if (raf == null) raf = requestAnimationFrame(onFrame);
    } else {
      cancelFrame();
    }
  }

  function setActive(on) {
    active = !!on;
    if (!active) {
      cancelFrame();
      displayMs = null;
      hideHover();
    }
    syncLoop();
  }

  function attach(el) {
    detach();
    mount = el;
    if (!mount) return;
    svg = svgEl('svg', { role: 'img', tabindex: '0', preserveAspectRatio: 'xMidYMid meet' });
    tip = document.createElement('div');
    tip.className = 'live-chart-tip';
    tip.setAttribute('role', 'status');
    tip.hidden = true;
    mount.replaceChildren(svg, tip);
    bound = { pointermove: onPointer, pointerleave: onLeave, keydown: onKey, blur: onLeave };
    bindSvg();
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(function () { refresh(); });
      observer.observe(mount);
    } else {
      window.addEventListener('resize', refresh);
    }
  }

  function detach() {
    cancelFrame();
    if (observer) {
      observer.disconnect();
      observer = null;
    } else if (typeof window !== 'undefined') {
      window.removeEventListener('resize', refresh);
    }
    if (svg && bound) {
      Object.keys(bound).forEach(function (evt) {
        svg.removeEventListener(evt, bound[evt]);
      });
    }
    bound = null;
    svg = null;
    tip = null;
    mount = null;
    dom = null;
    model = null;
    modelSig = '';
    lastSamples = [];
    lastLive = {};
    lastLaps = [];
    unitsMode = 'metric';
    hoverT = null;
    pointerY = null;
    active = false;
    running = false;
    timerMs = null;
    displayMs = null;
    frameXMax = MIN_WINDOW;
  }

  function render(samples, live, opts) {
    lastSamples = Array.isArray(samples) ? samples : [];
    lastLive = live || {};
    const o = opts || {};
    if (o.laps != null) lastLaps = lapEnds(o.laps);
    if (o.active != null) active = !!o.active;
    if (o.running != null) running = !!o.running;
    if (number(o.timerMs) != null) {
      timerMs = o.timerMs;
      renderTimerMs = o.timerMs;
      renderWall = nowWall();
    }
    if (o.units != null) unitsMode = isImperial(o.units) ? 'imperial' : 'metric';
    if (!svg || !mount) {
      syncLoop();
      return;
    }
    const size = measure();
    if (!size) {
      syncLoop();
      return;
    }
    const count = lastSamples.length;
    if (!count) displayMs = null;
    const first = count ? number(lastSamples[0].ts) : null;
    const last = count ? number(lastSamples[count - 1].ts) : null;
    const lapSig = lastLaps.length ? '|laps:' + lastLaps.join(',') : '|laps';
    const sig = size.w + 'x' + size.h + '|' + count + '|' + first + '|' + last + '|' + unitsMode + lapSig;
    if (sig !== modelSig) {
      modelSig = sig;
      model = build(lastSamples, size.w, size.h, unitsMode, lastLaps);
      drawModel();
    }
    updateCurrent();
    applyFrame(liveNow(false));
    syncLoop();
  }

  function refresh() {
    if (!svg || !mount) return;
    // Force a fresh measurement; the signature changes if the box moved.
    render(lastSamples, lastLive);
  }

  return {
    SERIES: SERIES,
    timeline: timeline,
    niceStep: niceStep,
    niceTimeMax: niceTimeMax,
    chartXMax: chartXMax,
    timeTicks: timeTicks,
    yDomain: yDomain,
    decimate: decimate,
    lapMarks: lapMarks,
    lapDistances: lapDistances,
    build: build,
    formatTime: formatTime,
    xAt: xAt,
    yAt: yAt,
    attach: attach,
    detach: detach,
    render: render,
    refresh: refresh,
    setActive: setActive,
    hideHover: hideHover,
  };
});
