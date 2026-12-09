variable "tenancy_ocid" {
  type = string
}

variable "region" {
  type    = string
  default = "us-ashburn-1"
}

variable "zone_name" {
  description = "Cloudflare zone (the domain)."
  type        = string
  default     = "upenderbattu.com"
}

variable "app_subdomain" {
  type    = string
  default = "plan"
}

variable "hostname" {
  description = "VM and Tailscale machine name; kubectl reaches the cluster at https://<hostname>:6443 over the tailnet."
  type        = string
  default     = "plan-prod"
}

variable "availability_domain_index" {
  description = "Which availability domain (0, 1 or 2) to try. Change it when Oracle reports 'Out of host capacity'."
  type        = number
  default     = 0
}

variable "ocpus" {
  type    = number
  default = 4
}

variable "memory_gbs" {
  type    = number
  default = 24
}

variable "boot_volume_gbs" {
  description = "Always Free covers 200 GB of block storage in total; leave room for the database volume."
  type        = number
  default     = 100
}

variable "ssh_public_key" {
  description = "Break-glass only, for the OCI serial console. Port 22 is never open to the internet; normal access is Tailscale SSH."
  type        = string
  default     = ""
}

variable "tailscale_auth_key" {
  description = "One-off, pre-approved Tailscale auth key, used once on first boot. Expire it within a day."
  type        = string
  sensitive   = true
}

variable "k3s_channel" {
  type    = string
  default = "stable"
}

variable "backup_user_email" {
  description = "Email for the backup machine user (Oracle identity domains require one). Set in terraform.tfvars."
  type        = string
}

variable "crossplane_user_email" {
  description = "Email for the Crossplane machine user. Default: backup_user_email with +crossplane before the @."
  type        = string
  default     = null
}

variable "admin_tailscale_ip" {
  description = "plan-prod's Tailscale IPv4 (tailscale ip -4 plan-prod); the admin UI names point here."
  type        = string
  default     = "100.67.89.111"
}
