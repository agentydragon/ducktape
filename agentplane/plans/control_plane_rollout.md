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

**Landed for HarnessHost and Executor.** The [standalone gateway](../environments/runtimegateway/SPEC.md)
watches [typed Runtime assignments](runtime_inventory.md) and serves both clients.
Sessions uses it for hosted harnesses; Central Sampler uses it for execution. The old
Environments listener no longer registers either service. Shadow comparisons, observation
reports and canary routing were removed. Do not plan a rollback that assumes those paths
are still present. For a gateway rollout, drain held execution sessions on their original
channels and verify new calls and reconnects without replaying uncertain work.

**Remaining lifecycle handoff.** Environments still serves lifecycle and diagnostics.
Its elected controller observes the Runtime directly and binds the workload.
The target calls for gateway transport of lifecycle operations such as `Quiesce`.
Specify how the control plane authenticates fresh observation evidence and retains
binding authority before moving this path. Do not treat an assignment or a local
gateway connection as a shutdown receipt.

Fence the old observer before accepting a successor's evidence. Require a fresh
authenticated snapshot before enabling idle shutdown. Test leader loss and reconnect
during quiescence, including a lost reply. Reverting observation requires the same
fenced handover. Keep the existing dial direction; reverse connections are separate work.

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
