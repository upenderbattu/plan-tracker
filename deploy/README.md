# Cluster add-ons via GitOps (step 3b)

Argo CD watches this folder in git and makes the cluster match it.

```
bootstrap/  applied once by hand: Argo CD's Helm values, the root Application
apps/       one Argo CD Application per add-on ("app of apps")
platform/   cluster-wide objects that need those add-ons (issuers, Traefik tweak)
```

| App | What | Version |
| --- | --- | --- |
| argocd | Argo CD, managing itself after the first install | chart 10.20.4 (v3.6.4) |
| cert-manager | Let's Encrypt certificates | v1.21.3 |
| sealed-secrets | Secrets that are safe to commit | chart 2.22.0 (v0.41.2) |
| cloudnative-pg | Postgres operator (database in 3c) | chart 0.29.2 (v1.30.2) |
| barman-cloud-plugin | CNPG backups to object storage | chart 0.9.0 (v0.16.0) |
| plan-tracker | Postgres `plan-db` (17.12), backups, and the app from 3d on | - |
| platform | ClusterIssuers, Traefik `externalTrafficPolicy: Local`, a staging test certificate | - |

To upgrade an add-on, change `targetRevision`, push, and watch it sync.

## First-time install

All over Tailscale, with `KUBECONFIG=~/.kube/plan-prod.yaml`.

1. Install Argo CD once with Helm (after this it manages itself through `apps/argocd.yaml`):
   ```
   helm repo add argo https://argoproj.github.io/argo-helm
   helm install argocd argo/argo-cd --version 10.20.4 -n argocd --create-namespace \
     -f deploy/bootstrap/argocd-values.yaml --wait
   ```
2. Give Argo CD read-only access to this private repo with a deploy key. The
   private half goes straight into the cluster and is never committed:
   ```
   ssh-keygen -t ed25519 -N '' -C argocd-plan-prod -f /tmp/argocd-deploy-key
   gh repo deploy-key add /tmp/argocd-deploy-key.pub --repo upenderbattu/plan-tracker --title argocd-plan-prod
   kubectl -n argocd create secret generic repo-plan-tracker \
     --from-literal=type=git \
     --from-literal=url=git@github.com:upenderbattu/plan-tracker.git \
     --from-file=sshPrivateKey=/tmp/argocd-deploy-key
   kubectl -n argocd label secret repo-plan-tracker argocd.argoproj.io/secret-type=repository
   rm /tmp/argocd-deploy-key /tmp/argocd-deploy-key.pub
   ```
3. Hand over to git:
   ```
   kubectl apply -f deploy/bootstrap/root.yaml
   ```
4. Watch it converge:
   ```
   kubectl -n argocd get applications -w
   kubectl -n plan-tracker get certificate plan-tracker-tls   # READY=True: HTTPS works
   ```

## The app (step 3d)

`charts/plan-tracker` is the app's Helm chart; `apps/plan-tracker-app.yaml` deploys it
with `values-prod.yaml` (the image tag) to https://plan.upenderbattu.com. Its two
secrets are sealed by you, from the repo root, with the cluster reachable:

```
deploy/scripts/seal-coach-password.sh   # prompts for the coach password (hidden), seals its bcrypt hash
deploy/scripts/seal-ghcr-pull.sh        # prompts for a GitHub token with read:packages, seals the pull secret
```

Commit the two `deploy/plan-tracker/*.sealedsecret.yaml` files; only this cluster can
decrypt them. Rerun a script to rotate. Check a rollout:

```
kubectl -n plan-tracker get pods,certificate,ingress
curl -sI https://plan.upenderbattu.com/login
```

## Releases (step 3e)

Every push to `main` that touches `api/` or `site/` runs API CI: tests, a multi-arch
image push, Trivy scans of the pushed image by digest (amd64 and arm64), then a
`release:` commit by CI that pins `tag` and `digest` in
`charts/plan-tracker/values-prod.yaml`. Argo CD picks it up within ~3 minutes.

```
ops/release-check.sh                  # read-only: CI, pinned = running digest, Argo, smoke test
git revert <release commit> && git push   # roll back to the previous image
```

## Argo CD UI

Not exposed to the internet. Port-forward over Tailscale:

```
kubectl -n argocd port-forward svc/argocd-server 8080:80
kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d; echo
```

Then open http://localhost:8080 and log in as `admin`. Change the password and
delete `argocd-initial-admin-secret` afterwards.

## Tested

Before the first real install, the three operator apps were installed on a
throwaway kind cluster (all Synced/Healthy within a minute) and both
ClusterIssuers registered with Let's Encrypt. CI (`.github/workflows/manifests.yml`)
schema-checks every manifest on each push.
