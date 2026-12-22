# Infrastructure on Oracle Cloud (step 3a)

One Ampere A1 VM (4 OCPU, 24 GB, Ubuntu 24.04) running k3s, reachable for admin
only over Tailscale. Everything is Always Free; a $1 budget alert catches mistakes.

```
bootstrap/   compartment, state bucket (versioned), budget alert. Local state.
prod/        network, VM + cloud-init (Tailscale, k3s), Cloudflare DNS. State in the bucket.
```

## What is open to the internet

| Port | Why |
| --- | --- |
| TCP 80, 443 | The app, via Traefik |
| UDP 41641 | Tailscale direct connections (optional; relays work without it) |
| ICMP 3/4 | Path MTU discovery |

SSH (22) and the Kubernetes API (6443) are closed on the public IP; both are
reached over the tailnet (`ssh ubuntu@plan-prod`, `https://plan-prod:6443`).
The OCI security list is the firewall; Oracle's default host iptables rules
are removed because they break pod networking.

## First-time setup

Prerequisites on the Mac: `terraform`, `oci` (with `~/.oci/config` from
`oci setup config`), the Tailscale app, signed in.

1. Bootstrap (once):
   ```
   cd infra/oci/bootstrap
   cp terraform.tfvars.example terraform.tfvars   # fill in
   terraform init && terraform apply
   terraform output -raw backend_hcl > ../prod/backend.hcl
   ```
2. Credentials for prod, kept in the macOS Keychain (never in files or chat):
   ```
   cd ../prod
   scripts/set-secret.sh cloudflare-dns-token   # Cloudflare: My Profile -> API Tokens -> "Edit zone DNS", zone upenderbattu.com only
   scripts/set-secret.sh tailscale-auth-key     # Tailscale: Settings -> Keys -> one-off, pre-approved, 1-day expiry
   ```
3. Prod (`scripts/tf.sh` is terraform with those two secrets passed in):
   ```
   cp terraform.tfvars.example terraform.tfvars   # fill in tenancy_ocid
   terraform init -backend-config=backend.hcl
   scripts/tf.sh plan -out=tfplan && scripts/tf.sh apply tfplan
   ```
   A brand-new compartment can answer "BucketNotFound" for a few minutes while
   Oracle's permissions propagate; retry `init`.
4. After about 5 minutes the VM shows up in Tailscale as `plan-prod`. In the
   Tailscale admin console, **disable key expiry** for it (otherwise access
   stops after 180 days). Then:
   ```
   scripts/kubeconfig.sh plan-prod
   export KUBECONFIG=~/.kube/plan-prod.yaml
   kubectl get nodes
   ```

## Day 2

- **Out of host capacity** on create: set `availability_domain_index` to 1 or 2, or retry later.
- **Rebuild the server on purpose:** `terraform apply -replace=oci_core_instance.k3s`
  is only one step of it; follow [docs/RECOVERY.md](../../docs/RECOVERY.md), or the sealing keys and data are lost.
- New Ubuntu images and edits to cloud-init do not replace the VM (see `lifecycle` in compute.tf);
  the OS patches itself with unattended-upgrades and reboots at 09:00 UTC when needed.
- The Tailscale auth key ends up in the VM's metadata and in Terraform state, which is why it is
  single-use and short-lived: after first boot it is worthless.
