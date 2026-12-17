# Control plane rollout with active Sessions

Execution order for the [deployment split](service_and_storage_boundaries.md#control-plane-provisioners-and-runtime-gateway).
Start with the [two running binaries](../docs/adr_two_binaries.md). End with three binaries in
three deployments and one PostgreSQL database for this scope. Keep the Sessions database in
place so the queue, command receipts, mailboxes, leases and handoffs never change databases.
Move the smaller responsibility first: who forwards the next RPC. Move persistent data last.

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

## 1. Establish contracts behind today's endpoints

Implement authenticated provisioning and gateway observation APIs in Environments first.
Separate inventory and lifecycle decisions from Kubernetes actions and Runtime connections.
Version reports by assignment, resource generation and incarnation; reject stale writers.
Test snapshot plus watch recovery, credential revocation, conflicting reports and retry after
a lost reply with a fake backend and local Runtime. Prove an old Runtime can remain running.
Add routing controls and drain metrics before moving traffic. Until cutover the existing
controller remains authoritative; comparisons must cause no writes or workload actions.

## 2. Extract the Runtime gateway

Start the gateway alongside Environments. Compare endpoint resolution and authenticated
observations for the same Environment, workload and boot IDs. Initially retain the controller's
[incarnation binding](../environments/README.md); an ordinary proxy watch cannot establish it.
Switch new HarnessHost and Executor calls separately, starting with canary targets. Keep existing
streams on the old proxy. Return new calls to it on failure.

Transfer binding observation and lifecycle RPCs last. Fence the old observer before accepting
a successor's reports and require a fresh authenticated snapshot before enabling idle shutdown.
Test leader loss and reconnect during Quiesce. Reverting observation requires the same fenced
handover. Keep the existing dial direction; reverse connections are separate work.

## 3. Extract the Kubernetes provisioner

Run a read-only comparison of desired actions against existing Pods, VMs, claims, finalizers,
UID pins and teardown deadlines. Require zero unintended replacements. Transfer reconciliation
under one shared election and a fenced assignment: drain outstanding Kubernetes writes and
verify the previous leader cannot mutate resources before enabling its successor. Election
alone cannot cancel an issued request. Re-read actual resources before acting or switching
back. Test a lost reply during create and delete. A watch gap must never trigger cleanup.
Remove Kubernetes credentials from management once all infrastructure duties have moved.

## 4. Combine management with Dispatcher, keeping both databases

Extend the Sessions binary to serve the management APIs against the existing Environments
database. Keep both schema migration histories independent. Roll compatible replicas with
surge capacity and preserve Dispatcher leases. Move management Service traffic and background
ownership separately; drain watches via tested snapshot and reconnect, keeping compatibility
listeners for pinned clients. Verify wake, lifecycle reports and authorization with current
clients. Roll back traffic and ownership to the previous binary against the same data.
Retire the old deployment only after all streams and workers have moved.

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
