data "cloudflare_zone" "main" {
  filter = {
    name = var.zone_name
  }
}

# DNS only (grey cloud), so Let's Encrypt and the cluster see real client
# traffic. Putting Cloudflare's proxy in front is a later, separate decision.
resource "cloudflare_dns_record" "app" {
  zone_id = data.cloudflare_zone.main.zone_id
  name    = "${var.app_subdomain}.${var.zone_name}"
  type    = "A"
  content = oci_core_instance.k3s.public_ip
  ttl     = 300
  proxied = false
  comment = "plan-tracker on k3s (Oracle); managed by Terraform in infra/oci/prod"
}
