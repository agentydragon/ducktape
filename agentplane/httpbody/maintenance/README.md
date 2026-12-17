# Guard the one-time HTTP body cleanup

Sampler and History use the same guard for `prune-http-bodies`. Each invocation needs a scope
(`--session ID` or `--all`) and a mode (`--dry-run` or `--apply`). Only apply requires
`--guard-file PATH`. No service runs this maintenance on startup.

## Run the staging backlog in one Job

Use the [operator CLI](ops/) to render a manual Job. Rendering only writes YAML. Neither Flux
nor a service rollout starts it. The operator needs access to inspect Deployments, Pods and
logs and to create, inspect and delete Jobs in `agentplane-staging`. No Kubernetes token is
mounted in the Job. Set `context` to the reviewed cluster context and `workdir` to a private
scratch directory.

```bash
staging_kubectl() {
  kubectl --context "$context" -n agentplane-staging "$@"
}
prune_ops() {
  bb run //agentplane/httpbody/maintenance/ops -- "$@"
}
deployed_image() {
  staging_kubectl get deployment "$1" -o jsonpath='{.spec.template.spec.containers[0].image}'
}
staging_kubectl rollout status deployment/central-sampler
staging_kubectl rollout status deployment/history-service
images=(--sampler-image "$(deployed_image central-sampler)" --history-image "$(deployed_image history-service)")
prune_ops render-bulk "${images[@]}" > "$workdir/preview.yaml"
prune_ops render-bulk "${images[@]}" --apply > "$workdir/apply.yaml"
cat "$workdir/preview.yaml"
diff -u "$workdir/preview.yaml" "$workdir/apply.yaml"
```

Review the images, scope and backup coverage before creating a Job. Check that both images
include `monitor-http-body-prune`, that the staging monitor role, Secret and egress policies
are deployed and that the [disk inventory](metrics.go) matches the current placement of
PostgreSQL, WAL and archives. No cleanup creates a backup. Removing bodies is irreversible
without a suitable restore point.

By default each image selects a full scan of that service. Supply both for a single launch. Sampler
runs as an init container and must exit successfully before History starts. A failed Sampler
scan blocks History. Pending handoffs and skipped records can remain after a successful scan.
Omit one image to run only the other service, for example to repeat History after the final
legacy capture expires. Each phase loads its own settings and database credentials. Only ordinary Sampler
apply receives the certificate for live acknowledgements from History.

The default is a guarded dry run. To preview, create the reviewed preview Job. For an approved
cleanup use `apply.yaml` instead. Use `create` with the fixed name to prevent overlap. Save each
phase's logs and the Job result before deleting it or starting another run.

```bash
staging_kubectl create -f "$workdir/preview.yaml"
staging_kubectl get pods -l batch.kubernetes.io/job-name=http-body-prune
staging_kubectl logs job/http-body-prune -c monitor
staging_kubectl logs job/http-body-prune -c sampler
# Once Sampler finishes and History starts
staging_kubectl logs job/http-body-prune -c history
staging_kubectl get job http-body-prune -o yaml
```

The Pod stays unready for serving traffic. Its phase can remain `Pending` while Sampler runs.
The Job needs no workstation publisher. Its monitor queries Mimir for disk space and the
PostgreSQL primary for replication and archiving every five seconds. The monitor alone receives
the temporary `http_body_monitor` login with `pg_monitor` membership. This role can read
cluster-wide statistics. Connections use read-only transactions. The monitor publishes to a
memory-backed volume mounted read-only by both cleanup phases.

- Both phases pause between batches on unsafe, incomplete or stale measurements. The monitor
  withdraws the file on probe failure and retries automatically. Set `--disk-max-age=75s` on `render-bulk`
  to allow the default one-minute scrape interval plus 15 seconds for ingestion jitter.
  The monitor checks the oldest disk reading at the start of each round. Each phase still
  rejects rounds older than 30 seconds, so a disk reading can be up to 105 seconds old
  by default. Use images that support the new monitor flag when rendering a new Job.
  Inspect `monitor` logs for measurement failures and phase logs for the reason for a pause.
- The default `--backup-reserve-gib=80` adds 80 GiB to the 8 GiB archive floor on **each**
  archive volume and backing pool. Size it for the next compressed base backup and live writes.
  The last measured base was 57.7 GiB. The threshold cannot prevent another workload from
  consuming space or guarantee that SeaweedFS can allocate volumes. Check backup success separately.
- The default rate is 1 MiB of scanned source per second. Adjust `--bytes-per-second` and
  `--deadline-seconds` when rendering. The 48-hour deadline covers both phases and pauses.
  There are no automatic Job retries. A timeout can leave committed batches. After a primary
  change or restart, recheck the cluster and create a fresh Job. The primary pin survives
  monitor restarts within a Pod.
- To pause manually, set `pod` to the Job Pod name and run
  `staging_kubectl exec "$pod" -c control -- touch /control/pause`. Use
  `rm -f /control/pause` in that container to resume. The control container cannot publish
  bulk measurements. An in-flight transaction may finish. Stop or remove the Job with
  `staging_kubectl delete job http-body-prune --cascade=foreground --wait`.

Before replacing a Job, check that its Pod has stopped too. Deleting a Job through a client
that orphans dependents can leave the scan running after the Job name becomes available.
Save the Job UID before stopping it. List Pods with
`staging_kubectl get pods -l batch.kubernetes.io/job-name=http-body-prune` and compare
their `batch.kubernetes.io/controller-uid` label with that UID. If a Pod remains from the
stopped run, stop that exact Pod and wait for it to disappear before creating the next Job.

Check the Job condition, both summaries and skipped ranges. Verify the result with a fresh
preview. A restart scans from the beginning and leaves completed replacements intact.

## Reclaim selected Sampler journal ranges

The `render-journal` command prepares a guarded Job with the same fixed
`http-body-prune` name. Finish and remove any HTTP cleanup Job before creating this one because
the two maintenance paths cannot run together. Follow the Sampler's [preview and reclaim
multiple journal pages](../../sampler/README.md#preview-and-reclaim-multiple-journal-pages)
procedure to select and review ranges.

```bash
sampler_image=$(deployed_image central-sampler)
session=12345678-1234-4321-8000-123456789abc
after=0
through=42
another_session=aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa
another_after=10
another_through=99
prune_ops render-journal --sampler-image "$sampler_image" --all > "$workdir/journal-all-preview.yaml"
prune_ops render-journal --sampler-image "$sampler_image" --session "$session" \
  --session "$another_session" > "$workdir/journal-session-preview.yaml"
prune_ops render-journal --sampler-image "$sampler_image" \
  --range "$session:$after:$through" --range "$another_session:$another_after:$another_through" \
  --apply > "$workdir/journal-apply.yaml"
```

The default is a dry run. Preview either all Sessions or repeat `--session` for selected
canonical UUIDs. Apply only accepts repeated `--range=UUID:after:through` values with distinct
Session IDs and `after < through`. Apply rejects `--all` and `--session`. `--recent-tail`
defaults to 4096 entries and is bounded to 4096–2147483647. The preview's Sampler container
uses the existing read-only History credential. Apply uses the Sampler workload certificate
for live History protection and verification. Its Sampler container receives no direct History
SQL credential.

Review the image, ranges, backup coverage and headroom as for the HTTP body Job. The journal
Job uses the same control and monitor sidecars and disk guard. Use the create, inspect, save-log
and delete procedure above before reusing the fixed Job name.

## Clean up a former Sampler ServiceAccount

An old History journal can identify its writer by Kubernetes ServiceAccount even when the
current Sampler uses a service URI. Preserve that provenance. An ordinary handoff failure
never enables this mode. Inventory both databases first. Obtain the namespace, name and UID
from the original writer on the retained History rows. Check which Sessions also exist in
Sampler. The combined Job handles **one** such Session and then all History Sessions for the
same writer. Verify that both deployed images support `--legacy-sampler-writer`.

Set `writer` to the reviewed `namespace/name/uid` and `session` to the shared Session UUID.
Use the same image, guard and Job review procedure as above.

```bash
legacy=(--legacy-sampler-writer "$writer" --legacy-sampler-session "$session")
prune_ops render-bulk "${images[@]}" "${legacy[@]}" > "$workdir/legacy-preview.yaml"
prune_ops render-bulk "${images[@]}" "${legacy[@]}" --apply > "$workdir/legacy-apply.yaml"
```

Both modes compare the full Sampler Session with the History primary before reporting
eligibility. Only this Sampler container receives the existing `agentplane_reader` password,
which grants read access beyond History. It uses a read-only History snapshot and receives
no workload TLS certificate. Sampler requires matching event contents, source, execution
Identity, executor and checkpoint. It rechecks the local journal under lock before changing
any bytes. A mismatch stops the Job before History starts.

Finish Sampler first. Expiry in History can remove the original payload needed for comparison.
For several shared Sessions run a Sampler-only Job for each with both legacy flags. After
every shared Session is verified, run History with only `--history-image` and
`--legacy-sampler-writer` to apply its current retention policy to that writer's journals,
including those that exist only in History. Compare the selected count with the inventory,
verify digests and repeat the preview. Run a separate ordinary scan for current service writers.

## Run an externally monitored Job

The original `render` command also supports a single Session or one service with a workstation
publisher. Publishing requires `get` on the Mimir gateway's `services/proxy` in `monitoring` and
exec access to the primary's `postgres` container and the Job's `control` sidecar. This mode
does not use the monitor login.

### Preview one Session

Use the functions above and set `session` to an idle Session UUID.

```bash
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
[disk inventory](metrics.go) still matches the database and WAL placement and the archive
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
disks and their HDD pools. The `sample` and `publish` commands accept the same positive
`--disk-max-age` duration as `render-bulk` (default 75 seconds). Older readings produce a pause
until fresh readings arrive. The independent 30-second round expiry also applies on disconnect.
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

## Verify each phase

For a new configuration, check restore options, preview and verify stable replication. Inspect
the before/after payload sizes, WAL generated by the maintenance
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
