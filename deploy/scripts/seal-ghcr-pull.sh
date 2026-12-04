#!/bin/sh
# Asks for a GitHub token (hidden) that can only READ packages, and seals it as
# the image pull secret into deploy/plan-tracker/ghcr-pull.sealedsecret.yaml.
# Create the token at github.com -> Settings -> Developer settings ->
# Personal access tokens -> Tokens (classic): scope read:packages only.
# Needs: kubeseal, KUBECONFIG pointing at the cluster.
set -eu
root="$(cd "$(dirname "$0")/../.." && pwd)"
out="$root/deploy/plan-tracker/ghcr-pull.sealedsecret.yaml"
user="${GHCR_USER:-upenderbattu}"
printf 'GitHub token with read:packages (input hidden): ' >&2
stty -echo; IFS= read -r token; stty echo; echo >&2
[ -n "$token" ] || { echo "empty; nothing changed" >&2; exit 1; }
kubectl create secret docker-registry ghcr-pull -n plan-tracker --dry-run=client -o yaml \
  --docker-server=ghcr.io --docker-username="$user" --docker-password="$token" |
  kubeseal --controller-namespace kube-system --controller-name sealed-secrets-controller --format yaml > "$out"
unset token
echo "Sealed into ${out#$root/}. Commit and push it."
