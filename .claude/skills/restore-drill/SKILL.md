---
name: restore-drill
description: Prove the plan-tracker Postgres backups restore, by restoring them into a scratch CloudNativePG cluster and checking a marker row written just before. Use when asked for a restore or backup drill.
---

# Restore drill

Changes the cluster (creates and deletes `plan-db-drill`, writes and removes one
marker row), so **ask the user before running it**, every time.

1. With `KUBECONFIG=~/.kube/plan-prod.yaml`, run `ops/drills/restore-drill.sh`
   (takes 2-5 minutes; run it in the background).
2. On PASS, add a row to the results table in `ops/drills/README.md` (date, result,
   restore time). On FAIL, keep the output, check `kubectl -n plan-tracker get
   cluster,pods` and the drill pod's logs, and report; don't retry blindly.
3. Make sure `plan-db-drill` is gone afterwards (`kubectl -n plan-tracker get cluster`).
