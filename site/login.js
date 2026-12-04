(() => {
  'use strict';
  const form = document.getElementById('login');
  const msg = document.getElementById('msg');
  form.addEventListener('submit', async e => {
    e.preventDefault();
    const btn = form.querySelector('button');
    btn.disabled = true;
    msg.textContent = '';
    try {
      const r = await fetch('/api/login', {
        method: 'POST',
        headers: {'Content-Type': 'application/json'},
        body: JSON.stringify({password: document.getElementById('pw').value}),
      });
      if (r.ok) { location.replace('/'); return; }
      const data = await r.json().catch(() => ({}));
      msg.textContent = data.error || 'Login failed.';
    } catch (err) {
      msg.textContent = "Can't reach the server. Check your connection.";
    }
    btn.disabled = false;
  });
})();
