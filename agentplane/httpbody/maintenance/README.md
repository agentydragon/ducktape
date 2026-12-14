# Guard the one-time HTTP body cleanup

Sampler and History use the same guard for `prune-http-bodies`. Each invocation needs a scope
(`--session ID` or `--all`) and a mode (`--dry-run` or `--apply`). Only apply requires
`--guard-file PATH`. No service runs this maintenance on startup.

## Run a staging Job

Use the [operator CLI](ops/) from a workstation with an authorized kubectl context. Nothing
schedules this Job. Rendering only writes YAML. The operator needs access to inspect Deployments,
Pods and logs and to create, inspect and delete Jobs in `agentplane-staging`. Publishing also
requires `get` on the Mimir gateway's `services/proxy` in `monitoring` and exec access to the
primary's `postgres` container and the Job's `control` sidecar. The Job gets no Kubernetes token
or monitoring credentials. Only Sampler apply mounts the workload certificate for live History
acknowledgements.

### Preview one Session

Set `context`, `session` and `workdir` to the reviewed cluster context, an idle Session UUID and a
private scratch directory. Start with Sampler and repeat with `service=history-service` after
verifying Sampler. Check that the Deployment has finished rolling before taking its image.

```bash
staging_kubectl() {
  kubectl --context "$context" -n agentplane-staging "$@"
}
prune_ops() {
  bb run //agentplane/httpbody/maintenance/ops -- "$@"
}
service=central-sampler
staging_kubectl rollout status "deployment/$service"
image=$(staging_kubectl get deployment "$service" -o jsonpath='{.spec.template.spec.containers[0].image}')
prune_ops render --service "$service" --image "$image" --session "$session" > "$workdir/preview.yaml"
cat "$workdir/preview.yaml"
```

Review the scope, image and `--dry-run` argument. Use `create` so the fixed name prevents an
overlapping run. Check the Job condition and save the scan result, including any skipped records.
Delete the finished Job before the next run.

```bash
staging_kubectl create -f "$workdir/preview.yaml"
staging_kubectl logs -f job/http-body-prune -c prune
staging_kubectl get job http-body-prune -o yaml
staging_kubectl delete job http-body-prune --cascade=foreground --wait
```

### Apply the reviewed scope

Deletion is irreversible without a suitable restore point. Review backup coverage and the risk of
any gap before proceeding. No cleanup command creates a backup. Confirm the
[disk inventory](ops/metrics.go) still matches the database and WAL placement and the archive
servers. Use a synchronized workstation clock. Inspect a fresh sample against the thresholds
below, including `slots_ok` and `archive_ok`. A successful `sample` means the probe returned data.
It can report unhealthy values or a pause.

```bash
primary=$(staging_kubectl get pods -l cnpg.io/cluster=postgres,cnpg.io/instanceRole=primary \
  -o jsonpath='{.items[*].metadata.name}')
prune_ops sample --context "$context" --primary "$primary"
prune_ops render --service "$service" --image "$image" --session "$session" --apply > "$workdir/apply.yaml"
diff -u "$workdir/preview.yaml" "$workdir/apply.yaml"
```

After reviewing the differences, create the Job. It waits for the first usable guard file before
writing. The Pod deliberately stays unready so the service's disruption budget counts only serving
replicas. Wait for the phase `Running`. Verify the Pod name and arguments before publishing.

```bash
staging_kubectl create -f "$workdir/apply.yaml"
staging_kubectl get pods -l batch.kubernetes.io/job-name=http-body-prune
pod=$(staging_kubectl get pods -l batch.kubernetes.io/job-name=http-body-prune \
  -o jsonpath='{.items[*].metadata.name}')
staging_kubectl get pod "$pod" -o jsonpath='{.spec.containers[0].args}'
prune_ops publish --context "$context" --primary "$primary" --pod "$pod"
```

Keep one publisher running. It samples every five seconds and atomically replaces the file in
a memory-backed volume mounted read-only by `prune`. Each round starts a 30-second clock
before querying Mimir and PostgreSQL. Staging scrapes disk capacity once a minute. The publisher
checks the oldest source timestamp across both database PVCs, both SSD pools, all three archive
disks and their HDD pools. If it is over 60 seconds old at the start of the round, the publisher
sends a pause until fresh readings arrive. This bounds disk age at 90 seconds even on disconnect.
A missing series, a failed query, a primary restart or loss of the primary role stops publication.
The publisher tries to remove the file on error or interruption. The Job checks expiry independently.

In a second terminal, watch `kubectl logs` and the database. For a manual hold, run
`staging_kubectl exec "$pod" -c control -- touch /control/pause`. Remove the file with
`rm -f /control/pause` in that container to resume. An in-flight batch may finish.
To stop, interrupt the publisher and delete the Job with foreground propagation. Check the
Job's `Complete` or `Failed` condition and the prune logs before removing a finished Job.
A publisher exit alone cannot establish success. Repeat the preview to verify the result.

For a full scan, replace `--session "$session"` with `--all` in both renders and choose
`--deadline-seconds` to cover scanning and pauses. The default is one hour with no Job retries.
At the default `--bytes-per-second=1048576`, 70 GiB of paced input alone takes about 20 hours.
A deadline can end a partially committed scan.

Bulk commands log `HTTP cleanup progress` every 30 seconds, including during guard pauses,
plus the opening estimate and final counters. `scanned_payload_bytes` counts payload bytes fetched
by batches that advanced the scan. `scanned_payload_bytes_per_second` averages those bytes over
the elapsed run time. `payload_bytes_saved` is net of replacement payloads and represents an
estimate in dry runs. The ETA uses opening Session cursor totals and measured
throughput. History estimates ordinary rows and blocks separately. Body sizes, packing, retries,
guard pauses and new events can change the estimate. No ETA is shown until the scan has measured
throughput, or once it has reached its opening estimate.

## Supply live measurements manually

For a custom publisher, use a separate operator process to refresh the file every five seconds. Leave monitoring
credentials outside the service. Share a directory that supports atomic rename. Avoid a projected
ConfigMap with a refresh interval longer than the guard's freshness limit.

1. Record the oldest measurement time as `observed_at` in RFC 3339 with a time zone. Include the
   age of any cached samples. Read available bytes on every primary and replica data and WAL
   filesystem. Use the minimum as `free_bytes`.
2. For `archive_free_bytes`, take the minimum usable space above reserve across the SeaweedFS HDD
   servers backing the WAL archive. Use `SeaweedFS_volumeServer_resource{type="avail"}` on these
   servers. The reserve is already deducted. Check the backing pools too. Pause if a pool is short,
   archive writes fail, the cluster changes primary or a required series goes missing.
3. With read access to the primary's replication and archive statistics, run the following once
   per refresh. The three shell variables must come from that round of monitoring. On any failure,
   stop publishing and let the file expire. Never refresh the timestamp on a previous sample.

```sh
PGOPTIONS="-c default_transaction_read_only=on -c statement_timeout=5s" \
  psql -XAtq -v ON_ERROR_STOP=1 -v observed_at="$observed_at" \
    -v free_bytes="$free_bytes" -v archive_free_bytes="$archive_free_bytes" \
    -f health.sql > "$guard_file.next" && mv "$guard_file.next" "$guard_file"
```

[The query](health.sql) expects staging's physical replica and logical subscriber. It checks each
slot's sender and WAL status and measures replay lag only on physical slots. A replica restoring
from the archive with a lost slot cannot authorize the job. A successful archive after the most
recent failure is required.

The guard checks the file after pacing and before each batch. Missing, incomplete, stale, future
or malformed readings pause work. Set `pause` to `true` in the producer's JSON or create the
file named by `--pause-file` for a manual hold. Stop the command to keep it stopped across a
policy change, restore or failover. Recheck the deployment and restart with fresh measurements.

| Flag                             |     Default | Effect                                                          |
| -------------------------------- | ----------: | --------------------------------------------------------------- |
| `--bytes-per-second`             |     1048576 | Pace source bytes across Sessions, allowing one batch at a time |
| `--guard-max-age`                |         30s | Pause on older measurements                                     |
| `--guard-check-interval`         |          5s | Poll interval while paused                                      |
| `--min-free-bytes`               | 42949672960 | Require 40 GiB on each database filesystem                      |
| `--min-archive-free-bytes`       |  8589934592 | Require 8 GiB above reserve on each archive disk                |
| `--max-replica-lag-bytes`        |    67108864 | Pause above 64 MiB physical replay lag                          |
| `--max-retained-wal-bytes`       |   134217728 | Pause above 128 MiB retained by any slot                        |
| `--max-pending-archive-segments` |          16 | Pause above 16 pending WAL files                                |

## Run one service at a time

Start with a preview. Check restore options and verify stable replication, then apply to one
small Session. Inspect the before/after payload sizes, WAL generated by the maintenance
connections, archive throughput, replica replay and append latency. Check reads from the middle of
rewritten blocks, unchanged non-HTTP events and identical Session cursors. Compare the results with
a second preview. Scale up only if the measured write rate leaves headroom for live traffic.
The guard can only see the most recent published measurements. Keep watching archive capacity and
vacuum progress, including TOAST. Ordinary vacuum makes space reusable within the relation.

Run Sampler first to release acknowledged copies. In History, let young inline bodies age out and
repeat the scan after the last legacy capture leaves the retention window. Resolve skipped ranges
and pending exports before retiring the commands. A restart rescans the journal and skips already
pruned payloads. Reverting the binaries cannot recover a pruned diagnostic body. Keep an appropriate
restore image for backups that contain old records.
