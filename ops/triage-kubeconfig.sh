#!/bin/sh
# Writes ~/.kube/triage-mcp-plan-prod: a kubeconfig for the read-only triage
# identity (deploy/platform/triage-readonly.yaml) with a short-lived token, for
# the k8s-triage-prod MCP server. The token never leaves that file (mode 600).
# The MCP server reads it at startup: after re-running this, restart Claude Code.
#   TOKEN_TTL=12h (default); needs Tailscale and ~/.kube/plan-prod.yaml.
set -eu
export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/plan-prod.yaml}"
out="$HOME/.kube/triage-mcp-plan-prod"
SA="system:serviceaccount:sre:triage-mcp"
for c in "yes list pods" "yes get pods/log" "yes list events" "yes list networkpolicies.networking.k8s.io" "no get networkpolicies.networking.k8s.io" "no update networkpolicies.networking.k8s.io" "no get secrets" "no delete pods" "no create pods/exec" "no list deployments.apps"; do
  set -- $c
  got=$(kubectl auth can-i "$2" "$3" --as="$SA" -n plan-tracker 2>/dev/null || true)
  [ "$got" = "$1" ] || { echo "permission check failed: $2 $3 -> $got (want $1)"; exit 1; }
done
token=$(kubectl create token triage-mcp -n sre --duration="${TOKEN_TTL:-12h}")
server=$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')
ca=$(kubectl config view --raw --minify -o jsonpath='{.clusters[0].cluster.certificate-authority-data}')
( umask 077
cat > "$out" <<KCFG
apiVersion: v1
kind: Config
clusters: [{name: plan-prod, cluster: {server: $server, certificate-authority-data: $ca}}]
users: [{name: triage-mcp, user: {token: $token}}]
contexts: [{name: triage-mcp, context: {cluster: plan-prod, user: triage-mcp}}]
current-context: triage-mcp
KCFG
)
echo "wrote $out (token valid ${TOKEN_TTL:-12h}); pods visible: $(KUBECONFIG=$out kubectl get pods -A --no-headers | wc -l | tr -d ' ')"
