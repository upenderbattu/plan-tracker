#!/bin/sh
# App-down drill: does stopping the app page your phone within 5 minutes?
#  1. Pause Argo CD auto-sync (root and plan-tracker-app), or self-heal would undo step 2 in seconds.
#  2. Scale the app to 0 and time PlanTrackerDown: pending, firing, handed to Alertmanager.
#  3. Restore from Git (kubectl apply root.yaml -> Argo re-enables plan-tracker-app's
#     self-heal -> 2 replicas) and time the recovery. The trap restores even on failure.
# Causes a real outage of ~5-6 minutes. Run only with the owner's OK.
set -eu
export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/plan-prod.yaml}"
root="$(cd "$(dirname "$0")/../.." && pwd)"
URL=https://plan.upenderbattu.com/readyz
kubectl -n monitoring port-forward svc/kps-prometheus 19090:9090 >/dev/null 2>&1 & pf1=$!
kubectl -n monitoring port-forward svc/kps-alertmanager 19093:9093 >/dev/null 2>&1 & pf2=$!
restore() {
  echo "-- restoring from Git"
  kubectl apply -f "$root/deploy/bootstrap/root.yaml" >/dev/null
  kubectl -n argocd annotate application root argocd.argoproj.io/refresh=hard --overwrite >/dev/null
  kill $pf1 $pf2 2>/dev/null || true
}
trap restore EXIT
sleep 3
start=$(date +%s); el() { echo "$(( $(date +%s) - start ))s"; }
state() { curl -s http://127.0.0.1:19090/api/v1/alerts | jq -r '[.data.alerts[] | select(.labels.alertname=="PlanTrackerDown") | .state][0] // "none"'; }
inam() { curl -s 'http://127.0.0.1:19093/api/v2/alerts?filter=alertname%3D%22PlanTrackerDown%22' | jq -r 'map(select(.status.state=="active")) | length'; }

echo "-- pausing Argo CD auto-sync for root and plan-tracker-app"
kubectl -n argocd patch application root --type merge -p '{"spec":{"syncPolicy":{"automated":null}}}' >/dev/null
kubectl -n argocd patch application plan-tracker-app --type merge -p '{"spec":{"syncPolicy":{"automated":null}}}' >/dev/null
echo "-- $(date -u +%H:%M:%SZ) scaling the app to 0 (t=0)"
start=$(date +%s)
kubectl -n plan-tracker scale deploy/plan-tracker --replicas=0 >/dev/null
last=""; sent=""
while [ $(( $(date +%s) - start )) -lt 600 ]; do
  code=$(curl -s -o /dev/null -m 5 -w '%{http_code}' $URL || true)
  s=$(state)
  [ "$s" != "$last" ] && { echo "   $(el)  public /readyz=$code  PlanTrackerDown=$s"; last=$s; }
  if [ "$s" = firing ] && [ -z "$sent" ] && [ "$(inam)" -gt 0 ]; then
    sent=$(el); echo "   $sent  Alertmanager has it; ntfy gets it after group_wait (30 s)"
    sleep 40; break
  fi
  sleep 5
done
[ -n "$sent" ] || { echo "FAIL: no page within 10 minutes"; exit 1; }
paged=$(el)
echo "-- $(date -u +%H:%M:%SZ) restoring"
restore; trap - EXIT
rstart=$(date +%s)
until [ "$(curl -s -o /dev/null -m 5 -w '%{http_code}' $URL || true)" = 200 ]; do
  [ $(( $(date +%s) - rstart )) -gt 600 ] && { echo "FAIL: not back after 10 minutes"; exit 1; }
  sleep 3
done
echo "-- back: /readyz 200 $(( $(date +%s) - rstart ))s after restore (outage ${paged} + $(( $(date +%s) - rstart ))s)"
echo "RESULT: alert handed to Alertmanager at $sent; phone should have buzzed ~30 s later. Check the ntfy timestamp."
