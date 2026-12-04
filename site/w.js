(() => {
  'use strict';
  const token = location.pathname.split('/').filter(Boolean)[1] || '';
  const esc = s => String(s == null ? '' : s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  const nice = d => { const [y, m, dd] = d.split('-').map(Number); return new Date(y, m - 1, dd).toLocaleDateString('en-US', {weekday:'long', month:'short', day:'numeric'}); };
  const card = (label, v) => `<div class="card"><div class="when">${label}</div><div class="date">${esc(nice(v.date))}</div>` +
    (v.workout ? `<div class="title">${esc(v.workout.title)}</div><div class="body">${esc(v.workout.body)}</div>`
               : `<div class="title mute">Nothing posted yet</div>`) + `</div>`;
  async function load() {
    const app = document.getElementById('app');
    try {
      const r = await fetch('/api/w/' + encodeURIComponent(token), {cache:'no-store'});
      const data = await r.json();
      if (!r.ok) { app.innerHTML = `<h1>Workout</h1><div class="card">${esc(data.error || 'This link does not work.')}</div>`; return; }
      app.innerHTML = `<h1>Workout</h1>${card('Today', data.today)}${card('Tomorrow', data.tomorrow)}<p class="mute" style="font-size:13px">Add this page to your home screen to check it quickly.</p>`;
    } catch (e) {
      app.innerHTML = `<h1>Workout</h1><div class="card">Can't reach the server. Check your connection and pull to refresh.</div>`;
    }
  }
  load();
  document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') load(); });
})();
