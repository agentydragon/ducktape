# Session Dispatcher

The [Control Plane](../README.md) serves Dispatcher, EnvironmentService and gRPC health at `sessions:8080` for durable Session admission,
watches, automatic wake and delivery. The TLS listener presents
`spiffe://agentplane/session-dispatcher` and admits live workload Identity SVIDs, exact service
SVIDs and explicitly scoped typed service delegation. Its health reports NOT_SERVING until the
PolicyService Identity view has completed its first snapshot, so a caller authenticated earlier is not
refused as UNAVAILABLE; a later PolicyService outage does not change it.

An Identity can read and control its own Sessions. A [session_access](../../policy/client/sessionaccess/README.md)
grant can extend that scope to another exact execution Identity. Control includes closing admission;
only the app can reopen or archive. The Dispatcher filters by execution Identity before pagination,
rechecks watch scope before each send, and checks cross-Identity control before wake and delivery.
Revocation fails queued commands; a command already claimed may run. Receipts keep the original
caller and service actor. Mailbox delivery uses its own policy.

The listener verifies workload certificates locally and resolves registrations through PolicyService
using the Sessions service SVID, scoped to the Sandbox namespace. The Dispatcher uses the [in-process Environment API](component/server.go) for its `WatchEnvironments` inventory, uncached authorization and cleanup reads, and automatic wake. It shares a process and ServiceAccount with the Kubernetes reconciler.

Sessions calls HarnessHost through the [Runtime gateway](../../runtime_gateway/SPEC.md)
at `runtime-gateway:8082`, presenting `spiffe://agentplane/sessions` and verifying
`spiffe://agentplane/runtime-proxy`. The client supplies the Environment UID and original
command ID. Central delivery calls the sampler, which uses the same gateway for Executor.

[Admission](internal/store/store.go) locks the Environment row to reject teardown before Dispatcher cleanup. Existing owners can settle in-flight work. Dispatcher automatic wake retains each row's attribution, and commits the requester's budget debit
with the guarded generation write on the shared database. Environments applies
`wakeOnSend`, the requester's policy or its own service-broker grants (`wake_service_callers`).
Action-attributed rows request as the Actions service while keeping the effective Identity in
attribution. Every Identity read goes through the required `policy_service` (a `WatchIdentities`-fed cache with
read-through `GetIdentity`); the Dispatcher does not read Identity objects from the Kubernetes API.
Delivery uses per-Session PostgreSQL leases. The Controller owns `Sandbox.status`; per-Sandbox ownership and Runtime observation
are independent of Dispatcher scheduling ownership. See the
[Dispatcher contract](dispatcher/SPEC.md) and [Runtime proxy contract](../environments/runtimeproxy/SPEC.md).

The required `rpc` block configures listener TLS and SPIFFE trust. `gateway_tls` authenticates HarnessHost calls to the Runtime Gateway.

## Replica ownership decision

Runtime routing works on any gateway replica: no connection Lease, epoch
or per-Sandbox control EndpointSlice; every proxy replica may call the Controller-bound Sandbox UID
and workload Pod UID with the observed Runtime boot ID. Watch loss closes only that replica's route;
Runtime restart or same-name replacement invalidates stale fences. Uncertain mutations are never
automatically replayed. The [proxy specification](../environments/runtimeproxy/SPEC.md) owns this
contract; Dispatcher delivery uses a timed per-Session PostgreSQL lease.

## Source and tests

[Control plane](../README.md) owns the binary, image and listener. In this directory:

- `component/` loads YAML
  settings from `AGENTPLANE_SESSIONS_CONFIG_FILE` against [`config.proto`](config.proto) and its
  protovalidate rules; unknown keys are logged and ignored. The database URL comes from the
  `AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL` Secret input. The independent
  `dispatcher_service_delegation` policy scopes each service actor to exact Dispatcher RPC
  methods. Environments owns its own roles and delegation settings.
- `internal/environmentinventory/`: a `WatchEnvironments` inventory and uncached EnvironmentService reads, with
  Identity lookups through the PolicyService view. Sessions accesses the local Environment API.
- `dispatcher/`: durable admission, watch, delivery, guarded wake and scheduling ownership.
- `internal/store/`: Session and dispatch persistence, leases, retention and notification reads.
- `migrations/`: Goose migrations for the Dispatcher database.
- `client.py`: the Python Environments Runtime proxy client; `testing/` provides narrow consumer peers and
  `dispatcher_process.py` runs the real binary for cross-language acceptance.

`rpc.listen_address` accepts a TCP address or an inherited `fd:N` as documented by
[`agentplane/net/listener`](../../net/listener/README.md).

`control-plane --migrate-only` applies Dispatcher migrations using
`AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL`. Full startup also opens the Environment schema.
The cross-language Notification acceptance runs a real Kubernetes API server and etcd through
`envtest` and issues Pod-bound ServiceAccount tokens. Narrow
consumer tests continue using lightweight gRPC peers.

## Deployment

The environment root owns the `sessions` Service, Dispatcher database and Secret. Its dependent
delivery Kustomization owns the serving workload and waits for the environment root to become
Ready. Each Sessions process initializes its schema before serving. The binary and migrations
share one image; schema changes remain compatible with old replicas during rolling updates.

See [rollout with active Sessions](../README.md#rollout-with-active-sessions).

### Schema changes

The Sessions database contains [Dispatcher tables](migrations/migrations.go) in `public` and [Environment tables](../environments/internal/recordstore/migrations.go) in [`environment_records`](../environments/internal/recordstore/published.go). Each schema owns its migration lock and Goose ledger. Keep notification channels distinct across the database. Notifications prompt a reread and cannot capture all changes.

Staging retired the source database and both legacy roles after the [record move](https://github.com/agentydragon/ducktape/pull/26806). The published schema is authoritative. Never restore either schema independently or reopen the old source. The handoff preserved workload and claim identities and resumed an existing Session. The [historical cutover](https://github.com/agentydragon/ducktape/blob/847d3be9a4bdaf766d4940208632d1f48fd962d6/agentplane/plans/environment_database.md) used a migration-only image.

1. **Additions.** A new Pod migrates before its Sessions process starts, while old Pods may still
   serve. Keep the migration compatible with both the old and new Sessions versions; the schema
   addition and code that uses it can ship together when that holds.
2. **Removals.** First stop serving code from using a column or table and let old Pods leave the
   Deployment. Drop it in a later migration.

`//agentplane/controlplane/session_dispatcher/migrations:test_migrations` covers fresh schema creation,
idempotent application and concurrent migrations.

### Session placement backfill

Goose 63 creates `dispatcher_background_migration`. Goose 64 queues
[`session_placement_uid`](migrations/placements.go). Each serving replica starts the
[background runner](../../postgres/background/README.md) after Dispatcher admission opens.
The runner and the app-only `MigrationService.WatchMigrations` share a separate pool of
up to two connections per replica. Migration-only startup enqueues the work and exits.

1. Before applying 64, verify that all active, restartable and rollback Dispatcher images
   include the [UID writer and dual reader](https://github.com/agentydragon/ducktape/pull/28425).
   This includes create and handoff writers. A nested write behind the cursor can escape the scan.
   Run the [retained placement census](../../plans/migration_census.md#retained-executor-addresses-and-session-placements)
   against the Dispatcher database. Install the required `background_migrations` settings before
   starting the new image. The previous image ignores the new key.
2. Check `pass`, `pass_skipped`, `rows_done`, `last_error` and `finished_at` on the queued row.
   The runner pages all Sessions, including closed, archived and detached ones. It skips busy
   Sessions for the next pass. A malformed, ambiguous or unknown spec or an inconsistent
   Environment projection fails the batch and leaves its cursor unchanged. Investigate the
   source record before retrying. Never infer a UID from a name or patch a receipt to unblock it.
3. After completion, repeat the census. Expect zero nested **current** specs and no invalid
   or mismatched placements. Only `session.spec` is rewritten. The usual watch trigger advances
   the version and notifies readers on changed rows. When `creation_spec` is null, the converted
   spec still matches the original create by UID. The first handoff saves the spec then present.
   An existing `creation_spec` keeps its exact bytes, even when its original target differs
   from the current one. Keep the nested reader for those receipts and old request retries.
4. For rollback, restore a compatible Dispatcher image and retain the ledger and committed
   batches. Check create retries and current placement after restart. A later runner resumes
   at the committed cursor. If any old writer returned, repeat the census and enqueue a new
   repair pass before relying on completion. Keep the affected tables stable until a later
   release checks `RequireFinished`. Completion alone says nothing about sampler or History data.

### Dispatch retention

[Migration 61](migrations/00061_retire_dispatch_tombstones.sql) requires
every Sessions replica to have stopped reading and pruning deletion receipts and
deleting standalone commands. Check the deployed images and confirm
`SELECT count(*) FROM public.dispatch_tombstone` returns zero before rollout.
If receipts reappear, investigate the writer. The migration refuses to drop a
nonempty table and rolls back the trigger changes with it.

Environment deletion retains the original commands. The migration leaves
`dispatch_watch_retention.pruned_through` intact so existing watch and page
cursors below that floor still require a fresh snapshot. Verify Session and command
reads and advancing watch versions after rollout. Roll back only to a reader that
runs without the tombstone table. The [upgrade test](migrations/upgrade_integration_test.go)
covers the preceding Goose provider starting on the contracted schema.

### Service attribution rollout

The [Dispatcher baseline](migrations/00056_baseline.sql) includes the
typed service proofs from migrations 43–45. Sessions and dispatches store
`service_spiffe_id` and, for delegated calls, the Identity and Action references.
The workload Identity and Pod columns stay empty for services. The Session execution
Identity remains independent. The old JSON proof columns and conversion functions
are gone.

### Enum storage rollout

The same baseline includes the numeric protobuf enum columns and indexes from
migrations 31–35. Use binaries that understand the numeric columns and typed proofs.
Never restore a pre-cutover backup over later writes to support an older reader.

## Subscription management

Dispatcher owns subscription creation keys, revisions and quotas. It counts distinct Sessions per
Identity UID. Omitting `subscription_limits` disables subscription management with `UNAVAILABLE`.

```yaml
subscription_limits:
  active_per_session: 64
  sessions_per_identity: 64
```

The Session's owning Identity manages its subscriptions. For the authored Thread trial, the
app alone may call `SetupThreadSubscription` with a Session ID, expected owner UID and Thread ID.
It creates one 30-day watch from change zero with a retry key derived from the Thread ID.
The Threads provider must still verify membership. List and watch also admit
Dispatcher service callers (the app's drawer via `GET /v1/sessions/{session_id}/subscriptions[:watch]`),
without creation keys. Creation retries compare the
normalized source and original lifetime within the Session, even after renewal or cancellation.
Pending and accepted watches consume quota until expiry or cancellation. Rejection releases the
slot. Renew with the last observed version. An expired watch must reacquire quota.

List and watch return current rows ordered by revision. Start at zero and upsert by subscription ID.
Resume within the same Session after the latest version on disconnect or lease expiry. Expiry is
the supplied absolute timestamp, so clients can mark it locally without another write or wakeup.
Closing admission cancels live watches and appends one summary of the cancelled sources
in the same transaction. Archive uses the same transition. Reopening makes that entry
eligible for an inbox notice and leaves the watches cancelled.

### Session status subscriptions

The internal `sessions` provider watches one exact Session UUID. It uses the committed versions,
PostgreSQL invalidations and authorized `DescribeSession` projection of `WatchSessions`. A watch
cannot target its own receiving Session, since an inbox notice can start a turn.

The owner of the receiving inbox needs read access to the target at creation and renewal.
Before each append, Dispatcher checks the receiving Session's recorded execution Identity against
the target's. Equal nonempty UIDs suffice. Otherwise a current `session_access.read` grant is
required. Policy unavailability or revocation withholds cross-Identity delivery. Restoring the
grant lets the next pass observe current state. Existing entries remain in the inbox.

Acceptance and the first snapshot commit together. Subsequent snapshots compare the full
`SessionStatus` except `activity.recorded_at`, `wake_assessment.observed_at` and
`wake_assessment.retry_at`. Thus changes to materialization, reason, admission, archive, readiness,
attachment, command counts, setup, harness failure cursor and `activity.observed.active_turn_id`
can wake the recipient. Session timestamps and placement metadata alone cannot. The payload retains
the original timestamps and uses the existing Session protobuf JSON projection.

Migration 62 stores the last compared binary status and Session version for each subscription.
The provider reads current rows after acquiring the receiving mailbox lock and commits progress
with the snapshot. Concurrent replicas, restarts and listener reconnects can retry without another
wake for the same state. Intermediate states can coalesce, including entire turns. This source
does not read History or deliver conversation content.

## Mailbox storage

Migration 46 splits each entry into immutable bytes or text in `mailbox_content` and a
`mailbox_delivery` with its Session, cursor, timestamp, subscription matches or sender metadata.
The store still reads and appends through `mailbox_entry`. This view also supports the existing
subscription merge, so version 45 replicas can serve during the roll and after a binary rollback.
The migration copies the table under an exclusive lock and swaps in the view in one transaction.
Allow space for both copies and their indexes. Reads and appends wait during the copy.
Acknowledgement advances a mailbox cursor. Session retention deletes the deliveries by cascade
and reclaims their content.

Migration 47 shares event bytes across Sessions when the provider, source event key and exact
payload all match. It locks the view and its underlying tables during backfill. A digest indexes
the tuple and a byte comparison guards against substituting different content. An event key
can still have different payloads in different mailboxes. Within one mailbox the original
conflict and subscription merge rules apply. Direct messages always get separate content rows.

Concurrent appends hold a key-share lock on reused content through delivery insertion.
Retention locks affected content in UUID order and checks remaining references in a separate
statement under PostgreSQL's default read committed isolation. Acknowledging or deleting one
recipient's entry cannot remove another's payload. Neither the internal content ID nor the
digest is part of the RPC contract.

### Provider subscriptions

The [Dispatcher provider RPCs](api/session_dispatcher.proto) admit Actions,
GitHub Observer and Threads over mTLS. Each subscription pins its provider's SPIFFE ID.

1. Open `WatchProviderSubscriptions` for `github`, `actions` or `threads`. Replace the local set on
   reconnect, then process upserts and removals. Retry pending work from that local set.
   Decode `source_spec` as a [Source](../../subscriptions/api/notifications.proto).
   Verify the Session Identity's UID and source access, including ownership of an Action request,
   before accepting a watch or disclosing source data. A missing Identity cannot authorize access.
2. Call `DecideProviderSubscription` with the subscription ID and initial state or a safe rejection
   reason. Leave transient failures pending. The first decision commits with its inbox entry.
   A retry returns that decision, even if the Session subsequently closed.
3. Call `DeliverProviderObservation` with the matching subscription IDs, stable event key and
   exact payload bytes. Dispatcher locks the destination Sessions in ID order, checks eligibility
   and commits one entry per eligible inbox in the same transaction. A conflict in any inbox
   rolls back the batch. A retry can add matches to an existing entry only if their acceptance
   precedes that entry. Previously committed matches keep their cursor after cancellation.

Advance provider checkpoints only after the delivery receipt. Retry an uncertain result with
the original key and bytes. Pending subscriptions still need a decision before delivery.

## Reattaching a native Session

Deleting an Environment interrupts running work. For an open, accepted native Session
with retained admission, unattempted inputs stay queued and new inputs can join them.
An unknown outcome remains unknown: check the original command receipt and History
before deciding whether to submit new work. The last Environment UID is provenance,
even if a new Environment has the same name.

Use `agentplane rpc sessions ListSessions '{"limit":50}'` to get the placement generation.
Choose a ready Environment running as the original Identity UID, with the same
independently retained HarnessStore and any workspace the conversation needs.
Then run:

```sh
agentplane rpc sessions AttachSession '{"sessionId":"SESSION_ID","expectedGeneration":"GENERATION","environmentUid":"ENVIRONMENT_UID"}'
```

The destination must prove that the previous Runtime sealed the Session on that
store. Missing proof or a missing native conversation ID prevents restore.
For a new Session on a scoped HarnessStore, the Dispatcher reserves one destination,
restores the conversation and commits placement together with queue release.
History checks that placement when the successor exports the retained journal.
Legacy records still require a sealed History acknowledgement and transfer before restore. After a timeout, retry the **same four arguments**. A pending
reservation blocks closing and archiving so the Identity cannot be released during
restore. If that destination is lost, retain the store and reservation for
reconciliation; there is no automatic redirection to another host.

### Rollout

Apply the additive schema first. Roll out detached admission and claim readers
before enabling retention. Deploy the History writer fence and placement service,
compatible Runtimes, and all Dispatcher replicas with handoff support before
configuring `handoff_history`. It requires the History ingress target, trusted
server URI and Sessions client SVID, plus network access between those services.
Omitting it disables legacy transfers. For placement-aware Runtime uploads configure
`journal_placement` in History and allow its SVID to reach Dispatcher. Deploy these
services before starting new Runtimes. Finish outstanding transfers before disabling the legacy route.
Do not roll back to binaries that ignore pending transfers or detached claims.

## Optional central sampler

The optional `central_sampler` configures one gRPC target and its service TLS credentials.
Omitting it disables central Session admission. `SessionSpec.placement` records either the exact
native environment and harness (`environment_hosted`) or the exact required central executor
environment (`central_sampler_v1`); callers do not choose a service endpoint. The Dispatcher sends
HarnessHost creation requests and commands to the configured sampler; wrapped native Sessions use
the same [`HarnessHostClient`](dispatcher/runtime_client.go) through the Environments proxy. Central
controls bypass executor readiness/wake checks after Session creation.

Executor runs in Environments, independently of Dispatcher admission. The sampler presents its own
narrow service SVID grant there; this process has no Executor receiver. See the
[central sampler contract](../../sampler/SPEC.md) and the
[Runtime proxy contract](../environments/runtimeproxy/SPEC.md).
