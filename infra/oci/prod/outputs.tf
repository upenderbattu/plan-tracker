output "public_ip" {
  value = oci_core_instance.k3s.public_ip
}

output "app_url" {
  value = "https://${cloudflare_dns_record.app.name}"
}

output "kubeconfig_command" {
  value = "${path.module}/scripts/kubeconfig.sh ${var.hostname}"
}
