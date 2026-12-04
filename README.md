# Plan Tracker

A phone-first web app for daily diet, macros, supplements and weekly progress. No build step, no server, no accounts. Everything you log stays in your own browser (localStorage); the code contains none of your health data.

## What it does

- **Today:** one-tap meal logging from the plan's menu (with protein swaps), quick-add for anything else, running calories / protein / carbs / fat / saturated fat / fiber / water against your targets, supplement checklist, weight, waist and training.
- **Progress:** weight chart with a 7-day average and goal line, the weekly adjustment rule (cut or add 150 kcal), a 7-day adherence table and a 14-day log.
- **Settings:** edit targets, export / import a JSON backup.

## Hosting

Netlify serves the `site/` folder. Every push to `main` runs `.github/workflows/deploy.yml`, which deploys `site/` to https://plan-tracker-upen.netlify.app with the Netlify CLI. It needs one repository secret, `NETLIFY_AUTH_TOKEN` (a Netlify personal access token). You can also run it by hand from the Actions tab.

Install on your phone: iPhone Safari → Share → Add to Home Screen. Android Chrome → menu → Install app.

## API (coach workouts + trainee link)

`api/` is a small Go service that serves the app and adds what needs a server:

- **Coach** (password login, 30-day session cookie): post one workout per day for the next two weeks, copy last week's, reset the trainee link.
- **Trainees** (no account): the private link `/w/<token>` shows today's and tomorrow's workout, nothing else. Resetting the link revokes the old one.
- **Ops**: `/healthz` (liveness), `/readyz` (database reachable), Prometheus metrics on a separate port (`:9090`), JSON logs, graceful shutdown on SIGTERM, migrations on start (advisory-locked).
- **Security**: bcrypt password, only SHA-256 hashes of session tokens stored, login rate limit (5 a minute per IP), JSON-only writes, strict security headers, distroless non-root image.

Run it locally (Docker Desktop running):

```bash
cp .env.example .env
go run ./api hash-password          # paste the hash into .env, in single quotes
docker compose up --build           # app + API on http://localhost:8080, metrics on :9090
```

Tests run against a real Postgres: `TEST_DATABASE_URL=postgres://... go test -race ./...` in `api/`.

CI (`.github/workflows/api.yml`): gofmt, vet, tests with the race detector against Postgres, image build, Trivy scan (fails on fixable HIGH/CRITICAL), then a multi-arch (amd64 + arm64) image pushed to `ghcr.io/upenderbattu/plan-tracker-api` on `main`.

Until the API runs on its own server, the Netlify site has no API: the Coach tab says so and everything else works as before.

## Things to know

- Data lives per device and per web address. Use the same URL every time, and export a backup every couple of weeks (Settings → Export backup). Clearing browser data erases it.
- To ship a change, edit `index.html` (markup, CSS) or `app.js` (logic) and bump `CACHE` in `sw.js` (for example `plan-tracker-v2`) so phones pick up the new version.
- Nutrition values are estimates taken from the plan's menu. Edit the `F` table at the top of `app.js` to change a food or its portion.
- Not medical advice.
