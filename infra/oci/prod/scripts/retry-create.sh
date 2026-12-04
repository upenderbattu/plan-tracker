#!/bin/sh
# Free Arm capacity comes and goes. This retries creating the server in each
# availability domain in turn, every 5 minutes, until one succeeds or the
# Tailscale auth key would have expired (about 20 hours).
# It only ever creates the VM and its DNS record; run it yourself and stop it with Ctrl-C.
set -u
cd "$(dirname "$0")/.."
end=$(( $(date +%s) + 20 * 3600 ))
try=0
while [ "$(date +%s)" -lt "$end" ]; do
  for ad in 0 1 2; do
    try=$((try + 1))
    printf '%s  try %d, AD-%d: ' "$(date '+%H:%M')" "$try" $((ad + 1))
    if out=$(scripts/tf.sh apply -input=false -no-color -auto-approve \
        -target=oci_core_instance.k3s -target=cloudflare_dns_record.app \
        -var availability_domain_index=$ad 2>&1); then
      echo "created."
      scripts/tf.sh apply -input=false -no-color -auto-approve -var availability_domain_index=$ad >/dev/null 2>&1
      echo "Set availability_domain_index = $ad in terraform.tfvars so later plans keep this AD."
      exit 0
    fi
    echo "$out" | grep -q 'Out of host capacity' && echo "out of capacity" || { echo "failed:"; echo "$out" | grep -E 'Error' | head -3; exit 1; }
  done
  sleep 300
done
echo "Gave up; generate a new Tailscale auth key before trying again."
exit 1
