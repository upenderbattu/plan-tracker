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
