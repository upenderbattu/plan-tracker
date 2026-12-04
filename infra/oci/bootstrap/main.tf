# One-time setup that the main configuration depends on: a compartment to hold
# everything, the bucket that stores Terraform state, and a $1 budget alert.
#
# This configuration keeps its own (tiny) state on your Mac, git-ignored,
# because the state bucket cannot store the state of the thing that creates it.
# Losing that local file is harmless: these resources can be imported again.

terraform {
  required_version = ">= 1.12"
  required_providers {
    oci = {
      source  = "oracle/oci"
      version = "~> 9.15"
    }
  }
}

provider "oci" {
  config_file_profile = "DEFAULT"
  region              = var.region
}

variable "tenancy_ocid" {
  type = string
}

variable "region" {
  type    = string
  default = "us-ashburn-1"
}

variable "alert_email" {
  description = "Where the budget alert is sent. Kept in the git-ignored terraform.tfvars."
  type        = string
}

resource "oci_identity_compartment" "plan_tracker" {
  compartment_id = var.tenancy_ocid
  name           = "plan-tracker"
  description    = "Everything for the plan tracker: network, VM, buckets."
  enable_delete  = true
}

data "oci_objectstorage_namespace" "ns" {
  compartment_id = var.tenancy_ocid
}

resource "oci_objectstorage_bucket" "tfstate" {
  compartment_id = oci_identity_compartment.plan_tracker.id
  namespace      = data.oci_objectstorage_namespace.ns.namespace
  name           = "plan-tracker-tfstate"
  access_type    = "NoPublicAccess"
  # Every state write keeps the previous version, so a bad apply can be undone.
  versioning = "Enabled"
}

# Always Free resources cost $0. This catches anything that is not, the moment
# it costs a cent, instead of at the end of the month.
resource "oci_budget_budget" "guard" {
  compartment_id = var.tenancy_ocid
  display_name   = "free-tier-guard"
  amount         = 1
  reset_period   = "MONTHLY"
  target_type    = "COMPARTMENT"
  targets        = [var.tenancy_ocid]
}

resource "oci_budget_alert_rule" "any_spend" {
  budget_id      = oci_budget_budget.guard.id
  display_name   = "any-actual-spend"
  type           = "ACTUAL"
  threshold      = 1 # percent of $1, so one cent
  threshold_type = "PERCENTAGE"
  recipients     = var.alert_email
  message        = "Oracle Cloud is charging money. Always Free should be $0: check Cost Analysis."
}

resource "oci_budget_alert_rule" "forecast" {
  budget_id      = oci_budget_budget.guard.id
  display_name   = "forecast-spend"
  type           = "FORECAST"
  threshold      = 50
  threshold_type = "PERCENTAGE"
  recipients     = var.alert_email
  message        = "Oracle Cloud forecasts spending this month. Always Free should be $0."
}

# On Pay As You Go, going past the free allowance would be billed rather than
# blocked. This quota makes Oracle refuse it instead: the plan-tracker
# compartment can never use more Arm than the Always Free 4 OCPU / 24 GB.
resource "oci_limits_quota" "free_tier_cap" {
  compartment_id = var.tenancy_ocid
  name           = "plan-tracker-free-tier-cap"
  description    = "Keep plan-tracker within the Always Free Arm allowance."
  statements = [
    "set compute-core quota standard-a1-core-count to 4 in compartment ${oci_identity_compartment.plan_tracker.name}",
    "set compute-memory quota standard-a1-memory-count to 24 in compartment ${oci_identity_compartment.plan_tracker.name}",
  ]
}

output "compartment_id" {
  value = oci_identity_compartment.plan_tracker.id
}

output "backend_hcl" {
  description = "Paste into ../prod/backend.hcl (git-ignored)."
  value       = <<-EOT
    bucket    = "${oci_objectstorage_bucket.tfstate.name}"
    namespace = "${data.oci_objectstorage_namespace.ns.namespace}"
    region    = "${var.region}"
    key       = "prod/terraform.tfstate"
  EOT
}
