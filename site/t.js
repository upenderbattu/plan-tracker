// Trainee page: /t (log in, today's workout, done + note, team) and
// /t/invite/<token> (choose a username and password from the coach's link).
(() => {
  'use strict';
  const app = document.getElementById('app');
  const parts = location.pathname.split('/').filter(Boolean);
  let inviteToken = parts[1] === 'invite' ? parts[2] || '' : '';
  const esc = s => String(s == null ? '' : s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  const nice = (d, opt) => { const [y, m, dd] = d.split('-').map(Number); return new Date(y, m - 1, dd).toLocaleDateString('en-US', opt || {weekday:'long', month:'short', day:'numeric'}); };
  let state = null;   // last /api/t/today answer
  let meas = null;    // own measurements, newest first (null = feature off)
  let measEdit = '';  // date being edited in the measurements form
  let chatEdit = false; // the Claude chat link form is open
  let pastAll = false; // show every past workout, not just the latest 14
  const FIELDS = [['weightKg', 'Weight', 'kg'], ['chestCm', 'Chest', 'cm'], ['waistCm', 'Waist', 'cm'], ['hipsCm', 'Hips', 'cm'], ['armCm', 'Arm', 'cm'], ['thighCm', 'Thigh', 'cm']];
  const localToday = () => { const d = new Date(); return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`; };
  const num = v => v == null ? '' : String(v);
  let busy = false;

  async function api(method, path, body) {
    const opt = {method, headers:{}, credentials:'same-origin', cache:'no-store'};
    if (body !== undefined) { opt.headers['Content-Type'] = 'application/json'; opt.body = JSON.stringify(body); }
    const r = await fetch(path, opt);
    const data = (r.headers.get('Content-Type') || '').includes('application/json') ? await r.json() : null;
    return {status:r.status, ok:r.ok, data};
  }
  const errOf = (r, fallback) => { const m = (r.data && r.data.error) || fallback; return m.charAt(0).toUpperCase() + m.slice(1) + (/[.!?]$/.test(m) ? '' : '.'); };
  const showMsg = (id, text, err) => { const el = document.getElementById(id); if (el) { el.textContent = text; el.className = 'msg' + (err ? ' err' : ''); } };
  const offline = () => { app.innerHTML = `<h1>Workout</h1><div class="card">Can't reach the server. Check your connection and try again.</div>`; };

  // ---- invite: choose username and password ----
  async function showInvite() {
    let r;
    try { r = await api('GET', '/api/t/invite/' + encodeURIComponent(inviteToken)); } catch (e) { return offline(); }
    if (r.status === 404) {
      // Used or expired. Most people who come back here already have an account:
      // show their page if they are logged in, else the login form.
      inviteToken = '';
      history.replaceState(null, '', '/t');
      return load('This link was already used or has expired. If you have set up your account, log in below. If not, ask your coach for a new link.');
    }
    if (!r.ok) { app.innerHTML = `<h1>Workout</h1><div class="card">${esc(errOf(r, 'This invite link does not work.'))}</div>`; return; }
    const reset = !!r.data.username;
    app.innerHTML = `<h1>Hi ${esc(r.data.name)}</h1><form class="card" id="inv">
      <h2>${reset ? 'Choose a new password' : 'Set up your account'}</h2>
      ${reset ? `<div class="small mute">Username: <strong>${esc(r.data.username)}</strong></div>` :
        `<label for="u">Username</label><input id="u" autocomplete="username" autocapitalize="none" spellcheck="false" minlength="3" maxlength="30" required>
         <div class="small mute">3-30 characters: letters, numbers, dot, dash or underscore.</div>`}
      <label for="p">Password</label><input id="p" type="password" autocomplete="new-password" minlength="10" required>
      <label for="p2">Password again</label><input id="p2" type="password" autocomplete="new-password" minlength="10" required>
      <div class="small mute">At least 10 characters.</div>
      <button class="primary full">Save and log in</button><div id="m" class="msg"></div></form>`;
    document.getElementById('inv').addEventListener('submit', async e => {
      e.preventDefault();
      const p = document.getElementById('p').value;
      if (p !== document.getElementById('p2').value) return showMsg('m', "The two passwords don't match.", true);
      const u = reset ? '' : document.getElementById('u').value;
      let res;
      try { res = await api('POST', '/api/t/invite', {token:inviteToken, username:u, password:p}); } catch (err) { return showMsg('m', "Can't reach the server.", true); }
      if (!res.ok) return showMsg('m', errOf(res, 'Could not save.'), true);
      history.replaceState(null, '', '/t');   // the invite is used up; keep it out of the address bar
      inviteToken = '';
      load();
    });
  }

  // ---- login ----
  function showLogin(note) {
    app.innerHTML = `<h1>Workout</h1>${note ? `<div class="card">${esc(note)}</div>` : ''}<form class="card" id="login">
      <h2>Log in</h2>
      <label for="u">Username</label><input id="u" autocomplete="username" autocapitalize="none" spellcheck="false" required>
      <label for="p">Password</label><input id="p" type="password" autocomplete="current-password" required>
      <button class="primary full">Log in</button><div id="m" class="msg"></div>
      <div class="small mute" style="margin-top:10px">Forgot your password? Ask your coach for a new link.</div></form>`;
    document.getElementById('login').addEventListener('submit', async e => {
      e.preventDefault();
      let r;
      try { r = await api('POST', '/api/t/login', {username:document.getElementById('u').value, password:document.getElementById('p').value}); } catch (err) { return showMsg('m', "Can't reach the server.", true); }
      if (!r.ok) return showMsg('m', errOf(r, 'Login failed.'), true);
      load();
    });
  }

  // ---- main view ----
  function render() {
    const s = state;
    let h = `<div class="top"><h1>Hi ${esc(s.name)}</h1><button class="link" data-act="logout">Log out</button></div>`;
    h += `<div class="card"><div class="when">Today</div><div class="date">${esc(nice(s.date))}</div>`;
    if (s.workout) {
      h += `<div class="title">${esc(s.workout.title)}</div><div class="body">${esc(s.workout.body)}</div>
        <button class="full ${s.mine.done ? 'done' : 'primary'}" data-act="toggle" aria-pressed="${s.mine.done}">${s.mine.done ? '✓ Done' : 'Mark done'}</button>
        <label for="note">Note (optional)</label><textarea id="note" maxlength="500" placeholder="e.g. knee hurt on squats, did 3 sets">${esc(s.mine.note)}</textarea>
        <div class="small mute">Everyone on the team can read your notes.</div>
        <button class="full" data-act="savenote">Save note</button><div id="m" class="msg"></div>`;
    } else {
      h += `<div class="title mute">Nothing posted for today</div>`;
    }
    h += `</div>`;

    if (s.workout) {
      const done = s.team.filter(t => t.done).length;
      h += `<div class="card"><h2>Team today · ${done} of ${s.team.length} done</h2>` + s.team.map(t =>
        `<div class="row"><div><div>${esc(t.name)}${t.me ? ' <span class="mute small">(you)</span>' : ''}</div>${t.note ? `<div class="note">“${esc(t.note)}”</div>` : ''}</div>
         <span class="${t.done ? 'tick' : 'mute'}">${t.done ? '✓' : '–'}</span></div>`).join('') + `</div>`;
    }

    h += viewFood();
    if (meas) h += viewMeasurements();

    if (s.history.length) {
      const shown = pastAll ? s.history : s.history.slice(0, 14);
      h += `<div class="card"><h2>Past workouts</h2>` + shown.map(d =>
        `<div class="row past"><div class="grow"><div class="small mute">${esc(nice(d.date, {weekday:'short', month:'short', day:'numeric', year: d.date.slice(0, 4) === s.date.slice(0, 4) ? undefined : 'numeric'}))}</div><div>${esc(d.title)}</div>${d.note ? `<div class="note">“${esc(d.note)}”</div>` : ''}${d.body ? `<details><summary>Show workout</summary><div class="body small">${esc(d.body)}</div></details>` : ''}</div>
         ${d.editable ? `<button class="${d.done ? 'done' : ''}" data-act="past" data-date="${esc(d.date)}" aria-pressed="${d.done}" aria-label="${d.done ? 'Undo done for ' : 'Mark done for '}${esc(d.date)}">${d.done ? '✓' : 'Done?'}</button>` : `<span class="${d.done ? 'tick' : 'mute'}" aria-label="${d.done ? 'Done' : 'Not marked'}">${d.done ? '✓' : '–'}</span>`}</div>`).join('') +
        (s.history.length > shown.length ? `<button class="full" data-act="pastall">Show older workouts (${s.history.length - shown.length})</button>` : '') + `</div>`;
    }
    h += `<p class="mute small">Add this page to your home screen to check it quickly.</p>`;
    app.innerHTML = h;
  }

  // Food log in the trainee's own Claude chat. Only the chat's address is saved
  // here; what they eat stays in that chat.
  const FOOD_START = 'Be my food log in this chat. When I tell you what I ate, list each food with estimated calories, protein, carbs, fat and fiber, then my total for the day. If a portion is unclear, ask me. First ask for my goal, weight and daily calorie and protein targets, and help me set them if I have none.';
  const FOOD_ASKS = [
    ['Log a meal', 'Add this to my food log for today and show my new total for the day. I ate: '],
    ['Today so far', 'Show everything in my food log for today, my total, and what is left against my targets.'],
    ['What to eat next', 'Looking at my food log for today and my targets, suggest two or three options for my next meal.'],
    ['My week', 'Summarize my food log for the last 7 days: daily calories and protein against my targets, and one or two things to improve.'],
  ];
  function viewFood() {
    const chat = state.claudeChat;
    let h = `<div class="card" id="food"><h2>Food log with Claude</h2>`;
    if (chat && !chatEdit) return h + `<div class="small mute">Tap one: the question is copied and your Claude chat opens. Paste it there and send.</div>
      <div class="asks">` + FOOD_ASKS.map(([label, q]) => `<a class="btn" href="${esc(chat)}" target="_blank" rel="noopener" data-act="ask" data-q="${esc(q)}">${esc(label)}</a>`).join('') + `</div>
      <div class="small mute" style="margin-top:8px">Your food log stays in your Claude chat. It is not saved here.</div>
      <button class="link" data-act="chatedit">Change link</button><div id="fm" class="msg"></div></div>`;
    return h + (chat ? '' : `<div class="small mute">Track what you eat in a chat with Claude. You need your own Claude account (claude.ai).</div>
      <a class="btn full" href="https://claude.ai/new?q=${encodeURIComponent(FOOD_START)}" target="_blank" rel="noopener">1. Start a food chat in Claude</a>
      <div class="small mute" style="margin-top:10px">2. Send the message there. Then open the chat in a browser, copy its address and paste it here.</div>`) +
      `<label for="chat">Link to your Claude chat</label><input id="chat" inputmode="url" autocomplete="off" autocapitalize="none" spellcheck="false" placeholder="https://claude.ai/chat/..." value="${esc(chat)}">
      <button class="primary full" data-act="chatsave">Save link</button>
      ${chat ? `<button class="full" data-act="chatcancel">Cancel</button><div class="small mute" style="margin-top:8px">Empty it and save to remove the link.</div>` : ''}<div id="fm" class="msg"></div></div>`;
  }
  async function saveChat() {
    let r;
    try { r = await api('PUT', '/api/t/claude-chat', {claudeChat:document.getElementById('chat').value}); } catch (e) { return showMsg('fm', "Can't reach the server. Nothing was saved.", true); }
    if (r.status === 401) return showLogin('Your session ended. Log in again.');
    if (!r.ok) return showMsg('fm', errOf(r, 'Could not save.'), true);
    state.claudeChat = r.data.claudeChat; chatEdit = false;
    render(); showMsg('fm', state.claudeChat ? 'Saved.' : 'Link removed.');
  }

  // Own measurements: private (only you and your coach see them).
  function viewMeasurements() {
    const cur = meas.find(m => m.date === measEdit) || {};
    let h = `<div class="card" id="meas"><h2>My measurements</h2><div class="small mute">Only you and your coach can see these.</div>
      <label for="m-date">Date</label><input id="m-date" type="date" max="${localToday()}" value="${esc(measEdit || localToday())}">
      <div style="display:grid;grid-template-columns:1fr 1fr;gap:0 10px">` + FIELDS.map(([k, name, unit]) =>
        `<div><label for="m-${k}">${name} (${unit})</label><input id="m-${k}" inputmode="decimal" value="${esc(num(cur[k]))}"></div>`).join('') +
      `</div><div class="small mute" style="margin-top:6px">Fill in what you measured; leave the rest empty.</div>
      <button class="primary full" data-act="msave">Save measurements</button>
      ${measEdit && meas.some(m => m.date === measEdit) ? `<button class="full" data-act="mdel" style="color:var(--bad)">Delete this day</button>` : ''}
      <div id="mm" class="msg"></div>`;
    h += window.ptCharts(FIELDS, meas);
    if (meas.length) {
      h += `<div style="overflow-x:auto;margin-top:10px"><table style="width:100%;border-collapse:collapse;font-size:14px"><tr>` +
        ['Date', 'kg', 'Chest', 'Waist', 'Hips', 'Arm', 'Thigh', ''].map(x => `<th style="text-align:left;padding:4px 6px 4px 0;color:var(--mute);font-weight:600">${x}</th>`).join('') + `</tr>` +
        meas.map(m => `<tr style="border-top:1px solid var(--line)"><td style="padding:6px 6px 6px 0;white-space:nowrap">${esc(nice(m.date, {month:'short', day:'numeric'}))}</td>` +
          FIELDS.map(([k]) => `<td style="padding:6px 6px 6px 0">${m[k] == null ? '–' : esc(num(m[k]))}</td>`).join('') +
          `<td><button class="link" data-act="medit" data-date="${esc(m.date)}">Edit</button></td></tr>`).join('') + `</table></div>`;
    }
    return h + `</div>`;
  }

  async function saveMeasurements() {
    const date = document.getElementById('m-date').value;
    const body = {};
    for (const [k, name] of FIELDS) {
      const raw = document.getElementById('m-' + k).value.trim().replace(',', '.');
      if (!raw) continue;
      const v = Number(raw);
      if (!Number.isFinite(v)) return showMsg('mm', `${name}: enter a number.`, true);
      body[k] = v;
    }
    if (!date) return showMsg('mm', 'Pick a date.', true);
    if (!Object.keys(body).length) return showMsg('mm', 'Enter at least one measurement.', true);
    if (meas.some(m => m.date === date) && date !== measEdit && !confirm(`You already have measurements on ${nice(date, {month:'short', day:'numeric'})}. Replace them?`)) return;
    let r;
    try { r = await api('PUT', '/api/t/measurements/' + date, body); } catch (e) { return showMsg('mm', "Can't reach the server. Nothing was saved.", true); }
    if (r.status === 401) return showLogin('Your session ended. Log in again.');
    if (!r.ok) return showMsg('mm', errOf(r, 'Could not save.'), true);
    meas = r.data.measurements; measEdit = '';
    render(); showMsg('mm', 'Saved.');
  }

  async function save(date, done, note) {
    if (busy) return;
    busy = true;
    let r;
    try { r = await api('PUT', '/api/t/done/' + date, {done, note}); } catch (e) { busy = false; return showMsg('m', "Can't reach the server. Nothing was saved.", true); }
    busy = false;
    if (r.status === 401) return showLogin('Your session ended. Log in again.');
    if (!r.ok) return showMsg('m', errOf(r, 'Could not save.'), true);
    await load();
    if (date === state.date) showMsg('m', 'Saved.');
  }

  app.addEventListener('click', async e => {
    const b = e.target.closest('[data-act]');
    if (!b || !state) return;
    const act = b.dataset.act;
    if (act === 'logout') { await api('POST', '/api/t/logout'); state = null; return showLogin(); }
    if (act === 'toggle') return save(state.date, !state.mine.done, document.getElementById('note').value);
    if (act === 'savenote') return save(state.date, state.mine.done, document.getElementById('note').value);
    if (act === 'ask') { try { navigator.clipboard.writeText(b.dataset.q); } catch (err) { /* the chat still opens */ } return; }
    if (act === 'chatsave') return saveChat();
    if (act === 'chatedit' || act === 'chatcancel') { chatEdit = act === 'chatedit'; render(); return; }
    if (act === 'msave') return saveMeasurements();
    if (act === 'medit') { measEdit = b.dataset.date; render(); document.getElementById('meas').scrollIntoView(); return; }
    if (act === 'mdel') {
      if (!confirm(`Delete your measurements on ${nice(measEdit, {month:'short', day:'numeric'})}?`)) return;
      const r = await api('DELETE', '/api/t/measurements/' + measEdit);
      if (!r.ok) return showMsg('mm', errOf(r, 'Could not delete.'), true);
      meas = r.data.measurements; measEdit = ''; render(); return showMsg('mm', 'Deleted.');
    }
    if (act === 'pastall') { pastAll = true; render(); return; }
    if (act === 'past') {
      const d = state.history.find(x => x.date === b.dataset.date);
      if (d) return save(d.date, !d.done, d.note);
    }
  });

  async function load(note) {
    let r;
    try { r = await api('GET', '/api/t/today'); } catch (e) { return offline(); }
    if (r.status === 401) { state = null; return showLogin(note); }
    if (!r.ok) { state = null; app.innerHTML = `<h1>Workout</h1><div class="card">${esc(errOf(r, 'Something went wrong.'))}</div>`; return; }
    const el = document.activeElement;
    const typing = el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA');
    if (typing && state) return;   // don't wipe something being typed
    state = r.data;
    meas = null;
    if (state.features && state.features.measurements) {
      const m = await api('GET', '/api/t/measurements').catch(() => null);
      if (m && m.ok) meas = m.data.measurements;
    }
    render();
  }

  if (inviteToken) showInvite(); else load();
  document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible' && !inviteToken && state) load(); });
})();
