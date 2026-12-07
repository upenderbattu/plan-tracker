#!/bin/sh
# Pod-kill drill: does losing an app pod cost users anything?
# Two rounds under steady load from this Mac (6 workers hitting /readyz):
#   graceful  kubectl delete pod: what a node drain or a rollout does
#             (preStop sleep, then SIGTERM, endpoints removed first)
#   crash     kubectl delete pod --force --grace-period=0: the process dies at
#             once, like an OOM kill or a segfault, before endpoints update
# Reports failed requests per round and how long until 2 pods were Ready again.
# Expected: no alert (two replicas). Argo CD does not mind: pods are not in Git.
# Run only with the owner's OK.
set -eu
. "$(dirname "$0")/lib.sh"
trap drill_cleanup EXIT
NS=plan-tracker
ready() { kubectl -n $NS get deploy plan-tracker -o jsonpath='{.status.readyReplicas}'; }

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
  log "2 pods Ready again ${back:+after ${back}s}${back:-: NOT within 120 s}"
  sleep 10
  load_stop
  load_report
}

[ "$(ready)" = 2 ] || { echo "need 2 Ready pods before the drill"; exit 1; }
prom_forward
round graceful ""
sleep 15
round crash "--force --grace-period=0"
echo "-- alerts firing now (expected: none): $(firing_alerts)"
