#!/bin/sh
# Release from this Mac when GitHub Actions can't run (e.g. free minutes used
# up). Same steps and the same gates as .github/workflows/api.yml:
#   1. gofmt, vet, tests with the race detector against a throwaway Postgres
#   2. build linux/amd64 + linux/arm64, push sha-<commit> and main to GHCR
#   3. Trivy scan of the pushed image BY DIGEST, both platforms (HIGH/CRITICAL
#      with a fix available = stop, nothing released)
#   4. pin tag + digest in values-prod.yaml, commit, push; Argo CD rolls it out
# Roll back exactly as for a CI release: git revert the release commit.
#
# Needs: docker (buildx), go, trivy, a clean main that is pushed, and a GHCR
# login with write:packages (you run these two once):
#   gh auth refresh -h github.com -s write:packages
#   gh auth token | docker login ghcr.io -u upenderbattu --password-stdin
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
IMAGE=ghcr.io/upenderbattu/plan-tracker-api
BUILDER=plan-release
PGNAME=plan-release-pg

say() { printf '\n== %s\n' "$*" >&2; }
die() { printf 'release-local: %s\n' "$*" >&2; exit 1; }

# --- preflight: release exactly what is on origin/main ---
[ "$(git rev-parse --abbrev-ref HEAD)" = main ] || die "not on main"
[ -z "$(git status --porcelain --untracked-files=no)" ] || die "uncommitted changes; commit and push first"
git fetch -q origin main
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] || die "HEAD is not origin/main; pull or push first"
SHA=$(git rev-parse HEAD)
for t in docker go trivy; do command -v $t >/dev/null || die "$t not installed"; done
# Only when CI can't: if API CI already ran (or is running) for this commit, it
# releases it too, and a second build of the same commit gets a different
# digest under the same tag (seen 2026-12-07: two rollouts per commit).
ci=$(gh run list --workflow api.yml --commit "$SHA" --json status,conclusion -q '[.[] | select(.conclusion != "startup_failure" and .conclusion != "cancelled")] | length' 2>/dev/null || echo "?")
[ "$ci" = 0 ] || [ "${FORCE_LOCAL:-}" = 1 ] || die "API CI has a run for $SHA ($ci): let CI release it (FORCE_LOCAL=1 to override)"

# --- 1. tests ---
say "1/4 tests (gofmt, vet, race, real Postgres)"
docker rm -f $PGNAME >/dev/null 2>&1 || true
docker run -d --rm --name $PGNAME -e POSTGRES_PASSWORD=test -e POSTGRES_DB=test \
  -p 127.0.0.1:55439:5432 postgres:17-alpine >/dev/null
trap 'docker rm -f $PGNAME >/dev/null 2>&1 || true' EXIT
i=0; until docker exec $PGNAME pg_isready -U postgres -d test >/dev/null 2>&1; do
  i=$((i+1)); [ $i -lt 60 ] || die "test Postgres did not start"; sleep 1; done
sleep 2
(
  cd api
  [ -z "$(gofmt -l .)" ] || { gofmt -l .; die "gofmt"; }
  go vet ./...
  TEST_DATABASE_URL='postgres://postgres:test@127.0.0.1:55439/test?sslmode=disable' go test -race -count=1 ./...
)
docker rm -f $PGNAME >/dev/null 2>&1 || true

# --- 2. build and push ---
say "2/4 build and push $IMAGE:sha-$SHA (amd64 + arm64)"
docker buildx inspect $BUILDER >/dev/null 2>&1 || docker buildx create --name $BUILDER --driver docker-container >/dev/null
meta=$(mktemp)
docker buildx build --builder $BUILDER --platform linux/amd64,linux/arm64 \
  -f api/Dockerfile -t "$IMAGE:sha-$SHA" -t "$IMAGE:main" \
  --metadata-file "$meta" --push . || die "build/push failed (logged in to ghcr.io with write:packages?)"
DIGEST=$(python3 -c "import json,sys; print(json.load(open(sys.argv[1]))['containerimage.digest'])" "$meta")
rm -f "$meta"
case "$DIGEST" in sha256:*) ;; *) die "no digest from the build";; esac
echo "pushed $IMAGE@$DIGEST" >&2

# --- 3. scan what was pushed ---
for p in linux/amd64 linux/arm64; do
  say "3/4 Trivy scan $p by digest"
  trivy image --quiet --platform "$p" --severity HIGH,CRITICAL --ignore-unfixed --exit-code 1 \
    "$IMAGE@$DIGEST" || die "scan failed for $p: nothing released (the image is pushed but not pinned)"
done

# --- 4. release commit ---
say "4/4 pin the image in values-prod.yaml"
f=deploy/charts/plan-tracker/values-prod.yaml
cat > "$f" <<EOF
# Production values, read by deploy/apps/plan-tracker-app.yaml.
# Written by CI (api.yml, release job) after the image passed both scans.
# Roll back: git revert the release commit.
image:
  tag: sha-$SHA
  digest: $DIGEST
EOF
git add "$f"
git diff --cached --quiet && { echo "already released" >&2; exit 0; }
short=$(printf '%s' "$SHA" | cut -c1-7)
git commit -q -m "release: plan-tracker-api sha-$short" \
  -m "Image $DIGEST, scanned for linux/amd64 and linux/arm64. Released from a Mac with ops/release-local.sh (GitHub Actions unavailable)."
git push -q origin HEAD:main
echo "Released sha-$short. Argo CD rolls it out within ~3 minutes; check with ops/release-check.sh." >&2
