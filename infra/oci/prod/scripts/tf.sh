#!/bin/sh
# Runs terraform with secrets read from the macOS Keychain (see set-secret.sh).
# Usage: scripts/tf.sh plan -out=tfplan
set -eu
cd "$(dirname "$0")/.."
get() { security find-generic-password -a "$USER" -s "plan-tracker/$1" -w 2>/dev/null || true; }
CLOUDFLARE_API_TOKEN=$(get cloudflare-dns-token)
TF_VAR_tailscale_auth_key=$(get tailscale-auth-key)
[ -n "$CLOUDFLARE_API_TOKEN" ] || { echo "Missing: scripts/set-secret.sh cloudflare-dns-token"; exit 1; }
[ -n "$TF_VAR_tailscale_auth_key" ] || { echo "Missing: scripts/set-secret.sh tailscale-auth-key"; exit 1; }
export CLOUDFLARE_API_TOKEN TF_VAR_tailscale_auth_key
exec terraform "$@"
