# Plan Tracker

Phone-first static PWA for Upen's daily diet/macro/supplement logging and weekly progress. Front end: no build step. Backend: Go API in api/ (Postgres) for coach workouts and the trainee link; not deployed yet (next: k3s on Oracle Cloud).

- Files: everything served lives in site/ (netlify.toml publishes only that folder): site/index.html (markup + CSS), site/app.js (all app logic, vanilla JS; no inline scripts, the CSP forbids them), site/login.html + login.js (login page, API server only), site/w.html + w.js (trainee page), site/sw.js (offline cache; bump CACHE on every change), manifest.webmanifest, icons.
- Data: browser localStorage key `plan_tracker_v1`, JSON export/import in Settings. Never commit personal health data to this repo.
- Food table: object `F` at the top of app.js (per-portion kcal, protein, carbs, fat, sat fat, fiber). Meals and protein swaps: `MEALS`. Supplement checklist: `SUPPS`. Default targets: `DEFAULTS`. Plan tab (default tab): weekly schedule `WEEK` and protein rotation `ROTATION` (both indexed by getDay(), 0 = Sunday), timeline built by `planItems()`; rest days (Wed, Sun) log the plan's rest-day cut (no banana, 100 g rice).
- Hosting: Netlify project plan-tracker-upen, live at https://plan-tracker-upen.netlify.app. Deploys on every push to main of the private GitHub repo upenderbattu/plan-tracker via .github/workflows/deploy.yml (Netlify CLI, secret NETLIFY_AUTH_TOKEN). The Netlify project is not Git-linked; the GitHub Action is the deploy path. Keep the site URL stable, because data is stored per web address.
- Full plan this app follows: doc "Upen: Strict Health & Performance Plan (Dec 2026)" at https://claude.ai/artifact/NNSoYt2apqiTg7gq6xzgfa
- Test: serve site/ (python3 -m http.server --directory site) and click through Plan, Today, Progress and Settings on a 390px-wide viewport.
- API: api/ (stdlib net/http routing, pgx, bcrypt, Prometheus on METRICS_PORT). Config by env: DATABASE_URL, COACH_PASSWORD_HASH, APP_TZ, COOKIE_SECURE, TRUST_PROXY, STATIC_DIR. Local: docker compose up (needs .env, git-ignored). Tests need TEST_DATABASE_URL. CI: .github/workflows/api.yml pushes ghcr.io/upenderbattu/plan-tracker-api.
- Browser-pane note: service workers only register on the pane's own preview servers (e.g. 8765), not on docker compose's :8080; that is a pane limit, not an app bug.
- Ideas not built yet: optional free synced database if he wants to log from the Mac too, CSV export, edit foods in the UI.
