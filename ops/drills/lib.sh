# Shared helpers for drills. Source it: . "$(dirname "$0")/lib.sh"
# Load runs from this Mac against the public URL, so it measures what a user
# sees (Traefik, Service endpoints, pods), not what the cluster thinks.
export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/plan-prod.yaml}"
DRILL_URL="${DRILL_URL:-https://plan.upenderbattu.com/readyz}"
DRILL_TMP="$(mktemp -d)"
T0=$(date +%s)

now() { date +%s; }
el() { echo "$(( $(now) - T0 ))s"; }
log() { printf '   %-6s %s\n' "$(el)" "$*"; }

# load_start N: N workers, each sending one request after another until load_stop.
# Every response is recorded as "<unix seconds> <http code>" (000 = no response).
load_start() {
  : > "$DRILL_TMP/codes"
  rm -f "$DRILL_TMP/stop"
  LOAD_PIDS=""
  i=0
  while [ $i -lt "${1:-6}" ]; do
    (
      while [ ! -f "$DRILL_TMP/stop" ]; do
        c=$(curl -s -o /dev/null -m 5 -w '%{http_code}' "$DRILL_URL" || true)
        echo "$(date +%s) ${c:-000}" >> "$DRILL_TMP/codes"
      done
    ) &
    LOAD_PIDS="$LOAD_PIDS $!"
    i=$((i + 1))
  done
}
load_stop() { touch "$DRILL_TMP/stop"; for p in $LOAD_PIDS; do wait "$p" 2>/dev/null || true; done; }

# load_report: totals, and when the failures happened (seconds since t=0).
load_report() {
  awk -v t0="$T0" '
    { n++; if ($2 ~ /^[23]/) ok++; else { bad++; codes[$2]++; s=$1-t0; if (first=="") first=s; last=s } }
    END {
      printf "   requests %d, ok %d, failed %d (%.2f%%)\n", n, ok, bad, n ? 100*bad/n : 0
      if (bad) { printf "   failures from t=%ds to t=%ds; codes:", first, last; for (c in codes) printf " %s x%d", c, codes[c]; printf "\n" }
    }' "$DRILL_TMP/codes"
}

# Prometheus / Alertmanager through port-forwards (closed by drill_cleanup).
prom_forward() {
  kubectl -n monitoring port-forward svc/kps-prometheus 19090:9090 >/dev/null 2>&1 & PF1=$!
  kubectl -n monitoring port-forward svc/kps-alertmanager 19093:9093 >/dev/null 2>&1 & PF2=$!
  sleep 3
}
# alert_state NAME: inactive / pending / firing, from Prometheus.
alert_state() {
  curl -s http://127.0.0.1:19090/api/v1/alerts |
    jq -r --arg n "$1" '[.data.alerts[] | select(.labels.alertname==$n) | .state] | if length==0 then "inactive" elif any(.=="firing") then "firing" else "pending" end'
}
# firing_alerts: names of every firing alert except the always-on ones.
firing_alerts() {
  curl -s http://127.0.0.1:19090/api/v1/alerts |
    jq -r '[.data.alerts[] | select(.state=="firing" and .labels.alertname!="Watchdog" and .labels.alertname!="InfoInhibitor") | .labels.alertname] | unique | join(",")'
}
drill_cleanup() { touch "$DRILL_TMP/stop" 2>/dev/null; kill ${PF1:-} ${PF2:-} 2>/dev/null || true; rm -rf "$DRILL_TMP"; }
