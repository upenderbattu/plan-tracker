(async () => {
'use strict';

/* ---------- constants ---------- */
const KEY = 'plan_tracker_v1';
// The plan itself (food table, meals, supplements, weekly schedule, protein
// rotation, default targets) lives in plan.json, shared with the server's Claude
// connector (api/plan.go). sw.js caches it, so the app still starts offline.
const PLAN = await (await fetch('plan.json')).json();
const F = PLAN.foods, MEALS = PLAN.meals, SUPPS = PLAN.supplements, TRAIN = PLAN.training,
  LIGHT_DAYS = PLAN.lightDays, DEFAULTS = PLAN.defaults, WEEK = PLAN.week, ROTATION = PLAN.rotation,
  SHOP = PLAN.shop, LIB = PLAN.library || [];
const BF = MEALS.find(m => m.id === 'bf'), OPTS = (BF && BF.options) || [];

/* ---------- small helpers ---------- */
const $ = s => document.querySelector(s);
const esc = s => String(s == null ? '' : s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const fmt = (n, d = 0) => Number(n).toLocaleString('en-US', {minimumFractionDigits:d, maximumFractionDigits:d});
const pad = n => String(n).padStart(2, '0');
const ymd = dt => dt.getFullYear() + '-' + pad(dt.getMonth() + 1) + '-' + pad(dt.getDate());
const today = () => ymd(new Date());
const parse = s => { const [y, m, d] = s.split('-').map(Number); return new Date(y, m - 1, d); };
const addDays = (s, n) => { const d = parse(s); d.setDate(d.getDate() + n); return ymd(d); };
const num = v => { const n = parseFloat(v); return isFinite(n) ? n : null; };
const sum = a => a.reduce((x, y) => x + y, 0);
const avg = a => a.length ? sum(a) / a.length : null;
const uid = () => Date.now().toString(36) + Math.random().toString(36).slice(2, 6);

/* ---------- storage ---------- */
let storageOK = true;
function fresh() { return {settings:{...DEFAULTS}, days:{}, plan:{}, lastExport:null}; }
function load() {
  try {
    const raw = localStorage.getItem(KEY);
    if (raw) {
      const o = JSON.parse(raw);
      return {settings:{...DEFAULTS, ...(o.settings || {})}, days:o.days || {}, plan:o.plan || {}, lastExport:o.lastExport || null};
    }
  } catch (e) { storageOK = false; }
  return fresh();
}
function persist() { try { localStorage.setItem(KEY, JSON.stringify(S)); } catch (e) { storageOK = false; } }
function save() { persist(); if (Y) markDirty(); }

let S = load();

/* ---------- sync with your server (step 5) ---------- */
// This device stays the working copy and keeps working offline. Every save()
// marks the days that changed as "dirty" with the edit time; sync() sends those
// and brings back whatever other devices changed (api/sync.go). A day edited on
// two devices is merged here (mergeDay), so neither loses what it logged. Sync
// state lives next to the data, under its own key.
const SYNC_KEY = 'plan_tracker_sync_v1';
const OLD = 1; // first upload from a device: marked ancient, so it never overwrites the server's copy of a day
function hash(str) {
  let h = 0x811c9dc5;
  for (let i = 0; i < str.length; i++) { h ^= str.charCodeAt(i); h = Math.imul(h, 0x01000193); }
  return (h >>> 0).toString(36) + '.' + str.length.toString(36);
}
const hashOf = v => hash(JSON.stringify(v));
// revs[d]: the server's revision of a day this device last saw. base[d]: for an
// edited day, that revision and its content before the edit. tried[d]: hashes
// of what was sent since, to recognise it when the answer to a push got lost.
function freshSync() { return {cursor:0, dirty:{}, hashes:{}, revs:{}, base:{}, tried:{}, pdirty:{}, phashes:{}, sdirty:0, shash:hashOf(S.settings), last:0, status:'idle'}; }
function loadSync() {
  try {
    const o = JSON.parse(localStorage.getItem(SYNC_KEY));
    if (o && typeof o.cursor === 'number' && o.dirty && o.hashes) { o.pdirty = o.pdirty || {}; o.phashes = o.phashes || {}; o.revs = o.revs || {}; o.base = o.base || {}; o.tried = o.tried || {}; return o; }
  } catch (e) { /* fall through */ }
  const o = freshSync(); // first run on this device: everything here goes up, marked old
  for (const d in S.days) { o.dirty[d] = OLD; o.hashes[d] = hashOf(S.days[d]); }
  if (Object.keys(S.days).length) o.sdirty = OLD;
  return o;
}
let Y = loadSync();
// The synced content of each day, as text; it becomes base[d] when the day is edited.
let shadow = {};
for (const d in S.days) if (!Y.dirty[d] && Y.hashes[d] === hashOf(S.days[d])) shadow[d] = JSON.stringify(S.days[d]);
function saveSync() { try { localStorage.setItem(SYNC_KEY, JSON.stringify(Y)); } catch (e) { storageOK = false; } }
function markDirty() {
  const now = Date.now();
  for (const d in S.days) {
    const h = hashOf(S.days[d]);
    if (Y.hashes[d] === h) continue;
    if (!Y.dirty[d]) Y.base[d] = {rev:Y.revs[d] || 0, data:shadow[d] ? JSON.parse(shadow[d]) : null};
    Y.hashes[d] = h; Y.dirty[d] = now;
  }
  for (const d in S.plan) for (const m in S.plan[d]) {
    const k = d + '|' + m, h = hashOf(S.plan[d][m]);
    if (Y.phashes[k] !== h) { Y.phashes[k] = h; Y.pdirty[k] = now; }
  }
  const sh = hashOf(S.settings);
  if (Y.shash !== sh) { Y.shash = sh; Y.sdirty = now; }
  saveSync(); scheduleSync(1500);
}
const pending = () => Object.keys(Y.dirty).length + Object.keys(Y.pdirty).length + (Y.sdirty ? 1 : 0);
// Plan changes ("no fish today: tofu at lunch"), made by the Claude connector
// (api/mcp.go) or here ("Back to plan" writes {}). Their own rows, apart from
// the day log, so a plan change never overwrites meals logged on another device.
const planChange = (d, m) => S.plan[d] && S.plan[d][m];
const changedMeal = (d, m) => { const c = planChange(d, m); return c && c.items && c.items.length ? c : null; };

// JSON with sorted keys: Postgres stores keys in its own order.
const canon = v => JSON.stringify(v, (k, x) => x && typeof x === 'object' && !Array.isArray(x) ? Object.fromEntries(Object.keys(x).sort().map(q => [q, x[q]])) : x);
// Three-way merge of one value: a side that did not change it since `base`
// gives way to the side that did; if both did, the newer edit wins.
function merge3(base, mine, theirs, mineNewer) {
  const b = canon(base), m = canon(mine), t = canon(theirs);
  return m === t || m === b ? theirs : t === b ? mine : mineNewer ? mine : theirs;
}
function mergeMap(base, mine, theirs, mineNewer) {
  const out = {};
  for (const k of new Set([...Object.keys(theirs), ...Object.keys(mine)])) {
    const v = merge3(base[k], mine[k], theirs[k], mineNewer);
    if (v !== undefined) out[k] = v;
  }
  return out;
}
// Merges a day edited here and on another device. Food entries merge one by one
// (by id), so do supplements and marks; other fields as a whole. The same food
// added on both devices (the same meal ticked twice) counts once.
function mergeDay(base, mine, theirs, mineNewer) {
  const b = base || {}, byId = day => Object.fromEntries((day.entries || []).map(e => ['e' + (e.id || canon(e)), e]));
  const out = mergeMap(b, mine, theirs, mineNewer), eb = byId(b), em = byId(mine), et = byId(theirs);
  const food = e => canon({...e, id:0});
  const added = Object.keys(et).filter(k => !eb[k] && !em[k]).map(k => food(et[k]));
  for (const k of Object.keys(em)) {
    const i = eb[k] || et[k] ? -1 : added.indexOf(food(em[k]));
    if (i >= 0) { added.splice(i, 1); delete em[k]; }
  }
  out.entries = Object.values(mergeMap(eb, em, et, mineNewer));
  for (const k of ['supps', 'marks']) if (mine[k] || theirs[k]) out[k] = mergeMap(b[k] || {}, mine[k] || {}, theirs[k] || {}, mineNewer);
  return out;
}
// Your own foods and saved meals (settings.foods) by id: the newer `at` wins. A
// deleted one stays as {del:1}, so another device can't bring it back. The
// server merges the same way (mergeFoods in api/sync.go).
function mergeFoods(mine, theirs) {
  const out = {...(theirs || {})};
  for (const [id, f] of Object.entries(mine || {})) if (!out[id] || f.at > out[id].at) out[id] = f;
  return out;
}
// Takes in the server's copy of one day. Returns true if the day shown changed.
function takeDay(d, sentAt) {
  const k = d.date, mine = Y.dirty[k], base = Y.base[k], local = S.days[k], at = Date.parse(d.updatedAt);
  let next = d.data;
  if (mine && local && base) {
    const landed = (Y.tried[k] || []).includes(hash(canon(d.data))); // this is our own push, so only edits made since then are new
    next = mergeDay(landed ? d.data : base.data, local, d.data, mine > at);
  } else if (mine && mine !== sentAt && mine > at) return false; // no base (first upload, import): the newer edit wins
  const clean = canon(next) === canon(d.data), diff = canon(next) !== canon(local);
  if (diff) S.days[k] = next;
  Y.hashes[k] = hashOf(S.days[k]);
  Y.revs[k] = d.rev || 0;
  shadow[k] = JSON.stringify(d.data);
  if (clean) { delete Y.dirty[k]; delete Y.base[k]; delete Y.tried[k]; }
  else { Y.base[k] = {rev:d.rev || 0, data:d.data}; Y.tried[k] = []; }
  return diff;
}

let syncing = false, syncAgain = false, syncTimer = null;
function scheduleSync(ms) { clearTimeout(syncTimer); syncTimer = setTimeout(sync, ms); }
async function sync() {
  if (syncing) { syncAgain = true; return; }
  syncing = true;
  const before = Y.status;
  let changed = false;
  try {
    for (let round = 0; round < 25; round++) {
      const dates = Object.keys(Y.dirty).filter(d => S.days[d]).slice(0, 200);
      for (const d of Object.keys(Y.dirty)) if (!S.days[d]) { delete Y.dirty[d]; delete Y.base[d]; delete Y.tried[d]; }
      const sent = {}; for (const d of dates) sent[d] = Y.dirty[d];
      const keys = Object.keys(Y.pdirty).filter(k => planChange(...k.split('|'))).slice(0, 100);
      for (const k of Object.keys(Y.pdirty)) if (!planChange(...k.split('|'))) delete Y.pdirty[k];
      const psent = {}; for (const k of keys) psent[k] = Y.pdirty[k];
      const ssent = Y.sdirty;
      const body = {
        cursor: Y.cursor,
        days: dates.map(d => ({date:d, data:S.days[d], updatedAt:new Date(sent[d]).toISOString(), ...(Y.base[d] ? {base:Y.base[d].rev} : {})})),
        changes: keys.map(k => { const [d, m] = k.split('|'); return {date:d, meal:m, data:S.plan[d][m], updatedAt:new Date(psent[k]).toISOString()}; }),
        settings: ssent ? {data:S.settings, updatedAt:new Date(ssent).toISOString()} : null,
      };
      for (const d of dates) Y.tried[d] = (Y.tried[d] || []).concat(hash(canon(S.days[d]))).slice(-20);
      saveSync();
      const r = await api('POST', '/api/sync', body);
      if (r.status === 401) { Y.status = 'login'; break; }
      if (!r.ok || !r.data) { Y.status = 'error'; break; }
      let merged = false; // a day merged with another device's edits goes up in the next round
      for (const d of r.data.days) {
        if (takeDay(d, sent[d.date])) changed = true;
        if (d.date in sent && Y.dirty[d.date]) merged = true;
      }
      for (const c of r.data.changes || []) {
        const k = c.date + '|' + c.meal, mine = Y.pdirty[k];
        if (mine && mine !== psent[k] && mine > Date.parse(c.updatedAt)) continue;
        const h = hashOf(c.data);
        if (Y.phashes[k] !== h) { (S.plan[c.date] = S.plan[c.date] || {})[c.meal] = c.data; Y.phashes[k] = h; changed = true; }
        delete Y.pdirty[k];
      }
      const st = r.data.settings;
      if (st && !(Y.sdirty && Y.sdirty !== ssent && Y.sdirty > Date.parse(st.updatedAt))) {
        // Settings: the newer side wins, except your own foods, which merge one by one.
        const next = {...DEFAULTS, ...st.data}, foods = mergeFoods(S.settings.foods, next.foods), ahead = canon(foods) !== canon(next.foods || {});
        if (ahead) next.foods = foods;
        const h = hashOf(next);
        if (Y.shash !== h) { S.settings = next; Y.shash = h; changed = true; }
        Y.sdirty = ahead ? Date.now() : 0;
      }
      Y.cursor = r.data.cursor; Y.last = Date.now(); Y.status = 'ok';
      if (changed) persist();
      saveSync();
      if (!r.data.more && !merged && !Object.keys(Y.dirty).some(d => S.days[d] && !(d in sent)) &&
        !Object.keys(Y.pdirty).some(k => !(k in psent))) break;
    }
  } catch (e) {
    Y.status = 'offline'; // fetch failed: no network or server unreachable; the changes wait here
  }
  saveSync();
  syncing = false;
  if (changed || Y.status !== before || ui.tab === 'settings') render();
  if (syncAgain) { syncAgain = false; scheduleSync(500); }
}
const ui = {tab:'plan', date:today(), pick:null, mark:null, msg:'', fp:null, ed:null, nf:null, cal:''};   // while open: fp the food picker, ed the food being changed, nf your own food being typed in, cal the month (YYYY-MM)

// Your own body measurements live in the day log (synced like everything else),
// apart from the trainees' (api/measurements.go). Weight has its own chart.
const BODY = [['waist', 'Waist', 'cm'], ['chest', 'Chest', 'cm'], ['hips', 'Hips', 'cm'], ['arm', 'Arm', 'cm'], ['thigh', 'Thigh', 'cm']];
const blank = () => ({entries:[], supps:{}, water:0, weight:'', waist:'', train:'', notes:'', marks:{}});
const getDay = d => S.days[d] || blank();
const edit = (d, fn) => { if (!S.days[d]) S.days[d] = blank(); fn(S.days[d]); save(); };

/* ---------- calculations ---------- */
function totals(day) {
  const t = {k:0, p:0, c:0, f:0, s:0, fi:0};
  for (const e of day.entries) for (const key in t) t[key] += e[key] || 0;
  return t;
}
// The day's training: what was logged, else what the plan has. It decides the
// calorie target, everywhere.
const trainingOf = d => getDay(d).train || WEEK[parse(d).getDay()].train;
const isLight = d => LIGHT_DAYS.includes(trainingOf(d));
const kcalTarget = d => S.settings.kcal - (isLight(d) ? S.settings.rest : 0);
// How complete a day's food log is: '' nothing logged, 'open' today (still being
// eaten), 'part' half-logged, 'full'. Only full days count in averages. A past day
// under 60% of its calories is taken as half-logged; day.full ('y' or 'n') is
// your own say. The connector follows the same rule (incomplete() in api/review.go).
const FULL_MIN = .6;
function dayState(d) {
  const day = getDay(d);
  if (!day.entries.length) return '';
  if (d >= today()) return 'open';
  if (day.full) return day.full === 'y' ? 'full' : 'part';
  return totals(day).k < kcalTarget(d) * FULL_MIN ? 'part' : 'full';
}
function dayStats(d) {
  const day = S.days[d];
  if (!day) return null;
  const t = totals(day);
  return {d, t, day, logged: day.entries.length > 0};
}
function lastDays(n, end) {
  const out = [];
  for (let i = n - 1; i >= 0; i--) out.push(addDays(end, -i));
  return out;
}
function weightsIn(dates) {
  return dates.map(d => num(getDay(d).weight)).filter(v => v !== null);
}

/* ---------- views ---------- */
function bar(label, val, target, unit, opts = {}) {
  const pct = target ? Math.min(100, Math.round(val / target * 100)) : 0;
  let cls = '';
  if (opts.limit) cls = val > target ? 'bad' : (val > target * .85 ? 'warn' : '');
  else if (opts.kcal) cls = val > target * 1.1 ? 'bad' : '';
  const d = opts.d || 0;
  return `<div class="m"><div class="row between small"><span>${label}</span><span class="mute">${fmt(val, d)} / ${fmt(target, d)} ${unit}</span></div><div class="bar ${cls}"><i style="width:${pct}%"></i></div></div>`;
}

/* ---------- Plan tab ---------- */
const mins = t => { const [h, m] = t.split(':').map(Number); return h * 60 + m; };
const clock = t => { let [h, m] = t.split(':').map(Number); const ap = h < 12 ? 'am' : 'pm'; h = h % 12 || 12; return h + ':' + pad(m) + ' ' + ap; };
const isRestPlan = d => !!WEEK[parse(d).getDay()].rest;
// plan.json periods: a date range that moves the wake-up time and swaps plan foods (e.g. no rice).
const PERIODS = PLAN.periods || [];
const periodOf = d => PERIODS.find(q => d >= q.from && d <= q.to);
function weekOf(d) {
  const w = WEEK[parse(d).getDay()], q = periodOf(d);
  return q && q.wake ? {...w, wake:q.wake} : w;
}

// Foods for a meal. From the Plan tab on a rest day the plan's cut applies:
// no banana in the shake and 100 g instead of 150 g of rice/quinoa at lunch.
function mealFoods(m, d, choice, fromPlan) {
  let ids = m.base.slice();
  if (fromPlan && isRestPlan(d)) ids = ids.filter(id => id !== 'banana').map(id => id === 'rice' ? 'rice100' : id);
  const q = periodOf(d);
  if (q && q.swap) ids = ids.map(id => q.swap[id] || id);
  return choice ? ids.concat([choice]) : ids;
}

// The day's timeline. Each item lists what "done" means: a meal, supplements, water, training.
function planItems(d) {
  const w = weekOf(d), r = ROTATION[parse(d).getDay()];
  const it = [];
  it.push({id:'wake', t:w.wake, title:'Wake up', detail:'500 ml water, then 1 tsp haleem seeds in 300 ml warm water with half a lemon. Weigh yourself after the toilet, before water.', supps:['haleem'], water:800, weight:true});
  if (w.sham) it.push({id:'sham', t:w.sham, title:'Shambhavi', detail:'About 21 min on an empty stomach. Until initiation: 10 min sitting with attention on the breath.', info:true});
  if (w.shake) it.push({id:'shake', t:w.shake, title:'Pre-workout shake', detail:w.rest ? 'Rest day: no banana.' : 'Shake the whey and collagen in water.', meal:'pre'});
  it.push({id:'train', t:w.trainAt, title:w.train, detail:w.trainNote || 'Class as programmed.', train:w.train});
  it.push({id:'oral', t:'8:30', title:'Brush and scrape tongue', detail:'At least 30 min after the lemon water.', info:true});
  it.push({id:'bf', t:'9:00', title:'Breakfast + supplements', detail:'Then D3 + K2, vitamin C, plant sterols 1 g.', meal:'bf', supps:['d3k2', 'vitc', 'ster1']});
  it.push({id:'psy1', t:'11:00', title:'Psyllium', detail:'5 g in 300 ml water, 2 h away from other supplements.', supps:['psy1']});
  it.push({id:'lunch', t:'12:00', title:'Lunch: ' + r[1], detail:'Then a 10-minute walk.', meal:'lunch', choice:r[0]});
  it.push({id:'psy2', t:'16:30', title:'Psyllium', detail:'5 g in 300 ml water.', supps:['psy2']});
  it.push({id:'dinner', t:'17:00', title:'Dinner: ' + r[3], detail:'Plant sterols 1 g with it.', meal:'dinner', choice:r[2], supps:['ster2']});
  it.push({id:'night', t:'21:00', title:'Golden milk + night supplements', detail:'Soy milk with turmeric, black pepper, cinnamon. Then ZMO, magnesium bisglycinate, ashwagandha.', meal:'night', supps:['zmo', 'mg', 'ash']});
  it.push({id:'pm', t:'21:15', title:'Floss, brush, scrape; skin routine', detail:'Retinoid on dry skin, then moisturizer. Minoxidil on the scalp.', info:true});
  it.push({id:'sleep', t:'21:30', title:'Lights out', detail:'Screens off at 8:45 pm.', info:true});
  if (!w.shake && changedMeal(d, 'pre')) it.push({id:'shake', t:w.trainAt, title:'Pre-workout', detail:'', meal:'pre'});
  for (const x of it) {
    const c = x.meal && changedMeal(d, x.meal);
    if (x.meal && !c) {
      const m = MEALS.find(q => q.id === x.meal);
      x.ing = (x.choice ? [x.choice] : []).concat(mealFoods(m, d, null, true)).map(id => F[id].n);
    }
    if (!c) continue;
    x.changed = c; x.choice = null;
    const o = c.opt && OPTS.find(q => q.id === c.opt);
    if (o) {
      x.opt = o.id;
      x.title = 'Breakfast: ' + o.name + (c.adj ? ' (adjusted)' : '');
      x.ing = c.items.map(i => i.name + (i.est ? ' (estimate)' : ''));
      x.how = o.detail;
      x.detail = (c.adj ? 'Adjusted: ' + c.adj + '. ' : '') + 'Then D3 + K2, vitamin C, plant sterols 1 g.';
      continue;
    }
    x.title = c.adj && !c.from ? x.title + ' (rebalanced)' : mealName(x.meal) + ' (changed)';
    x.ing = c.items.map(i => i.name + (i.est ? ' (estimate)' : ''));
    x.how = null;
    x.detail = ((c.adj ? 'Why: ' + c.adj + '.' : c.note ? c.note + '.' : '') + (x.supps ? ' Supplements as usual.' : '')).trim();
  }
  return it.sort((a, b) => mins(a.t) - mins(b.t));
}

// "Tofu, 200 g" -> name left, amount right, one ingredient per line.
function ingList(a) {
  if (!a || !a.length) return '';
  return '<ul class="ing">' + a.map(s => {
    const k = s.lastIndexOf(', '), amt = k > 0 && /\d/.test(s.slice(k + 2)) ? s.slice(k + 2) : '';
    return `<li><span>${esc(amt ? s.slice(0, k) : s)}</span>${amt ? `<span class="mute">${esc(amt)}</span>` : ''}</li>`;
  }).join('') + '</ul>';
}

const mealName = id => MEALS.find(x => x.id === id).name;

// Marks: a plan step marked missed or partly done, with a note on why, in
// day.marks[itemId] = {s:'missed'|'partly'|'', n:note}. Claude reads them
// through get_week_review (api/review.go) to plan around what keeps slipping.
const MARK_LABEL = {missed:'Missed', partly:'Partly'};
const markOf = (day, id) => { const m = day.marks && day.marks[id]; return m && (m.s || m.n) ? m : null; };
function setMark(d, id, fn) {
  edit(d, day => {
    day.marks = day.marks || {};
    const m = Object.assign({s:'', n:''}, day.marks[id]);
    fn(m);
    if (m.s || m.n) day.marks[id] = m; else delete day.marks[id];
  });
}
function itemDone(day, x) {
  if (x.info) return false;
  if (x.meal && !day.entries.some(e => e.meal === mealName(x.meal))) return false;
  if (x.supps && !x.supps.every(s => day.supps[s])) return false;
  if (x.train && day.train !== x.train) return false;
  return true;
}

function setSupp(d, id, on) {
  const x = SUPPS.find(q => q.id === id);
  d.supps[id] = on;
  if (x.food) {
    d.entries = d.entries.filter(e => e.src !== id);
    if (on) { const f = F[x.food]; d.entries.push({id:uid(), meal:'Psyllium', name:f.n, k:f.k, p:f.p, c:f.c, f:f.f, s:f.s, fi:f.fi, src:id}); }
  }
}

// One tap logs everything in an item; a second tap undoes it.
function togglePlanItem(itemId) {
  const x = planItems(ui.date).find(q => q.id === itemId);
  if (!x || x.info) return;
  const done = itemDone(getDay(ui.date), x);
  edit(ui.date, d => {
    if (!done && d.marks && d.marks[itemId] && d.marks[itemId].s === 'missed') d.marks[itemId].s = '';
    if (x.supps) for (const s of x.supps) setSupp(d, s, !done);
    if (x.water) d.water = Math.max(0, d.water + (done ? -x.water : x.water));
    if (x.train) d.train = done ? '' : x.train;
    if (x.meal) {
      const name = mealName(x.meal);
      if (done) d.entries = d.entries.filter(e => e.meal !== name);
      else if (!d.entries.some(e => e.meal === name)) {
        if (x.changed) for (const i of x.changed.items)
          d.entries.push({id:uid(), meal:name, name:i.name + (i.est ? ' (estimate)' : ''), k:+i.k || 0, p:+i.p || 0, c:+i.c || 0, f:+i.f || 0, s:+i.s || 0, fi:+i.fi || 0, src:null});
        else for (const id of mealFoods(MEALS.find(m => m.id === x.meal), ui.date, x.choice, true)) {
          const f = F[id];
          d.entries.push({id:uid(), meal:name, name:f.n, k:f.k, p:f.p, c:f.c, f:f.f, s:f.s, fi:f.fi, src:null});
        }
      }
    }
  });
}

// "Ask Claude": the chat runs in your own Claude plan and changes the plan
// through the Plan Tracker connector (api/mcp.go); the change shows here after
// the next sync. With a chat link set in Settings (S.settings.claudeChat), a
// tap copies the question and opens that chat (claude.ai can't pre-type into
// an existing chat); without one it opens a new chat with the question typed.
// Only the date and the question go in a link, never logged data.
const CHAT_RE = /^https:\/\/claude\.ai\/chat\/[0-9a-f-]{36}$/;
const claudeChat = () => CHAT_RE.test(S.settings.claudeChat || '') ? S.settings.claudeChat : '';
function askClaude(d) {
  const day = parse(d).toLocaleDateString('en-US', {weekday:'long', month:'short', day:'numeric'}) + ` (${d})`;
  const asks = [
    ['Veg day', `Using Plan Tracker: no non-veg on ${day}. Change the meals on my plan that have meat, fish or eggs, and keep protein close to my target.`],
    ['Swap a meal', `Using Plan Tracker: show my plan for ${day} and suggest a swap for one meal. Ask me which meal before changing anything.`],
    ['How am I doing?', `Using Plan Tracker: compare what I logged on ${day} with my plan and targets. What should I eat for the rest of the day?`],
    ['Weekly review', `Using Plan Tracker: run get_week_review for the 7 days up to ${day}. Summarize what I ate as planned, what I missed or only partly did and my notes on why, and spot patterns. Then suggest changes to my plan for the next 7 days that I can actually stick to. Ask me before changing anything.`],
  ];
  const chat = claudeChat();
  const link = q => chat ? `href="${esc(chat)}" data-act="askc" data-q="${esc(q)}"` : `href="https://claude.ai/new?q=${encodeURIComponent(q)}"`;
  return `<div class="card"><div class="mute small">${chat ? 'Ask Claude: copies the question and opens your Claude chat. Paste it there and send.' : 'Ask Claude (opens a new Claude chat; set your chat link in Settings to use one chat)'}</div><div class="chips">` +
    asks.map(([label, q]) => `<a class="chip" ${link(q)} target="_blank" rel="noopener">${esc(label)}</a>`).join('') +
    `</div></div>`;
}

/* ---------- Breakfast options ---------- */
// plan.json meals[bf].options; the first is the plan's own breakfast (base).
// Picking another writes a plan change {items, opt, note, by:'app'} for that
// day, so it syncs, the shopping list and Claude (get_day_plan) see it, and
// "Overnight oats" puts the plan back.
const MK = ['k', 'p', 'c', 'f', 's', 'fi'];
const r1 = v => Math.round(v * 10) / 10;
const itemOf = (id, x = 1) => { const f = F[id], o = {food:id, name:f.n}; for (const k of MK) o[k] = r1(f[k] * x); return o; };
function setBreakfast(d, id) {
  const o = OPTS.find(q => q.id === id);
  if (!o) return;
  S.plan[d] = S.plan[d] || {};
  S.plan[d].bf = id === OPTS[0].id ? {} : {items:o.foods.map(id => itemOf(id)), opt:o.id, note:o.name, by:'app'};
  save();
}

/* ---------- Rest of the day ---------- */
// Where the day is heading: logged + the plan's meals still to come (not
// logged, not marked missed) + psyllium not taken yet, against the targets.
// When it is off (protein or fiber short, calories over or under), it proposes
// changes to the meals still to come; "Apply" writes them as plan changes
// (by:'app', adj: why), which "Back to plan" undoes.
const RB = {kcalOver:150, kcalUnder:250, protein:10, fiber:5};
function dayTargets(d) {
  const st = S.settings;
  return {k:kcalTarget(d), p:st.p, c:st.c, f:st.f, s:st.s, fi:st.fi};
}
function rebalance(d) {
  const day = getDay(d), goal = dayTargets(d);
  const missed = x => { const m = markOf(day, x.id); return !!m && m.s === 'missed'; };
  const add = (t, o, x = 1) => { for (const k of MK) t[k] += (+o[k] || 0) * x; };
  const base = totals(day), rest = [];
  for (const x of planItems(d)) {
    if (x.info || missed(x)) continue;
    if (x.meal && !day.entries.some(e => e.meal === mealName(x.meal)))
      rest.push({meal:x.meal, t:x.t, name:mealName(x.meal), items:x.changed ? x.changed.items.map(i => ({...i})) : mealFoods(MEALS.find(m => m.id === x.meal), d, x.choice, true).map(id => itemOf(id)), edits:[]});
    for (const sid of x.supps || []) { const sp = SUPPS.find(q => q.id === sid); if (sp.food && !day.supps[sid]) add(base, F[sp.food]); }
  }
  const tot = () => { const t = {...base}; for (const r of all) for (const i of r.items) add(t, i); return t; };
  // A meal more than 90 min past but not logged still counts as eaten (it
  // was probably just not ticked), but only meals still ahead get changed.
  const now = new Date(), nowM = now.getHours() * 60 + now.getMinutes();
  const all = rest.splice(0), before = tot(), notes = [];
  rest.push(...all.filter(r => d !== today() || mins(r.t) >= nowM - 90));
  const first = ids => rest.find(r => ids.includes(r.meal));
  const last = ids => rest.slice().reverse().find(r => ids.includes(r.meal));
  const put = (r, id, why, x = 1) => { r.items.push(itemOf(id, x)); r.edits.push(why); };

  // Protein first: a whey scoop is the cheapest 16 g.
  let gap = goal.p - tot().p;
  if (gap > RB.protein && rest.length) {
    const n = Math.min(2, Math.ceil((gap - 4) / 16));
    for (let i = 0; i < n; i++) put(rest[Math.min(i, rest.length - 1)], 'whey', 'add whey 20 g (+16 g protein)');
  }
  // Calories over: trim carbs or fats in the meals still to come, latest meal
  // first, so the next meal (often around training) stays as planned. The
  // pre-workout banana is never cut. A half then a whole cut is one line.
  let t = tot(), over = t.k - goal.k;
  if (over > RB.kcalOver) {
    const fatsFirst = (t.f - goal.f) * 9 > (t.c - goal.c) * 4;
    const carbs = [['rice', .5, 'half the rice + quinoa'], ['rice100', .5, 'half the rice + quinoa'], ['sweetpot', .5, 'half the sweet potato'], ['bread2', .5, 'one slice of toast, not two'], ['potato', .5, 'half the potato'], ['potato100', .5, 'half the potato'], ['rice', 1, 'no rice + quinoa'], ['rice100', 1, 'no rice + quinoa'], ['potato', 1, 'no potato'], ['potato100', 1, 'no potato'], ['sweetpot', 1, 'no sweet potato']];
    const fats = [['oil14', .5, 'half the oil'], ['oil10', .5, 'half the oil'], ['walnut', 1, 'skip the walnuts'], ['avocado', 1, 'skip the avocado']];
    const cuts = fatsFirst ? fats.concat(carbs) : carbs.concat(fats);
    for (const [id, frac, why] of cuts) {
      for (const r of rest.slice().reverse()) {
        if (over <= 75) break;
        const i = r.items.findIndex(q => q.food === id && !(frac < 1 && q.half));
        if (i < 0) continue;
        const it = r.items[i], whole = frac === 1 || it.half, k = whole ? it.k : it.k * frac;
        if (whole) r.items.splice(i, 1);
        else { const h = itemOf(id, 1 - frac); h.name = F[id].n + ' (half)'; h.half = true; r.items[i] = h; }
        r.cut = r.cut || {};
        const prev = r.cut[id];
        r.cut[id] = {why, k:(prev ? prev.k : 0) + k};
        over -= k;
      }
    }
    for (const r of rest) for (const c of Object.values(r.cut || {})) r.edits.push(`${c.why} (−${fmt(c.k)} kcal)`);
    if (over > RB.kcalOver) notes.push(rest.length ? `Even so, about ${fmt(over)} kcal over: no extras for the rest of the day.` : `About ${fmt(over)} kcal over, with nothing left in the plan to trim. Tomorrow as planned; no need to make up for it.`);
  } else if (-over > RB.kcalUnder) {
    const r = first(['lunch', 'dinner']);
    const q = periodOf(d), add = (q && q.swap && q.swap.rice100) || 'rice100';
    if (r) { put(r, add, `add ${add === 'rice100' ? 'rice + quinoa 100 g' : F[add].n.replace(/ \(rest day\)$/, '').toLowerCase()} (+${fmt(F[add].k)} kcal)`); over += F[add].k; }
    const r2 = first(['bf', 'lunch', 'dinner']);
    if (-over > RB.kcalUnder && r2) put(r2, 'banana', 'add a banana (+90 kcal)');
  }
  // Fiber last, so cuts above can't leave it short: vegetables, chia, psyllium.
  let gap2 = goal.fi - tot().fi;
  if (gap2 > RB.fiber) {
    const r = first(['lunch', 'dinner']);
    if (r) { put(r, 'veg150', 'add 150 g vegetables (+4 g fiber)'); gap2 -= F.veg150.fi; }
    if (gap2 > 3 && rest.length) { put(rest[0], 'chia', 'add chia 10 g (+3 g fiber)'); gap2 -= F.chia.fi; }
    const r2 = last(['dinner', 'night']);
    if (gap2 > 3 && r2) put(r2, 'psy', 'add psyllium 5 g in a glass of water (+4 g fiber)');
  }
  for (const r of all) { delete r.cut; for (const i of r.items) delete i.half; }
  const after = tot();
  if (after.s > goal.s) notes.push(`Saturated fat is heading to ${fmt(after.s, 1)} g, over your ${fmt(goal.s)} g limit. Keep the rest of today's fat to olive oil, nuts and avocado: no cheese, paneer, butter, ghee or fried food.`);
  if (!rest.length) {
    if (goal.p - after.p > RB.protein) notes.push(`Protein is ${fmt(goal.p - after.p)} g short and the plan is done for today: a whey shake (20 g) closes 16 g of it.`);
    if (goal.fi - after.fi > RB.fiber) notes.push(`Fiber is ${fmt(goal.fi - after.fi)} g short: an apple (4 g) or a glass of water with 5 g psyllium (4 g) helps.`);
  }
  return {goal, before, after, changes:rest.filter(r => r.edits.length), notes};
}
function applyRebalance(d) {
  const rb = rebalance(d);
  S.plan[d] = S.plan[d] || {};
  for (const r of rb.changes) {
    const cur = planChange(d, r.meal) || {};
    const c = {items:r.items.map(i => { const o = {name:i.name}; if (i.food) o.food = i.food; if (i.est) o.est = true; for (const k of MK) o[k] = r1(+i[k] || 0); return o; }),
      by:'app', adj:[cur.adj, r.edits.join('; ')].filter(Boolean).join('; '), note:cur.opt ? cur.note : 'Rebalanced'};
    if (cur.opt) c.opt = cur.opt;
    if (cur.from || (cur.items && cur.items.length && !cur.opt && !cur.adj)) c.from = cur.from || cur.by || 'app';   // built on someone's change, not the plan
    S.plan[d][r.meal] = c;
  }
  save();
}
function viewRebalance(d) {
  const rb = rebalance(d);
  if (!rb.changes.length && !rb.notes.length) return '';
  const g = rb.goal, line = t => `${fmt(t.k)} / ${fmt(g.k)} kcal · protein ${fmt(t.p)} / ${fmt(g.p)} g · fiber ${fmt(t.fi)} / ${fmt(g.fi)} g`;
  let h = `<div class="card" id="rb"><h2>${d === today() ? 'Rest of today' : 'Rest of ' + parse(d).toLocaleDateString('en-US', {weekday:'long'})}</h2>
    <div class="small mute">Heading for ${line(rb.before)}.</div>`;
  if (rb.changes.length) {
    h += `<div style="margin:8px 0">` + rb.changes.map(r => `<div class="small" style="margin:4px 0"><strong>${esc(r.name)}:</strong> ${esc(r.edits.join('; '))}</div>`).join('') + `</div>
      <div class="small mute">With these: ${line(rb.after)}.</div>
      <button class="primary full" data-act="rbapply" style="margin-top:8px">Apply to the plan</button>`;
  }
  h += rb.notes.map(n => `<div class="note small" style="margin-top:8px">${esc(n)}</div>`).join('');
  return h + `</div>`;
}

/* ---------- Food picker: log what you actually ate ---------- */
// Plan foods and plan.json's library (typical portions of everyday food), in
// ½ to 3 portions. Entries keep src 'lib:<id>', 'food:<id>' or 'my:<id>' for "Recent".
const FRAC = {0.5:'½', 1:'1', 1.5:'1½', 2:'2', 3:'3'};
function srcFood(key) {
  const [t, id] = String(key).split(':');
  if (t === 'lib') return LIB.find(x => x.id === id) || null;
  if (t === 'my') { const f = (S.settings.foods || {})[id]; return f && f.t === 'food' ? {...f, id, n:f.n + (f.q ? ` (${f.q})` : '')} : null; }
  return F[id] ? {id, ...F[id]} : null;
}
// Your own foods and saved meals, in settings.foods so they sync:
//   {t:'food', n: name, q: what one portion is, k, p, c, f, s, fi, at}
//   {t:'meal', n: name, items: [{key, x}], at}
// `at` is the time of the last change. Deleted ones keep their content plus
// del:1, so a saved meal that uses a deleted food still works.
const MINE_MAX = 300;
const mine = t => Object.entries(S.settings.foods || {}).filter(([, f]) => !f.del && f.t === t).map(([id, f]) => ({...f, id}))
  .sort((a, b) => a.n.localeCompare(b.n));
function putMine(id, f) {
  const all = S.settings.foods || {}, old = all[id];
  S.settings.foods = {...all, [id]:{...f, at:Math.max(Date.now(), old ? old.at + 1 : 0)}};
  save();
}
const mealItems = m => m.items.map(i => ({...i, f:srcFood(i.key)})).filter(i => i.f);
const mealSum = m => { const t = {k:0, p:0}; for (const i of mealItems(m)) { t.k += i.f.k * i.x; t.p += i.f.p * i.x; } return t; };
const sameName = (a, b) => a.trim().toLowerCase() === b.trim().toLowerCase();

// The form for a new food (in the picker) or a changed one (in Settings).
function openFood(id, name) {
  const f = id && S.settings.foods[id];
  ui.nf = {id:id || null, v:{n:f ? f.n : name || '', q:f ? f.q : '', ...Object.fromEntries(MK.map(k => [k, f ? String(f[k]) : '']))}, err:'', odd:''};
}
function viewFoodForm() {
  const nf = ui.nf, fld = (k, label) => `<div><label for="nf-${k}">${label}</label><input id="nf-${k}" inputmode="decimal" autocomplete="off" value="${esc(nf.v[k])}"></div>`;
  return `<div class="fp"><strong>${nf.id ? 'Change your food' : 'Add your own food'}</strong>
    <div style="margin-top:10px"><label for="nf-n">Name</label><input id="nf-n" maxlength="80" autocomplete="off" placeholder="Protein bar" value="${esc(nf.v.n)}"></div>
    <div style="margin-top:10px"><label for="nf-q">One portion is</label><input id="nf-q" maxlength="40" autocomplete="off" placeholder="1 bar, 60 g" value="${esc(nf.v.q)}"></div>
    <div class="small mute" style="margin-top:10px">Numbers for that one portion, from the label. Leave empty what you don't know.</div>
    <div class="grid3" style="margin-top:6px">${fld('k', 'kcal')}${fld('p', 'Protein g')}${fld('c', 'Carbs g')}${fld('f', 'Fat g')}${fld('s', 'Sat fat g')}${fld('fi', 'Fiber g')}</div>
    ${nf.err ? `<div class="badc small" role="alert" style="margin-top:8px">${esc(nf.err)}</div>` : ''}
    <div class="row" style="margin-top:10px"><button class="primary grow" data-act="nfsave">${nf.odd ? 'Save anyway' : 'Save'}</button><button class="grow" data-act="nfcancel">Cancel</button></div></div>`;
}
// Returns the id of the saved food, or null with the reason in ui.nf.err.
function saveFood() {
  const nf = ui.nf, out = {t:'food', n:nf.v.n.trim().slice(0, 80), q:nf.v.q.trim().slice(0, 40)};
  const no = msg => { nf.err = msg; nf.odd = ''; return null; };
  if (!out.n) return no('Give the food a name.');
  if (mine('food').some(f => f.id !== nf.id && sameName(f.n, out.n))) return no(`You already have a food called ${out.n}. Change it in Settings, or use another name.`);
  if (!nf.id && mine('food').length >= MINE_MAX) return no(`That is ${MINE_MAX} foods, the most the app keeps. Delete some in Settings.`);
  for (const k of MK) {
    const raw = nf.v[k].trim().replace(',', '.'), v = raw === '' ? 0 : Number(raw);
    if (!Number.isFinite(v) || v < 0 || v > 5000) return no('Use plain numbers, 0 or more.');
    out[k] = r1(v);
  }
  if (!nf.v.k.trim()) return no('Fill in the calories (kcal).');
  if (out.f && out.s > out.f) return no('Saturated fat is part of fat, so it can\'t be more than fat.');
  // A typo on the label numbers would be logged again and again: ask once.
  const adds = 4 * out.p + 4 * out.c + 9 * out.f, now = JSON.stringify(out);
  if (out.p && out.c && out.f && Math.abs(adds - out.k) > Math.max(40, .25 * out.k) && nf.odd !== now) {
    nf.err = `Check the numbers: the protein, carbs and fat add up to about ${fmt(adds)} kcal, but you typed ${fmt(out.k)}.`; nf.odd = now; return null;
  }
  const id = nf.id || uid();
  putMine(id, out); ui.nf = null;
  return id;
}
// Puts a food in the basket; one that is there already gets the next portion up.
function toBasket(key, x) {
  const sizes = Object.keys(FRAC).map(Number).sort((a, b) => a - b), b = ui.fp.basket.find(q => q.key === key);
  if (b) b.x = sizes.find(v => v >= b.x + x) || 3; else ui.fp.basket.push({key, x});
}
function saveMeal() {
  const fp = ui.fp, n = (fp.mname || '').trim().slice(0, 80);
  if (!n) { fp.merr = 'Give the meal a name.'; return; }
  const old = mine('meal').find(m => sameName(m.n, n));
  if (old && !confirm(`Replace your saved meal “${old.n}” with these foods?`)) return;
  if (!old && mine('meal').length >= MINE_MAX) { fp.merr = `That is ${MINE_MAX} meals, the most the app keeps. Delete some in Settings.`; return; }
  putMine(old ? old.id : uid(), {t:'meal', n, items:fp.basket.map(b => ({key:b.key, x:b.x}))});
  fp.mname = null; fp.merr = ''; fp.msaved = n;
}
function viewMine() {
  const foods = mine('food'), meals = mine('meal');
  const row = (m, sub, edit) => `<div class="entry"><span class="n">${esc(m.n)}<br><span class="small mute">${esc(sub)}</span></span>${edit ? `<button class="mbtn" data-act="nfedit" data-id="${m.id}" aria-label="Change ${esc(m.n)}" style="min-height:44px;padding:4px 8px">Edit</button>` : ''}<button class="x" data-act="minedel" data-id="${m.id}" aria-label="Delete ${esc(m.n)}" style="min-height:44px">×</button></div>`;
  let h = `<div class="card" id="mine"><h2>My foods and meals</h2>`;
  if (!foods.length && !meals.length) h += `<div class="small mute" style="margin-bottom:8px">Foods you add here show up when you log what you ate. To save a meal, pick two or more foods there and tap “Save as a meal”.</div>`;
  if (meals.length) h += `<div class="meal">Meals</div><div>` + meals.map(m => { const t = mealSum(m); return row(m, `${mealItems(m).map(i => i.f.n + (i.x !== 1 ? ' × ' + FRAC[i.x] : '')).join(', ')} · ${fmt(t.k)} kcal`); }).join('') + `</div>`;
  if (foods.length) h += `<div class="meal">Foods</div><div>` + foods.map(f => ui.nf && ui.nf.id === f.id ? viewFoodForm() : row(f, `${f.q ? f.q + ' · ' : ''}${fmt(f.k)} kcal · ${fmt(f.p)} g protein`, true)).join('') + `</div>`;
  if (ui.nf && !ui.nf.id) h += viewFoodForm();
  else h += `<button class="full" data-act="nfopen" style="margin-top:8px">+ Add my own food</button>`;
  if (foods.length) h += `<div class="small mute" style="margin-top:8px">A change counts from the next time you log the food. Days already logged stay as they are.</div>`;
  return h + `</div>`;
}
function recentFoods() {
  const out = [];
  for (let i = 0; i < 21 && out.length < 8; i++) {
    const day = S.days[addDays(today(), -i)];
    if (day) for (const e of day.entries.slice().reverse()) if (/^(lib|food|my):/.test(e.src || '') && srcFood(e.src) && !srcFood(e.src).del && !out.includes(e.src) && out.length < 8) out.push(e.src);
  }
  for (const f of mine('food')) if (out.length < 8 && !out.includes('my:' + f.id)) out.push('my:' + f.id);
  for (const id of ['roti', 'dal', 'whiterice', 'sabzi', 'curd', 'idli', 'dosa', 'pizza']) if (out.length < 8 && !out.includes('lib:' + id)) out.push('lib:' + id);
  return out;
}
function fpResults() {
  const q = ui.fp.q.trim().toLowerCase();
  let keys, meals = mine('meal');
  if (!q) keys = recentFoods();
  else {
    const all = mine('food').map(f => ['my:' + f.id, srcFood('my:' + f.id).n]).concat(LIB.map(l => ['lib:' + l.id, l.n]).concat(Object.keys(F).map(id => ['food:' + id, F[id].n])));
    const words = q.split(/\s+/);
    meals = meals.filter(m => words.every(w => m.n.toLowerCase().includes(w)));
    keys = all.filter(([, n]) => words.every(w => n.toLowerCase().includes(w)))
      .sort((a, b) => (a[1].toLowerCase().startsWith(q) ? 0 : 1) - (b[1].toLowerCase().startsWith(q) ? 0 : 1)).slice(0, 12).map(a => a[0]);
  }
  const row = (act, id, n, t) => `<button class="fprow" data-act="${act}" data-id="${esc(id)}"><span>${esc(n)}</span><span class="mute small">${fmt(t.k)} kcal · ${fmt(t.p)} g P</span></button>`;
  const shown = q ? meals.slice(0, 12) : meals.slice(0, 6);
  let h = '';
  if (shown.length) h += `<div class="meal">My meals</div><div>${shown.map(m => row('fpmine', m.id, m.n, mealSum(m))).join('')}</div>` +
    (meals.length > shown.length ? `<div class="small mute">Search to see your other meals.</div>` : '') + (keys.length ? '<div class="meal">Foods</div>' : '');
  if (keys.length) h += `<div>${keys.map(k => { const f = srcFood(k); return row('fpadd', k, f.n, f); }).join('')}</div>`;
  if (!h) h = `<div class="small mute">No match.</div>`;
  return h + `<button class="full" data-act="nfopen" style="margin-top:8px">+ Add ${q ? `“${esc(ui.fp.q.trim())}” as ` : ''}my own food</button>`;
}
function viewPicker(chooseMeal) {
  if (ui.nf) return viewFoodForm();
  const fp = ui.fp, tot = {k:0, p:0, fi:0};
  let h = `<div class="fp">`;
  if (chooseMeal) h += `<div class="chips" style="margin-bottom:8px">` + ['Breakfast', 'Lunch', 'Dinner', 'Snack'].map(m =>
    `<button class="chip${fp.meal === m ? ' primary' : ''}" data-act="fpmeal" data-id="${m}" aria-pressed="${fp.meal === m}">${m}</button>`).join('') + `</div>`;
  h += `<input id="fp-q" type="search" placeholder="Search: roti, dal, pizza, banana…" value="${esc(fp.q)}" autocomplete="off" aria-label="Search foods">
    <div class="small mute" style="margin:6px 0 2px">Tap what you ate, then set the portion.</div><div id="fp-res">${fpResults()}</div>`;
  if (fp.basket.length) {
    h += `<div class="meal">Logging as ${esc(fp.meal)}</div>`;
    fp.basket.forEach((b, i) => {
      const f = srcFood(b.key); tot.k += f.k * b.x; tot.p += f.p * b.x; tot.fi += f.fi * b.x;
      h += `<div class="fpb"><div class="row between"><span>${esc(f.n)}</span><button class="x" data-act="fpdel" data-id="${i}" aria-label="Remove ${esc(f.n)}">×</button></div>
        <div class="chips">` + [0.5, 1, 1.5, 2, 3].map(v => `<button class="chip${b.x === v ? ' primary' : ''}" data-act="fpport" data-id="${i}" data-n="${v}" aria-pressed="${b.x === v}" aria-label="${v} portions">${FRAC[v]}</button>`).join('') +
        `<span class="mute small" style="align-self:center">${fmt(f.k * b.x)} kcal</span></div></div>`;
    });
    h += `<div class="small" style="margin:8px 0 0">Total ${fmt(tot.k)} kcal · ${fmt(tot.p)} g protein · ${fmt(tot.fi)} g fiber</div>`;
  }
  const n = fp.basket.length;
  if (fp.mname != null) h += `<div style="margin-top:10px"><label for="sm-name">Name of this meal</label><input id="sm-name" maxlength="80" autocomplete="off" placeholder="My dal dinner" value="${esc(fp.mname)}">${fp.merr ? `<div class="badc small" role="alert" style="margin-top:6px">${esc(fp.merr)}</div>` : ''}
    <div class="row" style="margin-top:8px"><button class="grow" data-act="smsave">Save meal</button><button class="grow" data-act="smcancel">Don't save</button></div></div>`;
  else if (fp.msaved) h += `<div class="small mute" role="status" style="margin-top:8px">Saved as “${esc(fp.msaved)}”. Tap Log to log it now.</div>`;
  else if (n > 1) h += `<button class="mbtn" data-act="smopen" style="min-height:44px">Save as a meal</button>`;
  h += `<div class="row" style="margin-top:10px"><button class="primary grow" data-act="fplog"${n ? '' : ' disabled'}>Log${n ? ' ' + n + ' item' + (n === 1 ? '' : 's') : ''}</button><button class="grow" data-act="fpclose">Cancel</button></div></div>`;
  return h;
}
function logPicked() {
  const fp = ui.fp;
  edit(ui.date, d => {
    for (const b of fp.basket) {
      const f = srcFood(b.key), e = {id:uid(), meal:fp.meal, name:f.n + (b.x !== 1 ? ' × ' + FRAC[b.x] : ''), src:b.key};
      for (const k of MK) e[k] = r1(f[k] * b.x);
      d.entries.push(e);
    }
    if (fp.step && d.marks && d.marks[fp.step] && d.marks[fp.step].s === 'missed') d.marks[fp.step].s = '';
  });
  ui.fp = null;
}
const mealNow = () => { const h = new Date().getHours(); return h < 11 ? 'Breakfast' : h < 15 ? 'Lunch' : h < 17 ? 'Snack' : 'Dinner'; };

function viewPlan() {
  const d = ui.date, day = getDay(d), w = weekOf(d), per = periodOf(d);
  const isToday = d === today();
  const items = planItems(d);
  const now = new Date(), nowM = now.getHours() * 60 + now.getMinutes();
  // "Next" = the first trackable item not done yet that isn't more than 90 min overdue.
  const missed = x => { const m = markOf(day, x.id); return !!m && m.s === 'missed'; };
  const next = isToday ? items.find(x => !x.info && !itemDone(day, x) && !missed(x) && mins(x.t) >= nowM - 90) : null;
  const trackable = items.filter(x => !x.info), doneN = trackable.filter(x => itemDone(day, x)).length;
  const missedN = trackable.filter(x => !itemDone(day, x) && missed(x)).length;
  const t = totals(day), kt = dayTargets(d).k;   // the planned training's target until training is logged
  const label = (isToday ? 'Today, ' : '') + parse(d).toLocaleDateString('en-US', {weekday:'long', month:'short', day:'numeric'});
  let h = dateBar(label);
  h += `<div class="card"><div class="row between"><div><div class="mute small">${esc(w.train)}${w.rest ? ' · rest-day calories' : ''}</div><strong>${doneN} of ${trackable.length} done${missedN ? `, ${missedN} missed` : ''}</strong></div><div style="text-align:right"><strong>${fmt(t.k)} / ${fmt(kt)} kcal</strong><div class="mute small">${fmt(t.p)} / ${fmt(S.settings.p)} g protein</div></div></div>`;
  h += `<div class="bar" style="margin-top:10px"><i style="width:${Math.round(doneN / trackable.length * 100)}%"></i></div>`;
  if (per) h += `<div class="small mute" style="margin-top:8px">${esc(per.name)}: day ${Math.round((parse(d) - parse(per.from)) / 864e5) + 1} of ${Math.round((parse(per.to) - parse(per.from)) / 864e5) + 1}${per.wake ? ' · wake ' + esc(clock(per.wake)) : ''}${per.swap && per.swap.rice ? ' · no rice' : ''}</div>`;
  h += `</div>`;
  if (d >= today()) h += viewRebalance(d);
  h += askClaude(d);
  h += `<div class="chips" style="margin:-4px 0 12px"><button class="chip" data-act="tab" data-id="shop">Shopping list (7 days)</button></div>`;
  h += `<div class="card plan">`;
  for (const x of items) {
    const done = itemDone(day, x), isNext = next && next.id === x.id, mk = x.info ? null : markOf(day, x.id);
    const shown = mk && mk.s && !(done && mk.s === 'missed') ? mk.s : '';
    const late = isToday && !x.info && !done && !shown && !isNext && mins(x.t) < nowM - 90;
    h += `<div class="pi${done ? ' done' : ''}${shown === 'missed' ? ' skip' : ''}${isNext ? ' next' : ''}${x.info ? ' info' : ''}">
      <div class="pt">${clock(x.t)}</div>
      <div class="grow"><div class="ptitle">${esc(x.title)}${x.changed && x.changed.by === 'claude' ? ' <span class="tag">by Claude</span>' : ''}${isNext ? ' <span class="tag">Next</span>' : ''}${shown ? ` <span class="tag ${shown}">${MARK_LABEL[shown]}</span>` : ''}${late ? ` <button class="tag late" data-act="mark" data-id="${x.id}">Missed?</button>` : ''}</div>
      ${ingList(x.ing)}${x.detail ? `<div class="small mute">${esc(x.detail)}</div>` : ''}${x.how ? `<details class="how small"><summary>How to make it</summary>${esc(x.how)}</details>` : ''}`;
    if (mk && mk.n && ui.mark !== x.id) h += `<div class="mnote small">“${esc(mk.n)}”</div>`;
    if (x.weight) h += `<div class="row" style="margin-top:6px"><input id="f-weight" data-field="weight" inputmode="decimal" placeholder="Weight kg" value="${esc(day.weight)}" style="max-width:130px"></div>`;
    const sb = (act, id, label) => `<button class="x small" style="font-size:13px;padding:4px 0;margin-right:14px" data-act="${act}" data-id="${id}">${label}</button>`;
    if (x.choice && ui.pick === 'plan-' + x.meal) {
      const m = MEALS.find(q => q.id === x.meal);
      h += `<div class="chips">` + m.choices.map(c => `<button class="chip" data-act="addmeal" data-id="${m.id}" data-choice="${c}" data-plan="1">${esc(F[c].n)}</button>`).join('') + `<button class="chip" data-act="pick" data-id="">Cancel</button></div>`;
    } else if (x.meal === 'bf' && OPTS.length > 1 && ui.pick === 'plan-bf') {
      const cur = x.opt || OPTS[0].id;
      h += `<div class="chips">` + OPTS.map(o => `<button class="chip${o.id === cur ? ' primary' : ''}" data-act="bfopt" data-id="${o.id}" aria-pressed="${o.id === cur}">${esc(o.name)}</button>`).join('') + `<button class="chip" data-act="pick" data-id="">Cancel</button></div>`;
    } else if (x.meal && !done && !(ui.fp && ui.fp.step === x.id)) {
      let b = '';
      if (x.meal === 'bf' && OPTS.length > 1) b += sb('pick', 'plan-bf', 'Change breakfast');
      if (x.choice) b += sb('pick', 'plan-' + x.meal, 'Swap protein');
      else if (x.changed && !x.opt) b += sb('unplan', x.meal, 'Back to plan');
      b += sb('fpopen', x.id, 'Ate something else');
      h += `<div style="display:flex;flex-wrap:wrap">${b}</div>`;
    }
    if (ui.fp && ui.fp.step === x.id) h += viewPicker(false);
    if (!x.info && ui.mark === x.id) {
      const cur = mk ? mk.s : '';
      h += `<div class="chips">` + (done ? [] : ['missed']).concat(['partly']).map(st =>
        `<button class="chip${cur === st ? ' primary' : ''}" data-act="markset" data-id="${x.id}" data-s="${st}" aria-pressed="${cur === st}">${MARK_LABEL[st]}</button>`).join('') +
        `<button class="chip" data-act="mark" data-id="">Done</button></div>` +
        `<input class="mnote-in" id="mn-${x.id}" data-marknote="${x.id}" maxlength="300" placeholder="Why? (e.g. no time, not hungry, ate out)" value="${esc(mk ? mk.n : '')}">`;
    } else if (!x.info) h += `<button class="x small mbtn" data-act="mark" data-id="${x.id}">${mk ? 'Edit note' : 'Missed / note'}</button>`;
    h += `</div>`;
    if (!x.info) h += `<button class="tick${done ? ' on' : ''}" data-act="plog" data-id="${x.id}" aria-label="${done ? 'Undo ' : 'Log '}${esc(x.title)}">${done ? '✓' : ''}</button>`;
    h += `</div>`;
  }
  h += `</div><div class="mute small" style="margin:0 4px 12px">Tap a circle to log everything in that step (meal, supplements, water, training). Tap again to undo. Skipped something or only had part of it? Use “Missed / note” and say why; Claude's weekly review uses it. Edit details on the Today tab.</div>`;
  return h;
}

/* ---------- Shopping list ---------- */
// Seven days of the plan as you see it on the Plan tab (rest-day cuts, protein
// swaps, Claude's changes) added up into what to buy, using plan.json's shop
// table. Ticks are per device and reset when the start day changes.
const SHOP_KEY = 'plan_tracker_shop_v1';
function shopState() {
  let st = null;
  try { st = JSON.parse(localStorage.getItem(SHOP_KEY)); } catch (e) { /* start fresh */ }
  // A list for a week that is already over starts again from today.
  return st && st.start && addDays(st.start, 6) >= today() ? st : {start:today(), have:{}};
}
function saveShop(st) { try { localStorage.setItem(SHOP_KEY, JSON.stringify(st)); } catch (e) { storageOK = false; } }

function shopList(start) {
  const need = {}, other = [], doses = {};
  const use = (id, q) => { for (const [item, a] of SHOP.uses[id]) need[item] = (need[item] || 0) + a * q; };
  // Today counts only what is still to come: not logged yet and not more than
  // 90 minutes past (the Plan tab's "Missed?" rule).
  const now = new Date(), nowM = now.getHours() * 60 + now.getMinutes();
  for (let i = 0; i < 7; i++) {
    const d = addDays(start, i);
    for (const x of planItems(d)) {
      if (d === today() && (mins(x.t) < nowM - 90 || (S.days[d] && itemDone(S.days[d], x)))) continue;
      if (x.meal && x.changed) {
        for (const it of x.changed.items) {
          const f = it.food && F[it.food];
          if (f && SHOP.uses[it.food]) use(it.food, f.k ? Math.round((+it.k || 0) / f.k * 4) / 4 || 1 : 1);
          else other.push({d, name:it.name});
        }
      } else if (x.meal) for (const id of mealFoods(MEALS.find(m => m.id === x.meal), d, x.choice, true)) use(id, 1);
      for (const sid of x.supps || []) {
        const sup = SUPPS.find(q => q.id === sid);
        if (SHOP.uses[sid]) use(sid, 1);
        else if (sup.food) use(sup.food, 1);
        else { const l = sup.l.replace(/\s*\(.*\)$/, ''); doses[l] = (doses[l] || 0) + 1; }
      }
    }
  }
  return {need, other, doses};
}

function shopAmount(it, v) {
  if (!it.u) return 'check stock';
  if (it.u === 'g' || it.u === 'ml') {
    const r = Math.ceil(v / 10) * 10;
    const big = r >= 1000 ? fmt(r / 1000, 1) + (it.u === 'g' ? ' kg' : ' L') : r + ' ' + it.u;
    return it.each ? `${big} (about ${Math.ceil(v / it.each)})` : big;
  }
  const n = Math.ceil(v);
  return n + ' ' + (n === 1 ? it.u.replace(/s$/, '') : it.u);
}

function viewShop() {
  const st = shopState(), {need, other, doses} = shopList(st.start);
  const dl = (d, o) => parse(d).toLocaleDateString('en-US', o);
  const label = dl(st.start, {weekday:'short', month:'short', day:'numeric'}) + ' to ' + dl(addDays(st.start, 6), {weekday:'short', month:'short', day:'numeric'});
  let h = `<div class="row between" style="margin-bottom:10px"><button data-act="shopweek" data-n="-7" aria-label="Previous week">‹</button><strong>${esc(label)}</strong><button data-act="shopweek" data-n="7" aria-label="Next week">›</button></div>`;
  h += `<div class="chips" style="margin:0 0 12px"><button class="chip" data-act="tab" data-id="plan">Back to plan</button>${st.start !== today() ? '<button class="chip" data-act="shopweek" data-n="0">From today</button>' : ''}<button class="chip" data-act="shopcopy">Copy list</button></div>`;
  const groups = {};
  for (const [key, it] of Object.entries(SHOP.items)) if (need[key] !== undefined) (groups[it.g] = groups[it.g] || []).push(key);
  const row = (key, name, amt) => { const on = !!st.have[key];
    return `<div class="pi${on ? ' done' : ''}"><div class="grow"><div class="ptitle">${esc(name)}</div><div class="small mute">${esc(amt)}</div></div><button class="tick${on ? ' on' : ''}" data-act="shophave" data-id="${esc(key)}" aria-label="${on ? 'Unmark ' : 'Mark got '}${esc(name)}">${on ? '✓' : ''}</button></div>`; };
  for (const [g, keys] of Object.entries(groups))
    h += `<div class="card plan"><strong>${esc(g)}</strong>` + keys.map(k => row(k, SHOP.items[k].n, shopAmount(SHOP.items[k], need[k]))).join('') + `</div>`;
  if (other.length) h += `<div class="card plan"><strong>From changed meals</strong>` +
    other.map((o, i) => row('o:' + o.d + ':' + i, o.name, dl(o.d, {weekday:'short', month:'short', day:'numeric'}))).join('') + `</div>`;
  if (Object.keys(doses).length) h += `<div class="card plan"><strong>Supplements (doses this week)</strong>` +
    Object.entries(doses).map(([l, n]) => row('s:' + l, l, n + ' dose' + (n === 1 ? '' : 's'))).join('') + `</div>`;
  h += `<div class="mute small" style="margin:0 4px 12px">From the plan for these 7 days, including swaps and Claude's changes; for today, only what is still to come. Rice and dal are dry weight. Tick what you have or bought; ticks stay on this device.</div>`;
  return h;
}

function shopText() {
  const st = shopState(), {need, other, doses} = shopList(st.start);
  const lines = ['Shopping list from ' + st.start];
  for (const [key, it] of Object.entries(SHOP.items))
    if (need[key] !== undefined && !st.have[key]) lines.push('- ' + it.n + ': ' + shopAmount(it, need[key]));
  other.forEach((o, i) => { if (!st.have['o:' + o.d + ':' + i]) lines.push('- ' + o.name + ' (' + o.d + ')'); });
  for (const [l, n] of Object.entries(doses)) if (!st.have['s:' + l]) lines.push('- ' + l + ': ' + n + ' doses');
  return lines.join('\n');
}

// Changing a logged food: portion, numbers, name or meal. ui.ed is the draft:
// {id, base name, x0/x portion at the start/now, from: macros at the start, v: typed text}.
const PORTION = / × (½|1½|2|3)$/;
function openEntry(e) {
  const m = PORTION.exec(e.name), x = m ? +Object.keys(FRAC).find(k => FRAC[k] === m[1]) : 1;
  const from = Object.fromEntries(MK.map(k => [k, +e[k] || 0]));
  ui.ed = {id:e.id, x0:x, x, from, v:{name:e.name.replace(PORTION, ''), meal:e.meal, ...Object.fromEntries(MK.map(k => [k, String(r1(from[k]))]))}};
}
function viewEntryEdit(e) {
  const ed = ui.ed, meals = [...new Set([...MEALS.map(m => m.name), 'Snack', 'Quick add', e.meal])];
  const fld = (k, label) => `<div><label for="ed-${k}">${label}</label><input id="ed-${k}" inputmode="decimal" value="${esc(ed.v[k])}"></div>`;
  return `<div class="fp"><label for="ed-name">Food</label><input id="ed-name" maxlength="120" value="${esc(ed.v.name)}">
    <div class="small mute" style="margin-top:10px">Portion</div><div class="chips" style="margin-top:4px">` + [0.5, 1, 1.5, 2, 3].map(x =>
      `<button class="chip${ed.x === x ? ' primary' : ''}" data-act="edport" data-n="${x}" aria-pressed="${ed.x === x}" aria-label="${x} portions">${FRAC[x]}</button>`).join('') + `</div>
    <div class="grid3" style="margin-top:10px">${fld('k', 'kcal')}${fld('p', 'Protein g')}${fld('c', 'Carbs g')}${fld('f', 'Fat g')}${fld('s', 'Sat fat g')}${fld('fi', 'Fiber g')}</div>` +
    (e.meal === 'Psyllium' ? '' : `<div style="margin-top:10px"><label for="ed-meal">Meal</label><select id="ed-meal">${meals.map(m => `<option${ed.v.meal === m ? ' selected' : ''}>${esc(m)}</option>`).join('')}</select></div>`) +
    `${ed.err ? `<div class="badc small" style="margin-top:8px">${esc(ed.err)}</div>` : ''}<div class="row" style="margin-top:10px"><button class="primary grow" data-act="edsave">Save</button><button class="grow" data-act="edcancel">Cancel</button></div></div>`;
}
function saveEntry() {
  const ed = ui.ed, out = {};
  for (const k of MK) {
    const raw = ed.v[k].trim().replace(',', '.'), v = raw === '' ? 0 : Number(raw);
    if (!Number.isFinite(v) || v < 0) { ed.err = 'Use plain numbers, 0 or more.'; return; }
    out[k] = v === r1(ed.from[k]) && ed.x === ed.x0 ? ed.from[k] : v;
  }
  if (!ed.v.name.trim()) { ed.err = 'Give the food a name.'; return; }
  out.name = ed.v.name.trim() + (ed.x !== 1 ? ' × ' + FRAC[ed.x] : ''); out.meal = ed.v.meal;
  edit(ui.date, d => { d.entries = d.entries.map(e => e.id === ed.id ? {...e, ...out} : e); });
  ui.ed = null;
}

// The date bar of Plan and Today; tapping the date opens a month to jump to any day.
function dateBar(label) {
  let h = `<div class="row between" style="margin-bottom:10px"><button data-act="day" data-n="-1" aria-label="Previous day">‹</button><button class="datebtn" data-act="cal" aria-expanded="${!!ui.cal}"><strong>${esc(label)}</strong> <span class="mute" aria-hidden="true">▾</span></button><button data-act="day" data-n="1" aria-label="Next day">›</button></div>`;
  if (!ui.cal) return h;
  const first = ui.cal + '-01', start = mondayOf(first), WORD = {'':'nothing logged', open:'today', part:'incomplete', full:'logged'};
  h += `<div class="card"><div class="row between"><button data-act="calmon" data-n="-1" aria-label="Previous month">‹</button><strong>${parse(first).toLocaleDateString('en-US', {month:'long', year:'numeric'})}</strong><button data-act="calmon" data-n="1" aria-label="Next month">›</button></div>
    <div class="cal">${['M', 'T', 'W', 'T', 'F', 'S', 'S'].map(x => `<span class="mute small">${x}</span>`).join('')}`;
  for (let i = 0; i < 42; i++) {
    const d = addDays(start, i);
    if (i % 7 === 0 && i > 0 && d.slice(0, 7) > ui.cal) break;
    if (d.slice(0, 7) !== ui.cal) { h += '<span></span>'; continue; }
    const st = d > today() ? '' : dayState(d);
    h += `<button data-act="goday" data-id="${d}" class="${d === ui.date ? 'on' : ''}${d === today() ? ' now' : ''}"${d === ui.date ? ' aria-current="date"' : ''} aria-label="${parse(d).toLocaleDateString('en-US', {month:'long', day:'numeric'})}${d > today() ? '' : ', ' + WORD[st]}">${+d.slice(8)}<i class="${st}"></i></button>`;
  }
  return h + `</div><div class="row between small mute" style="margin-top:8px"><span class="key"><i class="full"></i> logged &nbsp; <i class="part"></i> incomplete</span>${ui.date === today() ? '' : `<button data-act="goday" data-id="${today()}">Today</button>`}</div></div>`;
}

function viewToday() {
  const d = ui.date, day = getDay(d), t = totals(day), s = S.settings;
  const kt = kcalTarget(d);
  const isToday = d === today();
  const dt = parse(d);
  const label = (isToday ? 'Today, ' : '') + dt.toLocaleDateString('en-US', {weekday:'short', month:'short', day:'numeric'});
  let h = '';
  if (!storageOK) h += `<div class="note" style="margin-bottom:12px">Your browser is blocking storage, so entries will be lost when you close this page. Turn off private browsing.</div>`;
  const days = Object.keys(S.days).length;
  const le = S.lastExport ? (Date.now() - S.lastExport) / 864e5 : null;
  if (days >= 3 && !Y.last && (le === null || le > 14)) h += `<div class="note" style="margin-bottom:12px">Back up your data: Settings → Export backup. Your data is not on your server yet.</div>`;

  h += dateBar(label);

  h += `<div class="card"><div class="row between"><div><div class="big">${fmt(t.k)}</div><div class="mute small">of ${fmt(kt)} kcal${isLight(d) ? ' (rest-day target)' : ''}</div></div><div style="text-align:right"><div class="big" style="font-size:26px">${fmt(Math.max(0, kt - t.k))}</div><div class="mute small">kcal left</div></div></div>`;
  h += bar('Protein', t.p, s.p, 'g');
  h += bar('Carbs', t.c, s.c, 'g');
  h += bar('Fat', t.f, s.f, 'g');
  h += bar('Saturated fat (limit)', t.s, s.s, 'g', {limit:true, d:1});
  h += bar('Fiber', t.fi, s.fi, 'g');
  h += bar('Water', day.water / 1000, s.w, 'L', {d:1});
  h += `<div class="row" style="margin-top:10px"><button class="chip" data-act="water" data-n="250">+250 ml</button><button class="chip" data-act="water" data-n="500">+500 ml</button><button class="chip" data-act="water" data-n="-250">−250</button></div>`;
  const st = dayState(d);
  if (st === 'part') h += `<div class="note" style="margin-top:10px"><strong>Incomplete day.</strong> Not counted in your averages. Add what is missing below, or:<div style="margin-top:8px"><button data-act="dayfull" data-id="y">That was all I ate</button></div></div>`;
  if (st === 'full') h += `<div class="small mute" style="margin-top:10px">Counted in your averages. <button class="mbtn" data-act="dayfull" data-id="n">Mark as incomplete</button></div>`;
  h += `</div>`;

  h += `<div class="card"><h2>Log a meal</h2>`;
  if (ui.fp && !ui.fp.step) h += viewPicker(true);
  else h += `<button class="primary full" data-act="fpopen" data-id="" style="margin-bottom:8px">+ Log what you actually ate</button>`;
  for (const m of MEALS) {
    const base = sum(m.base.map(id => F[id].k));
    if (ui.pick === m.id && m.options) {
      h += `<div class="meal">${m.name}: which one?</div><div class="chips">` +
        m.options.map(o => `<button class="chip primary" data-act="addopt" data-id="${o.id}">${esc(o.name)}</button>`).join('') +
        `<button class="chip" data-act="pick" data-id="">Cancel</button></div>`;
    } else if (ui.pick === m.id) {
      h += `<div class="meal">${m.name}: choose protein</div><div class="chips">` +
        m.choices.map(c => `<button class="chip primary" data-act="addmeal" data-id="${m.id}" data-choice="${c}">${esc(F[c].n)}</button>`).join('') +
        `<button class="chip" data-act="pick" data-id="">Cancel</button></div>`;
    } else {
      h += `<div class="row" style="margin:6px 0"><button class="grow" style="text-align:left" data-act="${m.choices || (m.options && m.options.length > 1) ? 'pick' : 'addmeal'}" data-id="${m.id}">+ ${m.name}</button><span class="mute small">~${fmt(base)}${m.choices ? '+' : ''} kcal</span></div>`;
    }
  }
  h += `<div class="meal">Quick add</div>
    <input id="qa-name" placeholder="Name (e.g. restaurant dinner)" style="margin-bottom:8px">
    <div class="grid3"><input id="qa-k" inputmode="decimal" placeholder="kcal"><input id="qa-p" inputmode="decimal" placeholder="protein g"><input id="qa-c" inputmode="decimal" placeholder="carbs g"></div>
    <div class="grid3" style="margin-top:8px"><input id="qa-f" inputmode="decimal" placeholder="fat g"><input id="qa-s" inputmode="decimal" placeholder="sat fat g"><input id="qa-fi" inputmode="decimal" placeholder="fiber g"></div>
    <button class="full" data-act="quick" style="margin-top:8px">Add</button></div>`;

  h += `<div class="card"><h2>Logged</h2>`;
  if (!day.entries.length) h += `<div class="mute small">Nothing logged yet.</div>`;
  else {
    h += `<div class="small mute">Tap a food to change it.</div>`;
    for (const meal of new Set(day.entries.map(e => e.meal))) {
      h += `<div class="meal">${esc(meal)}</div>`;
      for (const e of day.entries.filter(q => q.meal === meal)) h += ui.ed && ui.ed.id === e.id ? viewEntryEdit(e) :
        `<div class="entry"><button class="ent" data-act="ented" data-id="${esc(e.id)}"><span class="n">${esc(e.name)}</span><span class="mute small">${fmt(e.k)} kcal · ${fmt(e.p, 0)} g P</span></button><button class="x" data-act="del" data-id="${esc(e.id)}" aria-label="Remove ${esc(e.name)}">×</button></div>`;
    }
  }
  h += `</div>`;

  h += `<div class="card"><h2>Supplements</h2>` +
    SUPPS.map(x => `<label class="check" style="color:var(--ink);font-size:16px;margin:0"><input type="checkbox" data-act="supp" data-id="${x.id}" ${day.supps[x.id] ? 'checked' : ''}><span>${esc(x.l)}</span></label>`).join('') + `</div>`;

  h += `<div class="card" id="body-card"><h2>Measurements</h2>
    <div class="grid2"><div><label for="f-weight">Weight (kg)</label><input id="f-weight" data-field="weight" inputmode="decimal" value="${esc(day.weight)}"></div>` +
    BODY.map(([k, name]) => `<div><label for="f-${k}">${k === 'waist' ? 'Waist at navel' : name} (cm)</label><input id="f-${k}" data-field="${k}" inputmode="decimal" value="${esc(day[k])}"></div>`).join('') + `</div>
    <div class="mute small" style="margin-top:8px">Weigh after the toilet, before water. Tape measurements weekly (Sunday); fill in only what you measured. Graphs are on the Progress tab.</div></div>`;
  h += `<div class="card"><h2>Training and notes</h2>
    <div><label for="f-train">Training today</label><select id="f-train" data-field="train"><option value="">Not logged (plan: ${esc(WEEK[dt.getDay()].train)})</option>${TRAIN.map(x => `<option ${day.train === x ? 'selected' : ''}>${x}</option>`).join('')}</select></div>
    <div style="margin-top:10px"><label for="f-notes">Notes</label><textarea id="f-notes" data-field="notes">${esc(day.notes)}</textarea></div></div>`;
  return h;
}

function lineChart(dates, goal) {
  const W = 340, H = 170, L = 34, R = 8, T = 10, B = 22;
  const pts = dates.map((d, i) => ({i, y:num(getDay(d).weight)})).filter(p => p.y !== null);
  if (pts.length < 2) return `<div class="mute small">Log your weight on at least two days to see the chart.</div>`;
  // 7-day moving average over logged weights
  const ma = pts.map(p => {
    const win = pts.filter(q => q.i <= p.i && q.i > p.i - 7).map(q => q.y);
    return {i:p.i, y:avg(win)};
  });
  const ys = pts.map(p => p.y).concat([goal]);
  let lo = Math.floor(Math.min(...ys) - .5), hi = Math.ceil(Math.max(...ys) + .5);
  if (hi - lo < 3) hi = lo + 3;
  const x = i => L + (W - L - R) * (dates.length === 1 ? 0 : i / (dates.length - 1));
  const y = v => T + (H - T - B) * (1 - (v - lo) / (hi - lo));
  const path = a => a.map((p, k) => (k ? 'L' : 'M') + x(p.i).toFixed(1) + ' ' + y(p.y).toFixed(1)).join(' ');
  let g = '';
  for (let v = lo; v <= hi; v++) g += `<line x1="${L}" x2="${W - R}" y1="${y(v)}" y2="${y(v)}" stroke="var(--line)"/><text x="${L - 4}" y="${y(v) + 3}" text-anchor="end">${v}</text>`;
  const first = dates[0].slice(5), last = dates[dates.length - 1].slice(5);
  return `<svg viewBox="0 0 ${W} ${H}" width="100%" role="img" aria-label="Weight chart">${g}
    <line x1="${L}" x2="${W - R}" y1="${y(goal)}" y2="${y(goal)}" stroke="var(--ok)" stroke-dasharray="4 3"/>
    <path d="${path(pts)}" fill="none" stroke="var(--mute)" stroke-width="1.2" opacity=".6"/>
    ${pts.map(p => `<circle cx="${x(p.i)}" cy="${y(p.y)}" r="2.2" fill="var(--mute)"/>`).join('')}
    <path d="${path(ma)}" fill="none" stroke="var(--brand)" stroke-width="2.4"/>
    <text x="${L}" y="${H - 6}">${first}</text><text x="${W - R}" y="${H - 6}" text-anchor="end">${last}</text></svg>
    <div class="small mute">Dots: daily weight · Line: 7-day average · Dashed: goal ${fmt(goal, 1)} kg</div>`;
}

function analysis() {
  const end = today(), s = S.settings;
  const cur = lastDays(7, end), prev = lastDays(7, addDays(end, -7));
  const wc = weightsIn(cur), wp = weightsIn(prev);
  const a = {n:wc.length, cur:avg(wc), prev:avg(wp), np:wp.length};
  a.rate = (a.cur !== null && a.prev !== null && wc.length >= 3 && wp.length >= 3) ? a.prev - a.cur : null;
  let msg = 'Log weight on at least 3 days in each of two consecutive weeks to get the weekly adjustment rule.';
  let cls = 'mute';
  if (a.rate !== null) {
    if (a.cur <= s.gw + .3) { msg = 'You are at your goal weight. Do not cut further; raise calories gradually and review the plan.'; cls = 'good'; }
    else if (a.rate < .25) { msg = `Losing ${fmt(Math.max(0, a.rate), 2)} kg/week, under the 0.25 kg target. If this holds a second week, remove 150 kcal (about 100 g of sweet potato or rice).`; cls = 'warnc'; }
    else if (a.rate > .7) { msg = `Losing ${fmt(a.rate, 2)} kg/week, faster than 0.7. Add back 150 kcal to protect muscle, skin and hair.`; cls = 'badc'; }
    else { msg = `Losing ${fmt(a.rate, 2)} kg/week. On track, change nothing.`; cls = 'good'; }
  }
  a.msg = msg; a.cls = cls;
  // adherence over last 7 days
  const rows = cur.filter(d => dayState(d) === 'full').map(dayStats);
  a.left = cur.filter(d => ['open', 'part'].includes(dayState(d)));
  a.logged = rows.length;
  a.kcal = avg(rows.map(r => r.t.k)); a.kcalT = avg(rows.map(r => kcalTarget(r.d))); a.p = avg(rows.map(r => r.t.p)); a.s = avg(rows.map(r => r.t.s)); a.fi = avg(rows.map(r => r.t.fi));
  a.kcalOk = rows.filter(r => Math.abs(r.t.k - kcalTarget(r.d)) <= kcalTarget(r.d) * .1).length;
  a.pOk = rows.filter(r => r.t.p >= s.p * .9).length;
  a.sOk = rows.filter(r => r.t.s <= s.s).length;
  a.train = cur.filter(d => { const t = getDay(d).train; return t && t !== 'Rest'; }).length;
  const suppDone = cur.map(d => getDay(d).supps).map(o => SUPPS.filter(x => o[x.id]).length);
  a.supp = suppDone.some(n => n > 0) ? Math.round(sum(suppDone) / (7 * SUPPS.length) * 100) : null;
  return a;
}

function viewBody() {
  const list = Object.keys(S.days).sort().reverse().map(d => Object.fromEntries([['date', d], ...BODY.map(([k]) => [k, num(S.days[d][k])])])).filter(m => BODY.some(([k]) => m[k] !== null));
  const nice = d => parse(d).toLocaleDateString('en-US', {month:'short', day:'numeric', year:d.slice(0, 4) === today().slice(0, 4) ? undefined : '2-digit'});
  let h = `<div class="card"><div class="row between"><h2 style="margin:0">Measurements</h2><button data-act="bodyadd">Add today's</button></div>`;
  if (!list.length) return h + `<div class="mute small" style="margin-top:8px">No tape measurements yet: waist, chest, hips, arm, thigh. A graph appears once you have measured on two days.</div></div>`;
  h += window.ptCharts(BODY, list) || `<div class="mute small" style="margin-top:8px">A graph appears once you have measured on two days.</div>`;
  return h + `<table style="margin-top:12px"><tr><th>Date</th>${BODY.map(([, name]) => `<th>${name}</th>`).join('')}</tr>` +
    list.slice(0, 12).map(m => `<tr><td>${nice(m.date)}</td>${BODY.map(([k]) => `<td>${m[k] === null ? '–' : fmt(m[k], 1)}</td>`).join('')}</tr>`).join('') + `</table></div>`;
}

function viewWeek() {
  const s = S.settings, end = today(), a = analysis();
  const all = Object.keys(S.days).filter(d => num(S.days[d].weight) !== null).sort();
  const start = all.length ? all[0] : end;
  const span = Math.max(14, Math.min(120, Math.round((parse(end) - parse(start)) / 864e5) + 1));
  const dates = lastDays(span, end);
  let h = `<h1>Progress</h1>`;
  h += `<div class="card"><h2>Weight</h2>${lineChart(dates, s.gw)}`;
  if (a.cur !== null) {
    h += `<div class="grid3" style="margin-top:10px"><div><div class="mute small">7-day avg</div><strong>${fmt(a.cur, 1)} kg</strong></div><div><div class="mute small">Start</div><strong>${fmt(s.sw, 1)} kg</strong></div><div><div class="mute small">To goal</div><strong>${fmt(Math.max(0, a.cur - s.gw), 1)} kg</strong></div></div>`;
    if (a.rate !== null && a.rate > .05 && a.cur > s.gw) {
      const weeks = (a.cur - s.gw) / a.rate, eta = new Date(Date.now() + weeks * 7 * 864e5);
      h += `<div class="small mute" style="margin-top:8px">At this pace you reach ${fmt(s.gw, 1)} kg around ${eta.toLocaleDateString('en-US', {month:'short', day:'numeric', year:'numeric'})}.</div>`;
    }
  }
  h += `</div><div class="card"><h2>This week's rule</h2><div class="${a.cls}" style="font-weight:600">${esc(a.msg)}</div></div>`;

  h += `<div class="card"><h2>Last 7 days</h2>`;
  if (!a.logged) h += `<div class="mute small">${a.left.length ? 'No complete day in the last 7 days yet.' : 'No meals logged in the last 7 days.'}</div>`;
  else {
    h += `<table><tr><th></th><th>Average</th><th>Target</th><th>Days OK</th></tr>
      <tr><td>Calories</td><td>${fmt(a.kcal)}</td><td>${fmt(a.kcalT)}</td><td>${a.kcalOk}/${a.logged}</td></tr>
      <tr><td>Protein g</td><td>${fmt(a.p)}</td><td>${fmt(s.p)}</td><td>${a.pOk}/${a.logged}</td></tr>
      <tr><td>Sat fat g</td><td>${fmt(a.s, 1)}</td><td>≤ ${fmt(s.s)}</td><td>${a.sOk}/${a.logged}</td></tr>
      <tr><td>Fiber g</td><td>${fmt(a.fi)}</td><td>${fmt(s.fi)}</td><td></td></tr></table>
      <div class="small mute" style="margin-top:6px">Days OK: calories within ±10%, protein at least 90% of target, saturated fat under the limit.</div>`;
  }
  if (a.left.length) h += `<div class="small" style="margin-top:10px">Not counted: ` + a.left.map(d =>
    `<button class="mbtn" data-act="goday" data-id="${d}">${d === end ? 'today (not over yet)' : `${parse(d).toLocaleDateString('en-US', {month:'short', day:'numeric'})} (incomplete, ${fmt(totals(getDay(d)).k)} kcal)`}</button>`).join(', ') + `</div>`;
  h += `<div class="grid2" style="margin-top:12px"><div><div class="mute small">Sessions trained</div><strong>${a.train} (plan: 7)</strong></div><div><div class="mute small">Supplement checklist</div><strong>${a.supp === null ? '–' : a.supp + '%'}</strong></div></div></div>`;

  h += viewBody();

  // missed or partly done steps and notes, last 7 days (from "Missed / note" on the Plan tab)
  const marked = [];
  for (const d of lastDays(7, end)) {
    const day = S.days[d];
    if (!day || !day.marks) continue;
    for (const x of planItems(d)) {
      const m = markOf(day, x.id);
      if (m) marked.push({d, x, m});
    }
  }
  if (marked.length) {
    h += `<div class="card"><h2>Missed this week</h2>` + marked.map(({d, x, m}) =>
      `<div class="entry"><span class="n">${esc(x.title)}${m.s ? ` <span class="tag ${m.s}">${MARK_LABEL[m.s]}</span>` : ''}${m.n ? `<div class="small mute">“${esc(m.n)}”</div>` : ''}</span><span class="mute small">${parse(d).toLocaleDateString('en-US', {weekday:'short', month:'short', day:'numeric'})}</span></div>`).join('') +
      `<div class="mute small" style="margin-top:8px">Plan tab → Ask Claude → Weekly review turns this into next week's plan.</div></div>`;
  }

  h += `<div class="card"><h2>Daily log</h2><table><tr><th>Date</th><th>kcal</th><th>P g</th><th>Sat g</th><th>kg</th></tr>`;
  const list = lastDays(14, end).reverse();
  for (const d of list) {
    const day = getDay(d), t = totals(day);
    h += `<tr><td><button class="mbtn" data-act="goday" data-id="${d}">${d.slice(5)}</button></td><td>${dayState(d) === 'part' ? '<span class="mute">incomplete</span> ' : ''}${day.entries.length ? fmt(t.k) : '–'}</td><td>${day.entries.length ? fmt(t.p) : '–'}</td><td>${day.entries.length ? fmt(t.s, 1) : '–'}</td><td>${esc(day.weight || '–')}</td></tr>`;
  }
  h += `</table></div>`;
  return h;
}

/* ---------- Coach tab: workouts for trainees (needs the API server) ---------- */
const coach = {status:'unknown', workouts:{}, share:null, editing:null, msg:'', flag:'off', trainees:[], done:[], invite:null,
  week:null, draft:{}, saving:false, mflag:'off',   // week: Monday (YYYY-MM-DD) of the week being planned; draft: typed text by input id
  sub:'work', meas:null, inCard:false, seq:0};   // sub: work | people | admin; meas: the person open on People {id, name, list, edit, form}; inCard: show msg in the measurements card
const COACH_ACTS = new Set(['wretry', 'wlogin', 'wlogout', 'wedit', 'wcancel', 'wcopy', 'wsave', 'wdel', 'wsharecopy', 'wsharerotate',
  'wflag', 'wtadd', 'wtinvite', 'wtpilot', 'wtdisable', 'wtcopy', 'wtclose', 'wkopen', 'wkweek', 'wksave', 'wkclose',
  'wsub', 'wmflag', 'wmopen', 'wmclose', 'wmadd', 'wmcancel', 'wmsave', 'wmedit', 'wmdel', 'wtexport', 'wtdelete', 'wtclaude']);

async function api(method, path, body) {
  const opt = {method, headers:{}, credentials:'same-origin'};
  if (body !== undefined) { opt.headers['Content-Type'] = 'application/json'; opt.body = JSON.stringify(body); }
  const r = await fetch(path, opt);
  let data = null;
  if ((r.headers.get('Content-Type') || '').includes('application/json')) data = await r.json();
  return {status:r.status, ok:r.ok, data};
}

// Monday of the week a date falls in (weeks run Monday to Sunday).
const mondayOf = d => addDays(d, -((parse(d).getDay() + 6) % 7));
// From four weeks back (each person's progress) to the end of next week (the week editor).
const coachRange = () => [addDays(today(), -27), addDays(mondayOf(today()), 13)];

// quiet: refresh what is on screen. If it fails, or you did something meanwhile
// (a save must not be undone by an older answer), what is there stays.
async function coachLoad(quiet) {
  const seq = coach.seq;
  try {
    const me = await api('GET', '/api/me');
    if (me.status === 401) { coach.status = 'login'; return render(); }
    if (!me.ok || !me.data) { if (quiet) return; coach.status = 'offline'; return render(); }
    const [from, to] = coachRange();
    const [list, share, flags, trainees, done] = await Promise.all([api('GET', `/api/workouts?from=${from}&to=${to}`), api('GET', '/api/share'),
      api('GET', '/api/flags'), api('GET', '/api/trainees'), api('GET', `/api/done?from=${from}&to=${today()}`)]);
    if (quiet && (coach.seq !== seq || ![list, share, flags, trainees, done].every(r => r.ok))) return;
    coach.workouts = {};
    for (const w of (list.data && list.data.workouts) || []) coach.workouts[w.date] = w;
    coach.share = share.data && share.data.path;
    coach.flag = (flags.data && flags.data.trainee_accounts) || 'off';
    coach.mflag = (flags.data && flags.data.measurements) || 'off';
    coach.trainees = (trainees.data && trainees.data.trainees) || [];
    coach.done = (done.data && done.data.done) || [];
    coach.status = 'in';
  } catch (e) { if (quiet) return; coach.status = 'offline'; }
  render();
}

function viewCoach() {
  if (coach.status === 'unknown') { coachLoad(); return `<h1>Coach</h1><div class="card mute">Loading…</div>`; }
  if (coach.status === 'offline') return `<h1>Coach</h1><div class="card"><strong>Workouts need the tracker server.</strong><div class="mute small" style="margin-top:6px">This address only hosts the app files. Posting workouts works once the app runs on its own server (with the API and database). Your diet tracking here is unaffected.</div><button style="margin-top:10px" data-act="wretry">Try again</button></div>`;
  const msg = coach.msg ? `<div class="note" style="margin-bottom:12px">${esc(coach.msg)}</div>` : '';
  if (coach.status === 'login') return `<h1>Coach</h1>${msg}<div class="card"><h2>Log in</h2><label for="w-pass">Coach password</label><input id="w-pass" type="password" autocomplete="current-password"><button class="primary" style="margin-top:10px;width:100%" data-act="wlogin">Log in</button></div>`;

  const top = coach.inCard ? '' : msg;
  if (coach.sub === 'people' && coach.meas) return viewPerson(top);
  let h = `<h1>Coach</h1><div class="grid3" style="margin-bottom:12px">` + [['work', 'Workouts'], ['people', 'People'], ['admin', 'Admin']].map(([k, label]) =>
    `<button data-act="wsub" data-id="${k}"${coach.sub === k ? ' class="primary"' : ''} aria-pressed="${coach.sub === k}">${label}</button>`).join('') + `</div>${top}`;
  return h + (coach.sub === 'people' ? viewPeople() : coach.sub === 'admin' ? viewAdmin() : viewWorkouts());
}

// Workouts: the next 14 days or the week planner, and who finished what.
function viewWorkouts() {
  if (coach.week) return viewWeekPlanner();
  let h = `<div class="card"><div class="row between"><h2 style="margin:0">Next 14 days</h2><button class="primary" data-act="wkopen">Plan a week</button></div>`;
  for (let i = 0; i < 14; i++) {
    const d = addDays(today(), i), w = coach.workouts[d];
    const label = (i === 0 ? 'Today' : i === 1 ? 'Tomorrow' : parse(d).toLocaleDateString('en-US', {weekday:'short'})) + ' · ' + parse(d).toLocaleDateString('en-US', {month:'short', day:'numeric'});
    if (coach.editing === d) {
      const prev = coach.workouts[addDays(d, -7)];
      h += `<div class="entry" style="display:block"><div class="meal" style="margin-top:4px">${esc(label)}</div>
        <label for="wo-title">Title</label><input id="wo-title" maxlength="120" value="${esc(wkVal('wo-title', w ? w.title : ''))}" placeholder="e.g. Engine day">
        <label for="wo-body" style="margin-top:8px">Workout</label><textarea id="wo-body" maxlength="5000" style="min-height:160px" placeholder="Warm-up&#10;Strength&#10;WOD&#10;Cool-down">${esc(wkVal('wo-body', w ? w.body : ''))}</textarea>
        <div class="row" style="margin-top:8px"><button class="primary grow" data-act="wsave" data-id="${d}">Save</button><button class="grow" data-act="wcancel">Cancel</button></div>
        <div class="row" style="margin-top:8px">${prev ? `<button class="grow" data-act="wcopy" data-id="${d}">Copy from ${esc(parse(addDays(d, -7)).toLocaleDateString('en-US', {weekday:'short', month:'short', day:'numeric'}))}</button>` : ''}${w ? `<button class="grow" style="color:var(--bad)" data-act="wdel" data-id="${d}">Delete</button>` : ''}</div></div>`;
    } else {
      h += `<div class="entry"><span class="n"><span class="small mute">${esc(label)}</span><br>${w ? esc(w.title) : '<span class="mute">Nothing posted</span>'}</span><button data-act="wedit" data-id="${d}">${w ? 'Edit' : 'Add'}</button></div>`;
    }
  }
  return h + `</div>` + viewDoneWeek();
}

const FLAG_LABEL = {off:'Off', pilot:'Pilot', on:'Everyone'};
const FLAG_HELP = {
  off:'Nobody can use trainee accounts. The shared link below works as before.',
  pilot:'Only trainees ticked "Pilot" can log in, and they only see each other.',
  on:'Every trainee with an account can log in and sees the whole team.',
};

// Admin: who can log in, the shared link, log out.
function viewAdmin() {
  const link = coach.share ? location.origin + coach.share : '';
  const chips = (act, cur) => `<div class="chips" style="margin:0 0 8px">` + ['off', 'pilot', 'on'].map(st =>
    `<button class="chip${cur === st ? ' primary' : ''}" data-act="${act}" data-id="${st}" aria-pressed="${cur === st}">${FLAG_LABEL[st]}</button>`).join('') + `</div>`;
  return `<div class="card"><h2>Trainee accounts</h2>${chips('wflag', coach.flag)}<div class="small mute">${esc(FLAG_HELP[coach.flag])} Trainees log in at <strong>${esc(location.origin)}/t</strong>.</div></div>
    <div class="card"><h2>Measurements for trainees</h2>${chips('wmflag', coach.mflag)}<div class="small mute">Who can log weight and body measurements on the trainee page. Each person sees only their own; you can always see and edit everyone's under People.</div></div>
    <div class="card"><h2>Shared link (no login)</h2><div class="small mute" style="margin-bottom:8px">Anyone with this link sees today's and tomorrow's workout, nothing else.</div>
    <input readonly value="${esc(link)}" id="w-link" aria-label="Shared link"><div class="row" style="margin-top:8px"><button class="primary grow" data-act="wsharecopy">Copy link</button><button class="grow" data-act="wsharerotate">Reset link</button></div></div>
    <button data-act="wlogout" style="width:100%;margin-bottom:12px">Log out</button>`;
}

const personStatus = t => t.disabled ? 'Disabled' : t.username ? `@${t.username}` : t.invitePending ? 'Invite not used yet' : 'Invite expired';
function viewInvite() {
  return !coach.invite ? '' : `<div class="note" style="margin-bottom:12px"><strong>Link for ${esc(coach.invite.name)}</strong>
    <div class="small" style="margin:4px 0 6px">Send it to them yourself. It works once, for 7 days.</div>
    <input readonly id="t-link" aria-label="Invite link" value="${esc(location.origin + coach.invite.path)}">
    <div class="row" style="margin-top:6px"><button class="primary grow" data-act="wtcopy">Copy link</button><button class="grow" data-act="wtclose">Done</button></div></div>`;
}

// The workouts posted in the last n days with this person's mark, newest first.
// Days before they were added don't count against them.
function personDays(t, n) {
  const joined = t.createdAt ? ymd(new Date(t.createdAt)) : '', out = [];
  for (let i = 0; i < n; i++) {
    const d = addDays(today(), -i), w = coach.workouts[d], m = coach.done.find(x => x.date === d && String(x.traineeId) === String(t.id));
    if (w && (d >= joined || m)) out.push({d, title:w.title, done:!!(m && m.done), note:(m && m.note) || ''});
  }
  return out;
}
const doneOf = list => `${list.filter(x => x.done).length} of ${list.length}`;

// People: everyone with their week; tap one for their progress and measurements.
function viewPeople() {
  let h = viewInvite() + `<div class="card"><h2>People</h2>`;
  if (!coach.trainees.length) h += `<div class="small mute">Nobody yet. Add the first person below.</div>`;
  for (const t of coach.trainees) {
    const wk = personDays(t, 7);
    h += `<button class="fprow" data-act="wmopen" data-id="${t.id}"><span class="grow">${esc(t.name)}<br><span class="small mute">${esc(personStatus(t))}</span></span>
      <span class="small mute" style="text-align:right">${wk.length ? `${doneOf(wk)} done<br>last 7 days` : ''}</span><span class="mute" aria-hidden="true">›</span></button>`;
  }
  return h + `</div><div class="card"><h2>Add a person</h2><div class="row"><input id="t-name" maxlength="40" value="${esc(wkVal('t-name', ''))}" placeholder="Name, e.g. Ravi" aria-label="Name" class="grow"><button class="primary" data-act="wtadd">Add</button></div>
    <div class="small mute" style="margin-top:6px">You get a link to send them, so they can choose a username and password.</div></div>`;
}

// One person: workouts done, measurements, account.
function viewPerson(top) {
  const t = coach.trainees.find(x => String(x.id) === String(coach.meas.id));
  if (!t) { coach.meas = null; return viewCoach(); }
  const month = personDays(t, 28), week = personDays(t, 7);
  let h = `<button class="chip" data-act="wmclose">‹ People</button><h1 style="margin-top:12px">${esc(t.name)} <span class="small mute" style="font-weight:400">${esc(personStatus(t))}</span></h1>${top}${viewInvite()}`;
  h += `<div class="card"><h2>Workouts</h2>`;
  if (!month.length) h += `<div class="small mute">No workouts posted since they joined.</div>`;
  else {
    h += `<div class="grid2"><div><div class="mute small">Done, last 7 days</div><strong>${week.length ? doneOf(week) : '–'}</strong></div><div><div class="mute small">Done, last 4 weeks</div><strong>${doneOf(month)}</strong></div></div>`;
    const row = x => `<div class="entry"><span class="n"><span class="small mute">${esc(x.d === today() ? 'Today' : parse(x.d).toLocaleDateString('en-US', {weekday:'short', month:'short', day:'numeric'}))}</span><br>${esc(x.title)}${x.note ? `<div class="small mute">“${esc(x.note)}”</div>` : ''}</span><span class="${x.done ? 'good' : 'mute'}" aria-label="${x.done ? 'Done' : 'Not marked'}">${x.done ? '✓' : '–'}</span></div>`;
    h += `<div style="margin-top:10px">${month.slice(0, 5).map(row).join('')}</div>`;
    if (month.length > 5) h += `<details class="how"><summary class="small">Older workouts (${month.length - 5})</summary>${month.slice(5).map(row).join('')}</details>`;
  }
  h += `</div>` + viewCoachMeasurements();
  return h + `<div class="card"><h2>Account</h2>
    ${coach.flag === 'pilot' || coach.mflag === 'pilot' ? `<div class="row between" style="margin-bottom:8px"><span class="small mute">Pilot group (see Admin)</span><button class="chip${t.pilot ? ' primary' : ''}" data-act="wtpilot" data-id="${t.id}" aria-pressed="${t.pilot}">Pilot${t.pilot ? ' ✓' : ''}</button></div>` : ''}
    <div class="grid2">${t.disabled ? '' : `<button data-act="wtinvite" data-id="${t.id}">${t.username ? 'Reset password' : 'New invite link'}</button>`}
    <button data-act="wtexport" data-id="${t.id}">Export data</button>
    <button data-act="wtdisable" data-id="${t.id}"${t.disabled ? '' : ' style="color:var(--bad)"'}>${t.disabled ? 'Enable' : 'Disable'}</button>
    ${t.disabled ? `<button style="color:var(--bad)" data-act="wtdelete" data-id="${t.id}">Delete for good</button>` : ''}</div></div>
    <div class="card"><h2>Food log with Claude</h2>
    <label for="cm-claude">Link to ${esc(t.name)}'s Claude chat</label><input id="cm-claude" inputmode="url" autocomplete="off" placeholder="https://claude.ai/chat/..." value="${esc(wkVal('cm-claude', t.claudeChat || ''))}">
    <button class="full" data-act="wtclaude" data-id="${t.id}" style="margin-top:8px">Save link</button>
    ${coach.meas.chatMsg ? `<div class="small" role="status" style="margin-top:8px">${esc(coach.meas.chatMsg)}</div>` : ''}
    <div class="small mute" style="margin-top:8px">It has to be a chat in their own Claude account; a link to one of yours won't open for them. They can also add it themselves on their page. What they log stays in that chat, you don't see it here.</div></div>`;
}

const MFIELDS = [['weightKg', 'Weight', 'kg'], ['chestCm', 'Chest', 'cm'], ['waistCm', 'Waist', 'cm'], ['hipsCm', 'Hips', 'cm'], ['armCm', 'Arm', 'cm'], ['thighCm', 'Thigh', 'cm']];

// The open person's measurements: graphs and history, and a form to add or fix an entry.
function viewCoachMeasurements() {
  const m = coach.meas, cur = m.list.find(x => x.date === m.edit) || {};
  const fmtD = d => parse(d).toLocaleDateString('en-US', {month:'short', day:'numeric', year:d.slice(0, 4) === today().slice(0, 4) ? undefined : '2-digit'});
  let h = `<div class="card" id="cm-card"><div class="row between"><h2 style="margin:0">Measurements</h2>${m.form ? '' : `<button data-act="wmadd">Add</button>`}</div>
    ${coach.msg && coach.inCard ? `<div class="note" style="margin-top:10px">${esc(coach.msg)}</div>` : ''}`;
  if (m.form) return h + `<div style="margin-top:10px"><label for="cm-date">Date</label><input id="cm-date" type="date" max="${today()}" value="${esc(wkVal('cm-date', m.edit || today()))}"></div>
    <div class="grid2" style="margin-top:10px">` + MFIELDS.map(([k, name, unit]) =>
      `<div><label for="cm-${k}">${name} (${unit})</label><input id="cm-${k}" inputmode="decimal" value="${esc(wkVal('cm-' + k, cur[k] == null ? '' : String(cur[k])))}"></div>`).join('') +
    `</div><div class="row" style="margin-top:10px"><button class="primary grow" data-act="wmsave">Save</button><button class="grow" data-act="wmcancel">Cancel</button>${m.edit ? `<button class="grow" style="color:var(--bad)" data-act="wmdel">Delete day</button>` : ''}</div></div>`;
  if (!m.list.length) return h + `<div class="small mute" style="margin-top:10px">No measurements yet.</div></div>`;
  return h + (window.ptCharts(MFIELDS, m.list) || `<div class="small mute" style="margin-top:10px">A graph appears after measurements on two dates.</div>`) +
    `<div style="overflow-x:auto;margin-top:10px"><table><tr><th>Date</th><th>kg</th><th>Chest</th><th>Waist</th><th>Hips</th><th>Arm</th><th>Thigh</th></tr>` +
    m.list.map(x => `<tr><td style="white-space:nowrap"><button class="mbtn" data-act="wmedit" data-id="${esc(x.date)}" aria-label="Edit ${esc(fmtD(x.date))}">${esc(fmtD(x.date))}</button></td>` +
      MFIELDS.map(([k]) => `<td>${x[k] == null ? '–' : esc(String(x[k]))}</td>`).join('') + `</tr>`).join('') + `</table></div><div class="small mute" style="margin-top:6px">Tap a date to change or delete it.</div></div>`;
}

function clearDraft(prefix) { for (const k of Object.keys(coach.draft)) if (k.startsWith(prefix)) delete coach.draft[k]; }

// Week planner: Monday to Sunday on one screen, saved with one tap. Past
// days are shown but not editable. Typed text lives in coach.draft, so a
// background sync re-render never loses it.
const wkVal = (id, saved) => coach.draft[id] !== undefined ? coach.draft[id] : saved;
function viewWeekPlanner() {
  const start = coach.week, thisMon = mondayOf(today());
  const fmtD = (d, o) => parse(d).toLocaleDateString('en-US', o);
  let h = `<div class="card"><div class="row between" style="margin-bottom:8px">
    <button data-act="wkweek" data-id="${thisMon}" ${start === thisMon ? 'disabled' : ''} aria-label="This week">‹</button>
    <strong>${start === thisMon ? 'This week' : 'Next week'} · ${esc(fmtD(start, {month:'short', day:'numeric'}))}–${esc(fmtD(addDays(start, 6), {month:'short', day:'numeric'}))}</strong>
    <button data-act="wkweek" data-id="${addDays(thisMon, 7)}" ${start !== thisMon ? 'disabled' : ''} aria-label="Next week">›</button></div>
    <div class="small mute" style="margin-bottom:6px">Fill the days you train and leave rest days empty. Trainees see each workout only on its own day. Clearing a saved day deletes it.</div>`;
  for (let i = 0; i < 7; i++) {
    const d = addDays(start, i), w = coach.workouts[d], prev = coach.workouts[addDays(d, -7)];
    const label = `${fmtD(d, {weekday:'long'})} · ${fmtD(d, {month:'short', day:'numeric'})}${d === today() ? ' · today' : ''}`;
    if (d < today()) {
      h += `<div class="entry" style="display:block"><div class="small mute">${esc(label)} · past</div><div>${w ? esc(w.title) : '<span class="mute">Nothing posted</span>'}</div></div>`;
      continue;
    }
    const tid = 'wk-t-' + d, bid = 'wk-b-' + d;
    h += `<div class="entry" style="display:block"><div class="meal" style="margin-top:4px">${esc(label)}</div>
      <input id="${tid}" maxlength="120" value="${esc(wkVal(tid, w ? w.title : ''))}" placeholder="${esc(prev ? 'Last week: ' + prev.title : 'Title, or leave empty for rest')}" aria-label="${esc(label)} title">
      <textarea id="${bid}" maxlength="5000" style="min-height:90px;margin-top:6px" placeholder="Workout" aria-label="${esc(label)} workout">${esc(wkVal(bid, w ? w.body : ''))}</textarea></div>`;
  }
  // The tab's message shows at the top too, but Save is down here: repeat it where the eye is.
  if (coach.msg) h += `<div class="note" style="margin-top:10px">${esc(coach.msg)}</div>`;
  h += `<div class="row" style="margin-top:10px"><button class="primary grow" data-act="wksave" ${coach.saving ? 'disabled' : ''}>${coach.saving ? 'Saving…' : 'Save week'}</button><button class="grow" data-act="wkclose">Close</button></div></div>`;
  return h;
}

// What saving the open week would do, per day: put, delete, or an error.
function weekChanges() {
  const out = [];
  for (let i = 0; i < 7; i++) {
    const d = addDays(coach.week, i);
    if (d < today()) continue;
    const w = coach.workouts[d];
    const t = wkVal('wk-t-' + d, w ? w.title : '').trim(), b = wkVal('wk-b-' + d, w ? w.body : '').trim();
    const name = parse(d).toLocaleDateString('en-US', {weekday:'long'});
    if (!t && b) out.push({d, name, err:'add a title'});
    else if (t && (!w || t !== w.title || b !== w.body)) out.push({d, name, put:{title:t, body:b}});
    else if (!t && !b && w) out.push({d, name, del:true});
  }
  return out;
}
const weekDirty = () => weekChanges().length > 0;

async function saveWeek() {
  const ch = weekChanges();
  const bad = ch.filter(c => c.err);
  if (bad.length) { coach.msg = 'Not saved: ' + bad.map(c => `${c.name} has a workout but no title`).join('; ') + '.'; return render(); }
  const dels = ch.filter(c => c.del);
  if (dels.length && !confirm(`Delete the workout on ${dels.map(c => c.name).join(', ')}? Those boxes are empty.`)) return;
  if (!ch.length) { coach.msg = 'Nothing changed.'; return render(); }
  coach.saving = true; render();
  const failed = [];
  for (const c of ch) {   // one at a time: a failure stops nothing else and is reported by day
    const r = c.del ? await api('DELETE', '/api/workouts/' + c.d) : await api('PUT', '/api/workouts/' + c.d, c.put);
    if (r.status === 401) { coach.saving = false; coach.status = 'login'; coach.msg = 'Your session expired. Log in again; days not saved yet are still in the editor.'; return render(); }
    if (!r.ok && !(c.del && r.status === 404)) { failed.push(`${c.name} (${(r.data && r.data.error) || 'error'})`); continue; }
    if (c.del) delete coach.workouts[c.d]; else coach.workouts[c.d] = r.data;
    delete coach.draft['wk-t-' + c.d]; delete coach.draft['wk-b-' + c.d];
  }
  coach.saving = false;
  const saved = ch.length - failed.length;
  coach.msg = failed.length ? `Saved ${saved} of ${ch.length} days. Not saved: ${failed.join(', ')}.` : `Week saved: ${saved} day${saved === 1 ? '' : 's'} updated.`;
  render();
}

// Who finished each day of the last week, with their notes.
function viewDoneWeek() {
  if (!coach.trainees.length) return '';
  let h = `<div class="card"><h2>Done this week</h2>`;
  let any = false;
  for (let i = 0; i < 7; i++) {
    const d = addDays(today(), -i), w = coach.workouts[d];
    if (!w) continue;
    any = true;
    const marks = coach.done.filter(m => m.date === d && m.done);
    const notes = coach.done.filter(m => m.date === d && m.note);
    h += `<div class="entry" style="display:block"><div class="small mute">${esc(i === 0 ? 'Today' : parse(d).toLocaleDateString('en-US', {weekday:'short', month:'short', day:'numeric'}))} · ${esc(w.title)}</div>
      <div>${marks.length ? marks.map(m => '✓ ' + esc(m.name)).join(', ') : '<span class="mute">Nobody yet</span>'}</div>` +
      notes.map(m => `<div class="small mute">${esc(m.name)}: “${esc(m.note)}”</div>`).join('') + `</div>`;
  }
  if (!any) h += `<div class="small mute">No workouts posted in the last 7 days.</div>`;
  return h + `</div>`;
}

async function coachAction(act, id) {
  coach.seq++;
  coach.msg = ''; coach.inCard = ['wmsave', 'wmdel'].includes(act);
  if (act === 'wsub') { coach.sub = id; render(); window.scrollTo(0, 0); return coachLoad(true); }
  if (act === 'wretry') { coach.status = 'unknown'; return render(); }
  if (act === 'wlogin') {
    const r = await api('POST', '/api/login', {password:$('#w-pass').value});
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'Login failed.'; return render(); }
    return coachLoad();
  }
  if (act === 'wlogout') { await api('POST', '/api/logout'); coach.status = 'login'; return render(); }
  if (act === 'wedit' || act === 'wcancel') { coach.editing = act === 'wedit' ? id : null; clearDraft('wo-'); return render(); }
  if (act === 'wcopy') {
    const prev = coach.workouts[addDays(id, -7)];
    if (prev) { coach.draft['wo-title'] = prev.title; coach.draft['wo-body'] = prev.body; render(); }
    return;
  }
  if (act === 'wsave') {
    const r = await api('PUT', '/api/workouts/' + id, {title:$('#wo-title').value, body:$('#wo-body').value});
    if (r.status === 401) { coach.status = 'login'; coach.msg = 'Your session expired. Log in again; your text is still in the editor.'; return render(); }
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'Could not save.'; return render(); }
    coach.workouts[id] = r.data; coach.editing = null; clearDraft('wo-'); coach.msg = 'Saved.'; return render();
  }
  if (act === 'wdel') {
    if (!confirm('Delete this workout?')) return;
    const r = await api('DELETE', '/api/workouts/' + id);
    if (!r.ok && r.status !== 404) { coach.msg = (r.data && r.data.error) || 'Could not delete.'; return render(); }
    delete coach.workouts[id]; coach.editing = null; clearDraft('wo-'); return render();
  }
  if (act === 'wsharecopy') {
    try { await navigator.clipboard.writeText($('#w-link').value); coach.msg = 'Link copied.'; }
    catch (e) { $('#w-link').select(); coach.msg = 'Select the link and copy it.'; }
    return render();
  }
  if (act === 'wflag') {
    if (id === coach.flag) return;
    const r = await api('PUT', '/api/flags/trainee_accounts', {state:id});
    if (r.status === 401) { coach.status = 'login'; return render(); }
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'Could not change the rollout.'; return render(); }
    coach.flag = id; coach.msg = `Trainee accounts: ${FLAG_LABEL[id]}.`; return render();
  }
  if (act === 'wtadd') {
    const r = await api('POST', '/api/trainees', {name:$('#t-name').value});
    if (r.status === 401) { coach.status = 'login'; return render(); }
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'Could not add.'; return render(); }
    coach.invite = {name:r.data.trainee.name, path:r.data.invitePath}; clearDraft('t-name');
    return coachLoad();
  }
  if (act === 'wtinvite') {
    const t = coach.trainees.find(x => String(x.id) === id);
    if (t && t.username && !confirm(`Make a password reset link for ${t.name}? Their current password keeps working until they use it.`)) return;
    const r = await api('POST', `/api/trainees/${id}/invite`);
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'Could not make a link.'; return render(); }
    coach.invite = {name:r.data.trainee.name, path:r.data.invitePath};
    return coachLoad();
  }
  if (act === 'wtclaude') {
    const t = coach.trainees.find(x => String(x.id) === id), at = coach.meas;
    if (!t || !at) return;
    const r = await api('PATCH', `/api/trainees/${id}`, {claudeChat:$('#cm-claude').value});
    if (r.status === 401) { coach.status = 'login'; return render(); }
    at.chatMsg = r.ok ? (r.data.claudeChat ? 'Saved. It is on their page now.' : 'Link removed.') : ((r.data && r.data.error) || 'Could not save.');
    if (r.ok) { Object.assign(t, r.data); delete coach.draft['cm-claude']; }
    return render();
  }
  if (act === 'wtpilot' || act === 'wtdisable') {
    const t = coach.trainees.find(x => String(x.id) === id);
    if (!t) return;
    if (act === 'wtdisable' && !t.disabled && !confirm(`Disable ${t.name}? They are logged out and cannot log in until you enable them.`)) return;
    const r = await api('PATCH', `/api/trainees/${id}`, act === 'wtpilot' ? {pilot:!t.pilot} : {disabled:!t.disabled});
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'Could not save.'; return render(); }
    Object.assign(t, r.data); return render();
  }
  if (act === 'wtexport' || act === 'wtdelete') {
    const t = coach.trainees.find(x => String(x.id) === id);
    if (!t) return;
    if (act === 'wtdelete' && !confirm(`Delete ${t.name} for good? Their login, done marks, notes and measurements are removed and cannot be brought back. Export first if you want a copy.`)) return;
    const r = await api(act === 'wtexport' ? 'GET' : 'DELETE', `/api/trainees/${id}` + (act === 'wtexport' ? '/export' : ''));
    if (r.status === 401) { coach.status = 'login'; return render(); }
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'That did not work. Try again.'; return render(); }
    if (act === 'wtexport') { saveFile(r.data, 'trainee-' + (t.username || t.id) + '-' + today() + '.json'); return render(); }
    if (coach.meas && String(coach.meas.id) === id) coach.meas = null;
    await coachLoad();
    coach.msg = `${t.name} was deleted.`; return render();
  }
  if (act === 'wtcopy') {
    try { await navigator.clipboard.writeText($('#t-link').value); coach.msg = 'Link copied.'; }
    catch (e) { $('#t-link').select(); coach.msg = 'Select the link and copy it.'; }
    return render();
  }
  if (act === 'wtclose') { coach.invite = null; return render(); }
  if (act === 'wmflag') {
    if (id === coach.mflag) return;
    const r = await api('PUT', '/api/flags/measurements', {state:id});
    if (r.status === 401) { coach.status = 'login'; return render(); }
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'Could not change the rollout.'; return render(); }
    coach.mflag = id; coach.msg = `Measurements: ${FLAG_LABEL[id]}.`; return render();
  }
  if (act === 'wmopen') {
    const t = coach.trainees.find(x => String(x.id) === id);
    const r = await api('GET', `/api/trainees/${id}/measurements`);
    if (r.status === 401) { coach.status = 'login'; return render(); }
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'Could not load measurements.'; return render(); }
    coach.meas = {id, name:t ? t.name : '', list:r.data.measurements, edit:'', form:false}; coach.invite = null; clearDraft('cm-'); render(); window.scrollTo(0, 0);
    return coachLoad(true);
  }
  if (act === 'wmclose') { coach.meas = null; coach.invite = null; clearDraft('cm-'); render(); return window.scrollTo(0, 0); }
  if (act === 'wmadd' || act === 'wmedit' || act === 'wmcancel') {
    Object.assign(coach.meas, {edit:act === 'wmedit' ? id : '', form:act !== 'wmcancel'}); clearDraft('cm-'); render();
    const c = document.getElementById('cm-card'); if (c) c.scrollIntoView();
    return;
  }
  if (act === 'wmsave' || act === 'wmdel') {
    const m = coach.meas, date = $('#cm-date').value;
    if (!date) { coach.msg = 'Pick a date.'; return render(); }
    let r;
    if (act === 'wmdel') {
      if (!confirm(`Delete ${m.name}'s measurements on ${date}?`)) return;
      r = await api('DELETE', `/api/trainees/${m.id}/measurements/${m.edit}`);
    } else {
      const body = {};
      for (const [k, name] of MFIELDS) {
        const raw = $('#cm-' + k).value.trim().replace(',', '.');
        if (!raw) continue;
        if (!Number.isFinite(Number(raw))) { coach.msg = `${name}: enter a number.`; return render(); }
        body[k] = Number(raw);
      }
      if (!Object.keys(body).length) { coach.msg = 'Enter at least one measurement.'; return render(); }
      if (m.list.some(x => x.date === date) && date !== m.edit && !confirm(`${m.name} already has measurements on ${date}. Replace them?`)) return;
      r = await api('PUT', `/api/trainees/${m.id}/measurements/${date}`, body);
    }
    if (r.status === 401) { coach.status = 'login'; return render(); }
    if (!r.ok) { coach.msg = (r.data && r.data.error) || 'Could not save.'; return render(); }
    m.list = r.data.measurements; m.edit = ''; m.form = false; clearDraft('cm-');
    coach.msg = act === 'wmdel' ? 'Deleted.' : `Saved ${m.name}'s measurements.`; return render();
  }
  if (act === 'wkopen') {
    // On Friday to Sunday, start with next week: that's the week being planned.
    const dow = parse(today()).getDay();
    coach.week = addDays(mondayOf(today()), (dow === 0 || dow >= 5) ? 7 : 0);
    coach.draft = {}; coach.editing = null; return render();
  }
  if (act === 'wkweek') { coach.week = id; return render(); }   // drafts are kept per day, so switching weeks loses nothing
  if (act === 'wksave') return saveWeek();
  if (act === 'wkclose') {
    if (weekDirty() && !confirm('Close without saving? Your changes to this week will be lost.')) return;
    coach.week = null; coach.draft = {}; return render();
  }
  if (act === 'wsharerotate') {
    if (!confirm('Reset the trainee link? The old link stops working and you will need to send the new one.')) return;
    const r = await api('POST', '/api/share/rotate');
    if (r.ok) { coach.share = r.data.path; coach.msg = 'New link created. Send it to your trainees.'; }
    return render();
  }
}

function syncText() {
  const n = pending(), ago = Y.last ? Math.round((Date.now() - Y.last) / 60000) : null;
  const when = ago === null ? 'not synced yet' : ago < 1 ? 'synced just now' : `synced ${ago} min ago`;
  const waiting = n ? ` ${n} change${n === 1 ? '' : 's'} waiting.` : '';
  if (Y.status === 'offline') return `Offline: ${when}.${waiting} They sync when you are back online; nothing is lost meanwhile.`;
  if (Y.status === 'login') return `Logged out, so not syncing.${waiting} <a href="/login">Log in again</a>; your changes stay here until then.`;
  if (Y.status === 'error') return `The server had a problem; ${when}.${waiting} It retries every minute.`;
  return `Your log is saved on your server and shows on every device you log in on: ${when}.${waiting}`;
}

/* ---------- reminders (api/push.go) ---------- */
// The server sends them, so this device only has to subscribe. Which ones and
// when is a synced setting (settings.remind, defaults in plan.json); being on
// is per device. Every start repeats the subscription: after a new login, or
// when the browser dropped it, the reminders carry on by themselves.
const REMIND = PLAN.reminders || [];
const PUSH_KEY = 'plan_tracker_push_v1';
const push = {status:'', busy:false, msg:''}; // status: '', none, install, denied, off, on
const pushWanted = v => {
  try { if (v !== undefined) localStorage.setItem(PUSH_KEY, v ? 'on' : 'off'); return localStorage.getItem(PUSH_KEY) === 'on'; } catch (e) { return false; }
};
const pushCan = () => 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;
const remindOf = r => ({at:r.at, off:false, ...((S.settings.remind || {})[r.id] || {})});
function setRemind(id, change) {
  const all = S.settings.remind || {};
  S.settings.remind = {...all, [id]:{...(all[id] || {}), ...change}};
  save();
}
const keyBytes = s => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt(0));
const keyText = buf => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
const pushSub = async () => (await navigator.serviceWorker.ready).pushManager.getSubscription();

// Subscribes this device (or finds its subscription) and tells the server.
async function pushRegister() {
  const k = await api('GET', '/api/push');
  if (!k.ok) throw new Error(k.status === 401 ? 'Log in again first.' : 'The server did not answer. Try again in a minute.');
  const pm = (await navigator.serviceWorker.ready).pushManager;
  let sub = await pm.getSubscription();
  // Made for another server key (a rebuilt database): it would never work.
  if (sub && sub.options && sub.options.applicationServerKey && keyText(sub.options.applicationServerKey) !== k.data.publicKey) { await sub.unsubscribe(); sub = null; }
  if (!sub) sub = await pm.subscribe({userVisibleOnly:true, applicationServerKey:keyBytes(k.data.publicKey)});
  const r = await api('POST', '/api/push/subscribe', {endpoint:sub.endpoint, p256dh:keyText(sub.getKey('p256dh')), auth:keyText(sub.getKey('auth'))});
  if (!r.ok) throw new Error((r.data && r.data.error) || 'The server did not accept this device.');
}

async function pushStart() {
  if (!pushCan()) {
    const ios = /iPhone|iPad|iPod/.test(navigator.userAgent || '');
    push.status = ios && !navigator.standalone ? 'install' : 'none';
  } else if (Notification.permission === 'denied') push.status = 'denied';
  else if (Notification.permission !== 'granted' || !pushWanted()) push.status = 'off';
  else {
    push.status = 'on';
    try { await pushRegister(); push.msg = ''; } catch (e) { if (navigator.onLine !== false) push.msg = 'Reminders may not arrive: ' + e.message; }
  }
  if (ui.tab === 'settings') render();
}

async function pushAction(act) {
  if (push.busy) return;
  push.busy = true; push.msg = '';
  try {
    if (act === 'pushon') {
      const p = await Notification.requestPermission(); // first: iPhones only ask right after a tap
      if (p !== 'granted') { push.status = p === 'denied' ? 'denied' : 'off'; return; }
      render();
      await pushRegister();
      pushWanted(true); push.status = 'on'; push.msg = 'On. Send a test to see one.';
    } else if (act === 'pushoff') {
      const sub = await pushSub();
      pushWanted(false); push.status = 'off';
      if (sub) { await sub.unsubscribe(); await api('POST', '/api/push/unsubscribe', {endpoint:sub.endpoint}); }
    } else {
      const sub = await pushSub();
      const r = sub ? await api('POST', '/api/push/test', {endpoint:sub.endpoint}) : null;
      push.msg = !r ? 'Turn reminders off and on again.' : r.ok ? 'Sent. It should show within a few seconds.' : (r.data && r.data.error) || 'That did not work.';
    }
  } catch (e) { push.msg = e instanceof TypeError ? 'No connection. Try again when you are online.' : e.message || 'That did not work.'; }
  finally { push.busy = false; render(); }
}

function viewReminders() {
  const text = {
    install:'On an iPhone, reminders only work from the home screen. In Safari: Share, then Add to Home Screen. Open the app from there and come back to this page.',
    none:'This browser cannot show notifications.',
    denied:'Notifications are blocked for this app. Allow them in your phone or browser settings, then reopen the app.',
    off:'Up to three a day, and only for what you have not logged yet.',
  }[push.status];
  const btn = (act, label, cls) => `<button class="${cls} grow" data-act="${act}" ${push.busy ? 'disabled' : ''}>${label}</button>`;
  let h = `<div class="card"><h2>Reminders</h2>`;
  if (text) h += `<div class="small">${text}</div>`;
  if (push.status === 'off') h += `<div class="row" style="margin-top:8px">${btn('pushon', push.busy ? 'Turning on...' : 'Turn on for this device', 'primary')}</div>`;
  if (push.status === 'on') {
    h += REMIND.map(r => {
      const v = remindOf(r);
      return `<div class="row between" style="margin-bottom:10px"><label class="check grow" style="color:var(--ink);font-size:16px;margin:0"><input type="checkbox" data-remind="${r.id}" ${v.off ? '' : 'checked'}><span>${esc(r.l)}<br><span class="mute small">${esc(r.d)}</span></span></label>` +
        (r.at === 'wake' ? '' : `<input type="time" style="width:auto;flex:none" aria-label="${esc(r.l)}: time" data-remindat="${r.id}" value="${esc(v.at)}">`) + `</div>`;
    }).join('') +
    `<div class="mute small" style="margin-bottom:8px">Times are New York time and apply to all your devices.</div>
    <div class="row">${btn('pushtest', 'Send a test', '')}${btn('pushoff', 'Turn off here', '')}</div>`;
  }
  if (push.msg) h += `<div class="small" role="status" style="margin-top:8px">${esc(push.msg)}</div>`;
  return h + `</div>`;
}

function viewSettings() {
  const s = S.settings;
  const fld = (k, label, step) => `<div><label for="s-${k}">${label}</label><input id="s-${k}" data-setting="${k}" inputmode="decimal" value="${s[k]}"></div>`;
  return `<h1>Settings</h1>
  <div class="card"><h2>Daily targets</h2>
    <div class="grid2">${fld('kcal', 'Calories (training day)')}${fld('rest', 'Rest-day reduction (kcal)')}${fld('p', 'Protein (g)')}${fld('c', 'Carbs (g)')}${fld('f', 'Fat (g)')}${fld('s', 'Saturated fat limit (g)')}${fld('fi', 'Fiber (g)')}${fld('w', 'Water (L)')}${fld('sw', 'Start weight (kg)')}${fld('gw', 'Goal weight (kg)')}</div>
    <div class="mute small" style="margin-top:8px">Rest days and Zone 2 days use the lower calorie target. Targets apply to all days, past and future.</div></div>
  ${viewMine()}
  ${viewReminders()}
  <div class="card"><h2>Claude chat</h2>
    <label for="s-chat">Link to the chat the Ask Claude buttons open</label>
    <input id="s-chat" data-chat="1" inputmode="url" autocomplete="off" placeholder="https://claude.ai/chat/..." value="${esc(s.claudeChat || '')}">
    <div class="mute small" style="margin-top:6px">On claude.ai, open the chat and copy the address from the browser bar. Empty = each tap opens a new chat.</div></div>
  <div class="card"><h2>Sync</h2>
    <div class="small" style="margin-bottom:8px">${syncText()}</div>
    <div class="row"><button class="grow" data-act="syncnow">Sync now</button><button class="grow" data-act="redownload">Re-download from server</button></div></div>
  <div class="card"><h2>Backup</h2>
    <div class="mute small" style="margin-bottom:8px">Your log syncs to your server, which is backed up nightly. A file backup is still a good idea now and then.${S.lastExport ? ' Last export: ' + new Date(S.lastExport).toLocaleDateString() + '.' : ''}</div>
    <div class="row"><button class="primary grow" data-act="export">Export backup</button><button class="grow" data-act="import">Import backup</button></div>
    <input id="import-file" type="file" accept="application/json,.json" hidden></div>
  <div class="card small mute"><strong>Install on your phone:</strong> iPhone Safari → Share → Add to Home Screen. Android Chrome → menu → Install app. This app estimates nutrition from the plan's menu and is not medical advice.</div>`;
}

function render() {
  const app = $('#app');
  const keep = document.activeElement && document.activeElement.id;
  const scroll = window.scrollY;
  let body = ui.tab === 'plan' ? viewPlan() : ui.tab === 'today' ? viewToday() : ui.tab === 'week' ? viewWeek() : ui.tab === 'coach' ? viewCoach() : ui.tab === 'shop' ? viewShop() : viewSettings();
  app.innerHTML = body + `<nav><button data-act="tab" data-id="plan" class="${ui.tab === 'plan' || ui.tab === 'shop' ? 'on' : ''}">Plan</button><button data-act="tab" data-id="today" class="${ui.tab === 'today' ? 'on' : ''}">Today</button><button data-act="tab" data-id="week" class="${ui.tab === 'week' ? 'on' : ''}">Progress</button><button data-act="tab" data-id="coach" class="${ui.tab === 'coach' ? 'on' : ''}">Coach</button><button data-act="tab" data-id="settings" class="${ui.tab === 'settings' ? 'on' : ''}">Settings</button></nav>`;
  window.scrollTo(0, scroll);
  if (keep && (keep.startsWith('qa-') || keep.startsWith('mn-') || keep.startsWith('wk-') || keep.startsWith('cm-') || keep.startsWith('wo-') || keep === 't-name' || keep.startsWith('ed-') || keep.startsWith('nf-') || keep === 'sm-name' || keep === 'fp-q')) { const el = document.getElementById(keep); if (el) el.focus(); }
}

/* ---------- actions ---------- */
function saveFile(data, name) {
  const a = document.createElement('a');
  a.href = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], {type:'application/json'})); a.download = name;
  document.body.appendChild(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(a.href), 2000);
}
function addFoods(ids, mealName, src) {
  edit(ui.date, day => {
    for (const id of ids) {
      const f = F[id];
      day.entries.push({id:uid(), meal:mealName, name:f.n, k:f.k, p:f.p, c:f.c, f:f.f, s:f.s, fi:f.fi, src:src || null});
    }
  });
}

function closeAll() { ui.pick = null; ui.mark = null; ui.fp = null; ui.ed = null; ui.nf = null; ui.cal = ''; }
function onClick(ev) {
  const el = ev.target.closest('[data-act]');
  if (!el) return;
  const act = el.dataset.act, id = el.dataset.id, n = el.dataset.n;
  if (COACH_ACTS.has(act)) { coachAction(act, id); return; }
  if (act === 'pushon' || act === 'pushoff' || act === 'pushtest') { pushAction(act); return; }
  if (act === 'tab') { ui.tab = id; closeAll(); render(); window.scrollTo(0, 0); if (id === 'coach' && coach.status === 'in') coachLoad(true); }
  else if (act === 'bodyadd') { ui.tab = 'today'; ui.date = today(); closeAll(); render(); const c = $('#body-card'); if (c) c.scrollIntoView({block:'start'}); }
  else if (act === 'day') { ui.date = addDays(ui.date, Number(n)); closeAll(); render(); }
  else if (act === 'goday') { ui.date = id; if (ui.tab !== 'plan') ui.tab = 'today'; closeAll(); render(); window.scrollTo(0, 0); }
  else if (act === 'cal') { ui.cal = ui.cal ? '' : ui.date.slice(0, 7); render(); }
  else if (act === 'calmon') { const [y, m] = ui.cal.split('-').map(Number); ui.cal = ymd(new Date(y, m - 1 + Number(n), 1)).slice(0, 7); render(); }
  else if (act === 'dayfull') { edit(ui.date, d => { d.full = id; }); render(); }
  else if (act === 'ented') { const e = getDay(ui.date).entries.find(q => q.id === id); if (e) openEntry(e); render(); }
  else if (act === 'edport') { const ed = ui.ed; ed.x = Number(n); for (const k of MK) ed.v[k] = String(r1(ed.from[k] / ed.x0 * ed.x)); render(); }
  else if (act === 'edsave') { saveEntry(); render(); }
  else if (act === 'edcancel') { ui.ed = null; render(); }
  else if (act === 'bfopt') { setBreakfast(ui.date, id); ui.pick = null; render(); }
  else if (act === 'addopt') { const o = OPTS.find(q => q.id === id); ui.pick = null; if (o) addFoods(o.foods, BF.name); render(); }
  else if (act === 'rbapply') { applyRebalance(ui.date); render(); }
  else if (act === 'fpopen') {
    const x = id && planItems(ui.date).find(q => q.id === id);
    ui.fp = {meal:x ? mealName(x.meal) : mealNow(), step:x ? x.id : null, q:'', basket:[]}; ui.pick = null; render();
  }
  else if (act === 'fpmeal') { ui.fp.meal = id; render(); }
  else if (act === 'fpadd') { toBasket(id, 1); ui.fp.msaved = ''; render(); }
  else if (act === 'fpmine') { const m = mine('meal').find(q => q.id === id); if (m) for (const i of mealItems(m)) toBasket(i.key, i.x); ui.fp.msaved = ''; render(); }
  else if (act === 'nfopen') { openFood(null, ui.fp ? ui.fp.q.trim() : ''); render(); const inp = document.getElementById(ui.nf.v.n ? 'nf-q' : 'nf-n'); if (inp) inp.focus(); }
  else if (act === 'nfedit') { openFood(id); render(); }
  else if (act === 'nfcancel') { ui.nf = null; render(); }
  else if (act === 'nfsave') { const made = saveFood(); if (made && ui.fp) { toBasket('my:' + made, 1); ui.fp.q = ''; } render(); }
  else if (act === 'minedel') {
    const f = (S.settings.foods || {})[id];
    if (!f || !confirm(`Delete “${f.n}”? Days already logged stay as they are.`)) return;
    putMine(id, {...f, del:1}); if (ui.nf && ui.nf.id === id) ui.nf = null; render();
  }
  else if (act === 'smopen') { ui.fp.mname = ''; render(); const inp = document.getElementById('sm-name'); if (inp) inp.focus(); }
  else if (act === 'smsave') { saveMeal(); render(); }
  else if (act === 'smcancel') { ui.fp.mname = null; ui.fp.merr = ''; render(); }
  else if (act === 'fpport') { ui.fp.basket[Number(id)].x = Number(n); ui.fp.msaved = ''; render(); }
  else if (act === 'fpdel') { ui.fp.basket.splice(Number(id), 1); ui.fp.msaved = ''; if (ui.fp.basket.length < 2) ui.fp.mname = null; render(); }
  else if (act === 'fpclose') { ui.fp = null; render(); }
  else if (act === 'fplog') {
    if (!ui.fp.basket.length) return;
    logPicked(); render();
    const rb = ui.tab === 'plan' && document.getElementById('rb');
    if (rb) rb.scrollIntoView({behavior:'smooth', block:'start'});
  }
  else if (act === 'water') { edit(ui.date, d => { d.water = Math.max(0, d.water + Number(n)); }); render(); }
  else if (act === 'pick') { ui.pick = id || null; render(); }
  else if (act === 'addmeal') {
    const m = MEALS.find(x => x.id === id);
    const ids = mealFoods(m, ui.date, el.dataset.choice, !!el.dataset.plan);
    ui.pick = null; addFoods(ids, m.name); render();
  }
  else if (act === 'plog') { togglePlanItem(id); render(); }
  else if (act === 'mark') {
    if (!id) { const inp = document.querySelector('[data-marknote]'); if (inp) setMark(ui.date, inp.dataset.marknote, m => { m.n = inp.value.trim().slice(0, 300); }); }
    ui.mark = id || null; render();
    const inp = id && document.getElementById('mn-' + id); if (inp) inp.focus();
  }
  else if (act === 'markset') {
    const inp = document.getElementById('mn-' + id), note = inp ? inp.value.trim().slice(0, 300) : null;
    setMark(ui.date, id, m => { m.s = m.s === el.dataset.s ? '' : el.dataset.s; if (note !== null) m.n = note; }); render();
  }
  else if (act === 'shopweek') { const st = shopState(); st.start = Number(n) ? addDays(st.start, Number(n)) : today(); st.have = {}; saveShop(st); render(); }
  else if (act === 'shophave') { const st = shopState(); st.have[id] = !st.have[id]; saveShop(st); render(); }
  else if (act === 'shopcopy') {
    const done = () => { el.textContent = 'Copied'; setTimeout(() => { el.textContent = 'Copy list'; }, 1500); };
    try { navigator.clipboard.writeText(shopText()).then(done, () => { el.textContent = 'Copy failed'; }); } catch (e) { el.textContent = 'Copy failed'; }
  }
  else if (act === 'askc') { try { navigator.clipboard.writeText(el.dataset.q); } catch (e) { /* the chat still opens */ } }
  else if (act === 'unplan') { (S.plan[ui.date] = S.plan[ui.date] || {})[id] = {}; save(); render(); }
  else if (act === 'del') { edit(ui.date, d => { d.entries = d.entries.filter(e => e.id !== id); }); render(); }
  else if (act === 'quick') {
    const g = k => num(document.getElementById('qa-' + k).value) || 0;
    const name = document.getElementById('qa-name').value.trim() || 'Quick add';
    const k = g('k');
    if (!k && !g('p')) return;
    edit(ui.date, d => d.entries.push({id:uid(), meal:'Quick add', name, k, p:g('p'), c:g('c'), f:g('f'), s:g('s'), fi:g('fi'), src:null}));
    render();
  }
  else if (act === 'export') {
    S.lastExport = Date.now(); save();
    saveFile(S, 'plan-tracker-backup-' + today() + '.json');
    render();
  }
  else if (act === 'import') $('#import-file').click();
  else if (act === 'syncnow') sync();
  else if (act === 'redownload') {
    const n = pending();
    if (!confirm('Replace the data on this device with the copy on your server?' + (n ? ` ${n} change${n === 1 ? '' : 's'} not synced yet will be lost.` : ''))) return;
    S = fresh(); persist(); Y = freshSync(); shadow = {}; saveSync(); render(); sync();
  }
}

function onChange(ev) {
  const el = ev.target;
  if (el.dataset.marknote) {
    const id = el.dataset.marknote, v = el.value.trim().slice(0, 300);
    setMark(ui.date, id, m => { m.n = v; });
  } else if (el.dataset.act === 'supp') {
    const id = el.dataset.id, on = el.checked;
    edit(ui.date, d => setSupp(d, id, on));
    render();
  } else if (el.dataset.field) {
    const f = el.dataset.field;
    const v = f === 'weight' || BODY.some(([k]) => k === f) ? el.value.trim().replace(',', '.') : el.value;
    edit(ui.date, d => { d[f] = v; });
    if (f === 'train') render();
  } else if (el.dataset.remind) {
    setRemind(el.dataset.remind, {off:!el.checked});
  } else if (el.dataset.remindat) {
    const r = REMIND.find(q => q.id === el.dataset.remindat);
    if (!/^\d\d:\d\d$/.test(el.value)) el.value = r.at;
    setRemind(r.id, {at:el.value});
  } else if (el.dataset.chat) {
    const v = el.value.trim().replace(/[?#].*$/, '');
    if (v === '' || CHAT_RE.test(v)) { S.settings.claudeChat = v; save(); el.value = v; }
    else { alert('That is not a claude.ai chat link. It looks like https://claude.ai/chat/ followed by a long id.'); el.value = S.settings.claudeChat || ''; }
  } else if (el.dataset.setting) {
    const v = num(el.value);
    if (v !== null && v > 0) { S.settings[el.dataset.setting] = v; save(); }
    else el.value = S.settings[el.dataset.setting];
  } else if (el.id === 'import-file' && el.files[0]) {
    const rd = new FileReader();
    rd.onload = () => {
      try {
        const o = JSON.parse(rd.result);
        if (!o || typeof o.days !== 'object') throw new Error('bad file');
        if (!confirm('Replace the data on this device with the backup? Its days also replace those on your server.')) return;
        S = {settings:{...DEFAULTS, ...(o.settings || {})}, days:o.days, plan:o.plan || {}, lastExport:o.lastExport || null};
        save();
        for (const d in S.days) delete Y.base[d]; // a backup replaces the server's days, it is not merged with them
        saveSync(); render();
      } catch (e) { alert('That file is not a valid backup.'); }
    };
    rd.readAsText(el.files[0]);
    el.value = ''; // so picking the same file again still triggers an import
  }
}

document.addEventListener('click', onClick);
document.addEventListener('change', onChange);
document.addEventListener('input', ev => {
  const id = ev.target && ev.target.id;
  if (id === 'fp-q' && ui.fp) { ui.fp.q = ev.target.value; const r = document.getElementById('fp-res'); if (r) r.innerHTML = fpResults(); return; }
  if (id && id.startsWith('nf-') && ui.nf) { ui.nf.v[id.slice(3)] = ev.target.value; return; }
  if (id === 'sm-name' && ui.fp) { ui.fp.mname = ev.target.value; return; }
  if (id && id.startsWith('ed-') && ui.ed) { ui.ed.v[id.slice(3)] = ev.target.value; return; }
  if (id && /^(wk-|cm-|wo-|t-name)/.test(id)) coach.draft[id] = ev.target.value;
});
if (location.hash === '#today') { ui.tab = 'today'; history.replaceState(null, '', './'); }
render();

/* midnight rollover: if the app stays open overnight, jump to the new day */
let lastToday = today();
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible' && today() !== lastToday) {
    if (ui.date === lastToday) ui.date = today();
    lastToday = today(); render();
  }
});

/* sync triggers: on start, when the network comes back, when the app comes to
   the front, every minute while open, and 1.5 s after each change (save()) */
window.addEventListener('online', () => sync());
document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') sync(); });
setInterval(() => { if (document.visibilityState === 'visible') sync(); }, 60000);
scheduleSync(300);

if ('serviceWorker' in navigator && location.protocol.indexOf('http') === 0) {
  navigator.serviceWorker.register('sw.js').catch(() => {});
  // A tapped reminder opens Today, whatever was on screen.
  navigator.serviceWorker.addEventListener('message', ev => {
    if (ev.data && ev.data.open === 'today') { ui.tab = 'today'; ui.date = today(); closeAll(); render(); window.scrollTo(0, 0); }
  });
}
pushStart();
window.__tracker = {S: () => S, Y: () => Y, sync, save, F, MEALS, analysis, totals, planItems, itemDone, ui, rebalance, mergeDay, dayState, kcalTarget, dayTargets}; // for tests
})();
