# Postgres backups (step 3c): a private bucket, and a user that can touch only
# that bucket. CloudNativePG's Barman Cloud Plugin writes to it through Oracle's
# S3-compatible API, using that user's "customer secret key".

locals {
  pg_backup_bucket = "plan-tracker-pg-backups"
}

# The bucket itself is managed by Crossplane since 2026-12-09
# (deploy/plan-tracker/backup-bucket.yaml). Terraform created it, then let go
# of it without deleting it. Everything around it stays here: the lifecycle
# safety net (it needs object permissions Crossplane must not have), the
# backup user and its key, and Crossplane's own user (crossplane.tf).
removed {
  from = oci_objectstorage_bucket.pg_backups
  lifecycle {
    destroy = false
  }
}

# Barman deletes backups past the 14-day retention itself; this is a safety net
# in case that ever stops, so the bucket can't grow past the free 20 GB unnoticed.
resource "oci_objectstorage_object_lifecycle_policy" "pg_backups" {
  depends_on = [oci_identity_policy.objectstorage_lifecycle]
  namespace  = data.oci_objectstorage_namespace.ns.namespace
  bucket     = local.pg_backup_bucket
  rules {
    name        = "delete-after-60-days"
    action      = "DELETE"
    is_enabled  = true
    time_amount = 60
    time_unit   = "DAYS"
  }
}

data "oci_objectstorage_namespace" "ns" {
  compartment_id = var.tenancy_ocid
}

resource "oci_identity_group" "pg_backup" {
  compartment_id = var.tenancy_ocid
  name           = "plan-tracker-pg-backup"
  description    = "Writes Postgres backups to the plan-tracker-pg-backups bucket, nothing else."
}

resource "oci_identity_user" "pg_backup" {
  compartment_id = var.tenancy_ocid
  name           = "plan-tracker-pg-backup"
  description    = "Machine user for CloudNativePG backups. No console password, no API signing key."
  email          = var.backup_user_email # identity domains require one
}

resource "oci_identity_user_group_membership" "pg_backup" {
  group_id = oci_identity_group.pg_backup.id
  user_id  = oci_identity_user.pg_backup.id
}

# Least privilege: list/read the one bucket, and manage objects only inside it.
resource "oci_identity_policy" "pg_backup" {
  compartment_id = local.compartment_id
  name           = "plan-tracker-pg-backup"
  description    = "Backup user: only the Postgres backup bucket."
  statements = [
    "Allow group ${oci_identity_group.pg_backup.name} to read buckets in compartment plan-tracker where target.bucket.name = '${local.pg_backup_bucket}'",
    "Allow group ${oci_identity_group.pg_backup.name} to manage objects in compartment plan-tracker where target.bucket.name = '${local.pg_backup_bucket}'",
  ]
}

# Object Storage itself runs the lifecycle rule above, so it needs permission
# to delete objects in this compartment.
resource "oci_identity_policy" "objectstorage_lifecycle" {
  compartment_id = local.compartment_id
  name           = "objectstorage-lifecycle"
  description    = "Lets Object Storage apply lifecycle rules in plan-tracker."
  statements = [
    "Allow service objectstorage-${var.region} to manage object-family in compartment plan-tracker",
  ]
}

# The S3-style access key. Its secret is in Terraform state (encrypted, in the
# private state bucket) and is sealed straight into a SealedSecret, never printed.
# Rotate: terraform apply -replace=oci_identity_customer_secret_key.pg_backup, then reseal.
resource "oci_identity_customer_secret_key" "pg_backup" {
  user_id      = oci_identity_user.pg_backup.id
  display_name = "cnpg-barman"
}

output "pg_backup_s3" {
  description = "Settings for the CloudNativePG ObjectStore (not secret)."
  value = {
    bucket   = local.pg_backup_bucket
    endpoint = "https://${data.oci_objectstorage_namespace.ns.namespace}.compat.objectstorage.${var.region}.oraclecloud.com"
  }
}

output "pg_backup_access_key_id" {
  value     = oci_identity_customer_secret_key.pg_backup.id
  sensitive = true
}

output "pg_backup_secret_key" {
  value     = oci_identity_customer_secret_key.pg_backup.key
  sensitive = true
}
