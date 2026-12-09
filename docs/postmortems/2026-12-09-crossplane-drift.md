# 2026-12-09: a manual change to the backup bucket was undone by Crossplane in 6 minutes

| | |
| --- | --- |
| Type | Drill (planned), step 8b: configuration drift on a Crossplane-managed resource |
| Impact | None for users. The backup bucket had object events turned on for 5 min 54 s; nothing subscribes to them. Backups and archiving unaffected. Data lost: none |
| Detected | By Crossplane's reconcile loop (event `UpdatedExternalResource` on `bucket/pg-backups`), not by an alert |
| Time to detect | Under 354 s (detection and fix are one step) |
| Time to recover | 353 s from the manual change to the bucket back as in Git |
| Root cause | Planned: a setting changed outside Git (Oracle API, same as a console edit) |
| Owner of follow-ups | Upen |

## Timeline

All times UTC. The change was made with the OCI CLI as the tenancy admin; the bucket was read back every 15 s.

| Time | t | Event |
| --- | --- | --- |
| 03:29:56 | 0 s | `oci os bucket update --object-events-enabled true` on `plan-tracker-pg-backups` (Git says `objectEventsEnabled: false`) |
| ~03:35:45 | ~350 s | Provider's next poll sees the difference; event `UpdatedExternalResource: Successfully requested update of external resource` |
| 03:35:50 | 353 s | Bucket reads `object-events-enabled: false` again |

## What happened

The bucket is a Crossplane managed resource (`deploy/plan-tracker/backup-bucket.yaml`) with
`managementPolicies: [Observe, Update, LateInitialize]`. The Oracle provider rechecks each
resource on a timer (default poll about 10 minutes), compares the real bucket with
`spec.forProvider`, and calls UpdateBucket when they differ. The drill landed partway into
the poll interval, so the fix came after about 6 minutes. Its credentials ("use buckets" on
this bucket only) were enough to fix the setting and nothing more.

The setting was chosen because it is harmless: public access, the riskiest drift, was not
touched. Crossplane would revert it the same way, in the same time.

## What went well / what didn't

- Went well: drift was fixed with no human step, the change is visible as a Kubernetes event, and the provider needed no permissions beyond BUCKET_UPDATE.
- Didn't: up to about 10 minutes of drift is possible by default. For a bucket made public by mistake that is a real exposure window.
- Didn't: nothing alerts on drift. Crossplane fixes it silently; you'd only know from the event or provider logs.

## Changes

| Change | Type | Status |
| --- | --- | --- |
| Decide the poll interval: `--poll=1m` on the provider via a DeploymentRuntimeConfig (more Oracle API calls, still far under limits for one bucket) vs the 10 min default | fix | to do |
| Alert when a Crossplane resource is not Synced/Ready for 15 min, and log `UpdatedExternalResource` events to Loki so drift fixes are visible | alert | to do |
| Runbook line in `deploy/README.md` (Crossplane): how to check the bucket and what drift looks like | runbook | done |

Blameless: this is about the system and its defaults, not about who typed what.
