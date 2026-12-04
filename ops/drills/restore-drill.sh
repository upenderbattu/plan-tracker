#!/bin/sh
# Restore drill: prove the Postgres backups can actually be restored.
#
#  1. Write a uniquely named marker row into the live database, AFTER the last
#     base backup, so it can only come back through archived WAL (point-in-time).
#  2. Force a WAL switch and wait until that WAL file is in the bucket.
#  3. Restore the bucket into a brand-new, separate cluster (plan-db-drill).
#  4. Check the marker is there; report how long the restore took.
#  5. Delete the drill cluster and the marker.
#
# Safe to run any time: the live cluster is only read from, apart from the one
# marker row (removed at the end). The drill cluster does not archive WAL, so it
# never writes to the bucket. Needs KUBECONFIG pointing at the cluster.
set -eu
NS=plan-tracker
SRC=plan-db
DRILL=plan-db-drill
MARK="drill-$(date -u +%Y%m%dT%H%M%SZ)-$$"
psql_src() { kubectl -n "$NS" exec "$SRC-1" -c postgres -- psql -X -v ON_ERROR_STOP=1 -d plantracker -tAc "$1"; }
cleanup() {
  kubectl -n "$NS" delete cluster "$DRILL" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  psql_src "DELETE FROM restore_drill WHERE note = '$MARK'" >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "1. Writing marker $MARK to $SRC"
psql_src "CREATE TABLE IF NOT EXISTS restore_drill (note text PRIMARY KEY, at timestamptz NOT NULL DEFAULT now())" >/dev/null
psql_src "INSERT INTO restore_drill (note) VALUES ('$MARK')" >/dev/null

echo "2. Switching WAL and waiting for it to be archived"
wal=$(psql_src "SELECT pg_walfile_name(pg_switch_wal())")
for i in $(seq 1 60); do
  last=$(psql_src "SELECT coalesce(last_archived_wal, '') FROM pg_stat_archiver")
  [ "$last" \> "$wal" ] || [ "$last" = "$wal" ] && break
  [ "$i" = 60 ] && { echo "   WAL $wal not archived after 5 minutes (last: $last)"; exit 1; }
  sleep 5
done
echo "   archived through $last"

echo "3. Restoring into a new cluster $DRILL"
start=$(date +%s)
kubectl -n "$NS" apply -f - <<EOF >/dev/null
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: $DRILL
  labels: {purpose: restore-drill}
spec:
  instances: 1
  imageName: $(kubectl -n "$NS" get cluster "$SRC" -o jsonpath='{.spec.imageName}')
  storage:
    size: 5Gi
  bootstrap:
    recovery:
      source: origin
  externalClusters:
    - name: origin
      plugin:
        name: barman-cloud.cloudnative-pg.io
        parameters:
          barmanObjectName: oci-backups
          serverName: $SRC
EOF
for i in $(seq 1 120); do
  phase=$(kubectl -n "$NS" get cluster "$DRILL" -o jsonpath='{.status.phase}' 2>/dev/null || true)
  [ "$phase" = "Cluster in healthy state" ] && break
  [ "$i" = 120 ] && { echo "   not healthy after 20 minutes (phase: $phase)"; kubectl -n "$NS" get pods -l cnpg.io/cluster="$DRILL"; exit 1; }
  sleep 10
done
took=$(( $(date +%s) - start ))
echo "   healthy after ${took}s"

echo "4. Checking the restored data"
found=$(kubectl -n "$NS" exec "$DRILL-1" -c postgres -- psql -X -d plantracker -tAc "SELECT count(*) FROM restore_drill WHERE note = '$MARK'")
tables=$(kubectl -n "$NS" exec "$DRILL-1" -c postgres -- psql -X -d plantracker -tAc "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'")
if [ "$found" = 1 ]; then
  echo "PASS: marker restored from archived WAL; $tables tables in public; restore took ${took}s"
else
  echo "FAIL: marker not found in the restored database"; exit 1
fi
echo "5. Cleaning up (drill cluster and marker)"
