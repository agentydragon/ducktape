# Control plane rollout with active Sessions

**Staging handoff complete.** [Sessions now serves both APIs](service_and_storage_boundaries.md#which-deployment-routes-a-session)
and elects the reconciler. Runtime Gateway deploys independently. The record move
(#26798 through #26803, #26806) preserved existing workload and claim identities
and resumed an existing Session. Both legacy database roles lost login access.
Keep the frozen source pending the [retention decision](task_dag.md#control-plane-migration).

The numbered steps below describe the historical transition from three deployments
and two databases. Use the [published schema notes](environment_database.md) for
current ownership. The continuity checks still apply to subsequent changes.

## Continuity gate for every switch

Rehearse with mixed versions in isolation, then use dedicated staging canaries before widening
traffic. Run a native turn on a shared host, a central turn following a long-running command,
and a queued send to a suspended Environment. Exercise the next input and mailbox delivery
after each switch. Compare command IDs, receipts, journal cursors, queue order, live process
handles, workload UIDs, Runtime boot IDs and Volume pins before and after. Require one wake,
no duplicate effects and no unexpected replacement or interruption. Verify stale callers are
still rejected. Include pending handoffs in the database rehearsal.

Keep the existing Services, client contracts and trust paths working during overlap. Add narrow
successor grants before routing traffic. Track active calls by old endpoint, including streams
on existing channels. Stop assigning new calls before draining; leave a replica serving for as
long as an existing stream requires it. Never force a rollout deadline by restarting a workload,
quiescing a host or replaying a possibly delivered command. If a client cannot switch without
losing work, leave it on the compatible path until idle. Stop expansion on new unknown receipts,
stuck delivery, lost output, stale routing or unexpected reconciliation. Record checkpoints,
owner and rollback evidence for each switch before starting the next.

## 1. Isolate Kubernetes behavior inside Environments

[Backend work](control_plane_components.md#implementation-order) now includes typed compute
and storage contracts, Kubernetes observation, workload decisions, PVC recovery and host
resource attribution. Verify remaining parity and authorization before transferring management.
Keep the existing controller as sole writer.

## 2. Extract the Runtime gateway

Staging enables `lifecycle_gateway_target` alongside HarnessHost and Executor. The controller
still binds the workload and owns diagnostics. The [standalone gateway](../environments/runtimegateway/SPEC.md#controller-lifecycle)
handles Quiesce, PrepareSuspend, ResumeAdmission and ongoing observations. To roll back,
remove the target and roll the controller before reverting the gateway.

Confirm fresh observations and held Executor operations during a drain. Rehearse leader loss, a lost reply, withdrawal, wake during idle
quiescence and checkpoint restore before retiring the compatibility path. Inventory reports
are never shutdown receipts.

**Observation reporting (proposal, not deployed).** If observations must cross the boundary,
reassess which ones before implementing this. The temporary report table was
[removed](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/environments/internal/recordstore/migrations/00017_drop_runtime_report.sql).

Each reporting stream starts with replica identity, version, sync state and a fresh
snapshot. Send heartbeats, applied assignment generations, application errors and
coalesced full observations. Acknowledge reports or request resynchronization on the
return stream. Applying configuration proves neither connectivity nor readiness.

Key observations by replica lifetime and Environment UID. Check assignment generation,
incarnation, connection generation and authenticated boot. Include Runtime facts, sample
times or a bounded disconnect reason. Fence superseded streams and late callbacks.
Expire freshness on stream loss or heartbeat timeout. Every Environments replica can
receive reports and serve combined reads. Share transient observations through unlogged
PostgreSQL tables and use `NOTIFY` to prompt a reread after commit. Replace the serialized
report snapshot with typed observation rows keyed by replica lifetime and Environment
UID. Replace a replica's rows and update its stream generation and heartbeat atomically.
Losing transient rows must leave durable assignments and accepted bindings intact.
Replica A's connection cannot authorize forwarding through B.

Build the frontend from Environment records left-joined to assignments and replica
observations. Watch statuses with an initial snapshot. Show expected endpoint, peer,
generation, admission and accepted boot beside each replica's applied generation,
observed boot, last contact and diagnostic. Distinguish unsynchronized, unassigned,
dial failure, authentication failure, boot mismatch and stale reports. Show replica
version, heartbeat, sync and counts in a gateway view. Link infrastructure and resource
details from their existing APIs; viewing inventory never wakes compute.

Test with all gateways down, two replicas disagreeing, withdrawal during reconnect,
partial snapshots, stale reports after replacement and an active Session through leader
handover.

## 3. Prepare the combined control plane

**Staging, 2026-12-19.** Sessions is configured to serve the Environment API
([`embed_environment_api_only`](https://github.com/agentydragon/ducktape/pull/26741)).
The `environments` Service still selects the standalone deployment, which retains the
reconciliation election. Keep both database connections and migration histories independent.

Inventory required API verbs and scope grants to workload namespaces wherever possible. Before granting writes,
test admission denials for unauthorized ServiceAccounts, Secret mounts and privileged
workloads alongside positive tests for approved Pod and virtualization templates.

The isolated `--environment-shadow-only` Deployment runs read-only comparisons with
its own ServiceAccount and SELECT-only Environments URL. It has no Dispatcher database
credential or RPC listener. Require zero unintended replacements.
Inspect the `environment-shadow` logs for complete scans, failed observations,
incarnation changes, and proposed replacements. Compare revisions with the elected
writer; reads are not atomic. Investigate teardown finalizers and deadlines separately.
Roll back by removing the canary Deployment before revoking its access.

The handoff used three mutually exclusive modes. Shadow scans and API-only
serving have since been retired. Staging uses `embed_environments: true` for
both management and reconciliation. The Dispatcher system test replaces an
elected Sessions replica and checks that the Runtime incarnation survives
leadership succession and scale-down.

## 4. Transfer management and reconciliation separately

Before moving the `environments` Service, require readiness on both Sessions TLS
listeners and check wake, authorization and watch reconnects against the embedded API.
Preserve Dispatcher leases and surge capacity. Keep the standalone listener available
for pinned clients and rollback. After switching traffic, verify watch snapshots,
wake and lifecycle observations. Revert the Service selector to roll back traffic.

Use a dedicated disposable staging Environment. Before enabling the second readiness
target, verify the Sessions image includes the dual-listener probe. Compare inventory
through each listener. Check that a reader cannot wake the Environment, an authorized
wake advances its generation once, and reconnecting to a different replica returns
the updated snapshot. Verify the standalone controller still holds the Lease and the
shadow observer proposes no unexpected replacement. After routing, check EndpointSlices
and repeat the lifecycle checks through the Service.

Transfer reconciliation under a shared election. Drain issued writes and fence the old
writer before enabling its successor; election alone cannot cancel an issued request.
Re-read actual resources before acting. Roll back ownership with the same procedure,
independently of traffic rollback, against the same data. Retire the old deployment and
its grants only after all streams and workers have moved.

## 5. Move Environment records into the Sessions database

Use [versioned migrations](../postgres/migrate/README.md) to prepare isolated destination
tables without blocking Session traffic. Inventory schema, migration ledger, sequence, trigger,
lock and notification collisions. Rehearse backup restoration and a consistent snapshot plus
ordered change capture including deletes. Measure load and throttle copying on delivery lag.
Keep the source authoritative; suppress destination side effects during catch-up.

Before switching, serialize all Environment writers behind a durable cutover gate, including
wake, teardown, report and background paths. Drain in-flight writes, fence stale replicas,
apply through the final source position and compare keys, contents, revisions, reservations,
claim pins and sequence positions. Keep serving Session traffic and existing Runtime routes.
Buffer or retry lifecycle requests with stable IDs within their deadlines. If the gate cannot
stay within the rehearsed latency budget, reopen the source before any destination write
and defer the switch. Never infer deletion from a partial inventory.

Switch readers and writers together, resnapshot watches without losing updates and keep the
source fenced. After the first target write, roll back only to code that uses the new database;
returning to the old database requires fenced reverse synchronization and validation.
Exercise crash recovery on both sides of this boundary before live cutover.

## 6. Retire compatibility paths

After a full rollout and rollback rehearsal with active traffic, confirm zero old readers,
writers and connections. Remove obsolete grants, adapters and replication. Retire the old
database separately after retention and restore checks. Introduce cross-record transactions
one invariant at a time, starting with wake versus teardown. Keep the external APIs stable.

### Controller election handoff

All contenders must use the same records database, schema and election
namespace. The only controller Lease is `agentplane-sandbox-controller` for
leader election. PostgreSQL transaction locks serialize passes per Sandbox.

Before rollout, verify every contender already uses scoped locks and child
create receipts. Never mix these controllers with pre-scoped binaries.
Once the last compatibility build has drained, remove the obsolete
`agentplane-sandbox-writer` Lease if present. Earlier scoped builds may
recreate the marker during a roll; current builds ignore it.

**Rolling handoff.** Deploy the bridge release everywhere first, with
`lifecycle_gateway_target` configured and `environment_service.sandbox_ownership_duration`
unset. The elected controller now claims rows too. Confirm migration 19,
that every replica runs the bridge or newer and that the active controller
owns Sandbox rows. A binary that only supports opt-in ownership is too old:
without the setting it would ignore another replica's claims.

Now roll out a duration (for example, `120s`, longer than two 45-second
passes). This removes election from admission. Both generations check the
same database holder, even if a lifecycle call lands on a different replica.
On clean shutdown a drained controller expires its claims and wakes peers;
after a crash peers must wait for expiry.

In distributed mode the first replica to claim a Sandbox owns its observations
and renews on reconciliation, requeuing within one third of the duration.
A takeover advances the Sandbox version. The lifecycle gateway checks the
unexpired holder and that version against PostgreSQL. A follower must not
withdraw another replica's serving route. Claim sync still serializes by
namespace. Ownership is sticky; adding a replica does not rebalance live rows.

Before wider use, stop one owner during a pass in a test fleet. Confirm
unrelated owners keep making progress, the expired row gets a new owner,
late control requests fail and a fresh authenticated observation restores
the route. Roll back to the bridge by removing the duration. Keep migration 19. For older binaries, first stop all contenders and drain outstanding work.

For a stuck scoped create, inspect `sandbox_child_create` in the Environments
schema, including `started_at`, attempt, name and Sandbox UID. The controller
automatically resolves the receipt when the live object carries the matching
Sandbox UID and create-attempt annotation. If absent, investigate the API
server outcome. Only after stopping writers and proving the POST cannot still
land may an operator remove that exact UID and attempt. Preserve any unknown
storage and Firecracker checkpoints for manual inspection.

Roll back only to a scoped writer build with migration 18 in place.
Check the elected holder, a running Sandbox UID and Runtime incarnation,
new Sandbox creation, suspension and wake after any transfer.
