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

    if (s.history.length) {
      h += `<div class="card"><h2>Your last two weeks</h2>` + s.history.map(d =>
        `<div class="row"><div><div class="small mute">${esc(nice(d.date, {weekday:'short', month:'short', day:'numeric'}))}</div><div>${esc(d.title)}</div>${d.note ? `<div class="note">“${esc(d.note)}”</div>` : ''}</div>
         <button class="${d.done ? 'done' : ''}" data-act="past" data-date="${esc(d.date)}" aria-pressed="${d.done}" aria-label="${d.done ? 'Undo done for ' : 'Mark done for '}${esc(d.date)}">${d.done ? '✓' : 'Done?'}</button></div>`).join('') + `</div>`;
    }
    h += `<p class="mute small">Add this page to your home screen to check it quickly.</p>`;
    app.innerHTML = h;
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
    if (act === 'past') {
      const d = state.history.find(x => x.date === b.dataset.date);
      if (d) return save(d.date, !d.done, d.note);
    }
  });

  async function load() {
    let r;
    try { r = await api('GET', '/api/t/today'); } catch (e) { return offline(); }
    if (r.status === 401) { state = null; return showLogin(); }
    if (!r.ok) { state = null; app.innerHTML = `<h1>Workout</h1><div class="card">${esc(errOf(r, 'Something went wrong.'))}</div>`; return; }
    const typing = document.activeElement && document.activeElement.id === 'note';
    if (typing && state) return;   // don't wipe a note being written
    state = r.data;
    render();
  }

  if (inviteToken) showInvite(); else load();
  document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible' && !inviteToken && state) load(); });
})();
