# Source and subscription transaction contract

This contract governs source writes, the matching and projection boundaries inside the Notification
Service, and the order of a mailbox append and its checkpoint. The mailboxes belong to the Session
Dispatcher; this service holds subscriptions, source state and source scheduling.

## Authority and participants

`internal/transaction.Runner` owns begin, commit and rollback for Notification
Service writes. Production wiring shares one runner between `internal/subscriptionstore.Store`, GitHub state
and the GitHub fanout coordinator. It delegates the SQL lifecycle to
`postgres.Transaction`; participants do not own that lifecycle. Its callback
receives a concrete `transaction.Tx` wrapping an unexported `*sql.Tx`, with only
`QueryContext`, `QueryRowContext` and `ExecContext`.
There is no unwrap, commit, rollback, begin or database accessor on this capability.
SQL argument lists use the driver's variadic SQL values; domain boundaries remain
closed typed sums.

Participant methods accept `transaction.Tx` and perform their writes directly.
An operation opens one runner callback at its outer boundary; a participant never
calls another transaction-opening method from that callback. Reads outside a write
transaction may use the database directly. Lease and notification helpers consume
only the query/exec capability they need.

`internal/sources/github/publication` owns the concrete GitHub wake publication
adapter and subscription initialization participants. It does not import `internal/subscriptionstore`.
GitHub state calls the wake adapter explicitly in its transaction.

`internal/sources/github/publication/fanout.Coordinator` owns fact-based delivery matching,
recording, ingestion, observation projection and retention. It holds the database,
shared runner, `internal/subscriptionstore.Store` and the `internal/mailbox` appender.
Source-owned projectors build the event to append and the checkpoint step in the same operation.

Subscription creation accepts the closed `sourceadapter.Authorization` sum:
`ActionsAuthorization` or `GitHubAuthorization`. Before taking locks, `sourceadapter.PrepareSubscription`
checks the authorization against the source and encodes the creation. The resulting
value carries the same GitHub access and subject through locking, binding and initialization. `internal/subscriptionstore` owns
idempotency replay, quotas and the subscription insert. Replay returns before
source grants or snapshots are written; new GitHub subscriptions establish their
grant before the subscription insert. Binding values use the existing relational
columns in `model.SubscriptionBinding`.

The common `model` package retains owner, destination and provider-neutral persistence values used
throughout the transaction, codecs, fanout and projection. Subscription lifecycle and persistence types
belong to `internal/subscriptionstore`; shared values stay at the common owner.
GitHub-only values and their codecs belong in
`internal/sources/github/{model,storagecodec}`. Mixed RPC/subscription sums belong
at an explicit typed adapter boundary that can import both domains. Neither domain
imports that adapter. Providers remain explicitly wired.

## Mailbox append, then checkpoint

The Dispatcher and Notification Service use separate databases. A source appends events through
`internal/mailbox.Append` before advancing its checkpoint. A crash between those steps repeats
the append. The [Dispatcher](../../session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes)
adds any new subscription IDs without duplicating the event.

[GitHub recording](../internal/sources/github/publication/fanout/deliveries.go) has three steps.

1. Prepare the page under the shared GitHub lock. Check the claim, subscription version, grant
   validity and subject generation. A stale page discovered here sends nothing.
2. Release the transaction and append to the Dispatcher. An append failure leaves the checkpoint
   unchanged, even if earlier entries in the page reached the mailbox.
3. In a new transaction, reacquire the lock and repeat the checks. If access lapsed, already
   appended entries remain in the mailbox. Only a valid page advances the checkpoint. Recheck
   time-sensitive conditions before commit so a late expiry rolls back the checkpoint and schedule.

GitHub records individual deliveries and observations in `github_subscription_delivery` and
`github_subscription_observation`. A later association can therefore make an older delivery
eligible without replaying the rest of the page.

For PR comments, webhook processing and REST completion claim the same retained version in
`github_comment_event` under the GitHub lock. A webhook stores only a marker, leaving its compact
fact and delivery identity in the receipt. A poll stores an immutable payload and publishes
a subject wake in the same transaction. If it wins, a later matching receipt records the latest
eligible subscription start time in `comment_covered_through`. This keeps the raw match decision
stable across cleanup. Explicit action-only followers still see the webhook. Every follower
uses its own creation boundary, including when it joins between a shared API read and commit.
Only a complete, successful list read advances that category's refresh time.

## Atomicity, ordering and wakeups

GitHub publication takes the shared GitHub lock before locking subscriptions in ID order.
GitHub network calls run outside the transaction. Changed facts and their wakeups commit together.

A partial page or a new subscription generation during processing makes the subscription due
immediately. A drained page keeps its next repair or retry deadline, if any. Only a subscription
without a deadline goes idle with `next_attempt` set to SQL NULL.

### GitHub wake selection

`github.app.wake_policy` chooses which live subscriptions a publication schedules. Workers always
apply installation grants, event and action filters, creation boundaries and checkpoints.

- `WAKE_MODE_APP` schedules all active followers of the App. This is the fallback for older settings.
  Startup also makes existing followers due in transactions of at most 100 rows, preserving
  error backoff. This lets a rollback recover a missed wake even if the source stays quiet.
- `WAKE_MODE_SHADOW` keeps broad scheduling and records whether any change since the last complete drain
  would have selected each subscription. An already-due, unclaimed row needs a write only to
  start a comparison window or to record its first candidate. A committed worker page increments
  `agentplane_notifications_github_shadow_pages_total` with boolean `candidate` and `matched`
  attributes. A nonempty page without a candidate logs the subscription ID and generation.
  Investigate these pages before cutover. Independent repairs, startup and in-flight pages can
  also provide work. Multiple changes can coalesce, so this comparison is per drain window and
  cannot prove coverage for each individual webhook.
- `WAKE_MODE_TARGETED` schedules named subjects and followers of CI revisions qualified by the subscribed
  repository and SHA. A newly learned association wakes its own followers even when they filter out the
  triggering event. A base change also includes open PRs on that base and PRs with an unknown
  or invalidated snapshot, including a racing refresh. Installation changes retain broad coverage.
  Webhooks and polled observations use the same adapter.

In targeted mode, compare the current schedule with a narrower CI event prediction using
`agentplane_notifications_github_event_shadow_pages_total{candidate,matched}`. A targeted
wake opens a comparison window. A later match can promote the prediction on an already-due
row without changing its generation or deadline or notifying workers. The window closes on
a complete drain. The two comparisons share the window column, so exclude mixed-version
and mixed-mode rollouts when evaluating coverage.

Each successful checkpoint writes the effective CI event names alongside the existing schedule.
An unknown selection keeps the candidate. An empty selection predicts no wake for CI.
A revision-only change needs a selected CI event. A directly named subject with any CI
interest stays eligible because a new revision link can expose earlier events. The prediction
keeps all non-CI publications and leaves action filters and grants to workers. Investigate
`candidate="false",matched="true"` before considering a scheduling change.

In both shadow and targeted modes, the publisher locks the selected rows in ID order before
checking their claims. An unclaimed, already-due row can read the committed facts on its next
pass. A claimed row gets a generation bump so its older read cannot put it to sleep. A publication
sends a work notification only if it changed a row.

Roll out periodic PR repair and verify that idle PRs have deadlines before enabling targeted
scheduling. Compare shadow pages, actual matches, database lock times and overdue work across
representative CI bursts and branch moves. Require no unexplained nonempty pages without a
candidate. To roll back, set `github.app.wake_policy` to `WAKE_MODE_APP` and restart the replicas for catch-up.

## Transaction and matching measurements

The runner names write transactions with a closed operation set in PostgreSQL's
`application_name`. `agentplane_notifications_transaction_setup_seconds` measures
client time from transaction start through backend naming, before participant work.
The existing lock-wait histogram includes the operation label. The lock-hold
histogram starts when `pg_advisory_xact_lock` returns successfully and ends after
commit or rollback returns, so it is client-observed lock duration rather than a
server-side estimate. Transaction outcomes distinguish committed work, callback
rollbacks, and transaction setup or finalization errors. Invalidated PR subject
rows and wake selection/rescheduling counts are added only after commit.

The GitHub phase histogram uses the fixed `pr_invalidation`, `receipt`, `wake`,
`raw_matching`, and `checkpoint` phases with the transaction operation. Matching
records delivery counts and empty results by bounded event family. Worker lag
records the overdue age of the oldest claimable subscription when work is claimed.
Coordinator receipt storage records `new`, `duplicate`, and `storage_error` outcomes
by bounded event family after the transaction completes. Mailbox append results use
normalized gRPC codes. These measurements use the service's existing OpenTelemetry
export path; IDs, repository names, backend PIDs, and error text are not metric dimensions.

### GitHub receipt and publication

Ingress authenticates the complete signed request and validates its projection before storage.
A receipt-only advisory lock serializes delivery IDs and position allocation through commit.
Subscription creation reads the maximum committed position, including pending receipts. Its raw
delivery boundary therefore stays at receipt even if publication lags. Generated observations
use their own sequence at publication, as they do for observations discovered by REST repair.

With `github.app.async_receipts` enabled, the receipt, digest, compact fact, optional raw body,
parsed work and worker notification commit together. A pending receipt has neither a head SHA
nor subject links, so neither matching path can return it. Installation events first take the
shared GitHub lock and invalidate grants and refresh leases in the receipt transaction.
Other asynchronous requests never take that lock.

Each replica listens before draining on startup, after reconnect and on a receipt notification.
Under the shared GitHub lock a worker selects the oldest position, applies its observations and
links, schedules followers and removes the work row in one commit. A failed transaction leaves
that position first for retry. An inline writer takes the shared lock before the receipt lock
and joins a nonempty queue so a configuration roll preserves order.

A check-run, review or PR lifecycle poll takes the highest pending receipt position before
calling GitHub. When the poll succeeds it records that boundary on each returned entity,
even when its state is unchanged. Earlier queued receipts still publish their links and raw
actions, but cannot overwrite that entity's polled state. A receipt accepted during the read
can still represent a new transition, including a rerun of the same check ID. Commit statuses
already use the provider's increasing status ID. This orders accepted work relative to polls,
not events that GitHub itself sends out of order.

With zero body retention the transaction stores no request body. Body cleanup nulls only expired bodies.
It takes row locks with `SKIP LOCKED` outside the GitHub advisory lock. A concurrent deletion
serializes on the receipt row. A later batch revisits skipped rows through the partial body index.
Migration 00033 marks legacy receipts without a compact fact as JSON null, which is not matchable.
Body cleanup leaves the receipt's position, digest, links and delivery checkpoint intact. Receipt
cleanup at fact retention skips pending work and later removes the whole receipt and its links.
