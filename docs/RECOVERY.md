# Rebuilding everything on a new server

For when plan-prod is gone for good. The code, manifests and encrypted secrets are
in Git; the data is in the backup bucket (14 days, to any moment). What Git can't
give back is below.

**How much of this is proven:** the database restore (restore drill, 85 s on
2026-12-04) and the sealing-key restore (2026-12-22, on a throwaway cluster). The
whole sequence, with a real replacement server, has **not** been run yet; the
"about an hour" in ROADMAP.md is an estimate until it has.

## Keep outside the server and outside this Mac

In the password manager:

- [ ] Sealed Secrets keys: `ops/sealing-keys.sh backup`, then the `.enc` file and its passphrase
- [ ] `infra/oci/prod/terraform.tfvars` and `infra/oci/prod/backend.hcl` (git-ignored, only on the Mac)
- [ ] `infra/oci/bootstrap/terraform.tfvars` and `terraform.tfstate` (local state of the state bucket)
- [ ] Logins: Oracle Cloud, Cloudflare, Tailscale, GitHub

If the sealing keys are lost, the way back is to run every `deploy/scripts/seal-*.sh`
again with new credentials, plus `grafana-admin` and `pg-backup-s3`.

## Steps

Run from the repo root on the Mac, on `main`. Stop at any step that doesn't show
what it says.

1. **Make sure the old server is really off.** Two databases must never write to the
   same backup folder. Remove the old `plan-prod` in the Tailscale admin console too,
   or the new one is named `plan-prod-1`.

2. **New server.** A fresh Tailscale key first (one-off, pre-approved, 1-day expiry):
   ```
   infra/oci/prod/scripts/set-secret.sh tailscale-auth-key
   infra/oci/prod/scripts/tf.sh plan -replace=oci_core_instance.k3s -out=tfplan
   ```
   The plan must replace only the VM and update the app's DNS record. Check that
   `metadata` changes too: compute.tf ignores later changes to `user_data`, and the
   old Tailscale key in it is used up. If it doesn't change, take `metadata["user_data"]`
   out of `ignore_changes` for this one run. Then:
   ```
   infra/oci/prod/scripts/tf.sh apply tfplan
   ```
   "Out of host capacity": see `infra/oci/prod/scripts/retry-create.sh`.

3. **Access.** After about 5 minutes the VM shows up in Tailscale; disable its key expiry.
   ```
   infra/oci/prod/scripts/kubeconfig.sh plan-prod
   export KUBECONFIG=~/.kube/plan-prod.yaml
   kubectl get nodes
   ```

4. **Sealing keys, before Argo CD** (the controller then starts with them):
   ```
   ops/sealing-keys.sh restore ~/plan-tracker-recovery/<newest file>.enc
   ```

5. **Tell Git about the new server**, in one commit, pushed before step 6:
   - `deploy/platform/traefik.yaml` `externalIPs` and `infra/oci/prod/variables.tf`
     `admin_tailscale_ip`: the new address (`tailscale ip -4 plan-prod`), then run
     `tf.sh apply` once more for the admin DNS names.
   - `deploy/plan-tracker/database.yaml`: **restore instead of starting empty.** As it
     stands it creates a new, empty database. Replace `bootstrap` and `plugins` with:
     ```yaml
     bootstrap:
       recovery:
         source: before
         database: plantracker
         owner: plantracker
     externalClusters:
       - name: before
         plugin:
           name: barman-cloud.cloudnative-pg.io
           parameters:
             barmanObjectName: oci-backups
             serverName: plan-db          # the folder to restore from
     plugins:
       - name: barman-cloud.cloudnative-pg.io
         isWALArchiver: true
         parameters:
           barmanObjectName: oci-backups
           serverName: plan-db-2          # a new folder; the old one is not empty
     ```
     Leave it like this afterwards: `bootstrap` is only read when the cluster is
     created. Next time, restore from `plan-db-2` and write to `plan-db-3`. Set the
     same folder as `serverName` in `ops/drills/restore-drill.sh`.

6. **Argo CD**: steps 1 to 4 of "First-time install" in [deploy/README.md](../deploy/README.md).
   It installs everything else. Delete the old deploy key on GitHub.

7. **Check.**
   ```
   kubectl -n plan-tracker get cluster plan-db     # "Cluster in healthy state"
   kubectl get sealedsecrets -A                    # all SYNCED=True
   ops/release-check.sh
   ops/query.sh alerts
   ```
   Log in and look at yesterday's meals: that proves the data is back, not only the
   app. The backup can miss the last few minutes before the server died. The phone
   still has them: **before opening the app online**, export a backup on it (Settings →
   Export backup, works offline), and import that file afterwards. An import replaces
   the server's days instead of merging with the older ones.

8. Take a new base backup, and write down how long each step took:
   ```
   kubectl -n plan-tracker create -f - <<'YAML'
   apiVersion: postgresql.cnpg.io/v1
   kind: Backup
   metadata: {generateName: after-rebuild-}
   spec: {cluster: {name: plan-db}, method: plugin, pluginConfiguration: {name: barman-cloud.cloudnative-pg.io}}
   YAML
   ```
