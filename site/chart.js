// Measurement charts, shared by the app (app.js) and the trainee page (t.js).
// One small line chart per measurement, each with its own scale: kg and cm, or
// an arm and a waist, never share an axis. Touch, hover or use the arrow keys to
// read any date; the tables next to the charts hold the same numbers.
(() => {
  'use strict';
  const esc = s => String(s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  const day = d => { const [y, m, dd] = d.split('-').map(Number); return Date.UTC(y, m - 1, dd) / 864e5; };
  const nice = (d, year) => { const [y, m, dd] = d.split('-').map(Number); return new Date(y, m - 1, dd).toLocaleDateString('en-US', {month:'short', day:'numeric', year:year ? 'numeric' : undefined}); };
  const one = v => String(Math.round(v * 10) / 10);
  const W = 160, H = 92, L = 26, R = 8, T = 8, B = 8;

  // Three round gridlines around the data. At least 2 units tall, so a change
  // of 0.2 cm doesn't look like a cliff.
  function scale(ys) {
    const min = Math.min(...ys), max = Math.max(...ys);
    for (const step of [1, 2, 5, 10, 20, 50, 100, 200]) {
      const lo = Math.floor(min / step) * step;
      if (lo + 2 * step >= max) return [lo, lo + step, lo + 2 * step];
    }
    return [0, 200, 400];
  }

  function chart([key, name, unit], list) {
    const pts = list.filter(m => m[key] != null).map(m => [m.date, Number(m[key])]).sort((a, b) => a[0] < b[0] ? -1 : 1);
    if (pts.length < 2) return '';
    const first = pts[0], last = pts[pts.length - 1], t0 = day(first[0]), span = day(last[0]) - t0, g = scale(pts.map(p => p[1]));
    const x = d => L + (W - L - R) * (day(d) - t0) / span, y = v => T + (H - T - B) * (1 - (v - g[0]) / (g[2] - g[0]));
    const xy = pts.map(p => [+x(p[0]).toFixed(1), +y(p[1]).toFixed(1)]), end = xy[xy.length - 1];
    const diff = Math.round((last[1] - first[1]) * 10) / 10, year = first[0].slice(0, 4) !== last[0].slice(0, 4);
    const now = one(last[1]) + ' ' + unit, since = (diff > 0 ? '+' : diff < 0 ? '−' : '±') + Math.abs(diff) + ' since ' + nice(first[0], year);
    const data = pts.map((p, i) => [xy[i][0], xy[i][1], one(p[1]) + ' ' + unit, nice(p[0], year)]);
    return `<div class="pt-chart" data-pts="${esc(JSON.stringify(data))}" data-now="${esc(now)}" data-since="${esc(since)}" tabindex="0" role="img"
        aria-label="${esc(`${name}: ${now} on ${nice(last[0], true)}, ${since}`)}" style="min-width:0;touch-action:pan-y;-webkit-user-select:none;user-select:none">
      <div style="font-size:13px;color:var(--mute)">${esc(name)}</div>
      <div data-v style="font-weight:600">${esc(now)}</div><div data-d style="font-size:12px;color:var(--mute)">${esc(since)}</div>
      <svg viewBox="0 0 ${W} ${H}" width="100%" aria-hidden="true" style="display:block;margin-top:4px">` +
      g.map(v => `<line x1="${L}" x2="${W - R}" y1="${y(v)}" y2="${y(v)}" style="stroke:var(--line)"/><text x="${L - 5}" y="${y(v) + 3}" text-anchor="end" style="fill:var(--mute);font-size:9px">${v}</text>`).join('') +
      `<line data-x x1="0" x2="0" y1="${T}" y2="${H - B}" style="stroke:var(--mute);display:none"/>
      <path d="${xy.map((p, i) => (i ? 'L' : 'M') + p[0] + ' ' + p[1]).join(' ')}" style="fill:none;stroke:var(--brand);stroke-width:2;stroke-linejoin:round;stroke-linecap:round"/>
      <circle data-dot cx="${end[0]}" cy="${end[1]}" r="4" style="fill:var(--brand);stroke:var(--card);stroke-width:2"/></svg>
      <div style="display:flex;justify-content:space-between;font-size:11px;color:var(--mute);padding-left:${L / W * 100}%"><span>${esc(nice(first[0]))}</span><span>${esc(nice(last[0]))}</span></div></div>`;
  }

  // fields: [[key, name, unit], ...]; list: [{date, <key>: number or null}, ...] in any order.
  function charts(fields, list) {
    const h = fields.map(f => chart(f, list)).filter(Boolean);
    return h.length ? `<div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(140px,1fr));gap:16px 14px;margin-top:12px">${h.join('')}</div>` : '';
  }

  // Shows point i of a chart, or its latest value again when i is null.
  function show(el, i) {
    const pts = JSON.parse(el.dataset.pts), p = pts[i === null ? pts.length - 1 : i], line = el.querySelector('[data-x]'), dot = el.querySelector('[data-dot]');
    el.querySelector('[data-v]').textContent = p[2];
    el.querySelector('[data-d]').textContent = i === null ? el.dataset.since : p[3];
    dot.setAttribute('cx', p[0]); dot.setAttribute('cy', p[1]);
    line.setAttribute('x1', p[0]); line.setAttribute('x2', p[0]);
    line.style.display = i === null ? 'none' : '';
    if (i === null) delete el.dataset.i; else el.dataset.i = i;
  }
  let active = null;
  const reset = () => { if (active && active.isConnected) show(active, null); active = null; };
  function point(ev) {
    const el = ev.target.closest && ev.target.closest('.pt-chart');
    if (el !== active) reset();
    if (!el) return;
    active = el;
    const box = el.querySelector('svg').getBoundingClientRect(), at = (ev.clientX - box.left) / box.width * W, pts = JSON.parse(el.dataset.pts);
    let best = 0;
    pts.forEach((p, i) => { if (Math.abs(p[0] - at) < Math.abs(pts[best][0] - at)) best = i; });
    show(el, best);
  }
  document.addEventListener('pointerdown', point);
  document.addEventListener('pointermove', point);
  document.addEventListener('keydown', ev => {
    const el = ev.target.closest && ev.target.closest('.pt-chart');
    if (!el || (ev.key !== 'ArrowLeft' && ev.key !== 'ArrowRight')) return;
    ev.preventDefault();
    if (el !== active) reset();
    active = el;
    const n = JSON.parse(el.dataset.pts).length, i = el.dataset.i === undefined ? n - 1 : Number(el.dataset.i) + (ev.key === 'ArrowLeft' ? -1 : 1);
    show(el, Math.max(0, Math.min(n - 1, i)));
  });
  document.addEventListener('focusout', reset);
  window.ptCharts = charts;
})();
