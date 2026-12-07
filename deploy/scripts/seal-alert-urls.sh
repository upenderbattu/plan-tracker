#!/bin/sh
# Seals where alerts go into deploy/monitoring/secrets/alert-urls.sealedsecret.yaml:
#  - ntfy: a new random topic on ntfy.sh (or NTFY_TOPIC=... to keep an existing one)
#  - healthchecks: your Healthchecks.io check's ping URL (the dead man's switch)
# Anyone who knows the topic can read your alerts, so keep it to yourself.
# Needs: kubeseal, curl, KUBECONFIG pointing at the cluster.
set -eu
root="$(cd "$(dirname "$0")/../.." && pwd)"
out="$root/deploy/monitoring/secrets/alert-urls.sealedsecret.yaml"
topic="${NTFY_TOPIC:-plan-alerts-$(openssl rand -hex 12)}"
# Anyone who guesses the topic can read the alerts: insist on a long random one.
if [ "${#topic}" -lt 30 ] || [ "$topic" = plan-alerts-1a2b3c ]; then
  echo "Topic '$topic' is too short to be private. Run without NTFY_TOPIC to get a random one." >&2
  exit 1
fi

echo "1. Your ntfy topic:  $topic"
echo "   In the ntfy phone app: + (Subscribe to topic) -> enter it exactly, server ntfy.sh."
printf '   Press Enter once subscribed, to send a test notification... ' ; read -r _
curl -fsS -o /dev/null -H "Title: plan-tracker alerts work" -d "Test from seal-alert-urls.sh. Real alerts look like this." "https://ntfy.sh/$topic"
printf '   Did it arrive on your phone? [y/N] '; read -r ok
[ "$ok" = y ] || [ "$ok" = Y ] || { echo "   Not sealed. Check the topic in the app and rerun with NTFY_TOPIC=$topic"; exit 1; }

echo
echo "2. Healthchecks.io: create a check named plan-prod-watchdog with Period 2 minutes"
echo "   and Grace 3 minutes; under Integrations add ntfy with server https://ntfy.sh"
echo "   and the same topic, priority High or Max. Then copy the check's ping URL."
printf '   Ping URL (https://hc-ping.com/...): '; read -r hc
case "$hc" in https://hc-ping.com/*) ;; *) echo "   That doesn't look like a ping URL; nothing changed."; exit 1;; esac

kubectl create secret generic alert-urls -n monitoring --dry-run=client -o yaml \
  --from-literal=ntfy="https://ntfy.sh/$topic?template=alertmanager" \
  --from-literal=healthchecks="$hc" |
  { echo "# Where Alertmanager sends alerts (ntfy topic, Healthchecks ping URL). Made by deploy/scripts/seal-alert-urls.sh."
    kubeseal --controller-namespace kube-system --controller-name sealed-secrets-controller --format yaml; } > "$out"
echo
echo "Sealed into ${out#$root/}. Commit and push it; Alertmanager picks it up within a few minutes."
echo "Keep the topic somewhere private (a password manager) in case you reinstall the app."
