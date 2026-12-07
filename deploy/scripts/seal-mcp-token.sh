#!/bin/sh
# Makes the bearer token for the Claude connector (api/mcp.go) and seals only
# its SHA-256 into deploy/plan-tracker/mcp-token.sealedsecret.yaml.
# The token is printed ONCE, here, for you to paste into claude.ai; it is never
# written to a file or the repo, and the cluster only ever sees its hash.
# Run it again to rotate the token (then update the connector in claude.ai).
# Needs: openssl, shasum, kubeseal, KUBECONFIG pointing at the cluster.
set -eu
root="$(cd "$(dirname "$0")/../.." && pwd)"
out="$root/deploy/plan-tracker/mcp-token.sealedsecret.yaml"
token="ptk_$(openssl rand -hex 32)"
sum=$(printf '%s' "$token" | shasum -a 256 | cut -d' ' -f1)
kubectl create secret generic mcp-token -n plan-tracker --dry-run=client -o yaml \
  --from-literal=sha256="$sum" |
  kubeseal --controller-namespace kube-system --controller-name sealed-secrets-controller --format yaml > "$out"
cat >&2 <<MSG

Sealed the token's hash into ${out#$root/}.

In claude.ai: Settings > Connectors > Add custom connector
  Name:   Plan Tracker
  URL:    https://plan.upenderbattu.com/mcp
  Auth:   Request headers
          header name:  Authorization
          header value: Bearer $token

This is the only time the token is shown. Copy it now, then clear this
terminal (Cmd+K). If you lose it, run this script again for a new one.
MSG
