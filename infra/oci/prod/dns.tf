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

# Portfolio: upenderbattu.com and www on GitHub Pages (repo
# upenderbattu/upenderbattu.github.io), off the cluster so drills never take it
# down. Addresses from GitHub's docs on custom apex domains. DNS only, so GitHub
# can issue the HTTPS certificate.
locals {
  github_pages_a    = ["185.199.108.153", "185.199.109.153", "185.199.110.153", "185.199.111.153"]
  github_pages_aaaa = ["2606:50c0:8000::153", "2606:50c0:8001::153", "2606:50c0:8002::153", "2606:50c0:8003::153"]
}

resource "cloudflare_dns_record" "portfolio_a" {
  for_each = toset(local.github_pages_a)
  zone_id  = data.cloudflare_zone.main.zone_id
  name     = var.zone_name
  type     = "A"
  content  = each.value
  ttl      = 300
  proxied  = false
  comment  = "portfolio on GitHub Pages; managed by Terraform in infra/oci/prod"
}

resource "cloudflare_dns_record" "portfolio_aaaa" {
  for_each = toset(local.github_pages_aaaa)
  zone_id  = data.cloudflare_zone.main.zone_id
  name     = var.zone_name
  type     = "AAAA"
  content  = each.value
  ttl      = 300
  proxied  = false
  comment  = "portfolio on GitHub Pages; managed by Terraform in infra/oci/prod"
}

resource "cloudflare_dns_record" "portfolio_www" {
  zone_id = data.cloudflare_zone.main.zone_id
  name    = "www.${var.zone_name}"
  type    = "CNAME"
  content = "upenderbattu.github.io"
  ttl     = 300
  proxied = false
  comment = "portfolio on GitHub Pages; managed by Terraform in infra/oci/prod"
}

# Admin UIs (Argo CD, Grafana): the names point at plan-prod's Tailscale
# address, so they only work from devices on your tailnet. Traefik also refuses
# any source outside Tailscale (deploy/platform/admin-ui.yaml). A rebuilt VM
# gets a new Tailscale address: update var.admin_tailscale_ip.
resource "cloudflare_dns_record" "admin" {
  for_each = toset(["argocd", "grafana"])
  zone_id  = data.cloudflare_zone.main.zone_id
  name     = "${each.key}.${var.zone_name}"
  type     = "A"
  content  = var.admin_tailscale_ip
  ttl      = 300
  proxied  = false
  comment  = "Tailscale-only admin UI on plan-prod; managed by Terraform in infra/oci/prod"
}
