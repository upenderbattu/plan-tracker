---
name: release-check
description: Check that plan-tracker production runs exactly what CI released (CI green, pinned digest = running digest, Argo CD Synced/Healthy, outside smoke test). Read-only. Use after a push to main, after a rollback, or when asked "is the release out / is prod OK".
---

# Release check (read-only)

1. From the repo root, with `KUBECONFIG=~/.kube/plan-prod.yaml` (Tailscale must be up), run:
   `ops/release-check.sh`
2. If API CI is still running for the latest commit, say so and stop; don't poll.
3. Argo CD polls Git every 3 minutes, so a digest mismatch within ~5 minutes of the
   release commit is normal: report it as "rolling out", not a failure.
4. Report each PASS/FAIL line. For a FAIL, gather evidence with read-only commands
   only (`kubectl get/describe/logs`, `gh run view --log-failed`) and propose a fix.

Never change anything: no `kubectl apply/delete/rollout`, no Argo sync, no git push.
A rollback is the user's decision: `git revert <release commit>` and push.
