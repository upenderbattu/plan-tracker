#!/bin/sh
# Pod-kill drill: does losing an app pod cost users anything?
# Two rounds under steady load from this Mac (6 workers hitting /readyz):
#   graceful  kubectl delete pod: what a node drain or a rollout does
#             (preStop sleep, then SIGTERM, endpoints removed first)
#   crash     the app process dies at once (SIGQUIT from a debug container),
#             like a crash, and the container restarts in place
# Reports failed requests per round and how long until 2 pods were Ready again.
# Expected: no alert (two replicas). Argo CD does not mind: pods are not in Git.
# Run only with the owner's OK.
set -eu
. "$(dirname "$0")/lib.sh"
trap drill_cleanup EXIT
NS=plan-tracker
ready() { kubectl -n $NS get deploy plan-tracker -o jsonpath='{.status.readyReplicas}'; }

# crash: the app process dies at once, as in a crash: no preStop, no graceful
# shutdown, the pod still listed as an endpoint until its readiness probe fails.
# The image has no shell, so a debug container (busybox) joins the app's process
# namespace and sends SIGQUIT, on which Go exits immediately (SIGKILL is ignored
# by a namespace's PID 1 when sent from inside it). The container restarts in place.
crash_round() {
  echo "-- round: crash (SIGQUIT to the app, from a debug container)"
  T0=$(now)
  load_start 6
  sleep 10
  pod=$(kubectl -n $NS get pods -l app.kubernetes.io/name=plan-tracker -o jsonpath='{.items[0].metadata.name}')
  restarts=$(kubectl -n $NS get pod "$pod" -o jsonpath='{.status.containerStatuses[0].restartCount}')
  ctr=$(kubectl -n $NS get pod "$pod" -o jsonpath='{.spec.containers[0].name}')
  log "crashing the app in $pod"
  kubectl -n $NS debug "$pod" --profile=general --target="$ctr" --image=busybox:1.37 -q -- kill -QUIT 1 >/dev/null 2>&1
  k=$(now); back=""
  while [ $(( $(now) - k )) -lt 120 ]; do
    sleep 1
    r=$(kubectl -n $NS get pod "$pod" -o jsonpath='{.status.containerStatuses[0].restartCount}')
    if [ "$r" != "$restarts" ] && [ "$(ready)" = 2 ]; then back=$(( $(now) - k )); break; fi
  done
  if [ -n "$back" ]; then log "restarted and Ready again after ${back}s"; else log "NOT back within 120 s"; fi
  sleep 10
  load_stop
  load_report
}

round() { # name, extra delete flags
  echo "-- round: $1"
  T0=$(now)
  load_start 6
  sleep 10
  pod=$(kubectl -n $NS get pods -l app.kubernetes.io/name=plan-tracker -o jsonpath='{.items[0].metadata.name}')
  log "deleting $pod $2"
  kubectl -n $NS delete pod "$pod" $2 --wait=false >/dev/null 2>&1
  k=$(now); back=""
  while [ $(( $(now) - k )) -lt 120 ]; do
    sleep 1
    if [ "$(ready)" = 2 ] && ! kubectl -n $NS get pod "$pod" >/dev/null 2>&1; then back=$(( $(now) - k )); break; fi
  done
  if [ -n "$back" ]; then log "2 pods Ready again after ${back}s"; else log "2 pods NOT Ready within 120 s"; fi
  sleep 10
  load_stop
  load_report
}

[ "$(ready)" = 2 ] || { echo "need 2 Ready pods before the drill"; exit 1; }
prom_forward
if [ "${ONLY:-}" != crash ]; then round graceful ""; sleep 15; fi   # ONLY=crash: just the crash round
crash_round
echo "-- alerts firing now (expected: none): $(firing_alerts)"
