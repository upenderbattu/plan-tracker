// Runs the real site/*.js files in Node with a small stand-in for the browser.
// Called by frontend_test.go, which passes the Go side's day plans as a file:
//   node frontend.mjs <site dir> <cases.json>
// Prints one line per problem and exits 1 if there are any.
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';

const [site, casesFile] = process.argv.slice(2);
const read = f => fs.readFileSync(path.join(site, f), 'utf8');
const problems = [];
const check = (ok, msg) => { if (!ok) problems.push(msg); };
const settle = async () => { for (let i = 0; i < 20; i++) await new Promise(r => setImmediate(r)); };
const answer = (status, body) => ({status, ok:status >= 200 && status < 300, headers:{get:() => 'application/json'}, json:async () => JSON.parse(JSON.stringify(body))});

// A page with one real element per id; enough for code that writes innerHTML
// and listens on document. fetch goes to `routes(method, path)`.
function browser(pathname, routes) {
  const els = {}, listeners = {}, store = {};
  const el = id => els[id] || (els[id] = {id, innerHTML:'', textContent:'', value:'', className:'', dataset:{}, style:{},
    addEventListener() {}, focus() {}, select() {}, scrollIntoView() {}});
  const on = (type, fn) => (listeners[type] = listeners[type] || []).push(fn);
  const location = {pathname, origin:'https://example.test', protocol:'https:', hash:'', search:'', href:'https://example.test' + pathname};
  const w = {
    console, URL, URLSearchParams, Blob, Date, Intl, location,
    document:{getElementById:el, querySelector:s => s[0] === '#' ? el(s.slice(1)) : null, querySelectorAll:() => [],
      addEventListener:on, visibilityState:'visible', activeElement:null},
    localStorage:{getItem:k => k in store ? store[k] : null, setItem:(k, v) => { store[k] = String(v); }, removeItem:k => { delete store[k]; }},
    navigator:{}, history:{replaceState:(a, b, url) => { location.pathname = url; }},
    addEventListener:on, scrollTo() {}, scrollY:0, confirm:() => true, alert:m => { throw new Error('alert: ' + m); },
    setTimeout:() => 0, clearTimeout() {}, setInterval:() => 0, clearInterval() {},
    fetch:async (url, opt = {}) => routes(opt.method || 'GET', String(url)),
  };
  w.window = w; w.self = w; w.globalThis = w;
  return {w, el, click:data => { const t = {dataset:data}; t.closest = () => t; for (const fn of listeners.click || []) fn({target:t, preventDefault() {}}); }};
}
const run = (b, file) => vm.runInNewContext(read(file), b.w, {filename:'site/' + file});

process.on('unhandledRejection', e => problems.push('unhandled error: ' + (e && e.stack || e)));

// 1. Every script parses, and every file the offline cache lists exists
//    (one missing file and the service worker never installs).
for (const f of fs.readdirSync(site).filter(f => f.endsWith('.js'))) {
  try { new vm.Script(read(f), {filename:'site/' + f}); } catch (e) { problems.push(`site/${f} does not parse: ${e.message}`); }
}
const cached = /const FILES = \[([^\]]*)\]/.exec(read('sw.js'));
check(cached, 'sw.js: FILES list not found');
for (const m of (cached ? cached[1] : '').matchAll(/'([^']+)'/g)) if (m[1] !== './') check(fs.existsSync(path.join(site, m[1])), `sw.js caches ${m[1]}, which does not exist`);

// 2. The app starts and draws every tab.
const flags = {trainee_accounts:'on', measurements:'on'};
const app = browser('/', (method, url) => {
  const p = url.split('?')[0];
  if (p === 'plan.json') return answer(200, JSON.parse(read('plan.json')));
  if (p === '/api/me') return answer(200, {ok:true});
  if (p === '/api/workouts') return answer(200, {workouts:[]});
  if (p === '/api/share') return answer(200, {path:'/w/x'});
  if (p === '/api/flags') return answer(200, flags);
  if (p === '/api/trainees') return answer(200, {trainees:[{id:1, name:'Test Person', username:'test', pilot:true, disabled:false}]});
  if (p === '/api/done') return answer(200, {done:[]});
  return answer(503, {error:'not in this test'});
});
run(app, 'app.js');
await settle();
const T = app.w.__tracker;
if (!T) problems.push('site/app.js did not start');
else {
  const draw = what => {
    const html = app.el('app').innerHTML;
    check(html.length > 200, `${what}: nothing drawn`);
    const bad = /.{0,60}\b(undefined|NaN|\[object Object\]).{0,60}/.exec(html);
    check(!bad, `${what}: shows "${bad && bad[0]}"`);
  };
  for (const tab of ['plan', 'today', 'week', 'coach', 'settings', 'shop']) {
    try { app.click({act:'tab', id:tab}); await settle(); draw(tab + ' tab'); } catch (e) { problems.push(`${tab} tab: ${e.stack}`); }
  }
  check(app.el('app').innerHTML.length && T.ui.tab === 'shop', 'tabs do not switch');

  // 3. The app and the Claude connector (dayPlan in api/plan.go) agree on each
  //    day: which meals, when, which foods, and what one tap logs.
  const NAMES = Object.fromEntries(T.MEALS.map(m => [m.id, m.name]));
  const macros = {k:'kcal', p:'protein_g', c:'carbs_g', f:'fat_g', s:'sat_fat_g', fi:'fiber_g'};
  for (const {plan, changes} of JSON.parse(fs.readFileSync(casesFile, 'utf8'))) {
    const d = plan.date, S = T.S();
    delete S.days[d]; S.plan[d] = changes || {};   // a date can come up in more than one case
    const items = T.planItems(d), meals = items.filter(x => x.meal);
    const same = (what, js, go) => check(JSON.stringify(js) === JSON.stringify(go), `${d} ${what}: app ${JSON.stringify(js)}, connector ${JSON.stringify(go)}`);
    same('meals', meals.map(x => x.meal).sort(), plan.meals.map(m => m.meal).sort());
    const train = items.find(x => x.id === 'train');
    same('training', [train.title, train.t], [plan.training, plan.training_at]);
    if (plan.wake_at) same('wake-up', items.find(x => x.id === 'wake').t, plan.wake_at);
    T.ui.tab = 'plan'; T.ui.date = d;
    for (const m of plan.meals) {
      const x = meals.find(q => q.meal === m.meal);
      if (!x) continue;
      same(m.meal + ' time', x.t, m.time);
      same(m.meal + ' foods', x.ing.slice().sort(), m.foods.map(f => f.name + (f.estimate ? ' (estimate)' : '')).sort());
      app.click({act:'plog', id:x.id});
      const logged = ((S.days[d] || {}).entries || []).filter(e => e.meal === NAMES[m.meal]);
      const t = T.totals({entries:logged});
      for (const [js, go] of Object.entries(macros)) {
        check(Math.abs(t[js] - m.totals[go]) <= 0.6, `${d} ${m.meal} ${go}: app logs ${t[js]}, connector says ${m.totals[go]}`);
      }
    }
    draw('plan tab on ' + d);
  }
}

// 4. Trainee page: a used or expired invite link leads to the login form, or
//    straight to the workout for someone still logged in.
const trainee = async (loggedIn, inviteStatus) => {
  const b = browser('/t/invite/abc', (method, url) => {
    if (url.startsWith('/api/t/invite/')) return answer(inviteStatus, inviteStatus === 200 ? {name:'Test Person'} : {error:'this invite link has expired or was already used'});
    if (url === '/api/t/today') return loggedIn ? answer(200, {name:'Test Person', date:'2026-12-22', today:null, workout:null, history:[], team:[], features:{}}) : answer(401, {error:'log in'});
    return answer(404, {error:'not found'});
  });
  run(b, 't.js');
  await settle();
  return {html:b.el('app').innerHTML, path:b.w.location.pathname};
};
let t = await trainee(false, 404);
check(t.html.includes('id="login"') && t.html.includes('already used') && t.path === '/t', `used invite, logged out: expected the login form, got ${t.path} ${t.html.slice(0, 300)}`);
t = await trainee(true, 404);
check(t.html.includes('Test Person') && !t.html.includes('id="login"') && t.path === '/t', `used invite, logged in: expected the workout page, got ${t.path} ${t.html.slice(0, 300)}`);
t = await trainee(false, 200);
check(t.html.includes('id="inv"'), `new invite: expected the sign-up form, got ${t.html.slice(0, 300)}`);

await settle();
if (problems.length) { console.log(problems.slice(0, 30).join('\n')); process.exit(1); }
console.log('front end ok');
