# Control plane rollout with active Sessions

Execution order for the [deployment split](service_and_storage_boundaries.md#control-plane-kubernetes-backend-and-runtime-gateway).
Start with the [two running binaries](../docs/adr_two_binaries.md). End with two binaries in
two deployments and one PostgreSQL database for this scope. Keep the Sessions database in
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

## 1. Isolate Kubernetes behavior inside Environments

The first five implementation changes landed on devel. They isolate operations, but
the controller still interprets native workload types. Follow the [component plan and
interface sketches](control_plane_components.md) for the remaining steps. Start with
read-only translation and parity checks; move lifecycle policy and then storage and
compute behind those interfaces. Keep one live writer and the existing database.
Require resource query parity, including Mimir outages, and test route authority
behind the existing proxy before extracting a service.

## 2. Extract the Runtime gateway

First change discovery in the existing deployment. Follow the [Runtime inventory
contract](runtime_inventory.md) and verify each stage independently:

1. Publish Get, List and Watch for assignments. Populate them alongside lifecycle
   changes. Show expected endpoints in the operator App even with no observations.
2. Have each existing proxy replica watch in shadow mode. Compare its expected endpoint,
   incarnation, peer and admission against the current inventory without opening duplicate
   Runtime connections. Report observations from existing connections and expose differences
   per replica in the App. Exercise a partial snapshot and withdrawal during reconnect.
3. Switch discovery for canary targets after parity. Test assignment expiry, stale boots,
   revocation, control-plane failover and fallback to current discovery. Keep each target
   on one source at a time and preserve admitted streams. Retain the old path for rollback.

4. Measure active HarnessHost and Executor handlers on each replica with
   `agentplane_runtime_proxy_active_calls`, split by service and unary or streaming call.
   Start the gateway alongside Environments. Compare authenticated observations for
   the same Environment, workload and boot IDs. Keep the controller's
   [incarnation binding](../environments/README.md); a proxy watch cannot establish it.
5. Switch callers for canary targets, first HarnessHost, then Executor. Select the
   gateway when starting a new call or execution session, even when a client has a
   cached channel to the old proxy. Let existing watches and held execution sessions
   finish on their original path, including follow-up operations on live handles.
   Rehearse rollback by routing new work back without replaying a dispatched command.
6. Verify every caller has switched, including reconnect paths. A zero gauge between
   calls cannot prove this. Check that all old replicas still report metrics and
   both services have zero active handlers. Keep the old path available while a
   client still needs it. Retire proxy methods only after their callers have moved;
   other services on the shared listener may still be in use. Use graceful gRPC
   shutdown for ordinary replica retirement.

Transfer binding observation and lifecycle RPCs last. Fence the old observer before accepting
a successor's reports and require a fresh authenticated snapshot before enabling idle shutdown.
Test leader loss and reconnect during Quiesce. Reverting observation requires the same fenced
handover. Keep the existing dial direction; reverse connections are separate work.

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
