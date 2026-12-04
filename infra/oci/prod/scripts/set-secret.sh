#!/bin/sh
# Stores a secret in the macOS Keychain, typed at a hidden prompt, so it never
# lands in a file, shell history or chat.
# Usage: scripts/set-secret.sh cloudflare-dns-token | tailscale-auth-key
set -eu
name="$1"
printf 'Paste %s (input hidden), then Enter: ' "$name"
stty -echo; read -r value; stty echo; echo
[ -n "$value" ] || { echo "empty, nothing stored"; exit 1; }
security add-generic-password -U -a "$USER" -s "plan-tracker/$name" -w "$value"
echo "Stored plan-tracker/$name in the login Keychain."
