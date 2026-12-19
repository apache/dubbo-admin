# Upgrading Dubbo Admin with a shared MySQL or PostgreSQL store

Replicas that use resource-first reconciliation and the same index definitions
can roll normally. Use the cutover below when upgrading from a release that
rebuilds a whole resource kind at startup, or when adding or changing an index.
Apply the same rule to rollbacks.

An older process can commit a snapshot it read before a newer write. Even a
replica that locks resources first can leave a stale value on update or omit an
index on insert if it lacks that indexer. An earlier successful startup of the
target version cannot repair later writes. **At least one target replica must
start after every incompatible writer and its last transaction have finished.**

## Cut over a shared database

1. Inventory all Admin deployments, jobs and standalone instances using this
   database, including other clusters. Pin the target image by digest. Pause
   autoscaling, automated rollback and any controller that could restore the old
   image or replica count. Drain incoming traffic. Discovery and background
   tasks also write, so blocking HTTP writes alone is insufficient.
2. Stop the incompatible processes and wait for their database sessions and
   transactions to finish. If a host is unreachable, fence its database account
   and terminate its sessions before proceeding. Use a separate account for
   the target in that case. Keep the old release fenced during recovery.
3. Start one fresh target instance with the full set of indexers on the same
   database. Normal startup runs the incremental repair for each kind. Keep
   traffic drained until the checks below pass.
4. Restore capacity using the target image, then restore traffic and the
   automation updated to that image.

### Kubernetes example

This example assumes a single Deployment, the chart's Admin labels, and a
maintenance window. It pauses Admin reads and writes while scaled to zero.
Set `NS` and `TARGET_IMAGE` first. Run each block in the same shell and save
the original replica count for retries.

```sh
set -eu
: "${NS:?set the Admin namespace}" "${TARGET_IMAGE:?set the target image digest}"
replicas=$(kubectl -n "$NS" get deployment dubbo-admin -o jsonpath='{.spec.replicas}')
echo "Original replica count: $replicas"
kubectl -n "$NS" scale deployment/dubbo-admin --replicas=0
kubectl -n "$NS" rollout status deployment/dubbo-admin --timeout=5m
pods=$(kubectl -n "$NS" get pods -l app=dubbo-admin -o name)
if [ -n "$pods" ]; then
  kubectl -n "$NS" wait --for=delete -l app=dubbo-admin pod --timeout=5m
fi
```

Verify that all old pods and their database sessions have terminated.
Set the image at zero replicas and wait for the new template to take effect.

```sh
kubectl -n "$NS" set image deployment/dubbo-admin admin="$TARGET_IMAGE"
kubectl -n "$NS" rollout status deployment/dubbo-admin --timeout=5m
kubectl -n "$NS" scale deployment/dubbo-admin --replicas=1
kubectl -n "$NS" rollout status deployment/dubbo-admin --timeout=10m
kubectl -n "$NS" logs deployment/dubbo-admin -c admin
```

## Verify before restoring traffic

Check for `GORM store initialized for resource kind` for each expected kind.
Investigate any `backfill` warnings, since invalid payloads and indexer errors
can leave rows unrepaired. Compare old and new values for a changed resource
and check a newly added resource using the affected index. For example, for
an Instance whose IP changed, this query should return only the current IP
once. Substitute the actual resource key.

```sql
SELECT index_value, COUNT(*) AS copies
FROM resource_indices
WHERE resource_kind = 'Instance'
  AND resource_key = '<instance-key>'
  AND index_name = 'idx_instance_ip'
GROUP BY index_value;
```

If an incompatible instance ran again, fence it, wait for its transactions to
end and start a fresh target replica even if other target pods are ready.
Repeat verification. Leave the shared index table in place.

After successful verification, restore the recorded capacity.

```sh
kubectl -n "$NS" scale deployment/dubbo-admin --replicas="$replicas"
kubectl -n "$NS" rollout status deployment/dubbo-admin --timeout=10m
```
