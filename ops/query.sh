#!/bin/sh
# Read-only queries against the cluster's Prometheus and Loki, over a temporary
# port-forward (Tailscale must be up; KUBECONFIG=~/.kube/plan-prod.yaml).
#   ops/query.sh prom  '<PromQL>'                 instant query, prints label set and value
#   ops/query.sh alerts                            alerts firing or pending right now
#   ops/query.sh logs  '<LogQL>' [since=30m]      log lines, newest first (max 200)
set -eu
export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/plan-prod.yaml}"
pf() { # svc port localport
  kubectl -n monitoring port-forward "svc/$1" "$3:$2" >/dev/null 2>&1 & pid=$!
  trap 'kill $pid 2>/dev/null' EXIT
  for _ in 1 2 3 4 5 6 7 8 9 10; do curl -s -o /dev/null "http://127.0.0.1:$3/" && return; sleep 0.5; done
}
case "${1:-}" in
  prom)
    pf kps-prometheus 9090 19090
    curl -sG http://127.0.0.1:19090/api/v1/query --data-urlencode "query=$2" |
      jq -r '.data.result[] | "\(.metric | del(.__name__) | to_entries | map("\(.key)=\(.value)") | join(" "))  \(.value[1])"' ;;
  alerts)
    pf kps-prometheus 9090 19090
    curl -s http://127.0.0.1:19090/api/v1/alerts |
      jq -r '.data.alerts[] | select(.labels.alertname != "Watchdog") | "\(.state)  \(.labels.severity // "-")  \(.labels.alertname)  \(.labels.namespace // "")  since \(.activeAt)  \(.annotations.summary // "")"' ;;
  logs)
    pf loki 3100 13100
    since="${3:-30m}"
    curl -sG http://127.0.0.1:13100/loki/api/v1/query_range --data-urlencode "query=$2" \
      --data-urlencode "since=$since" --data-urlencode limit=200 --data-urlencode direction=backward |
      jq -r '.data.result[] | .stream.pod as $p | .values[] | "\($p)  \(.[1])"' | head -200 ;;
  *) sed -n '2,7p' "$0"; exit 2 ;;
esac
