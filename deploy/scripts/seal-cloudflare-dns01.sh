#!/bin/sh
# Seals a Cloudflare API token ("Zone DNS: Edit" on upenderbattu.com) into
# deploy/platform/cloudflare-dns01.sealedsecret.yaml, for cert-manager's
# letsencrypt-dns issuer (HTTPS on the Tailscale-only admin UIs).
# By default it reuses the token Terraform uses, from the macOS Keychain
# (infra/oci/prod/scripts/set-secret.sh cloudflare-dns-token); to use a
# separate token, store it first with: infra/oci/prod/scripts/set-secret.sh cloudflare-dns01-token
# The token is never printed or written unencrypted.
# Needs: kubeseal, KUBECONFIG pointing at plan-prod.
set -eu
root="$(cd "$(dirname "$0")/../.." && pwd)"
out="$root/deploy/platform/cloudflare-dns01.sealedsecret.yaml"
get() { security find-generic-password -a "$USER" -s "plan-tracker/$1" -w 2>/dev/null || true; }
tok=$(get cloudflare-dns01-token)
[ -n "$tok" ] || tok=$(get cloudflare-dns-token)
[ -n "$tok" ] || { echo "No Cloudflare token in the Keychain: infra/oci/prod/scripts/set-secret.sh cloudflare-dns01-token" >&2; exit 1; }
printf '%s' "$tok" |
  kubectl create secret generic cloudflare-dns01 -n cert-manager --dry-run=client -o yaml --from-file=api-token=/dev/stdin |
  kubeseal --controller-namespace kube-system --controller-name sealed-secrets-controller --format yaml > "$out"
tok=
echo "Sealed ${out#$root/}. Commit and push it; certificates follow in about 2 minutes." >&2
