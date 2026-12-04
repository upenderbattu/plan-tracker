terraform {
  required_version = ">= 1.12"

  # State lives in the versioned OCI bucket made by ../bootstrap, with locking,
  # so two applies can never run at once. Settings: backend.hcl (git-ignored).
  backend "oci" {}

  required_providers {
    oci = {
      source  = "oracle/oci"
      version = "~> 9.15"
    }
    cloudflare = {
      source  = "cloudflare/cloudflare"
      version = "~> 5.29"
    }
  }
}

provider "oci" {
  config_file_profile = "DEFAULT"
  region              = var.region
}

# Reads CLOUDFLARE_API_TOKEN from the environment: a token limited to
# "Zone DNS: Edit" on this one zone.
provider "cloudflare" {}
