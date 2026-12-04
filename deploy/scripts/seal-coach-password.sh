#!/bin/sh
# Asks for the coach password (hidden, twice), hashes it with bcrypt, and seals
# the hash into deploy/plan-tracker/coach-password.sealedsecret.yaml.
# The password never touches a file, your shell history or the repo; only the
# encrypted hash is committed, and only the cluster can decrypt it.
# Needs: go, kubeseal, KUBECONFIG pointing at the cluster.
set -eu
root="$(cd "$(dirname "$0")/../.." && pwd)"
out="$root/deploy/plan-tracker/coach-password.sealedsecret.yaml"
ask() { printf '%s' "$1" >&2; stty -echo; IFS= read -r v; stty echo; echo >&2; printf '%s' "$v"; }
pw=$(ask "New coach password (at least 10 characters): ")
pw2=$(ask "Same again: ")
[ "$pw" = "$pw2" ] || { echo "They don't match; nothing changed." >&2; exit 1; }
hash=$(printf '%s\n' "$pw" | (cd "$root/api" && go run . hash-password))
unset pw pw2
kubectl create secret generic coach-password -n plan-tracker --dry-run=client -o yaml \
  --from-literal=hash="$hash" |
  kubeseal --controller-namespace kube-system --controller-name sealed-secrets-controller --format yaml > "$out"
echo "Sealed into ${out#$root/}. Commit and push it; Argo CD applies it, and the app picks it up on its next restart."
