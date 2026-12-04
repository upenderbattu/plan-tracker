# Plan Tracker

Phone-first static PWA for Upen's daily diet/macro/supplement logging and weekly progress. No build step, no backend.

- Files: everything served lives in site/ (netlify.toml publishes only that folder): site/index.html (all UI + logic, vanilla JS), site/sw.js (offline cache; bump CACHE on every change), manifest.webmanifest, icons.
- Data: browser localStorage key `plan_tracker_v1`, JSON export/import in Settings. Never commit personal health data to this repo.
- Food table: object `F` at the top of the script in index.html (per-portion kcal, protein, carbs, fat, sat fat, fiber). Meals and protein swaps: `MEALS`. Supplement checklist: `SUPPS`. Default targets: `DEFAULTS`. Plan tab (default tab): weekly schedule `WEEK` and protein rotation `ROTATION` (both indexed by getDay(), 0 = Sunday), timeline built by `planItems()`; rest days (Wed, Sun) log the plan's rest-day cut (no banana, 100 g rice).
- Hosting: Netlify project plan-tracker-upen, live at https://plan-tracker-upen.netlify.app. Deploys on every push to main of the private GitHub repo upenderbattu/plan-tracker via .github/workflows/deploy.yml (Netlify CLI, secret NETLIFY_AUTH_TOKEN). The Netlify project is not Git-linked; the GitHub Action is the deploy path. Keep the site URL stable, because data is stored per web address.
- Full plan this app follows: doc "Upen: Strict Health & Performance Plan (Dec 2026)" at https://claude.ai/artifact/NNSoYt2apqiTg7gq6xzgfa
- Test: serve site/ (python3 -m http.server --directory site) and click through Plan, Today, Progress and Settings on a 390px-wide viewport.
- Ideas not built yet: optional free synced database if he wants to log from the Mac too, CSV export, edit foods in the UI.
