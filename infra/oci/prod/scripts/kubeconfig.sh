#!/bin/sh
# Copies the cluster's kubeconfig over Tailscale SSH to ~/.kube/<host>.yaml,
# pointing at the tailnet name instead of 127.0.0.1.
# Usage: scripts/kubeconfig.sh plan-prod
set -eu
host="${1:-plan-prod}"
out="$HOME/.kube/$host.yaml"
mkdir -p "$HOME/.kube"
umask 077
ssh "ubuntu@$host" sudo cat /etc/rancher/k3s/k3s.yaml |
  sed "s#https://127.0.0.1:6443#https://$host:6443#; s#: default\$#: $host#" > "$out"
echo "Wrote $out. Use it with: export KUBECONFIG=$out"
