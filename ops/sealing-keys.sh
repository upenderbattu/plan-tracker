#!/bin/bash
# Back up and restore the Sealed Secrets private keys. Without them every
# *.sealedsecret.yaml in Git is unreadable after the server is lost, and each
# secret (backup bucket, alert URLs, GHCR, Cloudflare, ...) has to be made again.
#
#   ops/sealing-keys.sh backup [dir]    ask for a passphrase, write an encrypted copy
#                                       (default dir: ~/plan-tracker-recovery)
#   ops/sealing-keys.sh status [dir]    does the newest backup hold every key in the cluster?
#   ops/sealing-keys.sh restore <file>  put the keys into the cluster KUBECONFIG points at
#
# Run it yourself: the keys and the passphrase pass only through this script's
# memory, and nothing secret is printed. Keep a copy of the .enc file AND the
# passphrase in your password manager; a copy only on this Mac is not a backup.
# The controller adds a new key every 30 days; back up again after sealing
# something new (ops/release-check.sh says when a key is not backed up).
# Needs: kubectl (KUBECONFIG for plan-prod), kubeseal, openssl, jq.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/plan-prod.yaml}"
NS=kube-system
LABEL=sealedsecrets.bitnami.com/sealed-secrets-key
die() { echo "sealing-keys: $*" >&2; exit 1; }
crypt() { PP="$pass" openssl enc -aes-256-cbc -pbkdf2 -iter 600000 -md sha256 -a -pass env:PP "$@"; }
ask() { # prompt; sets $pass. SEALING_KEYS_PASSPHRASE is for tests only.
  if [ -n "${SEALING_KEYS_PASSPHRASE:-}" ]; then pass=$SEALING_KEYS_PASSPHRASE; return; fi
  printf '%s (hidden): ' "$1" >&2; IFS= read -rs pass </dev/tty; echo >&2
}
in_cluster() { kubectl -n $NS get secret -l $LABEL -o name | sed 's#^secret/##' | sort; }

case "${1:-}" in
backup)
  dir="${2:-$HOME/plan-tracker-recovery}"
  keys=$(kubectl -n $NS get secret -l $LABEL -o json | jq -c '{apiVersion:"v1", kind:"List",
    items:[.items[] | {apiVersion, kind, type, data, metadata:{name:.metadata.name, namespace:.metadata.namespace, labels:.metadata.labels}}]}')
  names=$(printf '%s' "$keys" | jq -r '.items[].metadata.name' | sort)
  [ -n "$names" ] || die "no sealing keys found in $NS"

  # Prove these keys open every secret in Git before calling it a backup.
  n=0
  while IFS= read -r f; do
    kubeseal --recovery-unseal --recovery-private-key <(printf '%s' "$keys") < "$f" >/dev/null 2>&1 || die "the keys do not open ${f#"$root"/}"
    n=$((n+1))
  done < <(find "${SEALED_DIR:-$root/deploy}" -name '*.sealedsecret.yaml')
  [ $n -gt 0 ] || die "no *.sealedsecret.yaml files found"
  echo "The keys open all $n sealed secrets in Git." >&2

  ask "Passphrase for the backup, at least 12 characters"; first=$pass
  [ ${#first} -ge 12 ] || die "use at least 12 characters"
  ask "Same passphrase again"; [ "$pass" = "$first" ] || die "the two did not match, nothing written"
  umask 077; mkdir -p "$dir"
  out="$dir/sealing-keys-$(date +%Y%m%d-%H%M%S).enc"
  printf '%s' "$keys" | crypt -salt > "$out"
  [ "$(crypt -d < "$out")" = "$keys" ] || { rm -f "$out"; die "the written file does not decrypt, removed it"; }
  printf '%s\n' "$names" > "${out%.enc}.names"
  echo "Wrote $out ($(printf '%s\n' "$names" | wc -l | tr -d ' ') key(s))." >&2
  echo "Now save that file and the passphrase in your password manager." >&2 ;;
status)
  dir="${2:-$HOME/plan-tracker-recovery}"
  newest=$(find "$dir" -name 'sealing-keys-*.names' 2>/dev/null | sort | tail -1) || true
  [ -n "$newest" ] || { echo "no backup of the sealing keys on this Mac; run ops/sealing-keys.sh backup"; exit 1; }
  cluster=$(in_cluster) || { echo "cannot read the keys in the cluster"; exit 1; }
  missing=$(comm -23 <(printf '%s\n' "$cluster") "$newest")
  [ -z "$missing" ] || { echo "newer key(s) not in $(basename "$newest" .names): $(echo $missing); run ops/sealing-keys.sh backup"; exit 1; }
  echo "all sealing keys are in $(basename "$newest" .names).enc" ;;
restore)
  file="${2:-}"; [ -f "$file" ] || die "usage: ops/sealing-keys.sh restore <file.enc>"
  ask "Passphrase of the backup"
  keys=$(crypt -d < "$file" 2>/dev/null) && printf '%s' "$keys" | jq -e '.items | length > 0' >/dev/null 2>&1 || die "wrong passphrase or damaged file"
  echo "Cluster: $(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')" >&2
  printf '%s' "$keys" | kubectl apply --server-side --force-conflicts -f - >/dev/null
  echo "Restored: $(printf '%s' "$keys" | jq -r '[.items[].metadata.name] | join(", ")')" >&2
  # A controller that is already running reads keys only at start.
  if kubectl -n $NS get deploy sealed-secrets-controller >/dev/null 2>&1; then
    kubectl -n $NS rollout restart deploy/sealed-secrets-controller >/dev/null
    kubectl -n $NS rollout status deploy/sealed-secrets-controller --timeout=120s >&2
  fi ;;
*) sed -n '2,18p' "$0"; exit 2 ;;
esac
