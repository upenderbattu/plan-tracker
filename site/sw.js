// Offline cache. Bump CACHE when you change index.html, app.js or plan.json so phones pick up the new version.
const CACHE = 'plan-tracker-v22';
const FILES = ['./', 'index.html', 'app.js', 'chart.js', 'plan.json', 'manifest.webmanifest', 'icon-192.png', 'icon-512.png'];

self.addEventListener('install', e => {
  e.waitUntil(caches.open(CACHE).then(c => c.addAll(FILES)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', e => {
  e.waitUntil(
    caches.keys()
      .then(keys => Promise.all(keys.filter(k => k !== CACHE).map(k => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

// Network first so updates show up quickly; fall back to cache when offline.
self.addEventListener('fetch', e => {
  const req = e.request;
  const url = new URL(req.url);
  // Never cache the API, the trainee pages or the login page: they must always be live.
  if (req.method !== 'GET' || url.origin !== self.location.origin || url.pathname.startsWith('/api/') ||
      url.pathname.startsWith('/w/') || url.pathname.startsWith('/login') ||
      url.pathname === '/t' || url.pathname.startsWith('/t/') || url.pathname === '/t.js') return;
  e.respondWith(
    fetch(req)
      .then(res => {
        // Only keep real pages: a redirect to the login page must never
        // replace the cached app, or the app would not open offline.
        if (res.ok && !res.redirected) {
          const copy = res.clone();
          caches.open(CACHE).then(c => c.put(req, copy));
        }
        return res;
      })
      .catch(() => caches.match(req).then(r => r || caches.match('index.html')))
  );
});
