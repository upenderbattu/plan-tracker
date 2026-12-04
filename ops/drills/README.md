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
