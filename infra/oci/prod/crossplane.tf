# Crossplane (deploy/apps/crossplane*.yaml) manages the Postgres backup bucket's
# settings from Git. It signs in as this machine user with an API key.
#
# Why not Instance Principal: on k3s every pod on the VM could use the VM's
# identity, and BUCKET_UPDATE is enough to make the bucket public. An API key
# sealed into crossplane-system is readable only by the provider pod.
#
# The private key never touches Terraform state or disk:
# deploy/scripts/seal-crossplane-oci.sh makes it in memory, seals it into the
# cluster and writes only the public key next to this file.

resource "oci_identity_group" "crossplane" {
  compartment_id = var.tenancy_ocid
  name           = "plan-tracker-crossplane"
  description    = "Crossplane on plan-prod: settings of the backup bucket only."
}

resource "oci_identity_user" "crossplane" {
  compartment_id = var.tenancy_ocid
  name           = "plan-tracker-crossplane"
  description    = "Machine user for Crossplane. No console password; one API key, sealed in the cluster."
  email          = coalesce(var.crossplane_user_email, replace(var.backup_user_email, "@", "+crossplane@"))
}

resource "oci_identity_user_group_membership" "crossplane" {
  group_id = oci_identity_group.crossplane.id
  user_id  = oci_identity_user.crossplane.id
}

# Least privilege: "use buckets" is BUCKET_INSPECT, BUCKET_READ and BUCKET_UPDATE.
# No BUCKET_CREATE or BUCKET_DELETE, and no object permissions, so Crossplane
# can neither delete the bucket nor read or delete a single backup.
resource "oci_identity_policy" "crossplane" {
  compartment_id = local.compartment_id
  name           = "plan-tracker-crossplane"
  description    = "Crossplane: read and update the Postgres backup bucket's settings, nothing else."
  statements = [
    "Allow group ${oci_identity_group.crossplane.name} to use buckets in compartment plan-tracker where target.bucket.name = '${local.pg_backup_bucket}'",
  ]
}

# Added once seal-crossplane-oci.sh has written the public key.
locals {
  crossplane_pub = "${path.module}/crossplane-oci.pub.pem"
}

resource "oci_identity_api_key" "crossplane" {
  count     = fileexists(local.crossplane_pub) ? 1 : 0
  user_id   = oci_identity_user.crossplane.id
  key_value = fileexists(local.crossplane_pub) ? file(local.crossplane_pub) : ""
}

output "crossplane_oci" {
  description = "Non-secret values the seal script puts into Crossplane's credentials."
  value = {
    tenancy_ocid     = var.tenancy_ocid
    user_ocid        = oci_identity_user.crossplane.id
    region           = var.region
    compartment_ocid = local.compartment_id
  }
}
