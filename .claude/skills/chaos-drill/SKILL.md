---
name: chaos-drill
description: Run one planned failure drill on plan-tracker production (pod kill or crash, bad image release, NetworkPolicy break, app down), time detection and recovery, triage it, and hand the numbers to the postmortem skill. Use when the user asks to run a drill, a chaos test or a game day.
---

# Chaos drill (changes production: ask first, every time)

Each drill is a script in `ops/drills/` that records every request a user would
have sent (load from the Mac against the public URL), the alert timeline from
Prometheus, and recovery time, and rolls back on any exit. Results go in
`ops/drills/README.md` and a postmortem in `docs/postmortems/`.

| Drill | Script | Outage | Takes |
| --- | --- | --- | --- |
| Pod loss and crash | `pod-kill-drill.sh` (`ONLY=crash` for just the crash) | none expected | 3 min |
| Bad image release | `bad-image-drill.sh` (needs a GHCR login with write:packages) | none expected | up to 20 min |
| NetworkPolicy break | `netpol-drill.sh` (pauses for triage) | yes, ~6-10 min | 15 min |
| App down | `app-down-drill.sh` | yes, ~5 min | 8 min |
| Database restore | `restore-drill.sh` | none (scratch namespace) | 5 min |

1. **Ask the user** which drill, saying what users will see and for how long. A
   yes covers that drill once. Never run two at a time.
2. Preconditions: `ops/release-check.sh` green, no alert firing (`ops/query.sh alerts`),
   clean git tree on main (the Git-based drills commit and revert).
3. Run the script in the background and keep its output; note the UTC start time.
4. For drills with an outage, triage while it is live, as the `incident-triage`
   skill says (k8s-triage-prod tools first, then "recent change?"), without
   looking at what the drill changed. Time alert → diagnosis. `netpol-drill.sh`
   waits for the file it names before reverting.
5. After: `ops/query.sh alerts` until the drill's alerts resolve; ask the user
   whether the phone got the page.
6. Record the result row in `ops/drills/README.md`, then use the `postmortem` skill.
   Every drill should end in a fix, an alert or a runbook change.
