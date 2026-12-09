#!/bin/sh
# Makes the API key Crossplane uses to sign in to Oracle Cloud and seals it into
# deploy/crossplane/oci-creds.sealedsecret.yaml (namespace crossplane-system).
# The private key lives only in this script's memory and in the sealed secret:
# it is never written to disk, printed, or put in Terraform state. Only the
# public key is written, to infra/oci/prod/crossplane-oci.pub.pem, for Terraform.
#
# Order: 1) scripts/tf.sh apply (creates the user), 2) this script,
#        3) scripts/tf.sh apply again (uploads the public key), 4) commit both files.
# Rotate: run it again, apply, commit; then delete the old key in the console.
# Needs: openssl, jq, terraform (via infra/oci/prod/scripts/tf.sh), kubeseal,
#        KUBECONFIG pointing at plan-prod.
set -eu
root="$(cd "$(dirname "$0")/../.." && pwd)"
tf="$root/infra/oci/prod"
out="$root/deploy/crossplane/oci-creds.sealedsecret.yaml"
pub="$tf/crossplane-oci.pub.pem"

vals=$("$tf/scripts/tf.sh" output -json crossplane_oci)
user=$(printf '%s' "$vals" | jq -r .user_ocid)
case "$user" in ocid1.user.*) ;; *) echo "No Crossplane user yet: run infra/oci/prod/scripts/tf.sh apply first." >&2; exit 1;; esac

priv=$(openssl genrsa -traditional 2048 2>/dev/null) # PKCS#1, the format Oracle documents
printf '%s\n' "$priv" | openssl pkey -pubout > "$pub"
fp=$(printf '%s\n' "$priv" | openssl pkey -pubout -outform DER | openssl md5 -c | sed 's/^.*= //')

# The key goes to jq through the environment, not argv, so it never shows in ps.
creds=$(printf '%s' "$vals" | PK="$priv
" jq -c --arg fp "$fp" '{tenancy_ocid, user_ocid, region, fingerprint: $fp, private_key: env.PK, auth: "ApiKey"}')

mkdir -p "$(dirname "$out")"
printf '%s' "$creds" |
  kubectl create secret generic oci-creds -n crossplane-system --dry-run=client -o yaml --from-file=credentials=/dev/stdin |
  kubeseal --controller-namespace kube-system --controller-name sealed-secrets-controller --format yaml > "$out"
priv=; creds=

echo "Sealed ${out#$root/} and wrote ${pub#$root/} (key fingerprint $fp)." >&2
echo "Next: infra/oci/prod/scripts/tf.sh apply, then commit both files." >&2
