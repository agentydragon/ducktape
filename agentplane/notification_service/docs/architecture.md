# Notification Service internals

Client-visible behavior belongs in the [API reference](api.md); deployment and recovery procedures
belong in the [service README](../README.md). The subscription store holds durable subscription and source-scheduling decisions. The source coordinator processes due
subscriptions and appends their events to Session mailboxes, which the Session Dispatcher owns. The integration app is only a client.

## Package boundaries

`model` owns subscription definitions, source-event identities, provider-neutral persistence values,
selection rules and their JSON encoding. It has no database, transport or worker dependency.
`internal/subscriptionstore` owns PostgreSQL transactions, subscriptions and source leases; it consumes
model types without defining their vocabulary. `internal/mailbox` appends provider events to Session
mailboxes through the Dispatcher.

`github/client` owns authenticated REST reads, pagination, response normalization and typed request
errors. It depends on `model` and the shared `github/settings`, not on persistence or scheduling.
The parent `github` package processes due subscriptions and normalizes webhook deliveries; `webhook`
verifies signatures and handles HTTP ingress. `github/testing` provides the shared fake API used by
client and provider tests. The `sources` package dispatches durable source jobs by provider.

Future sharing of GitHub ingestion and reads is tracked under
[`GITHUB_OBSERVATION_SERVICE`](../../plans/task_dag.md#github_observation_service--shared-github-observations).

Access, subject, check-run, commit-status and review reads have distinct source-state completion methods.
The GitHub-owned `state` package validates each lease and access fence in the same transaction as its
observations and wakeups. It receives the database and explicit same-transaction effects at service
construction; it has no dependency on the subscription store.
A source appends to the Session's mailbox, then advances its checkpoint in a fenced transaction
([transaction contract](transactions.md#mailbox-append-then-checkpoint)).

## Storage and scheduling

The service owns a PostgreSQL database and role on the shared cluster. The serving process applies
Goose migrations before it opens listeners or starts workers. Its migration-only mode uses the same
binary and migration code. [The baseline](../migrations/notifications/00036_baseline.sql) creates
a fresh schema or adds branch observations to version 35 without copying rows. The upgrade checks
for both parent tables and two valid, ready delivery matching indexes before adding the new tables. See [deployment](../README.md#running-and-deployment).

A source claim leases the due subscription itself (`claim`, `claim_until`), and every fenced write locks that
row. Subscriptions carry their owner Identity, and Session-level changes take a per-Session advisory lock.
Subscription `creation_proto` remains a binary protobuf snapshot. GitHub matches compact receipt facts.
Matching skips older receipts whose fact is JSON null. Their normal retention policy still applies.

One PostgreSQL LISTEN connection per replica distributes committed invalidations, never payloads.
Workers drain durable state at startup and after reconnect. Source claims, generations and
fenced commits prevent stale workers from overwriting newer work. Listener loss fails readiness.
Actions history is read through its API, not its database. Pending GitHub retries and page continuations, provider backoff and delivery retries survive process
restarts. A successful PR reconciliation persists the earliest jittered subject or selected-resource repair
deadline and any settling or retry deadlines. A bounded maintenance pass schedules idle followers left by
older replicas. Each refresh uses the existing subject or resource lease. Request pacing and GitHub backoff
for PR reconciliations share a durable budget per App and installation. Maintenance itself makes no GitHub API
requests.
See [`sources`](../internal/sources/worker.go), [`subscriptionstore`](../internal/subscriptionstore/store.go) and
[`wakeups`](../../postgres/wakeups).

## Delivery

Sources append each event to the Session's Dispatcher mailbox with a `source_event_key` and the matching
subscription IDs, then advance their own checkpoint. A crash between the two repeats an idempotent
append. The Dispatcher owns entry cursors, notices, acknowledgement and quotas
([mailbox contract](../../session_dispatcher/dispatcher/README.md)); this service keeps subscriptions,
source cursors and retry state.

### Dispatcher mailbox cutover

The November 30, 2026 staging rollout transferred mailbox reads, writes, acknowledgement and
notice scheduling to the Dispatcher. It created mailboxes for all 155 existing Sessions
([#20993](https://github.com/agentydragon/ducktape/pull/20993)). The operator had retired the
pre-cutover Sessions, so the release discarded their old inbox entries and subscriptions. Read-only
checks after the follow-up rollout confirmed the old inbox, entry and notice tables were gone
([#21059](https://github.com/agentydragon/ducktape/pull/21059)).

The Dispatcher submits each notice as an ordinary input command. Mailbox status uses that command's
delivery receipt, whose admission state reports delivery to the execution path. Harness consumption
is a separate outcome. The Dispatcher and App serve mailbox diagnostics, and Notification
Service serves subscription diagnostics. The old notice worker and History access were removed
([#21033](https://github.com/agentydragon/ducktape/pull/21033),
[#21082](https://github.com/agentydragon/ducktape/pull/21082)).

## Shared GitHub state

Repository/subject identity is separate from App/installation/repository access. Names are
observations; numeric repository and installation identities fence access. Subscription bindings
keep both identities, while immutable creation parameters serve idempotency.

Shared access and subject refreshes use leases, persisted backoff and generation fences. Network
calls run outside database locks. The [REST client](../internal/sources/github/client/client.go) returns
rate-limit errors immediately so the provider can persist retries instead of sleeping inside a lease.
Installation lifecycle webhooks invalidate cached grants and
in-flight refreshes. Appending mailbox entries and advancing the checkpoint recheck access generations and expiry under the
same lock as invalidation; a lost lease cannot overwrite a newer observation.

Subject-to-revision associations are additive and repository-qualified. They do not grant access
to a fork: matching also requires its validated installation/repository grant. Delivery-subject
links support events without a SHA; later association discovery can select earlier retained CI
receipts. Receipt positions are serialized against subscription creation. Expiring a raw body leaves
its receipt, compact fact and subject links intact. Expiring the receipt at fact retention cascades to its
subject links without removing mailbox entries the Dispatcher already stores. Receipts predating the first retention
migration use that migration's timestamp because their ingestion times were not recorded.

Shared failure observations belong to their access/subject records, not copies on every
subscription or mailbox history. These are current-state records, not temporal versions. See
[`state`](../internal/sources/github/state/state.go), [`coordinator.go`](../internal/sources/github/publication/fanout/coordinator.go),
[`deliveries.go`](../internal/sources/github/publication/fanout/deliveries.go), and the
[schema](../migrations/notifications/00036_baseline.sql).

### Mergeability freshness

GitHub's REST `mergeable` lags base-branch moves and names no evaluated pair. A 2026-10-28 probe
(synthetic PR #12341, only the base moving) saw `true`/`clean` for 119 seconds after a conflicting
base push, then a stale `false`/`dirty` after the base was restored, before `null`/`unknown` and
`true`. The PR's `base.sha` kept naming the original base throughout, and responses carry
`Cache-Control: private, max-age=60`; the probe could not separate HTTP caching from computation
lag. Hence the service validates a positive's test-merge parents against freshly read refs, reports
a negative only as GitHub's answer at `observedAt`, rechecks negatives after 5, 15 and 45 seconds,
and gives UNKNOWN results four settling retries after 5, 15, 45 and 60 seconds. An exhausted
result waits for a new event or explicit catch-up. These bounds are a cost/latency choice, not
a freshness guarantee.

## Recovery acceptance

The [GitHub service acceptance test](../cmd/acceptance_github_test.go) runs the configured HTTP API,
background workers and PostgreSQL store against the shared fake GitHub API and a test Dispatcher
peer. It restarts the service with a pending catch-up job. The workers append check-run,
commit-status, review and lifecycle entries to the Dispatcher peer. Later observations of the same
facts retain their source event keys without allocating duplicate mailbox entries.
[Dispatcher integration tests](../../session_dispatcher/dispatcher/mailbox_integration_test.go)
exercise notice submission and mailbox acknowledgement at their owner.

## Service identities

Workers use the Notifications service SVID for Actions and Dispatcher.
Dispatcher owns Session lookup for notification subscriptions.
Actions service-reader access does not confer operator or execution rights. The receiver verifies workload
SVIDs through PolicyService and admits exact service SVID diagnostic grants. It performs no TokenReview
or Kubernetes API reads. The Dispatcher's Session and mailbox checks own Session and message
authorization. The listener
schema has no bearer mode, so a settings file naming one fails startup. This Deployment projects only its
workload certificate and the workload CA bundle, sets no peer `token_file`, and its Role grants no
TokenReview. Network and reader allowlists are owned by
[`cluster/cdk8s/agentplane/notifications.py`](../../../cluster/cdk8s/agentplane/notifications.py),
not by the integration app. Operator watch streams use committed invalidations to reread current
state; PostgreSQL NOTIFY is not their replay log.
