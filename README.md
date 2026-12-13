# Plan Tracker

A phone-first web app for daily diet, macros, supplements and weekly progress, plus coach workouts and a trainee link. No front-end build step. Everything you log stays in your own browser (localStorage); the code contains none of your health data.

## What it does

- **Today:** one-tap meal logging from the plan's menu (with protein swaps), quick-add for anything else, running calories / protein / carbs / fat / saturated fat / fiber / water against your targets, supplement checklist, weight, waist and training.
- **Progress:** weight chart with a 7-day average and goal line, the weekly adjustment rule (cut or add 150 kcal), a 7-day adherence table and a 14-day log.
- **Settings:** edit targets, export / import a JSON backup.

## Hosting

https://plan.upenderbattu.com, behind a login (only `/login` and the trainee link are public). The Go API serves `site/` from the same image, on k3s on an Oracle Cloud Arm VM; Terraform in `infra/`, Kubernetes manifests and the Helm chart in `deploy/` (Argo CD, GitOps). Every push to `main` that touches `api/` or `site/` is tested, scanned and released by CI with no manual step; see `deploy/README.md` (releases, rollback) and `docs/ROADMAP.md`. Until 2026-12-04 the app was on Netlify (plan-tracker-upen.netlify.app); that deploy is retired.

Install on your phone: iPhone Safari → Share → Add to Home Screen. Android Chrome → menu → Install app.

## API (coach workouts + trainee link)

`api/` is a small Go service that serves the app and adds what needs a server:

- **Breakfast options**: Overnight oats, Avocado toast + tofu, Ragi malt, Moong dal chilla (plan.json meals[bf].options), each close to the same protein and fiber. "Change breakfast" on the Plan tab picks one for that day; the numbers, shopping list and Claude follow.
- **Log what you actually ate**: a food list (plan foods plus about 70 everyday dishes) with ½ to 3 portions, from the Today tab or "Ate something else" on a Plan meal. Quick add takes fiber too.
- **Rest of today** (Plan tab): where the day is heading against your targets, with suggested changes to the meals still to come; "Apply to the plan" writes them, "Back to plan" undoes them.
- **Coach** (password login, 30-day session cookie): post one workout per day for the next two weeks, copy last week's, reset the trainee link. **Plan a week** fills Monday to Sunday (this week or next) on one screen and saves it with one tap; empty days are rest days, clearing a saved day deletes it.
- **Measurements** (flag `measurements`, Off / Pilot / Everyone in the Coach tab): each trainee logs weight (kg) and chest, waist, hips, arm, thigh (cm) on /t and sees their own history and change since the first entry; only they and the coach see it. The coach can add or fix anyone's entries under Trainee accounts → Measurements.
- **Trainees** (no account): the private link `/w/<token>` shows today's and tomorrow's workout, nothing else. Resetting the link revokes the old one.
- **Trainee accounts** (behind the feature flag `trainee_accounts`, switched in the Coach tab: Off / Pilot / Everyone): the coach adds a trainee by name and sends them a one-time invite link (7 days); they choose a username and password and log in at `/t`. They see today's workout only, tick **Done**, add a note, and see who else finished today and everyone's notes. A new link from the coach resets a password. Trainee logins use their own table and cookie and can never reach the tracker or any coach endpoint. Flag Off: nobody can log in, and the shared link works as before.
- **Ops**: `/healthz` (liveness), `/readyz` (database reachable), Prometheus metrics on a separate port (`:9090`), JSON logs, graceful shutdown on SIGTERM, migrations on start (advisory-locked).
- **Security**: bcrypt password, only SHA-256 hashes of session tokens stored, login rate limit (5 a minute per IP), JSON-only writes, strict security headers, distroless non-root image.

Run it locally (Docker Desktop running):

```bash
cp .env.example .env
go run ./api hash-password          # paste the hash into .env, in single quotes
docker compose up --build           # app + API on http://localhost:8080, metrics on :9090
```

Tests run against a real Postgres: `TEST_DATABASE_URL=postgres://... go test -race ./...` in `api/`.

CI (`.github/workflows/api.yml`): gofmt, vet, tests with the race detector against Postgres, image build, Trivy scan (fails on fixable HIGH/CRITICAL), then a multi-arch (amd64 + arm64) image pushed to `ghcr.io/upenderbattu/plan-tracker-api` on `main`, scanned again by digest for both architectures, and released by a CI commit to `deploy/charts/plan-tracker/values-prod.yaml`.

## Things to know

- Data lives per device and per web address. Use the same URL every time, and export a backup every couple of weeks (Settings → Export backup). Clearing browser data erases it.
- To ship a change, edit `index.html` (markup, CSS) or `app.js` (logic) and bump `CACHE` in `sw.js` (for example `plan-tracker-v2`) so phones pick up the new version.
- Nutrition values are estimates taken from the plan's menu. Edit the `F` table at the top of `app.js` to change a food or its portion.
- Not medical advice.
