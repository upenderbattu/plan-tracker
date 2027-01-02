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
  const el = id => els[id] || (els[id] = {id, innerHTML:'', textContent:'', value:'', className:'', dataset:{}, style:{}, on:{},
    addEventListener(type, fn) { this.on[type] = fn; }, focus() {}, select() {}, scrollIntoView() {}});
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
    fetch:async (url, opt = {}) => routes(opt.method || 'GET', String(url), opt),
  };
  w.window = w; w.self = w; w.globalThis = w;
  return {w, el, click:data => { const t = {dataset:data}; t.closest = () => t; for (const fn of listeners.click || []) fn({target:t, preventDefault() {}}); },
    type:(id, value) => { for (const fn of listeners.input || []) fn({target:{id, value}}); },
    tap:data => { const t = {dataset:data}; t.closest = () => t; el('app').on.click({target:t}); },   // t.js listens on #app
    change:(data, props) => { for (const fn of listeners.change || []) fn({target:{dataset:data, files:[], ...props}}); }};
}
const run = (b, file) => { for (const f of ['chart.js', file]) vm.runInNewContext(read(f), b.w, {filename:'site/' + f}); };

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
const ymd = d => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
const T0 = ymd(new Date()), T1 = ymd(new Date(Date.now() - 2 * 864e5));
const flags = {trainee_accounts:'on', measurements:'on'};
const app = browser('/', (method, url) => {
  const p = url.split('?')[0];
  if (p === 'plan.json') return answer(200, JSON.parse(read('plan.json')));
  if (p === '/api/me') return answer(200, {ok:true});
  if (p === '/api/workouts') return answer(200, {workouts:[{date:T0, title:'Leg day', body:'Squats'}, {date:T1, title:'Engine day', body:'Row'}, {date:'2020-01-01', title:'Before joining', body:'x'}]});
  if (p === '/api/share') return answer(200, {path:'/w/x'});
  if (p === '/api/flags') return answer(200, flags);
  if (p === '/api/trainees') return answer(200, {trainees:[{id:1, name:'Test Person', username:'test', pilot:true, disabled:false, createdAt:T1 + 'T12:00:00Z'}]});
  if (p === '/api/trainees/1' && method === 'PATCH') return answer(400, {error:'that is not a Claude chat link, it looks like https://claude.ai/chat/ followed by a long id'});
  if (p === '/api/done') return answer(200, {done:[{date:T1, traineeId:1, name:'Test Person', done:true, note:'felt good'}]});
  if (p === '/api/trainees/1/measurements') return answer(200, {measurements:[{date:T0, weightKg:79}, {date:T1, weightKg:80}]});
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

  // Coach sub-tabs: each shows its own things only; a person opens with
  // their workouts and measurements.
  app.click({act:'tab', id:'coach'}); await settle();
  const html = () => app.el('app').innerHTML;
  const shows = (what, yes, no) => { draw(what); for (const x of yes) check(html().includes(x), `${what}: "${x}" missing`); for (const x of no) check(!html().includes(x), `${what}: shows "${x}"`); };
  shows('coach workouts', ['Next 14 days', 'Leg day'], ['Shared link', 'Add a person']);
  app.click({act:'wsub', id:'admin'}); await settle(); shows('coach admin', ['Shared link', 'Log out'], ['Next 14 days', 'Add a person']);
  app.click({act:'wsub', id:'people'}); await settle(); shows('coach people', ['Test Person', '1 of 2 done', 'Add a person'], ['Next 14 days', 'Shared link']);
  app.click({act:'wmopen', id:'1'}); await settle(); shows('coach person', ['1 of 2', 'felt good', 'class="pt-chart"', '79 kg', 'Reset password'], ['Next 14 days', 'Add a person']);
  check(html().includes('cm-claude'), 'coach person: no Claude link field');
  app.el('cm-claude').value = 'x'; app.click({act:'wtclaude', id:'1'}); await settle(); shows('coach claude link', ['it looks like https://claude.ai/chat/'], []);
  app.click({act:'wmadd'}); await settle(); shows('coach add measurement', ['cm-weightKg'], ['class="pt-chart"']);
  app.click({act:'wmclose'}); await settle(); shows('coach back to people', ['Add a person'], []);

  // Your own measurements: a graph per measurement with two dates, none with one.
  const days = T.S().days, graphs = html => (html.match(/class="pt-chart"/g) || []).length;
  days['2026-12-06'] = {entries:[], supps:{}, water:0, waist:'86,5', chest:'100', notes:'', marks:{}};
  days['2026-12-13'] = {entries:[], supps:{}, water:0, waist:'85', arm:'33', notes:'', marks:{}};
  app.click({act:'tab', id:'week'}); draw('progress with measurements');
  check(graphs(app.el('app').innerHTML) === 1 && app.el('app').innerHTML.includes('85 cm'), 'progress: expected one graph (waist)');
  days['2026-12-13'].waist = ''; app.click({act:'tab', id:'week'}); draw('progress with single measurements');
  check(graphs(app.el('app').innerHTML) === 0, 'progress: a graph from a single measurement');
  delete days['2026-12-06']; delete days['2026-12-13'];

  // One calorie target per day everywhere: the plan's rest day counts until
  // training is logged. Half-logged days and today stay out of the averages.
  const back = n => ymd(new Date(new Date().setHours(12) - n * 864e5));
  const food = k => ({entries:[{id:'e1', meal:'Lunch', name:'Dal × 2', k, p:20, c:30, f:4, s:1, fi:6, src:'lib:dal'}], supps:{}, water:0, train:'', notes:'', marks:{}});
  const wed = [1, 2, 3, 4, 5, 6, 7].map(back).find(d => new Date(d + 'T12:00').getDay() === 3), base = T.S().settings;
  check(T.kcalTarget(wed) === base.kcal - base.rest && T.dayTargets(wed).k === T.kcalTarget(wed), 'planned rest day: target is not the rest-day one');
  days[wed] = {...food(500), train:'CrossFit'}; check(T.kcalTarget(wed) === base.kcal, 'logged training does not win over the plan'); delete days[wed];
  days[back(0)] = food(900); days[back(1)] = food(1950); days[back(2)] = food(700);
  let an = T.analysis();
  check(an.logged === 1 && an.kcal === 1950 && an.left.length === 2, `averages: counted ${an.logged} days, average ${an.kcal}`);
  app.click({act:'tab', id:'week'}); shows('progress with incomplete days', ['Not counted', 'incomplete, 700 kcal', 'today (not over yet)'], []);
  app.click({act:'goday', id:back(2)}); shows('incomplete day', ['Incomplete day.'], []);
  app.click({act:'dayfull', id:'y'}); check(T.dayState(back(2)) === 'full' && T.analysis().logged === 2, 'marking a day complete has no effect');
  app.click({act:'dayfull', id:'n'}); check(T.dayState(back(2)) === 'part', 'marking a day incomplete has no effect');

  // Changing a logged food: portion scales the numbers, cancel changes nothing.
  const e1 = () => days[back(2)].entries[0];
  app.click({act:'ented', id:'e1'}); shows('edit a food', ['ed-name', 'value="Dal"', 'value="700"'], []);
  app.click({act:'edport', n:'1'}); app.click({act:'edcancel'}); check(e1().k === 700, 'cancel changed the food');
  app.click({act:'ented', id:'e1'}); app.click({act:'edport', n:'1'}); app.click({act:'edsave'});
  check(e1().k === 350 && e1().p === 10 && e1().name === 'Dal' && e1().id === 'e1' && e1().src === 'lib:dal', 'half the portion: ' + JSON.stringify(e1()));
  app.click({act:'ented', id:'e1'}); T.ui.ed.v.k = 'abc'; app.click({act:'edsave'}); check(T.ui.ed && e1().k === 350, 'a bad number was saved');
  T.ui.ed.v.k = '410,5'; T.ui.ed.v.meal = 'Dinner'; app.click({act:'edsave'}); check(e1().k === 410.5 && e1().meal === 'Dinner', 'typed numbers: ' + JSON.stringify(e1()));

  // The month: every day once, and a tap goes there.
  T.ui.date = '2026-02-10'; app.click({act:'cal'}); draw('calendar');
  check((html().match(/data-act="goday" data-id="2026-02-/g) || []).length === 28, 'calendar: February 2026 does not have 28 days');
  app.click({act:'calmon', n:'-1'}); app.click({act:'calmon', n:'-1'}); check(T.ui.cal === '2025-12', 'calendar: two months back from 2026-02 is ' + T.ui.cal);
  app.click({act:'goday', id:'2025-12-31'}); check(T.ui.date === '2025-12-31' && !T.ui.cal, 'calendar: a tap does not open the day');
  for (const n of [0, 1, 2]) delete days[back(n)];

  // Your own foods and saved meals: type in, log, save as a meal, change, delete.
  {
    const mine = () => Object.values(T.S().settings.foods || {}), D0 = back(0);
    T.ui.date = D0; app.click({act:'tab', id:'today'}); app.click({act:'fpopen', id:''});
    app.type('fp-q', 'protein bar'); app.click({act:'nfopen'}); shows('own food form', ['Add your own food', 'value="protein bar"'], ['fp-res']);
    const fill = o => { for (const k in o) app.type('nf-' + k, o[k]); };
    app.click({act:'nfsave'}); shows('own food without calories', ['Fill in the calories'], []);
    fill({n:'Bar <b>', q:'1 bar, 60 g', k:'abc'}); app.click({act:'nfsave'}); shows('own food, bad number', ['plain numbers'], []);
    fill({k:'2100', p:'20', c:'22,5', f:'7', s:'9'}); app.click({act:'nfsave'}); shows('own food, sat fat over fat', ['part of fat'], []);
    fill({s:'3'}); app.click({act:'nfsave'}); shows('own food, typo', ['add up to about 233 kcal', 'Save anyway'], []);
    check(!mine().length, 'own food: saved with an open question');
    fill({k:'210'}); app.click({act:'nfsave'});
    const id = Object.keys(T.S().settings.foods)[0], bar = T.S().settings.foods[id];
    check(mine().length === 1 && bar.c === 22.5 && bar.fi === 0, 'own food: ' + JSON.stringify(mine()));
    shows('own food in the basket', ['Bar &lt;b&gt; (1 bar, 60 g)', 'Log 1 item'], ['Save as a meal', 'Bar <b>']);
    app.click({act:'fpadd', id:'lib:roti'}); app.click({act:'fpport', id:'1', n:'1.5'}); app.click({act:'fpadd', id:'lib:roti'});
    check(T.ui.fp.basket[1].x === 3, 'basket: 1½ and one more is ' + T.ui.fp.basket[1].x);
    app.click({act:'fpport', id:'1', n:'2'}); app.click({act:'smopen'}); app.click({act:'smsave'}); shows('meal without a name', ['Give the meal a name'], []);
    app.type('sm-name', 'Gym dinner'); app.click({act:'smsave'}); shows('meal saved', ['Saved as “Gym dinner”', 'My meals'], []);
    app.click({act:'fplog'});
    check(days[D0].entries.length === 2 && days[D0].entries[0].src === 'my:' + id && days[D0].entries[0].k === 210, 'own food logged: ' + JSON.stringify(days[D0].entries));
    const before = days[D0].entries.map(e => [e.name, e.k]);
    const meal = Object.entries(T.S().settings.foods).find(([, f]) => f.t === 'meal')[0];
    app.click({act:'tab', id:'settings'}); shows('own foods in settings', ['Gym dinner', '1 bar, 60 g'], []);
    app.click({act:'nfedit', id}); fill({k:'230'}); app.click({act:'nfsave'});
    check(T.S().settings.foods[id].k === 230 && T.S().settings.foods[id].at > bar.at && days[D0].entries[0].k === 210, 'changing a food must not change the log');
    app.click({act:'nfopen'}); fill({n:'bar <B>', k:'1'}); app.click({act:'nfsave'}); shows('same name twice', ['already have a food'], []); app.click({act:'nfcancel'});
    app.click({act:'minedel', id}); check(mine().length === 2 && T.S().settings.foods[id].del === 1, 'deleted food is gone for good');
    app.click({act:'tab', id:'today'}); app.click({act:'fpopen', id:''});
    check(!html().includes('data-id="my:'), 'a deleted food is still offered');
    app.click({act:'fpmine', id:meal}); app.click({act:'fplog'});
    const after = days[D0].entries.slice(2).map(e => [e.name, e.k]);
    check(after.length === 2 && after[0][1] === 230 && JSON.stringify(after[1]) === JSON.stringify(before[1]), 'saved meal logs ' + JSON.stringify(after));
    delete days[D0]; delete T.S().settings.foods;
  }

  // Reminders: the server's supplement times and steps are the plan's own.
  const steps = T.planItems(back(0)), supps = JSON.parse(read('plan.json')).supplements;
  for (const x of supps) {
    const it = steps.find(q => q.supps && q.supps.includes(x.id));
    check(it && it.id === x.step && (x.at === 'wake' ? it.id === 'wake' : it.t === x.at), `plan.json: supplement ${x.id} is not at step ${x.step}, ${x.at}`);
  }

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

// Reminders on a phone that can: on, times, test, off; and again after a restart.
{
  const calls = [];
  let sub = null, asked = 0;
  const bytes = n => new Uint8Array(n).fill(4).buffer;
  const mk = () => ({endpoint:'https://web.push.apple.com/x', getKey:k => bytes(k === 'auth' ? 16 : 65), options:{}, unsubscribe:async () => { sub = null; return true; }});
  const phone = browser('/', (method, url, opt) => {
    if (url === 'plan.json') return answer(200, JSON.parse(read('plan.json')));
    if (url.startsWith('/api/push')) { calls.push([method, url, opt.body && JSON.parse(opt.body)]); return url === '/api/push' ? answer(200, {publicKey:'BAQE'}) : answer(204, null); }
    return answer(503, {error:'not in this test'});
  });
  const reg = {pushManager:{getSubscription:async () => sub, subscribe:async () => (sub = mk())}};
  phone.w.navigator = {userAgent:'test', serviceWorker:{register:async () => reg, ready:Promise.resolve(reg), addEventListener() {}}};
  phone.w.PushManager = class {}; phone.w.atob = atob; phone.w.btoa = btoa;
  phone.w.Notification = {permission:'default', requestPermission:async () => { asked++; return (phone.w.Notification.permission = 'granted'); }};
  run(phone, 'app.js'); await settle();
  const html = () => phone.el('app').innerHTML, T = phone.w.__tracker;
  phone.click({act:'tab', id:'settings'});
  check(html().includes('Turn on for this device') && !asked && !calls.length, 'reminders: must wait for a tap before asking');
  phone.click({act:'pushon'}); await settle();
  const s = calls.find(c => c[1] === '/api/push/subscribe');
  check(s && s[2].endpoint === 'https://web.push.apple.com/x' && s[2].p256dh.length === 87 && s[2].auth.length === 22, 'reminders: subscribe sent ' + JSON.stringify(s));
  for (const x of ['Morning weigh-in', 'value="13:00"', 'value="20:30"', 'Send a test']) check(html().includes(x), `reminders: "${x}" missing`);
  phone.change({remindat:'noon'}, {value:'12:45'}); phone.change({remind:'weigh'}, {checked:false});
  check(JSON.stringify(T.S().settings.remind) === '{"noon":{"at":"12:45"},"weigh":{"off":true}}', 'reminders: settings ' + JSON.stringify(T.S().settings.remind));
  phone.click({act:'pushtest'}); await settle(); check(html().includes('Sent.'), 'reminders: no answer to the test');
  calls.length = 0; run(phone, 'app.js'); await settle();
  check(calls.some(c => c[1] === '/api/push/subscribe'), 'reminders: not repeated after a restart');
  phone.click({act:'tab', id:'settings'}); phone.click({act:'pushoff'}); await settle();
  check(!sub && calls.some(c => c[1] === '/api/push/unsubscribe') && html().includes('Turn on for this device'), 'reminders: still on after turning off');
}

// The service worker shows every push, readable or not, and a tap opens Today.
{
  const on = {}, shown = [], opened = [], posted = [];
  let windows = [], work;
  const w = {URL, location:{origin:'https://example.test'}, addEventListener:(t, fn) => { on[t] = fn; }, caches:{},
    registration:{showNotification:async (title, o) => { shown.push([title, o.body, o.tag]); }},
    clients:{matchAll:async () => windows, openWindow:async u => { opened.push(u); }}};
  w.self = w;
  vm.runInNewContext(read('sw.js'), w);
  const fire = async (type, ev) => { on[type]({...ev, waitUntil:p => { work = p; }}); await work; };
  await fire('push', {data:{json:() => ({title:'A', body:'B', tag:'noon'})}});
  await fire('push', {data:null});
  check(JSON.stringify(shown) === '[["A","B","noon"],["Plan Tracker","","reminder"]]', 'sw.js: push shows ' + JSON.stringify(shown));
  const notification = {close() {}};
  await fire('notificationclick', {notification});
  check(opened[0] === './#today', 'sw.js: a tap opens ' + opened[0]);
  windows = [{url:'https://example.test/t', focus() {}}, {url:'https://example.test/', postMessage:m => posted.push(m.open), focus:async () => {}}];
  await fire('notificationclick', {notification});
  check(opened.length === 1 && posted[0] === 'today', 'sw.js: a tap does not use the open app');
}

// 4. Trainee page: a used or expired invite link leads to the login form, or
//    straight to the workout for someone still logged in.
const trainee = async (loggedIn, inviteStatus) => {
  const b = browser('/t/invite/abc', (method, url, opt) => {
    if (url.startsWith('/api/t/invite/')) return answer(inviteStatus, inviteStatus === 200 ? {name:'Test Person'} : {error:'this invite link has expired or was already used'});
    if (url === '/api/t/today') return loggedIn ? answer(200, {name:'Test Person', date:'2026-12-22', today:null, workout:null, history:[], team:[], features:{}}) : answer(401, {error:'log in'});
    if (url === '/api/t/claude-chat') return answer(200, JSON.parse(opt.body));
    return answer(404, {error:'not found'});
  });
  run(b, 't.js');
  await settle();
  return {b, html:b.el('app').innerHTML, path:b.w.location.pathname};
};
let t = await trainee(false, 404);
check(t.html.includes('id="login"') && t.html.includes('already used') && t.path === '/t', `used invite, logged out: expected the login form, got ${t.path} ${t.html.slice(0, 300)}`);
t = await trainee(true, 404);
check(t.html.includes('Test Person') && !t.html.includes('id="login"') && t.path === '/t', `used invite, logged in: expected the workout page, got ${t.path} ${t.html.slice(0, 300)}`);
// Food log: no link yet = how to start; a saved link = buttons that open it.
{
  const html = () => t.b.el('app').innerHTML, chat = 'https://claude.ai/chat/01234567-89ab-cdef-0123-456789abcdef';
  check(t.html.includes('Start a food chat') && t.html.includes('claude.ai/new?q=') && !/undefined|NaN/.test(t.html), 'food log: no way to start');
  t.b.el('chat').value = chat; t.b.tap({act:'chatsave'}); await settle();
  check((html().match(new RegExp(`href="${chat}"`, 'g')) || []).length === 4 && !html().includes('id="chat"'), 'food log: link not used after saving');
  t.b.tap({act:'chatedit'}); check(html().includes(`value="${chat}"`), 'food log: link cannot be changed');
}
t = await trainee(false, 200);
check(t.html.includes('id="inv"'), `new invite: expected the sign-up form, got ${t.html.slice(0, 300)}`);

// 5. Sync: two devices edit the same day while offline; both keep everything.
//    `server` follows the rules of api/sync.go (tested there): a day whose base
//    is not the stored revision is not written, and pushed days always come back.
const sorted = v => JSON.parse(JSON.stringify(v, (k, x) => x && typeof x === 'object' && !Array.isArray(x) ? Object.fromEntries(Object.keys(x).sort().reverse().map(q => [q, x[q]])) : x));
const server = {rev:0, days:{}, settings:null, loseAnswer:false,
  sync({cursor, days, settings}) {
    if (settings) {   // newer side wins, foods merge by `at`
      const have = this.settings, newer = !have || settings.updatedAt > have.updatedAt, foods = {...(have && have.data.foods)};
      for (const [id, f] of Object.entries(settings.data.foods || {})) if (!foods[id] || f.at > foods[id].at) foods[id] = f;
      const win = newer ? settings : have;
      this.settings = {data:sorted({...win.data, foods}), updatedAt:win.updatedAt, rev:++this.rev};
    }
    for (const p of days) {
      const have = this.days[p.date];
      if (have && (p.base === undefined ? have.updatedAt >= p.updatedAt : p.base !== have.rev)) continue;
      this.days[p.date] = {date:p.date, data:sorted(p.data), updatedAt:p.updatedAt, rev:++this.rev};
    }
    const out = Object.values(this.days).filter(d => d.rev > cursor || days.some(p => p.date === d.date));
    const st = this.settings && (settings || this.settings.rev > cursor) ? this.settings : null;
    return {cursor:Math.max(cursor, ...out.map(d => d.rev), st ? st.rev : 0), days:out, changes:[], settings:st, more:false};
  }};
const device = async stored => {
  const dev = {online:true};
  const b = browser('/', (method, url, opt) => {
    if (url === 'plan.json') return answer(200, JSON.parse(read('plan.json')));
    if (url !== '/api/sync') return answer(503, {error:'not in this test'});
    if (!dev.online) throw new Error('offline');
    const res = server.sync(JSON.parse(opt.body));
    if (server.loseAnswer) { server.loseAnswer = false; throw new Error('answer lost'); }
    return answer(200, res);
  });
  for (const k in stored || {}) b.w.localStorage.setItem(k, stored[k]);
  run(b, 'app.js');
  await settle();
  dev.T = b.w.__tracker;
  dev.edit = fn => { fn(dev.T.S().days[D] = dev.T.S().days[D] || {entries:[], supps:{}, water:0, weight:'', notes:'', marks:{}}); dev.T.save(); };
  dev.sync = async () => { await dev.T.sync(); await settle(); };
  dev.day = () => dev.T.S().days[D] || {entries:[]};
  dev.names = () => dev.day().entries.map(e => e.name).sort().join(', ');
  dev.stored = () => Object.fromEntries(['plan_tracker_v1', 'plan_tracker_sync_v1'].map(k => [k, b.w.localStorage.getItem(k)]));
  return dev;
};
const D = '2026-12-01', eat = (id, name) => ({id, meal:'Quick add', name, k:100, p:1, c:1, f:1, s:0, fi:0, src:null});
const same = (what, got, want) => check(JSON.stringify(got) === JSON.stringify(want), `sync, ${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
const phone = await device(), mac = await device();
phone.edit(d => { d.entries.push(eat('a', 'Oats'), eat('b', 'Egg')); d.supps.zmo = true; d.water = 500; });
await phone.sync(); await mac.sync();
same('first pull', mac.names(), 'Egg, Oats');
phone.online = mac.online = false;
phone.edit(d => { d.entries.push(eat('c', 'Rice'), eat('p', 'Tea')); d.supps.mg = true; d.weight = '80'; });
mac.edit(d => { d.entries = d.entries.filter(e => e.id !== 'b'); d.entries.push(eat('d', 'Dal'), eat('m', 'Tea')); d.supps.zmo = false; d.notes = 'from the mac'; });
await phone.sync(); await mac.sync();
phone.online = mac.online = true;
await phone.sync(); await mac.sync(); await phone.sync();
for (const [n, x] of [['phone', phone], ['mac', mac]]) {
  same(n + ' foods after both edited', x.names(), 'Dal, Oats, Rice, Tea');
  same(n + ' other fields', [x.day().supps.zmo, x.day().supps.mg, x.day().weight, x.day().notes, x.day().water], [false, true, '80', 'from the mac', 500]);
  same(n + ' waiting changes', Object.keys(x.T.Y().dirty), []);
}
// The same field changed on both: the newer edit wins, on both devices.
phone.edit(d => { d.notes = 'older'; }); await new Promise(r => setTimeout(r, 5)); mac.edit(d => { d.notes = 'newer'; });
await mac.sync(); await phone.sync(); await mac.sync();
same('same field on both', [phone.day().notes, mac.day().notes], ['newer', 'newer']);
// The answer to a push gets lost, then the food just sent is deleted: it stays deleted.
phone.edit(d => { d.entries.push(eat('x', 'Mistake')); });
server.loseAnswer = true; await phone.sync();
phone.edit(d => { d.entries = d.entries.filter(e => e.id !== 'x'); });
await phone.sync(); await mac.sync();
same('delete after a lost answer', [phone.names(), mac.names()], ['Dal, Oats, Rice, Tea', 'Dal, Oats, Rice, Tea']);
// A device that last synced with the app version before merging knows no revisions.
const old = phone.stored(), sy = JSON.parse(old.plan_tracker_sync_v1);
for (const k of ['revs', 'base', 'tried']) delete sy[k];
old.plan_tracker_sync_v1 = JSON.stringify(sy);
const updated = await device(old);
updated.edit(d => { d.entries.push(eat('u', 'Upma')); });
mac.edit(d => { d.entries = d.entries.filter(e => e.id !== 'c'); });
await mac.sync(); await updated.sync(); await mac.sync();
same('first sync after the update', [updated.names(), mac.names()], ['Dal, Oats, Tea, Upma', 'Dal, Oats, Tea, Upma']);
// Edits waiting offline survive closing the app, with what they were based on.
updated.online = false;
updated.edit(d => { d.entries = d.entries.filter(e => e.id !== 'u'); });
mac.edit(d => { d.entries.push(eat('z', 'Soup')); });
await mac.sync();
const reopened = await device(updated.stored());
await reopened.sync(); await mac.sync();
same('offline edit after reopening', [reopened.names(), mac.names()], ['Dal, Oats, Soup, Tea', 'Dal, Oats, Soup, Tea']);

// Foods added on two devices while offline: both keep both. A delete stays one.
{
  const a = await device(), b = await device();
  const put = (d, id, f) => { const s = d.T.S().settings; s.foods = {...s.foods, [id]:{t:'food', n:id, q:'', k:100, p:1, c:1, f:1, s:0, fi:0, ...f}}; d.T.save(); };
  const live = d => Object.entries(d.T.S().settings.foods || {}).filter(([, f]) => !f.del).map(([id, f]) => id + f.k).sort().join(' ');
  put(a, 'bar', {at:10}); await new Promise(r => setTimeout(r, 5)); put(b, 'soup', {at:20}); b.T.S().settings.kcal = 1999; b.T.save();
  await a.sync(); await b.sync(); await a.sync();
  same('foods from two devices', [live(a), live(b), a.T.S().settings.kcal], ['bar100 soup100', 'bar100 soup100', 1999]);
  put(a, 'bar', {at:30, del:1}); put(b, 'soup', {at:31, k:150});
  await b.sync(); await a.sync(); await b.sync(); await a.sync();
  same('one deleted, one changed', [live(a), live(b)], ['soup150', 'soup150']);
  same('settings waiting', [a.T.Y().sdirty, b.T.Y().sdirty], [0, 0]);
}

await settle();
if (problems.length) { console.log(problems.slice(0, 30).join('\n')); process.exit(1); }
console.log('front end ok');
