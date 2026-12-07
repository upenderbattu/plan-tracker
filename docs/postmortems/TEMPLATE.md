# YYYY-MM-DD: <what users saw, in a few words>

| | |
| --- | --- |
| Type | Drill (planned) / Incident (real) |
| Impact | Who saw what, for how long. Failed requests: n of N (x %). Data lost: none / … |
| Detected | How (alert name, at t=…), or "not detected" |
| Time to detect | First failure → alert on the phone |
| Time to recover | First failure → users fine again |
| Root cause | One sentence |
| Owner of follow-ups | Upen |

## Timeline

All times UTC, t=0 = the change or failure that started it.

| Time | t | Event |
| --- | --- | --- |
| hh:mm:ss | 0 s | … |

## What happened

A few sentences: the trigger, how the system behaved, why it behaved that way.

## Detection and triage

Did the alert fire, and how long did it take? What did the triage skill and the
sre-agent-lab `k8s-triage` tools show, and did they point at the cause? What was
missing?

## What went well / what didn't

- Went well: …
- Didn't: …

## Changes

Each item is a fix, an alert or a runbook, with where it landed (commit, file).

| Change | Type | Status |
| --- | --- | --- |
| … | fix / alert / runbook | done in `abc1234` / to do |

Blameless: this is about the system and its defaults, not about who typed what.
