# Plan tracker roadmap

Written 2026-12-03 after step 2. Each step lists what gets built, what "done" means, what you can talk about in interviews, and what you have to do yourself. One step is roughly one evening session unless noted.

## Where we are

| Step | Status |
| --- | --- |
| 1. Plan tab (front end) | Done |
| 2. Go API + Postgres, Coach tab, trainee link, CI (tests, Trivy, multi-arch image to GHCR) | Done, runs locally with `docker compose up`; not deployed yet |
| 3. Platform on Oracle Cloud (k3s, Terraform, Argo CD, CloudNativePG, TLS) | Done 2026-12-04 (3a to 3e: `plan-prod` with k3s, Tailscale-only admin; Argo CD app of apps, cert-manager, Sealed Secrets; CNPG Postgres 17 with Barman Cloud Plugin backups to OCI, restore drill passed in 85 s; the app live at https://plan.upenderbattu.com with a Let's Encrypt certificate; 3e release pipeline live: scanned-by-digest images released by CI, rolled back by git revert). Phone data moved and the Netlify deploy retired the same day. Step 3 done |
| 4. Observability and SLOs | Done 2026-12-07: Prometheus, Grafana SLO dashboard, Loki, availability and latency SLOs with tested burn-rate alerts to ntfy, Healthchecks.io dead man's switch; app-down drill paged in ~3.5 min |
| 5. Diet sync through the API | Done 2026-12-07: offline-first sync through POST /api/sync, phone and Mac confirmed; days edited on two devices are merged since 2026-12-22 |
| 6. Chaos, incidents, postmortems | First 3 drills done 2026-12-07 (pod crash, bad image, NetworkPolicy), each with a postmortem and a fix or alert; still to do: Postgres disk full, TLS expiry, VM reboot, and the full VM rebuild |
| 7. AI: Claude connector for the diet plan; coach assistant (Claude API) | 7a (Claude connector) done 2026-12-07: "no non-veg today" from the Claude app changed the Plan tab; 7b (workout drafts) not started |
| Ops agent skills | Built inside steps 3c, 3e, 4 and 6 (see below) |

## Decisions you need to make before step 3

1. **Oracle Cloud sign-up.** Needs a card for identity checks; Always Free resources are not charged. Your **home region is permanent** for Always Free, so pick one close to you (for example `us-ashburn-1`). Free Arm capacity is sometimes "out of host capacity"; we retry or try another availability domain.
2. **Domain for HTTPS.** Option A: free subdomain from DuckDNS (`something.duckdns.org`), $0. Option B: your own domain, about $10 a year (Cloudflare Registrar sells at cost). B looks better on a portfolio and avoids depending on a free DNS service. Either works with Let's Encrypt.
3. **Where alerts go.** ntfy (free phone push, recommended), Telegram bot, or email.
4. **Admin access.** I recommend Tailscale (you already use it): SSH and the Kubernetes API reachable only over your tailnet, nothing but 80/443 open to the internet.

**Decided 2026-12-04:**

| Decision | Choice |
| --- | --- |
| Home region | `us-ashburn-1` |
| Domain | `upenderbattu.com`, bought at Cloudflare Registrar; DNS on Cloudflare |
| Alerts | ntfy |
| Admin access | Tailscale only; nothing but 80/443 open to the internet |

Addresses on the domain:

| Address | Serves | Hosted on |
| --- | --- | --- |
| `upenderbattu.com` | Portfolio | GitHub Pages (free; repo `upenderbattu.github.io`), so drills on the cluster never take it down |
| `plan.upenderbattu.com` | Plan tracker and the trainee link | k3s on Oracle |
| `status.upenderbattu.com` | Public uptime/SLO page (step 4) | External uptime service |
| Grafana, Argo CD | Not public | Tailscale only |

DNS records are managed in Terraform (Cloudflare provider, an API token scoped to this one zone), not by hand in the dashboard.

Also decided: **Oracle Cloud, not AWS.** AWS's free plan (since July 2025) is up to $200 of credits for 6 months and its always-free compute is too small for k3s plus the add-ons; EKS has a paid control plane. An optional throwaway EKS lab on AWS credits can be added later for EKS practice.

Needed before step 7 (not now): **a monthly spending cap for the Claude API**, since that is the one part of the project that isn't $0.

## Step 3: platform on Oracle Cloud (about 5 sessions)

Goal: the app and API live at `https://plan.upenderbattu.com`, deployed by Argo CD from git, with backups.

### 3a. Infrastructure with Terraform (1 session)

- `infra/oci/`: VCN, public subnet, security list (only 80/443 inbound), one Ampere A1 VM (4 OCPU, 24 GB, Ubuntu), cloud-init that installs Tailscale and k3s.
- Terraform state in OCI Object Storage (S3-compatible, free tier), not on your laptop.
- A $1 budget alert on the tenancy so any accidental paid resource is caught.
- Automatic OS security updates (unattended-upgrades) from day one; k3s upgrades later through the system-upgrade-controller.
- CI for infra: `terraform fmt -check`, `validate`, and a Trivy config scan of the Terraform on every pull request.
- **You do:** create the OCI account, an API signing key, and a Tailscale auth key; paste them into a local, git-ignored `terraform.tfvars`.
- **Done when:** `terraform apply` creates the VM, `kubectl get nodes` works over Tailscale, and port 22/6443 are closed on the public IP.
- **Interview topics:** IaC, state and locking, plan vs apply, drift, least-privilege networking, cloud-init.

### 3b. Cluster add-ons via GitOps (1 session)

- Install Argo CD with Helm, then everything else as Argo CD Applications ("app of apps") from `deploy/` in this repo: cert-manager + Let's Encrypt issuer, Sealed Secrets, CloudNativePG operator. k3s already ships Traefik (ingress) and a NetworkPolicy controller.
- Argo CD reads the repo (private then, public since 2026-12-17) with a read-only deploy key.
- **Done when:** Argo CD shows all apps Healthy/Synced, and a test certificate is issued (staging issuer first, to avoid Let's Encrypt rate limits).
- **Interview topics:** GitOps (pull vs push), drift detection, operators/CRDs, cert-manager and ACME challenges.

### 3c. Database with CloudNativePG (1 session)

- One Postgres instance (single node, so no real HA; be honest about that), daily base backups plus WAL archiving to OCI Object Storage. Done with the Barman Cloud Plugin (CNPG's built-in backups are deprecated, removed in 1.32) and a least-privilege OCI user; see `ops/drills/`.
- **Restore drill:** restore into a new cluster from the backup and check the workouts are there. A backup is only real once restored. Do it by hand once, then turn it into the `restore-drill` skill.
- **Done when:** a scheduled backup exists in the bucket and the restore drill passes.
- **Interview topics:** StatefulSets and PVCs, operators, RPO/RTO, point-in-time recovery, why "backups untested = no backups".

### 3d. The app on the cluster (1 session)

**Done 2026-12-04.** Checked from outside: HTTP redirects to HTTPS (301), the certificate is from Let's Encrypt (expires 2027-03-04, cert-manager renews it), `/` and `/app.js` redirect to `/login` without a session, the CSP and security headers are set, a wrong password gets 401, the metrics port is not reachable, and a pod without the app label cannot reach Postgres. You confirmed login and the Coach tab on your phone, and the trainee link on mobile data. Seen on the first rollout: the image pull failed with 401 for about 3 minutes, most likely because the pods started before the pull secret was unsealed; it recovered on its own (backoff retry).

- Review issues 1 and 2 and the login in front of the diet pages were done early (2026-12-04). Remaining here: Traefik's `externalTrafficPolicy: Local` (see issue 1).
- Helm chart `deploy/charts/plan-tracker`: Deployment (2 replicas, rolling update with maxUnavailable 0), readiness/liveness probes, CPU/memory requests and limits, `securityContext` (non-root, read-only root filesystem, all capabilities dropped), PodDisruptionBudget, Service, Ingress with TLS, NetworkPolicy (only Traefik may reach the app; only the app may reach Postgres).
- Secrets as SealedSecrets: `COACH_PASSWORD_HASH`, the GHCR pull secret (the image on GHCR is private; the repo itself is public since 2026-12-17).
- **Login in front of the diet pages:** done 2026-12-04 in the API (everything except the login and trainee pages needs the coach session). Keep the tracker unlinked from the portfolio.
- Production settings: `COOKIE_SECURE=true` (HTTPS only), `TRUST_PROXY=true` (behind Traefik), `APP_TZ=America/New_York`.
- **You do:** choose the real coach password (I never see it: you run `hash-password` and seal the hash yourself).
- **Done when:** `https://plan.upenderbattu.com` serves the app with a valid certificate, you can log in on the Coach tab, and the trainee link works from a phone on mobile data.
- **Interview topics:** probes and their failure modes, requests vs limits and OOMKills, rolling updates, PDBs, pod security, NetworkPolicy.

### 3e. Hands-off releases and the move off Netlify (1 session)

**Done 2026-12-04.** Your phone's data was exported from Netlify and imported at the new address; the Netlify deploy workflow and `netlify.toml` are removed (the Netlify project and its `NETLIFY_AUTH_TOKEN` secret are yours to delete).

**Release pipeline:** API CI now runs test → image (multi-arch push) → scan (Trivy on the pushed image by digest, linux/amd64 and linux/arm64, both must pass) → release (commits `tag` + `digest` into `values-prod.yaml`; the chart deploys `tag@digest`). Measured:

| Check | Result |
| --- | --- |
| First hands-off release (`sha-9d264c7`) | push → CI 4 jobs green → release commit → Argo CD synced in ~5 min (its 3-minute Git poll) → `ops/release-check.sh` all PASS |
| Rollback drill | `git revert` of the release commit: old image running ~10 s after push (with an Argo refresh); reverting the revert restored the release |
| Requests lost during a rollout | before: 12 of 199 failed (pods stopped listening before Traefik removed them). Fix: `preStop` sleep 5 s. After: 0 of 598 over 3 runs (one earlier run right after the change still lost 7; re-measure in step 4 with Traefik metrics) |

Also added: `helm lint` + kubeconform on the rendered chart in Manifests CI, Dependabot (Go modules, Dockerfile, Actions; weekly, grouped), skills `release-check` and `restore-drill` in `.claude/skills/`. Release commits are made with `GITHUB_TOKEN`, so they don't start other workflows (no loop; Manifests CI doesn't run on them, which is fine as they only change the tag and digest). Since 2026-12-22 a ruleset blocks force pushes to `main` and deleting it (CI still pushes release commits directly).

- Fix review issues 5 and 6: scan the pushed multi-arch image and deploy it by digest.
- Skill `release-check` (see Ops agent skills).
- Release flow: CI builds `sha-<commit>`, then commits that tag into `deploy/` values; Argo CD syncs it. Rollback = `git revert`. (The bump commit only touches `deploy/`, so it doesn't retrigger the image build.)
- CI for manifests: `helm lint` and `kubeconform` on every pull request, plus Dependabot for Go modules, GitHub Actions and the base images.
- **Cutover:** on the Netlify site, Settings → Export backup on your phone; open the new address, Import backup, add it to the home screen. Send your 3 trainees the link from the Coach tab. Then retire the Netlify deploy workflow.
- **Done when:** a push to `main` reaches production with no manual step, a bad image is rolled back by a `git revert`, and your phone runs from the new address with its history intact.
- **Interview topics:** GitOps release flow, image provenance and pinning by digest, supply-chain scanning, rollback strategy.

## Side task: portfolio site (1 session, any time)

**Done 2026-12-07.** https://upenderbattu.com, one hand-written page in the public repo `upenderbattu/upenderbattu.github.io`, served by GitHub Pages (instead of Cloudflare Pages: no extra account or token). Apex A/AAAA and `www` CNAME in `infra/oci/prod/dns.tf`.


- One-page static site at `upenderbattu.com` built from your GitHub profile README (summary, projects, articles), in its own repo, deployed to Cloudflare Pages on every push.
- Links to the projects and write-ups, not to the tracker app itself.

## Step 4: observability and SLOs (about 2 sessions)

**Done 2026-12-07.** Built: kube-prometheus-stack (Prometheus 31-day retention, Alertmanager, Grafana), Loki (14 days) fed by Alloy, blackbox exporter probing `https://plan.upenderbattu.com/readyz` every 30 s through the public IP; scrapes for the app, Postgres (CNPG) and Traefik. SLOs: availability 99.5% (synthetic checks; real trainee traffic is too sparse for a ratio) and latency 95% < 300 ms (real requests; added a 0.3 s histogram bucket). Multi-window burn-rate alerts plus `PlanTrackerDown`, generated by `deploy/monitoring/tools/` and unit-tested with promtool in CI. Alerts: ntfy topic (sealed); Watchdog pings Healthchecks.io every minute as the outside check. Skill `incident-triage` + `ops/query.sh`. Drill: app scaled to 0 → alert firing at 3 min 5 s, on your phone ~30 s later (confirmed), back 16 s after restore (`ops/drills/README.md`).

Lessons worth telling: right after adding the 0.3 s bucket the latency SLI read 55% "slow", because old pods' requests had no such bucket; the rule now divides only by series that have it (with a promtool test). A seal script now refuses short ntfy topics, after a guessable example topic nearly got sealed.

Since 2026-12-22 GitHub Actions also checks the URL from outside (uptime.yml), which Healthchecks can't: DNS or the Oracle security list breaking while the VM is fine. Not done: re-measure the dropped-requests-during-rollout numbers with Traefik metrics (3e).

- kube-prometheus-stack (Prometheus, Alertmanager, Grafana) and Loki for logs, all through Argo CD. The VM has room (24 GB).
- A ServiceMonitor scrapes the app's metrics port (already built: requests and latency by route).
- **SLOs:** trainee page availability 99.5% over 30 days; 95% of API requests under 300 ms. Multi-window burn-rate alerts, not "CPU high".
- An **external** uptime check (free UptimeRobot or Grafana Cloud synthetic) so you hear about it when the whole VM is down, which in-cluster monitoring can't tell you.
- Alerts to the channel you picked (ntfy recommended).
- Skill `incident-triage` (see Ops agent skills).
- **Done when:** a Grafana dashboard shows the SLOs, and stopping the app pages your phone within 5 minutes.
- **Interview topics:** SLI vs SLO vs SLA, error budgets, burn rates, the four golden signals, cardinality (why routes, not paths, are labels).

## Step 5: diet sync (about 2 sessions)

**Done 2026-12-07:** you confirmed it on your phone and Mac (logged on one, showed on the other). `POST /api/sync` (api/sync.go) pushes a device's changed days and pulls everything newer in one request; tables `diet_days` and `diet_settings` (migration 002). Per day, the newer edit wins; edit times from the future are clamped to the server's clock; writes hold an advisory lock so revisions commit in order and no device can skip one. The app (sync block in app.js) marks changed days on every save and syncs on start, when it comes to the front, every minute and 1.5 s after a change; offline changes wait in storage. A device's first upload is marked "ancient", so old local data never overwrites the server's copy of a day. Settings shows the sync state; "Re-download from server" replaced "Erase all data".

Tested locally with two "devices" (localhost and 127.0.0.1, separate storage): first upload of existing days, a meal logged on one shows on the other, both edited while the server was down (one reloaded offline and kept its changes), the newer edit won on both, re-download restores everything. Go tests cover conflicts, idempotent pushes, clamping, validation and paging.

**Merging, 2026-12-22:** the first version kept only the newer edit when two devices changed the same day offline. Now a pushed day names the revision it was edited from; if the stored day moved on, the server refuses it and returns the stored one, and the app does a three-way merge (food entries by id, supplements and notes one by one) and pushes the result. Known limits, worth saying in interviews: the same field changed on both devices still goes to the newer edit, by the devices' clocks; plan changes and settings are last write wins. Health data now sits in Postgres and its nightly backups in your private Oracle bucket (encrypted at rest by Oracle, not by us).

- API: your days, entries and settings stored per day (`days(date, data jsonb, updated_at)`), behind your coach login.
- App: keep working offline; queue changes and sync when online; last write wins per day, by `updated_at`.
- One-time import of your phone's existing local data, after an export backup.
- **Done when:** a meal logged on your phone shows on your Mac, and airplane mode on the phone loses nothing.
- **Interview topics:** offline-first design, conflict resolution, idempotent APIs, schema migrations on a live system.

## Step 6: chaos, incidents and postmortems (ongoing)

- Planned failures, one at a time: kill the app pod, fill Postgres's disk, expire the TLS certificate, break NetworkPolicy, ship a bad image, reboot the VM.
- The big one: **destroy the VM and rebuild everything** from Terraform, Argo CD and the database backup, timing it. This proves the "about an hour" recovery claim. Steps: docs/RECOVERY.md (written 2026-12-22, not run yet).
- For each: did the alert fire, did your sre-agent-lab triage agent find the cause, how long to recover. Write a one-page postmortem (timeline, impact, root cause, what changes).
- Skills `chaos-drill` and `postmortem` (see Ops agent skills).
- **Done when:** three postmortems written; each led to a fix, an alert or a runbook.

**Progress 2026-12-07:** three drills, three postmortems in docs/postmortems/, each with a change: Traefik retry middleware (pod crash), `PlanTrackerReleaseStuck` alert (bad image: no user impact but an 11-minute silent stuck release), CI check that NetworkPolicy selectors match real pods (NetworkPolicy typo: 5 minutes latent, then a 6.5-minute outage). The sre-agent-lab triage agent now has its own read-only identity on plan-prod (k8s-triage-prod) and diagnosed drill 3 in 4 tool calls plus `git log`. Skills `chaos-drill` and `postmortem` written. Still to do: Postgres disk full, TLS expiry, VM reboot, the full VM rebuild; the to-do items in each postmortem.
- **Interview topics:** this becomes your "tell me about an incident" answer, with real numbers.

## Step 7a: Claude connector for the diet plan

**Done 2026-12-07:** you asked Claude (custom connector, sign-in method "API key", sent as Authorization: Bearer) to drop non-veg for the day and the Plan tab showed the change. You use the same Claude chat as always (web or phone) with a custom connector, "Plan Tracker", pointing at `https://plan.upenderbattu.com/mcp`. Ask "what's on my plan today?" or "no non-veg today, change lunch and dinner" and Claude reads your plan and changes the meals; the Plan tab shows the change ("Lunch (changed)", tagged "by Claude") after the next sync, with "Back to plan" to undo it. No Anthropic API key and no per-token cost: the model runs in your Claude subscription, the server only offers tools.

- **Server:** a remote MCP server inside the Go API (api/mcp.go, official MCP Go SDK, stateless streamable HTTP). Tools: `get_day_plan`, `get_day_log`, `get_targets`, `list_foods` (read-only), `set_meal`, `reset_meal`. The plan is read from site/plan.json, the same file the app uses, and api/plan.go mirrors the app's `planItems()` (rest-day cut, protein rotation), so both show the same day.
- **Data:** plan changes have their own table and sync stream (`plan_changes`, migration 003, `changes` in `POST /api/sync`), one row per day and meal, last write wins. They never touch the day log, so Claude's change can't overwrite meals you logged on a phone that was offline. Server writes are always the newest (at least 1 ms after the stored row).
- **Guardrails:** bearer token checked against a sealed SHA-256 (the token is shown once by deploy/scripts/seal-mcp-token.sh, never stored); no secret = `/mcp` returns 404. Bad tokens share the login limiter (5 a minute per IP); 120 requests a minute overall. Claude can't log food as eaten, change supplements or settings, or touch any day outside yesterday to a week ahead; at most 12 items, foods by id from the food table (macros computed by the server) or custom items with bounded estimated macros, marked "(estimate)". Every call is logged (tool and arguments) and counted in `plantracker_mcp_tool_calls_total{tool,result}`.
- **Tested:** Go tests for auth, rate limit, every tool, guardrails and sync isolation; locally end to end (MCP handshake with curl, change shown on the Plan tab, ticked lunch logged the changed foods, "Back to plan" synced back).
- **Release note:** GitHub Actions minutes for the private repo ran out the same day (runs failed with `startup_failure` or stayed queued), so this was released with ops/release-local.sh: the same tests, multi-arch build, Trivy scans by digest and release commit as CI, run from the Mac (needs a GHCR login with write:packages). claude.ai first tried OAuth and failed ("couldn't register with sign-in service"); the API now answers OAuth discovery with 404.
- **Known limits:** Claude sees your diet log when you ask it to (it's your own Claude account, but it is health data leaving the server); a lost token means re-running the seal script and re-adding the connector (claude.ai can't edit a connector's auth).
- **Interview topics:** MCP as an integration surface, tool design for LLMs (small typed tools, server-side validation, error messages the model can act on), least privilege for an AI writer, separating AI-written data from user data.

## Step 7b: AI coach assistant (about 2 sessions)

Goal: AI helps you coach, and you stay the one who publishes. Nothing the model writes reaches a trainee until you have read and saved it.

- **Draft a workout.** On the Coach tab, a "Draft with AI" button next to a day: you type a short brief ("upper body, 45 min, dumbbells only"); the API sends the brief plus the last 14 days of workouts to Claude and gets back a structured draft (title, body) through structured outputs. The draft fills the editor; you edit, then save as usual. No auto-publish.
- **Weekly plan (optional second feature).** "Draft next week" proposes 7 days that follow on from the last two weeks (progression, rest days), each one editable before saving.
- **Where it runs.** Only in the Go API, behind your coach login, using the official Anthropic Go SDK. The API key is a SealedSecret in the cluster and never reaches the browser.
- **Model.** Default Claude Opus 5.5 (`claude-opus-5-5`, $4 / $20 per million input / output tokens; a draft is roughly 2-3K tokens in and 1K out, so about 3 cents). A few drafts a week is under $1 a month. Choosing a cheaper model (Haiku) is your call, not mine.
- **Guardrails, and what to talk about in interviews:**
  - Hard monthly spend cap set in the Anthropic Console, plus the API's own limit: 20 drafts a day, enforced in Postgres so it holds across pods.
  - Timeouts, the SDK's retries, and a clear message when the model is unavailable or declines (`refusal` stop reason); the Coach tab still works without AI.
  - Metrics: drafts requested, tokens in/out, estimated cost, latency, failures, on the step 4 Grafana board, with an alert when the spend rate would cross the cap.
  - Prompt injection: the only inputs are your brief and your own past workouts, and output is shown to you as an editable draft, never executed or published directly.
  - Your diet and health data is never sent; this feature sees workouts only.
  - A small eval: about 20 saved briefs with checks (right length, respects equipment and time, no rest-day violations), run in CI only when the prompt changes, since every run costs money.
- **You do:** create the Anthropic Console account, set the spending cap, create an API key and seal it yourself (I never see it).
- **Done when:** you draft, edit and save a workout from your phone; the trainee page shows it; the Grafana board shows its token cost; turning the key off leaves the Coach tab working with AI disabled.
- **Interview topics:** putting an LLM in production: secrets, cost controls, rate limits, failure modes, human-in-the-loop, structured outputs, evals, observability.
- **Later, only if you want it:** a weekly review of your own diet log. That would send your health data to the API, so it stays off unless you opt in explicitly.

## Step 8: platform engineering with Crossplane, then Backstage

Goal: cloud resources managed from Git like the app, then a self-service "new instance" path. Terraform keeps the foundation (VM, network, IAM); Crossplane, run by Argo CD, keeps platform resources in line with Git.

- **8a. Crossplane and the backup bucket:** done 2026-12-09.
  - Crossplane 2.4.4 plus Oracle's own provider (`ghcr.io/oracle/provider-oci-objectstorage:v2.1.0`, Apache 2.0; not Upbound's paid "Official" builds). Apps: `deploy/apps/crossplane*.yaml`, config in `deploy/crossplane/`.
  - Signs in as machine user `plan-tracker-crossplane` (`infra/oci/prod/crossplane.tf`) with "use buckets" on the backup bucket only: read and update settings, no create, no delete, no object access. Not Instance Principal: on k3s every pod could use the VM's identity, and BUCKET_UPDATE can make a bucket public.
  - Its API key is made in memory and sealed by `deploy/scripts/seal-crossplane-oci.sh`; only the public key is in Git and Terraform. Rotate: run the script, `scripts/tf.sh apply`, commit, delete the old key.
  - Handover: Observe-only first (it read the real bucket), then Terraform let go with a `removed` block (destroy = false), then Crossplane got `[Observe, Update, LateInitialize]` (`deploy/plan-tracker/backup-bucket.yaml`). Postgres archiving checked fine after.
  - Stays in Terraform: the 60-day lifecycle rule (setting it needs object delete permission), the backup user and all IAM.
- **8b. Drift drill:** done 2026-12-09. Object events turned on by hand; Crossplane put the bucket back in 353 s (default ~10 min poll). Note: `docs/postmortems/2026-12-09-crossplane-drift.md`; to do: decide the poll interval, alert on resources not Synced.
- **Side task, done 2026-12-09:** Argo CD and Grafana at https://argocd.upenderbattu.com and https://grafana.upenderbattu.com, Tailscale only (DNS to the Tailscale IP, Traefik allowlist, app passwords, DNS-01 certificates). See `deploy/README.md`, "Admin UIs".
- **8c. Composition:** an XRD `PlanTrackerInstance` that makes namespace, database, backup bucket, DNS name and Argo app for one more copy of the app (the "one copy per person" answer). Needs more provider permissions, scoped by name pattern.
- **8d. Backstage, kept small:** catalog for the three repos, TechDocs from `docs/`, Kubernetes and Argo CD plugins, and one template that opens a PR adding a `PlanTrackerInstance` claim.
- **Interview topics:** foundation vs platform layer, why one owner per resource, adopting existing resources without downtime (observe, then hand over), least privilege for a cloud controller, pod identity on non-managed Kubernetes.

## Feature: trainee accounts behind a feature flag (shipped 2026-12-11, flag off)

Trainees get their own login (invite link from the coach, no email), see today's workout only, tick Done with a note, and see who else finished. Built as a progressive rollout exercise.

- **Flag:** `trainee_accounts` in table `feature_flags`, switched in the Coach tab without a release: Off → Pilot (only ticked trainees, who see only each other) → Everyone. Checked on every trainee request, so Off locks everyone out at once.
- **Rollout:** (1) release with the flag Off and check prod behaves as before; (2) Pilot with a test trainee account of your own; (3) add one real person to the pilot; (4) Everyone; (5) then retire the shared `/w/` link (separate change).
- **Rollback:** flag Off first (seconds, no release). Code rollback is also safe: migration 004 only adds tables.
- **Security:** trainee sessions have their own table and cookie, so they can never pass the coach check (tests cover every coach endpoint and the tracker files). Same login limiter, bcrypt, constant-time unknown-user check.
- **Interview topics:** feature flags vs deploys, pilot/canary cohorts, kill switch, expand-only migrations, separating authorization by construction rather than by checks.

## Ops agent skills

Runbooks written as Claude Code skills in `.claude/skills/` of this repo, so an agent can carry them out. Each one is written only after doing the task by hand once, so it encodes a procedure that is known to work.

| Skill | What it does | Built in | Can change things? |
| --- | --- | --- | --- |
| `restore-drill` | Restores the latest CloudNativePG backup into a scratch namespace, checks the workouts are there, reports the time taken, cleans up | 3c | Only the scratch namespace |
| `release-check` | CI green, the running image digest equals the scanned one, Argo CD Synced/Healthy, smoke test passes | 3e | No, read-only |
| `incident-triage` | Gathers evidence with the sre-agent-lab `k8s-triage` MCP tools plus Prometheus and Loki queries, and proposes a likely cause | 4 | No, read-only |
| `postmortem` | Turns triage notes and alert timestamps into a one-page postmortem in `docs/postmortems/` | 6 | Writes a doc only |
| `chaos-drill` | Runs one planned failure, times detection and recovery, then calls `postmortem` | 6 | Yes, only after your yes for each drill |

Rules: read-only by default; anything that changes the cluster asks you first; no skill gets the coach password, cluster-admin rights, the Claude API key or your diet data.

**Interview line:** "my runbooks are skills an agent runs; read-only by default, a human approves every change, and every drill produces numbers and a postmortem." This ties plan-tracker to sre-agent-lab as one story.

## Issues found while reviewing step 2

1. **Spoofable client IP behind Traefik.** Fixed 2026-12-04: the limiter now uses the last `X-Forwarded-For` hop (the one Traefik appended), with tests. For Traefik itself to see real client IPs in 3d, its Service needs `externalTrafficPolicy: Local`; otherwise every request appears to come from the node and all clients share one limit.
2. **Inline scripts force `script-src 'unsafe-inline'` in the CSP.** Fixed 2026-12-04: scripts moved to `app.js`, `w.js` and `login.js`; the CSP is now `script-src 'self'` (plus `base-uri 'none'`, `form-action 'self'`).
3. **The rate limiter is per pod.** With 2 replicas, an attacker gets 10 tries a minute instead of 5. Fine at this scale; noted rather than fixed.
4. **Readiness depends on the database.** If Postgres is down, every pod goes unready and even the static app stops loading. Decide: keep (simple, honest) or split readiness so static pages keep serving. Good interview discussion either way.
5. **Fixed 2026-12-04 (3e).** **Only the amd64 image is scanned;** the arm64 image (the one Oracle runs) is built from the same code but not scanned. Scan the pushed image by digest instead. Fix in 3e.
6. **Fixed 2026-12-04 (3e).** **Deploy by digest, not the `:main` tag,** so what runs is exactly what was scanned. Fix in 3e.
7. **Test coverage is 66.6%.** Add tests for the store's error paths and the migration runner. Any time.

## Risks to know about

- **Single VM, single Postgres:** a VM failure means downtime until it is rebuilt. Terraform plus tested backups should make that a rebuild of about an hour (not timed yet, see docs/RECOVERY.md), not a loss of data. That trade-off is fine for 4 users, and worth saying out loud in interviews.
- **Oracle may reclaim idle Always Free instances.** As I understand their policy, a free instance can be reclaimed when its CPU, network and memory use all stay low (around 20%) for a week, and a 4-user app on a 24 GB VM may well sit below that. The usual fix is upgrading the account to Pay As You Go: Always Free resources stay $0 and the reclaim rule no longer applies, with the $1 budget alert catching anything paid. I'll check Oracle's current wording before we rely on it.
- **Free-tier limits change.** The 4 OCPU / 24 GB Arm allowance is what I last knew; we confirm it in the console before writing Terraform.
- **Your phone's data lives per web address.** Every move of the app (Netlify to your domain) needs an export and import until step 5's sync exists.

## Tomorrow

Start with the four decisions above, then 3a. Have ready: a card for Oracle sign-up, and about 30 minutes for the account and key setup that only you can do.
