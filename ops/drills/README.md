# Drills

Runbooks that prove recovery works, run against the real cluster.

## Restore drill (`restore-drill.sh`)

Writes a marker row after the latest base backup, waits until its WAL is in the
bucket, restores the bucket into a new cluster, and checks the marker is there.
Passing proves base backups **and** WAL archiving (point-in-time recovery).

```
KUBECONFIG=~/.kube/plan-prod.yaml ops/drills/restore-drill.sh
```

Run it after any change to the database, the backup plugin or the bucket, and
at least monthly.

| Date | Result | Restore time | Notes |
| --- | --- | --- | --- |
| 2026-12-04 | PASS | 85 s | First drill. Empty database (app not deployed yet), so this measures the floor; repeat once real data exists. |

**What this means for recovery:**
- **RPO** (data you can lose): at most about 5 minutes, CloudNativePG's
  `archive_timeout`; usually less, since WAL ships as it fills.
- **RTO** (time to restore): 85 s on this drill for the database alone. A full
  rebuild after losing the VM adds Terraform + first boot + Argo CD sync (step 6 measures it).

## App-down drill (`app-down-drill.sh`)

Pauses Argo CD auto-sync, scales the app to 0, and times `PlanTrackerDown` from
pending to firing to Alertmanager; then restores everything from Git
(`kubectl apply -f deploy/bootstrap/root.yaml`) and times the recovery. A real
outage of about 4 minutes: run it only with the owner's OK.

```
KUBECONFIG=~/.kube/plan-prod.yaml ops/drills/app-down-drill.sh
```

| Date | Result | Alert firing | Phone | Back after restore | Notes |
| --- | --- | --- | --- | --- | --- |
| 2026-12-07 | PASS | 3 min 5 s | ~3 min 35 s (30 s group wait), confirmed on the phone | 16 s | Goal: page within 5 minutes. Outage 3 min 45 s + 16 s. |

**Where the time goes:** the alert needs 2 minutes of failed checks
(`max_over_time(...[2m]) == 0`) plus `for: 1m`, so one blip never pages; then
Alertmanager's 30 s `group_wait`. To page faster, shorten those, at the cost of
more false pages.

## Pod-kill drill (`pod-kill-drill.sh`)

Under load from the Mac (6 workers on `/readyz`): deletes one of the two app
pods gracefully, then crashes one for real (SIGQUIT from a debug container; the
image has no shell). `ONLY=crash` runs only the crash. No outage expected.

| Date | Graceful | Crash | Notes |
| --- | --- | --- | --- |
| 2026-12-07 | 0 of 1,906 failed; Ready in 26 s | 12 of 951 failed (502, within 1 s); restarted in 3 s | Then the Traefik retry fix: 3 and 6 failed per crash. [Postmortem](../../docs/postmortems/2026-12-07-pod-crash.md) |

## Bad-image drill (`bad-image-drill.sh`)

Releases a copy of the running image that exits at startup, through a commit to
`values-prod.yaml`; watches users, the rollout and alerts; reverts with `git revert`.

| Date | Users | First alert | Rollback | Notes |
| --- | --- | --- | --- | --- |
| 2026-12-07 | 0 of 9,009 failed | `TargetDown` after 10 min 50 s (indirect) | healthy 6 s after the revert push | Added `PlanTrackerReleaseStuck` (5 min). [Postmortem](../../docs/postmortems/2026-12-07-bad-image.md) |

## NetworkPolicy drill (`netpol-drill.sh`)

Commits a NetworkPolicy with the wrong app label, watches 5 minutes, deletes the
app pods (as a reboot would), waits for `PlanTrackerDown`, pauses for triage
(`touch` the file it prints), reverts. A real outage.

| Date | Latent | Outage | Alert | Triage → revert | Recovery | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-07 | 5 min, 0 failed | 6 min 28 s, 5,152 failed (503) | `PlanTrackerDown` after 3 min 8 s | 2 min 40 s (k8s-triage-prod + git log) | 49 s | CI check for NetworkPolicy selectors added. [Postmortem](../../docs/postmortems/2026-12-07-netpol.md) |
