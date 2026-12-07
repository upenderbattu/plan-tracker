#!/bin/sh
# Bad-image drill: what happens when a release crashes on start?
#  1. Builds a broken copy of the running image (STATIC_DIR points nowhere, so
#     the app exits at startup) and pushes it as drill-bad-<time>.
#  2. Releases it the normal way: a commit to values-prod.yaml, synced by Argo CD.
#  3. Under light load from this Mac, watches users (failed requests), the
#     rollout and alerts, until an alert fires or WAIT_MIN minutes pass.
#  4. Rolls back the normal way: git revert of that commit, and times recovery.
# Expected: maxUnavailable 0 keeps both old pods serving, so no outage; the
# question is whether anything tells you the release is stuck.
# Needs a GHCR login with write:packages. Run only with the owner's OK.
set -eu
. "$(dirname "$0")/lib.sh"
root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
NS=plan-tracker
WAIT_MIN=${WAIT_MIN:-20}
f=deploy/charts/plan-tracker/values-prod.yaml
IMAGE=ghcr.io/upenderbattu/plan-tracker-api
drill_commit=""
reverted=""

finish() {
  if [ -n "$drill_commit" ] && [ -z "$reverted" ]; then
    echo "-- rolling back (script stopped early)"
    git pull -q --rebase && git revert --no-edit "$drill_commit" >/dev/null && git push -q
  fi
  drill_cleanup
}
trap finish EXIT

[ -z "$(git status --porcelain --untracked-files=no)" ] || { echo "commit your changes first"; exit 1; }
git pull -q --rebase
good=$(kubectl -n $NS get deploy plan-tracker -o jsonpath='{.spec.template.spec.containers[0].image}')
echo "-- running image: $good"

echo "-- building the bad image"
tag="drill-bad-$(date -u +%Y%m%d-%H%M)"
dir=$(mktemp -d)
printf 'FROM %s\nENV STATIC_DIR=/nonexistent\n' "$good" > "$dir/Dockerfile"
meta="$dir/meta.json"
docker buildx build --builder plan-release --platform linux/arm64 -t "$IMAGE:$tag" \
  --metadata-file "$meta" --push "$dir" >/dev/null 2>&1
digest=$(python3 -c "import json,sys; print(json.load(open(sys.argv[1]))['containerimage.digest'])" "$meta")
rm -rf "$dir"
echo "   pushed $IMAGE:$tag@$digest"

prom_forward
T0=$(now)
load_start 2
cp "$f" "$DRILL_TMP/values-prod.good"
cat > "$f" <<EOF
# Production values, read by deploy/apps/plan-tracker-app.yaml.
# DRILL (ops/drills/bad-image-drill.sh): a release that crashes on start.
image:
  tag: $tag
  digest: $digest
EOF
git add "$f"
git commit -q -m "DRILL: release a bad image ($tag)" -m "ops/drills/bad-image-drill.sh; reverted by the same script."
git push -q
drill_commit=$(git rev-parse HEAD)
kubectl -n argocd annotate application plan-tracker-app argocd.argoproj.io/refresh=normal --overwrite >/dev/null
log "bad release pushed ($(git rev-parse --short HEAD)); t=0 here"

last=""; alerted=""
while [ $(( $(now) - T0 )) -lt $(( WAIT_MIN * 60 )) ]; do
  sleep 15
  st=$(kubectl -n $NS get pods -l app.kubernetes.io/name=plan-tracker \
    -o jsonpath='{range .items[*]}{.status.containerStatuses[0].ready}/{.status.containerStatuses[0].state.waiting.reason}/{.status.containerStatuses[0].restartCount} {end}')
  fa=$(firing_alerts)
  fails=$(awk '$2 !~ /^[23]/' "$DRILL_TMP/codes" | wc -l | tr -d ' ')
  line="pods: $st| failed requests so far: $fails | firing: ${fa:-none}"
  [ "$line" != "$last" ] && { log "$line"; last=$line; }
  if [ -n "$fa" ]; then alerted=$(el); log "ALERT after $alerted: $fa"; sleep 60; break; fi
done
[ -n "$alerted" ] || log "no alert within $WAIT_MIN minutes"

echo "-- rolling back: git revert $drill_commit"
git pull -q --rebase
git revert --no-edit "$drill_commit" >/dev/null
git push -q
reverted=1
kubectl -n argocd annotate application plan-tracker-app argocd.argoproj.io/refresh=normal --overwrite >/dev/null
k=$(now)
until kubectl -n $NS get deploy plan-tracker -o jsonpath='{.spec.template.spec.containers[0].image}' | grep -qv drill-bad \
  && kubectl -n $NS rollout status deploy/plan-tracker --timeout=5s >/dev/null 2>&1; do
  [ $(( $(now) - k )) -lt 600 ] || { log "rollback NOT complete after 10 min"; break; }
  sleep 5
done
log "rolled back: deployment healthy $(( $(now) - k ))s after the revert push"
sleep 10
load_stop
load_report
echo "-- alerts firing now: $(firing_alerts)"
