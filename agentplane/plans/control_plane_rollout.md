# Control plane rollout with active Sessions

Execution order for the [deployment split](service_and_storage_boundaries.md#control-plane-kubernetes-backend-and-runtime-gateway).
**December 18 baseline.** [Three deployments](service_and_storage_boundaries.md#which-deployment-routes-a-session)
now run against two databases. The target is two deployments and one PostgreSQL database
for this scope. Keep the Sessions database in place so the queue, command receipts,
mailboxes, leases and handoffs never change databases. Move persistent data last.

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

HarnessHost and Executor already use the [standalone gateway](../environments/runtimegateway/SPEC.md),
which watches [Runtime assignments](../environments/internal/service/SPEC.md#runtime-assignments).

**Remaining lifecycle handoff.** Environments still serves lifecycle and diagnostics.
Its elected controller observes the Runtime directly and binds the workload.
Move `Quiesce` forwarding first. Keep the elected controller's authenticated
`WatchState(observe_only=true)` stream as the source of binding and completion
evidence throughout this step.

1. Deploy a controller-only gateway method before switching callers. Publish the
   drain authorization with the durable attempt, before the first call.
   [Assignment generation](../environments/internal/controller/assignment.go)
   can currently emit a draining assignment without an accepted boot. Carry the
   controller-verified boot for this operation even when readiness drops. Never
   infer it from a gateway connection or grant new execution while draining.
2. Require the current leader's authorization and match Environment UID, assignment
   generation, incarnation and boot against a live assignment and authenticated
   connection. Reject missing or stale evidence. Test withdrawal and replacement
   while a call is in flight; discard replies for superseded targets.
3. Select one transport per attempt. On timeout, wait for fresh `Quiesced` evidence
   for that incarnation or the persisted retry deadline. Even after rollback,
   never replay immediately through the old path. Exercise the
   [lost-reply leader change](../environments/internal/controller/controller_test.go)
   through the gateway before enabling it. Test the idle and generation guards
   separately before moving `PrepareSuspend` and `ResumeAdmission`.

**Observation handoff.** Before retiring the direct stream, demonstrate how the
controller authenticates the first Runtime snapshot before an accepted boot exists.
Keep binding authority in the control plane. Fence the old observer before accepting
a successor's evidence in either rollout direction. Require a fresh authenticated
snapshot before enabling idle shutdown. Inventory reports alone cannot authorize
shutdown. Keep the existing dial direction; reverse connections are separate work.

**Observation reporting (proposal, not deployed).** If observations must cross the boundary,
reassess which ones before implementing this. The temporary report table was
[removed](../environments/internal/recordstore/migrations/00017_drop_runtime_report.sql).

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

Embed Environment management and its Kubernetes backend in the Sessions binary. Keep
both database connections and migration histories independent. Inventory required API
verbs and scope grants to workload namespaces wherever possible. Before granting writes,
test admission denials for unauthorized ServiceAccounts, Secret mounts and privileged
workloads alongside positive tests for approved Pod and virtualization templates.

Run the new reconciler read-only. Compare intended actions against live resources,
finalizers, UID pins and teardown deadlines. Require zero unintended replacements.

## 4. Transfer management and reconciliation separately

Roll compatible replicas with surge capacity and preserve Dispatcher leases. Move management
Service traffic first; drain watches via tested snapshot and reconnect, keeping compatibility
listeners for pinned clients. Verify wake, lifecycle observations and authorization.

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
