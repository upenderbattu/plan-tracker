#!/bin/sh
# Read-only release check: is production running exactly what CI released?
#  1. The last API CI run on main succeeded.
#  2. The digest pinned in Git (origin/main) is the digest every app pod runs.
#  3. Argo CD reports plan-tracker-app Synced and Healthy.
#  4. Smoke test from outside: HTTPS, login gate, health, certificate not near expiry.
# Needs: gh, kubectl with KUBECONFIG for plan-prod (over Tailscale), curl, openssl.
set -u
HOST=plan.upenderbattu.com
NS=plan-tracker
fail=0
ok()  { echo "PASS  $1"; }
bad() { echo "FAIL  $1"; fail=1; }

run=$(gh run list --workflow api.yml --branch main --event push -L 1 --json conclusion,headSha,url \
  --jq '.[0] | "\(.conclusion) \(.headSha[0:7]) \(.url)"' 2>/dev/null)
case "$run" in success*) ok "API CI on main: $run";; *) bad "API CI on main: ${run:-no run found}";; esac

git fetch -q origin main 2>/dev/null
want=$(git show origin/main:deploy/charts/plan-tracker/values-prod.yaml | sed -n 's/^ *digest: *//p')
tag=$(git show origin/main:deploy/charts/plan-tracker/values-prod.yaml | sed -n 's/^ *tag: *//p')
running=$(kubectl -n "$NS" get pods -l app.kubernetes.io/name=plan-tracker \
  -o jsonpath='{range .items[*]}{.status.containerStatuses[0].imageID}{"\n"}{end}' | sed 's/.*@//' | sort -u)
if [ -z "$want" ]; then
  bad "no digest pinned in values-prod.yaml (tag $tag only)"
elif [ "$running" = "$want" ]; then
  ok "all pods run the pinned image $tag@$want"
else
  bad "pinned $want but pods run: $(echo $running)"
fi

app=$(kubectl -n argocd get application plan-tracker-app -o jsonpath='{.status.sync.status}/{.status.health.status} rev {.status.sync.revision}')
case "$app" in Synced/Healthy*) ok "Argo CD: $app";; *) bad "Argo CD: $app";; esac
ready=$(kubectl -n "$NS" get deploy plan-tracker -o jsonpath='{.status.readyReplicas}/{.spec.replicas}')
[ "${ready%/*}" = "${ready#*/}" ] && ok "pods ready $ready" || bad "pods ready $ready"

code() { curl -sS -o /dev/null -m 10 -w '%{http_code}' "$1"; }
[ "$(code https://$HOST/healthz)" = 200 ] && ok "/healthz 200" || bad "/healthz not 200"
[ "$(code https://$HOST/login)" = 200 ] && ok "/login 200" || bad "/login not 200"
[ "$(code https://$HOST/)" = 303 ] && ok "/ redirects to login (303)" || bad "/ is not behind the login"
[ "$(code http://$HOST/)" = 301 ] && ok "http redirects to https" || bad "http does not redirect"
end=$(echo | openssl s_client -connect $HOST:443 -servername $HOST 2>/dev/null | openssl x509 -noout -enddate | cut -d= -f2)
if echo | openssl s_client -connect $HOST:443 -servername $HOST 2>/dev/null | openssl x509 -noout -checkend 1209600 >/dev/null; then
  ok "certificate valid past 14 days (until $end)"
else
  bad "certificate expires within 14 days ($end)"
fi

# Not part of the release, but nothing else would remind you.
keys=$("$(dirname "$0")/sealing-keys.sh" status 2>/dev/null) || echo "NOTE  sealing keys: ${keys:-status unknown}"

[ $fail = 0 ] && echo "RELEASE OK" || echo "RELEASE NOT OK"
exit $fail
