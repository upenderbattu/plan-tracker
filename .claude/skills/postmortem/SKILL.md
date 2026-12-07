---
name: postmortem
description: Write a one-page blameless postmortem for a plan-tracker drill or incident in docs/postmortems/, from drill output, alert timestamps and triage notes. Use after a drill or an outage, or when the user asks for a postmortem or incident write-up.
---

# Postmortem (writes a doc only)

1. Copy `docs/postmortems/TEMPLATE.md` to `docs/postmortems/YYYY-MM-DD-<short-name>.md`.
2. Fill it from evidence only: drill output (request counts, failure window,
   recovery seconds), alert states (`ops/query.sh alerts`, Prometheus `ALERTS`),
   `git log` for changes and reverts, and the triage notes. Mark estimated times
   with `~`; never invent a number or a log line you didn't see.
3. Impact in user terms: failed requests n of N, duration, data lost, share of
   the 30-day error budget (99.5% availability = 216 minutes).
4. Time to detect = first user-visible failure to the alert firing (the phone is
   ~30 s later). Time to recover = first failure to last failure.
5. Root cause in one sentence; then why the system behaved that way.
6. Changes: each a fix, an alert or a runbook, with its commit or "to do". If it
   is done, check it (tests, promtool, a re-run of the drill).
7. Keep it blameless and to one page. Link it from the drill's row in
   `ops/drills/README.md`.
