# Session Dispatcher

The [Control Plane](../controlplane/README.md) serves Dispatcher, EnvironmentService and gRPC health at `sessions:8080` for durable Session admission,
watches, automatic wake and delivery. The TLS listener presents
`spiffe://agentplane/session-dispatcher` and admits live workload Identity SVIDs, exact service
SVIDs and explicitly scoped typed service delegation. Its health reports NOT_SERVING until the
PolicyService Identity view has completed its first snapshot, so a caller authenticated earlier is not
refused as UNAVAILABLE; a later PolicyService outage does not change it.

An Identity can read and control its own Sessions. A [session_access](../policy/sessionaccess/README.md)
grant can extend that scope to another exact execution Identity. Control includes closing admission;
only the app can reopen or archive. The Dispatcher filters by execution Identity before pagination,
rechecks watch scope before each send, and checks cross-Identity control before wake and delivery.
Revocation fails queued commands; a command already claimed may run. Receipts keep the original
caller and service actor. Mailbox delivery uses its own policy.

The listener verifies workload certificates locally and resolves registrations through PolicyService
using the Sessions service SVID, scoped to the Sandbox namespace. The Dispatcher reads Sandboxes
through EnvironmentService as a service reader: a `WatchEnvironments` inventory for delivery and
uncached `GetEnvironment` and `ListEnvironments` reads for authorization, execution Identity and
cleanup. It requests automatic wake there too, as a `WakeEnvironment` executor. It has no
Kubernetes client, API token, RBAC or kube-apiserver egress.

To roll back across the workload reader migration, first deploy the preceding PolicyService-only
image with the current settings. After it is serving, restore
`resolve_workloads_via_policy_service: true` and wait for the settings rollout. Then deploy the
older image that selects its workload reader.

Sessions calls HarnessHost through the [Runtime gateway](../environments/runtimegateway/SPEC.md)
at `runtime-gateway:8082`, presenting `spiffe://agentplane/sessions` and verifying
`spiffe://agentplane/runtime-proxy`. The client supplies the Environment UID and original
command ID. Central delivery calls the sampler, which uses the same gateway for Executor.

Dispatcher automatic wake retains each row's attribution, and commits the requester's budget debit
with the guarded generation write on the shared database. Environments applies
`wakeOnSend`, the requester's policy or its own service-broker grants (`wake_service_callers`).
Action-attributed rows request as the Actions service while keeping the effective Identity in
attribution. Every Identity read goes through the required `policy_service` (a `WatchIdentities`-fed cache with
read-through `GetIdentity`); the Dispatcher does not read Identity objects from the Kubernetes API.
Delivery uses per-Session PostgreSQL leases. The Controller owns `Sandbox.status`; per-Sandbox ownership and Runtime observation
are independent of Dispatcher scheduling ownership. See the
[Dispatcher contract](dispatcher/SPEC.md) and [Runtime proxy contract](../environments/runtimeproxy/SPEC.md).

The required `rpc` block configures TLS and SPIFFE trust. Sessions uses `gateway_tls`
for EnvironmentService calls; its `server_uri` must be the Environments Service SVID,
`spiffe://agentplane/sandbox-controller`. HarnessHost calls
reuse the client credentials but pin the Runtime gateway identity independently.

## Replica ownership decision

Runtime routing works on any gateway replica: no connection Lease, epoch
or per-Sandbox control EndpointSlice; every proxy replica may call the Controller-bound Sandbox UID
and workload Pod UID with the observed Runtime boot ID. Watch loss closes only that replica's route;
Runtime restart or same-name replacement invalidates stale fences. Uncertain mutations are never
automatically replayed. The [proxy specification](../environments/runtimeproxy/SPEC.md) owns this
contract; Dispatcher delivery uses a timed per-Session PostgreSQL lease.

## Source and tests

Source lives under `agentplane/session_dispatcher/`: `cmd/` owns signal/log setup,
`component/` owns deployment settings and server composition,
`dispatcher/` owns Session admission/delivery, `internal/store/` owns persistence, and
`internal/sandboxinventory/` owns its Sandbox catalog over EnvironmentService. CI publishes the image as
`agentplane-sessions`.

- `../controlplane/`, `component/` implement process and listener wiring. The process loads YAML
  settings from `AGENTPLANE_SESSIONS_CONFIG_FILE` against [`config.proto`](config.proto) and its
  protovalidate rules; unknown keys are logged and ignored. The database URL comes from the
  `AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL` Secret input. The independent
  `dispatcher_service_delegation` policy scopes each service actor to exact Dispatcher RPC
  methods. Environments owns its own roles and delegation settings.
- `internal/sandboxinventory/`: a `WatchEnvironments` inventory and uncached EnvironmentService reads, with
  Identity lookups through the PolicyService view, that supply the Dispatcher contract. It dials
  `environment_service_target` (default: the Environments Service in the Sandbox namespace) with `gateway_tls`.
- `dispatcher/`: durable admission, watch, delivery, guarded wake and scheduling ownership.
- `internal/store/`: Session and dispatch persistence, leases, retention and notification reads.
- `migrations/`: Goose migrations for the Dispatcher database.
- `client.py`: the Python Environments Runtime proxy client; `testing/` provides narrow consumer peers and
  `dispatcher_process.py` runs the real binary for cross-language acceptance.

`rpc.listen_address` accepts a TCP address or an inherited `fd:N` as documented by
[`agentplane/net/listener`](../net/listener/README.md).

Build `//agentplane/controlplane/cmd:control-plane` or `//agentplane/session_dispatcher:image`.
The same binary embeds Goose migrations and applies them before request handling or workers start.
`sessions --migrate-only` initializes a database using the same lifecycle and
`AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL`. PostgreSQL session locks serialize simultaneous
startup attempts. Integration tests exercise real PostgreSQL and queue-to-Runner delivery over
the separate Environments mTLS receiver on RBE.
The cross-language Notification acceptance runs a real Kubernetes API server and etcd through
`envtest` and issues Pod-bound ServiceAccount tokens. Narrow
consumer tests continue using lightweight gRPC peers.

## Deployment

The environment root owns the `sessions` Service, Dispatcher database and Secret. Its dependent
delivery Kustomization owns the serving workload and waits for the environment root to become
Ready. Each Sessions process initializes its schema before serving. The binary and migrations
share one image; schema changes remain compatible with old replicas during rolling updates.

Staging routes both the `sessions` and `environments` Services to these replicas.
Each serves both APIs; each controller reconciles the Sandboxes it owns. Runtime Gateway
deploys separately and watches assignments through EnvironmentService.

The Sessions database holds Dispatcher tables in `public` and Environment tables in
`environment_records`. Each schema has its own [migration lock and ledger](../plans/environment_database.md).
Embedded startup requires the published Environment schema. Check both API endpoints
and unexpired Sandbox owners when verifying a rollout.

### Schema changes

1. **Additions.** A new Pod migrates before its Sessions process starts, while old Pods may still
   serve. Keep the migration compatible with both the old and new Sessions versions; the schema
   addition and code that uses it can ship together when that holds.
2. **Removals.** First stop serving code from using a column or table and let old Pods leave the
   Deployment. Drop it in a later migration.

`//agentplane/session_dispatcher/migrations:test_migrations` covers fresh schema creation,
idempotent application and concurrent migrations.

### Service attribution rollout

Migration 43 adds `service_spiffe_id` to both `dispatch` and `session`. Delegations also require
`delegated_identity_name`, `delegated_identity_uid`, `action_request_id` and `action_execution_id`.
The workload Identity and Pod columns stay empty for services. Older readers reject a service
proof alongside those columns. The Session execution Identity remains independent.

Migration 43 rejects malformed or lossy conversions with counts per table and rolls back its
schema changes. Investigate the recorded proofs before retrying. Never reconstruct a historical
Identity from a current name lookup. Migration 44 copies up to 500 proofs per transaction.
Each batch briefly excludes writers while it suppresses watch updates. Restarting resumes
with the remaining rows. The final constraints validate both the typed proofs and their exact
legacy encoding.

Migration 45 retires the JSON rollback representation after the rollback window. Before deploying
it, ensure no running, restartable or supported rollback image predates the typed-proof reader and
writer. Version 44 is the minimum supported image: its startup and typed reads are tested against
the version 45 schema. Older JSON-only images cannot start after the columns are dropped. The
migration preflight requires zero missing or divergent proofs and validated typed-proof constraints;
it reports counts without printing proof values. It drops only the legacy columns, checks, triggers
and conversion functions. The typed proof constraints and independent Session execution Identity
remain. The migration performs no row updates, so it leaves dispatch and Session watch versions
unchanged. After the scan, it requests both table locks with a 500 ms lock timeout; if active work
keeps a lock busy, startup fails before the drops and can retry.

Before rollout, run this attribution check and require both counts to be zero. The migration repeats
the check under the schema migration lock:

```sql
WITH proofs AS (
    SELECT service_attribution, service_spiffe_id, delegated_identity_name, delegated_identity_uid,
        action_request_id, action_execution_id FROM dispatch
    UNION ALL
    SELECT service_attribution, service_spiffe_id, delegated_identity_name, delegated_identity_uid,
        action_request_id, action_execution_id FROM session
)
SELECT count(*) FILTER (WHERE (service_attribution IS NULL) <> (service_spiffe_id IS NULL)) AS missing,
    count(*) FILTER (WHERE service_attribution IS NOT NULL AND service_spiffe_id IS NOT NULL
        AND service_attribution IS DISTINCT FROM dispatcher_legacy_proof(service_spiffe_id,
            delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id)) AS divergent
FROM proofs;
```

After rollout, check readiness, existing Session and command receipts, and advancing watch versions.
Keep the version 44 startup/typed-read check and the earlier overlap test pinned to version 44.

### Enum storage rollout

The enum storage rollout is complete. Migrations 00031–00033 added and indexed the public protobuf
enum numbers, with the numeric backfill gated before cutover; the Dispatcher now reads and writes
those numeric columns.
Migration 00034 validated and dropped the historical text columns and their compatibility
functions. Migration 00035 removed the retired ServiceAccount, delegated-Identity and wake
attribution columns.

The current schema has no text representation to restore through Goose. A rollback to a
text-dependent binary requires an isolated pre-00034 database backup and the matching older
binary; restoring that backup over later writes would lose data. Historical migration tests
retain the mixed-version coverage for the rollout.

## Subscription management

Migration 49 adds per-Session creation keys and revisions to the subscriptions from migration 48.
Leave `subscription_limits` absent while the old Notification Service owns watches. The Dispatcher
then refuses subscription management with `UNAVAILABLE`. Before enabling the field, deploy readers
on every replica and verify the provider can discover watches, authorize their sources and deliver
decisions. The current service uses 64 active subscriptions per Session and 64 Sessions per account.
The equivalent Dispatcher configuration counts distinct Sessions per Identity UID.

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

The [Dispatcher provider RPCs](dispatcher/api/session/session_dispatcher.proto) admit Actions,
Notifications and Threads over mTLS. Each subscription pins its provider's SPIFFE ID.

1. Open `WatchProviderSubscriptions` for `github`, `actions` or `threads`. Replace the local set on
   reconnect, then process upserts and removals. Retry pending work from that local set.
   Decode `source_spec` as a [Source](../notifications/api/notifications.proto).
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

Use `agentplane session-dispatcher list` to get the placement generation.
Choose a ready Environment running as the original Identity UID, with the same
independently retained HarnessStore and any workspace the conversation needs.
Then run:

```sh
agentplane session-dispatcher attach SESSION_ID GENERATION ENVIRONMENT_NAME ENVIRONMENT_UID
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
[central sampler contract](../sampler/SPEC.md) and the
[Runtime proxy contract](../environments/runtimeproxy/SPEC.md).
