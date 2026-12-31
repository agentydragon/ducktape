# Session subscription API

The [Session Dispatcher](../../controlplane/session_dispatcher/api/session_dispatcher.proto)
owns subscriptions and mailboxes. [notifications.proto](../api/notifications.proto)
defines the shared source and status messages. Setup and configuration belong in the
[service README](../../github_observer/README.md); internal delivery and storage design is in [architecture](../../github_observer/docs/architecture.md).

## Agent API

Agents use `agentplane notifications`, which calls the Dispatcher over gRPC with the Runner SVID.
The App reads subscription lifecycle and source diagnostics through the same Dispatcher stream
using `SessionDispatcherService.WatchSubscriptions` over Connect with `include_provider_status` set.

Use the last subscription version as the list cursor. The caller-chosen creation key is scoped
to the Session. Repeating a creation request with the same key returns the original subscription
even after cancellation. Cancelling a watch preserves the Action and earlier inbox entries.

Subscription creation and views use a `source` that is a oneof with `actions`, `github`, `threads` or `session`. The common envelope
owns session, idempotency, and lifetime. Actions owns its request ID and starting sequence.
The CLI accepts this JSON with `notifications subscribe create --request-file`:

```json
{
  "sessionId": "session-id",
  "idempotencyKey": "follow-action",
  "source": {
    "actions": { "requestId": "d49b85b5-849f-4e7d-a644-d4a8b8c16127", "afterSequence": 0 }
  }
}
```

The returned `source` is the immutable subscription specification, including its original starting
sequence, not a moving worker checkpoint. Mailbox entries are keyed by their provider and source event key in the Dispatcher; one
event can match multiple subscriptions. Payload content remains provider-defined:

```json
{
  "cursor": "1",
  "event": {
    "actions": { "requestId": "d49b85b5-849f-4e7d-a644-d4a8b8c16127", "sequence": 1 }
  },
  "payload": { "sequence": "1", "state": "ACTION_STATE_DECISION_PENDING", "at": "2026-10-04T12:00:00Z", "actor": null },
  "subscriptionIds": ["ecf2527e-12cc-4506-b21c-7f82669466ce"]
}
```

New Action payloads are ProtoJSON of [`ActionEvent`](../../action_service/api/action_service.proto)
with proto field names. `sequence` is a decimal string, `state` is a protobuf enum name, and `at`
is a UTC RFC 3339 timestamp. `actor` is null unless an authenticated actor caused the event; its
variants are `caller` (optionally with `caller_uid`), `caller_identity`, and `operator`.
The source event key is `<request_id>:<sequence>:protojson-v1`. Retained entries keep their
original payload and key; a replay across the cutover can leave one entry in each format.

For Session status, use `"source": {"session": {"sessionId": "WATCHED_SESSION_ID"}}`. The outer
`sessionId` selects a different receiving inbox. Both creation and renewal require inbox ownership
and read access to the watched Session. The internal `sessions` provider rechecks the recipient's
read access before delivery. The usual decision entry precedes the first snapshot. Snapshot payload
bytes contain a protobuf JSON [Dispatcher Session](../../controlplane/session_dispatcher/api/session_dispatcher.proto).
The [status comparison](../../controlplane/session_dispatcher/README.md#session-status-subscriptions)
coalesces updates and excludes clock changes. No History or SessionSpec is included.

An Action cancellation's `actor` is attribution: `account` retains a ServiceAccount namespace and
name, `identity` retains an Identity name and UID, and `issuer` plus `subject` identifies an operator.
These forms are exclusive. Recreating an Identity does not rewrite a stored actor. Source access is
checked against the request owner independently of the actor who cancelled it.

Pull-request subscriptions include the Agentplane-generated `mergeability_changed` selector by
default. Selecting it explicitly replaces the defaults and accepts no `actions` filter. The service
records mergeability observations when the pull request is conflicted and later changes to either
mergeable or conflicted; it creates no mailbox entry while the result is pending. A subscriber joining a
PR that is already conflicted receives a snapshot of current state, which may use a cached observation
made before subscription creation, so its `observedAt` can predate the subscription. A conflict
observed after subscription is a transition, including the first transition from unknown. The service
monitors both the pull-request head and base,
and retries pending mergeability checks, so an agent can end its turn after confirming the subscription
and reading current state. Both snapshots and transitions use `event.githubMergeability` with `appId`,
`repositoryId`, and `pullRequestNumber`; its `observation` oneof contains `snapshotVersion` for a
current conflicted snapshot sent to a joining subscriber or `sequence` for a transition observed after
subscription. A snapshot version increases when relevant current state changes; transition sequences
are durable and globally increasing. Neither is a GitHub webhook delivery UUID. Payloads use camelCase fields
`repository`, `pullRequestNumber`, `baseRef`, `headSha`, `baseSha`, `previousMergeability` (`UNKNOWN` for an initial snapshot or a first observed transition from unknown), `mergeability` (`MERGEABLE` or `CONFLICTING`), and `observedAt` (timestamp).

An open `MERGEABLE` observation requires GitHub's successful test merge commit to have exactly
the observed base and head as its two parents. Its payload additionally contains
`mergeCommit: {"sha":"...","baseSha":"...","headSha":"..."}`. The service reads the current base
branch ref after fetching that commit; it does not use the PR response's potentially stale base SHA
as the current tip. Missing or mismatched test merge evidence leaves the observation `UNKNOWN`.
`CONFLICTING` is GitHub's reported result alongside the refs read by the service: GitHub exposes no
equivalent proof of the pair evaluated for a negative result. GitHub can also keep returning a stale definite
positive after a base change: rejecting it and polling does not guarantee a settling deadline.
Neither those refs nor elapsed time
proves a fresh conflict calculation. Read current state before acting on either kind of notice.

A `source` with no provider set is rejected as `INVALID_ARGUMENT`. A service without the GitHub App refuses
a `github` source with `PERMISSION_DENIED`; no route lists enabled providers. Mailbox cursors,
acknowledgement, and runner notices remain provider-neutral.

Agent workflows are served by the shared guide service and described in the [workflow guide](agents/index.md). Notices
identify the mailbox and its preparation-time acknowledgement/coverage cursors; reading and acknowledging the mailbox
remain explicit client operations. A retried notice retains its original text.

## Subscriptions, retention and quotas

The [Dispatcher mailbox](../../controlplane/session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes) owns
entries, notices, acknowledgement and payload retention.

Subscriptions default to seven days and can be renewed for up to 30 days at a time. Configured
[quotas](../../github_observer/README.md#resource-quotas) bound the Sessions with subscriptions per Identity and active subscriptions per Session. Lowering a
quota blocks new allocations without deleting retained data. Cancelled and
expired subscriptions remain inspectable and idempotently replayable without consuming active
capacity. Renewing an expired subscription needs an active slot; renewing an active one does not
consume another slot. Replaying a creation key returns its retained subscription without
reactivating it, even at the limit.

## Source authorization

An Actions subscription must name a request owned by the authenticated subscriber; ownership is
checked at creation and during processing. A subscription grants no ability to cancel, decide or
execute that Action. Agent tokens are not retained or forwarded to source services.

Any authenticated workload may subscribe to repositories accessible through the service's GitHub
App, including private repositories. Subscription ownership still scopes reads and management. Access
revocation or a changed installation/repository identity stops new matching; delivered entries
remain in the mailbox. A changed identity requires explicit subscription recreation.

## GitHub webhook ingestion and matching

`POST /v1/webhooks/github` authenticates GitHub deliveries with `X-Hub-Signature-256`, not a
workload SVID. It requires a UUID `X-GitHub-Delivery`, `X-GitHub-Event`, and a signature over the
exact request body. Successful acceptance returns HTTP 202 with `accepted: true` and `duplicate`.
An identical retained App/delivery-ID retry returns `duplicate: true`; conflicting content under
the same retained ID returns 409. A signed ping returns 202 without storing a receipt.

Invalid signatures return 401; invalid delivery IDs, malformed or unsupported events return 400;
oversized bodies return 413. A bounded queue may wait briefly for capacity before reading the body.
Queue overflow and admission timeout return 503 with `Retry-After: 5`. Waiting consumes part of the
same deadline as reading and storing the delivery. For non-ping deliveries, 202 confirms durable
receipt. Matching, runner delivery and acknowledgement are separate steps. If the response is
lost, [redeliver the same ID](../../github_observer/README.md#http-admission-and-refusals).
Installation lifecycle events are not
PR activity. With asynchronous receipt processing, subscription scheduling and matching
can follow the response. An accepted installation change already invalidates cached grants.
Upstream signatures and installation tokens are never returned to agents.

An ordinary issue can be followed with `subject={"issue":{"number":123}}`. Its defaults
are all `issues` lifecycle actions and ordinary `issue_comment` events; explicit action filters
can narrow these. Issue subjects do not accept CI events or PR numbers; PR comments remain PR
events rather than ordinary issue events.

`workflow_job` facts contribute their repository-qualified `head_sha` and optional branch
reference. They can match PR/branch/commit subscriptions that explicitly select `workflow_job`,
including an action filter such as `completed`. A job has no authoritative PR-number list:
PR matches use observed head associations rather than inferring a PR from its branch name.
Delivered job facts contain the accepted job/run IDs, steps, status and conclusion.

GitHub subscriptions consider accepted deliveries after their creation boundary. Catch-up,
late PR/commit association matching and delivery-ID deduplication are bounded by the configured
[fact retention](../../github_observer/README.md#github-event-retention). A receipt that expires before
matching is no longer available for catch-up. After receipt cleanup, ingress accepts a redelivery
as new. If the Session mailbox already contains the same event key, the Dispatcher still checks
the payload against the stored entry and deduplicates an identical replay.

Webhook `payload` contains the [event-specific fields](agents/github.md#follow-github-activity)
selected by the [projection](../../github_observer/internal/sources/github/facts/project.go).
When enabled, the Observer archives the original bytes of new authenticated deliveries as `raw_body`,
with its own [retention window](../../github_observer/README.md#github-event-retention). Matching and
rendering use the compact protobuf fact. Receipts that predate compact facts have SQL `NULL` in
`fact_proto` and are skipped by matching; any archived body still follows the raw-body retention policy.

PR, issue, exact branch and fixed-commit subjects use native GitHub event/action names. Default CI means completed
`check_run` and `status`; `check_suite`, `workflow_run` and `workflow_job` require explicit selection. PR comments/reviews,
branch push/create/delete, and immutable commit matching are distinct. Branch deletion does not cancel
following that name.

Every subscription is scoped to the named repository and its bound installation. PR subscriptions
use the base repository for CI, including checks run there against a contributor's head SHA. They
never look up the contributor's installation. Subscribe separately to a branch or commit in the
contributor's repository for CI run there. This applies to existing subscriptions too.

CI matching uses explicit subject references and retained PR/branch-to-SHA associations within that
repository. Empty PR arrays are supported by SHA correlation. A later association can make an earlier
retained CI delivery eligible. Association evidence may predate the subscription, but delivered
receipts must follow its creation boundary. Heads never observed cannot be reconstructed.
Payload SHA, not mailbox order, identifies the revision involved.

An active branch subscription selecting `push`, `create` or `delete` also receives an Agentplane
`branch_head_observation` snapshot on its first successful read and when the observed current head changes.
The service [refreshes watched heads](../../github_observer/README.md#github-source-work-and-mailbox-delivery),
retries failures and repairs idle subscriptions left by older replicas. Concurrent followers share the read. Each
snapshot's `observation:<app>:<repository>:branch_head:<version>` source key is stable across append retries;
the per-subscription checkpoint is advanced only after an idempotent mailbox append. The payload contains
`repository`, `branch`, nullable `headSha` and `previousHeadSha`, `observedAt`, and nullable `webhookSeen`.
A null head means GitHub reported the branch absent; following the name continues across recreation.
`webhookSeen` reports whether a matching push was received since the previous successful poll at the moment
the change was observed; null means a first observation or repository rename. A late webhook can still arrive,
so false is not proof of permanent webhook loss. Real webhooks remain separate and can accompany a snapshot.

This converges to the latest head while the subscription remains active and GitHub and the service recover;
it does not reconstruct pushes, pusher details or transient changes between polls. Delivery can be delayed by
rate limits, unavailability, backoff, or an unavailable Session, and retention and acknowledgement still apply.
Branch CI and fixed-commit subscriptions do not get periodic CI fact repair from this feature.

Active PR subscriptions periodically reconcile the current head, lifecycle and mergeability, as well as
selected check runs, commit statuses, reviews and PR comments. Followers of the same PR share refreshes.
[Periodic repair](../../github_observer/README.md#periodic-pull-request-repair) can be delayed by API budgets,
provider backoff or unavailability. Earlier triggers can reuse recent observations. Recovering
missed webhook actions requires GitHub redelivery, even when repair finds the current state.
PR defaults report completed check runs and all commit statuses. An unfiltered `check_run` filter
follows all observed states. Explicit action filters such as `check_run:created` and
`check_run:completed` select only actual webhook actions.

For PRs, unfiltered `issue_comment` and `pull_request_review_comment` selectors include periodic
reads of the conversation and inline comment lists. An explicit action filter alone selects
webhooks only. The service reports each recovered version as an observation with `pullRequestNumber`,
`id`, `body`, `htmlUrl`, `createdAt`, `updatedAt`, `observedAt` and any available `user` and inline
location fields. A version is scoped to the App, installation, repository, PR and event category
and identified by comment ID, update time and text. A webhook processed first keeps its delivery
identity. A poll that wins suppresses a matching late creation or edit for the followers eligible
for that observation. A deletion remains a webhook event. Deduplication lasts for the configured
source retention period.

Repair starts at subscription creation, or at rollout for subscriptions already active. It skips
versions with an earlier GitHub update time, including any updates rounded down before that boundary
in the same second. Renewals keep the original boundary. An edit to an older comment can qualify.
No deletion is inferred from a comment missing from a page. Issue subjects continue to use webhooks.

Each generated `event.githubObservation` identifies the GitHub App, repository, event category and durable sequence
ordered within that category; it has no webhook delivery ID. A normalized CI fact uses the same identity whether a
webhook or targeted catch-up observes it first. The check-run or commit-status payload mirrors the native GitHub
object and carries no `event` or `action`; the event category is in the identity. Check-run payloads contain
`repositoryId`, `headSha`, `id`, optional `appId` for the check's owning App, `name`, `status`, optional
`conclusion`, `detailsUrl`, optional `startedAt` and `completedAt`, and `observedAt`. Check-run statuses are
`queued`, `waiting`, `pending`, `requested`, `in_progress` and `completed`. Commit-status payloads contain
`repositoryId`, `sha`, `id`, `context`, `state`, `targetUrl`, optional `description` (the poster's summary, e.g. the first failing target) and `updatedAt` and `observedAt`; states are
`error`, `failure`, `pending` and `success`.
These are current facts for the followed PR head, not full event or action history; facts no longer exposed by
GitHub cannot be recovered. Branch and fixed-commit CI notifications use the retained webhook fact projections.

Observations retained from before the native-resource split keep their original payload and identity. Those
legacy payloads use `headSha`, `name`, `status`, `detailsUrl`, `event` and optional `action`/`checkAppId` for both
categories. New observations use the native category-specific fields above. Migration does not rewrite mailbox
copies or reissue unchanged facts merely to change their payload shape.

Event and action filters are unordered sets. Reordering or repeating identical selectors does not
change subscription identity; responses use canonical ordering.
Authentication errors, suspended installations and refresh backoff are exposed through
shared access/subject observations in subscription introspection.

Transient/rate-limit failures retry with backoff. Access and subject observations expose `error`
and absolute `retry_at` values; these are not runner-delivery deadlines. A cancelled subscription
can still show shared observations maintained for another active subscriber.

Accepted webhooks remain durable within the fact receipt retention window while a source is backing off. New ingress does not shorten that
source's retry deadline; workers resume matching retained receipts after the deadline, including
after restart, and clear the error on success. No client-side resubscription or reconciliation is
needed for this recovery. Webhook deliveries GitHub never successfully submitted are outside that
guarantee. A changed installation/repository identity requires explicit subscription recreation.

## Session subscription diagnostics

The Dispatcher sends subscription upserts by version and provider status snapshots keyed by
subscription ID. Use the Dispatcher record for expiry, cancellation and acceptance. An absent
provider report does not mean that the subscription is cancelled.

## Current source-processing observations

Subscription reads and Session watches expose `last_success_at`, `error_kind`, `error`,
`error_since`, and `error_observed_at`. Failure kinds are `rate_limited`, `unavailable`,
`access_denied`, `source_changed`, and `processing_error`. Success clears the failure fields and
advances `last_success_at`, which is null before the first successful processing pass.

Repeated failures of one kind preserve `error_since` and update their details and observation
time. A different kind starts a new `error_since`. For an active GitHub subscription, check these fields.

- `next_source_check_at` gives the next scheduled source pass, including normal periodic work.
- Subscription `retry_at` gives that time only during a processing failure.
- `github.subject.retryAt` can describe a short mergeability recheck even after a successful pass.
  When settling ends it can clear while `next_source_check_at` still shows periodic repair.

Cancelled and expired subscriptions retain observations without an active retry.
A successful pass does not prove complete webhook coverage, current
remote authorization or runner delivery. Observation changes do not create mailbox entries or
acknowledge anything.

GitHub subscriptions additionally expose access and subject observations in `github.access` and
`github.subject`, separately from subscription processing. Actions subscriptions return no
GitHub status. Access observations include validation time, expiry and `currently_valid` at the
time of the read; that is not a promise about later delivery. Observations include failure facts,
retry and refresh-lease deadlines. A subject refresh monitors both PR head and base changes and
can produce mergeability observations. A scheduled refresh alone implies no pending mailbox notice.

`github.checkRuns` and `github.commitStatuses` report independent refresh states for this App, installation and
pull request: last success, any refresh error and its observation time, the next retry, and an in-flight refresh
lease. A failure refreshing one category does not hide the other's state or block its repair. These statuses are
separate from webhook-subscription processing and do not promise complete event history or runner delivery.

`github.issueComments` and `github.reviewComments` report independent conversation and inline
comment refresh times, failures and retry deadlines. Either list can succeed while the other
backs off. The worker still processes webhook activity when a list request fails.

`github.reviews` reports independent refresh state for currently exposed, non-pending review facts. Lifecycle
refresh uses the existing `github.subject` state. Generated review and lifecycle entries use the existing
`pull_request_review` and `pull_request` event categories; default filters and the subscription command are
unchanged. Review facts include `pullRequestNumber`, `id`, `reviewer` (`id` and `login`), uppercase `state`,
`commitSha`, optional `submittedAt`, `body`, `htmlUrl`, `action` and `observedAt`. `APPROVED` is one review
record, not an aggregate approval result or an evaluation of repository review rules. Lifecycle facts include
`pullRequestNumber`, current `OPEN`, `CLOSED` or `MERGED` `state`, `headSha`, `baseRef`, optional `action` and
`observedAt`. An initial `OPEN` poll establishes a quiet baseline; an initial terminal state is an
actionless current fact; later observed state or ref changes infer lifecycle actions. Action filters receive only
facts carrying a matching action. Refresh failures, access boundaries and retry state for reviews are reported
under `github.reviews`, independently of webhook-subscription processing. These observations do not reconstruct
full review history or lifecycle transitions between refreshes.
