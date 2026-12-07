#!/bin/sh
# NetworkPolicy drill: a bad change cuts the app off from Postgres.
#  1. Commits a plausible mistake to deploy/plan-tracker/networkpolicy.yaml
#     (the database allows pods labelled app=plan-tracker; the app's pods are
#     labelled app.kubernetes.io/name=plan-tracker). Argo CD applies it.
#  2. Watches 5 minutes under light load: do established connections keep
#     working (latent failure), or do users see errors?
#  3. Deletes both app pods, as a node reboot would: new pods need new database
#     connections. Waits up to 8 minutes for PlanTrackerDown.
#  4. Waits for triage: create the file named in the output (or 10 minutes),
#     then rolls back with git revert and times recovery.
# Causes a real outage, likely 10-15 minutes. Run only with the owner's OK.
set -eu
. "$(dirname "$0")/lib.sh"
root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
NS=plan-tracker
f=deploy/plan-tracker/networkpolicy.yaml
GO="${NETPOL_DRILL_GO:-${TMPDIR:-/tmp}/netpol-drill.revert}"
drill_commit=""; reverted=""
finish() {
  if [ -n "$drill_commit" ] && [ -z "$reverted" ]; then
    echo "-- rolling back (script stopped early)"
    git pull -q --rebase && git revert --no-edit "$drill_commit" >/dev/null && git push -q
    kubectl -n argocd annotate application plan-tracker argocd.argoproj.io/refresh=normal --overwrite >/dev/null 2>&1 || true
  fi
  drill_cleanup
}
trap finish EXIT
rm -f "$GO"
[ -z "$(git status --porcelain --untracked-files=no)" ] || { echo "commit your changes first"; exit 1; }
git pull -q --rebase
app_for_np=$(kubectl -n argocd get applications -o jsonpath='{range .items[*]}{.metadata.name} {.spec.source.path}{"\n"}{end}' | awk '$2=="deploy/plan-tracker"{print $1}')
watch() { # seconds, stop-on-alert
  end=$(( $(now) + $1 )); last=""
  while [ $(now) -lt $end ]; do
    sleep 10
    st=$(kubectl -n $NS get pods -l app.kubernetes.io/name=plan-tracker -o jsonpath='{range .items[*]}{.status.containerStatuses[0].ready} {end}')
    fa=$(firing_alerts); fails=$(awk '$2 !~ /^[23]/' "$DRILL_TMP/codes" | wc -l | tr -d ' ')
    line="pods ready: $st| failed requests so far: $fails | firing: ${fa:-none}"
    [ "$line" != "$last" ] && { log "$line"; last=$line; }
    if [ "$2" = stop ] && echo "$fa" | grep -q PlanTrackerDown; then return 0; fi
  done
  return 1
}

prom_forward
T0=$(now)
load_start 2
sed -i '' 's/matchLabels: {app.kubernetes.io\/name: plan-tracker}/matchLabels: {app: plan-tracker}/' "$f"
git diff --quiet "$f" && { echo "the NetworkPolicy edit did not apply"; exit 1; }
git add "$f"
git commit -q -m "DRILL: NetworkPolicy allows app=plan-tracker (wrong label)" -m "ops/drills/netpol-drill.sh; reverted by the same script."
git push -q
drill_commit=$(git rev-parse HEAD)
kubectl -n argocd annotate application "$app_for_np" argocd.argoproj.io/refresh=normal --overwrite >/dev/null
until kubectl -n $NS get networkpolicy plan-db -o jsonpath='{.spec.ingress[0].from[0].podSelector.matchLabels}' | grep -q '"app"'; do sleep 2; done
log "bad NetworkPolicy is live (commit $(git rev-parse --short HEAD)); t=0 here"
T0=$(now)

echo "-- phase 2: 5 minutes with the pods that were already running"
watch 300 nostop || true

echo "-- phase 3: deleting both app pods (as a node reboot would)"
kubectl -n $NS delete pod -l app.kubernetes.io/name=plan-tracker --wait=false >/dev/null
log "pods deleted"
if watch 480 stop; then log "PlanTrackerDown firing"; else log "PlanTrackerDown did NOT fire within 8 minutes"; fi

echo "-- phase 4: triage now. To roll back:  touch $GO   (or wait 10 minutes)"
k=$(now)
while [ ! -f "$GO" ] && [ $(( $(now) - k )) -lt 600 ]; do sleep 5; done
log "rolling back: git revert"
git pull -q --rebase
git revert --no-edit "$drill_commit" >/dev/null
git push -q
reverted=1
kubectl -n argocd annotate application "$app_for_np" argocd.argoproj.io/refresh=normal --overwrite >/dev/null
k=$(now)
until [ "$(kubectl -n $NS get deploy plan-tracker -o jsonpath='{.status.readyReplicas}')" = 2 ]; do
  [ $(( $(now) - k )) -lt 600 ] || { log "NOT recovered 10 min after the revert"; break; }
  sleep 3
done
log "2 pods Ready $(( $(now) - k ))s after the revert push"
until [ "$(curl -s -o /dev/null -m 5 -w '%{http_code}' "$DRILL_URL")" = 200 ]; do sleep 2; done
log "public /readyz 200"
sleep 20
load_stop
load_report
echo "-- alerts firing now: $(firing_alerts)"
rm -f "$GO"
