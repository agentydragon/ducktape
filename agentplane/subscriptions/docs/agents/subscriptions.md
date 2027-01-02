# Subscribe, wait, and clean up

When you start a worker or take over its follow-up, create a watch in your own inbox.
Verify that the provider accepted the watch; a create response alone does not establish acceptance.

## Manage a watch without a shell

Make these Code Mode calls without an execution profile: they run as your Session's Identity. To follow a
worker, call `sessions__CreateSubscription`. The outer `session_id` is your inbox;
`source.session.session_id` is the worker:

```json
{
  "session_id": "YOUR_SESSION_ID",
  "idempotency_key": "follow-WATCHED_SESSION_ID",
  "source": {
    "session": {
      "session_id": "WATCHED_SESSION_ID",
      "events": ["SESSION_EVENT_NAME_TURN_ENDED", "SESSION_EVENT_NAME_CLOSED", "SESSION_EVENT_NAME_FAILED"]
    }
  }
}
```

Choose exactly one source: `session`, `threads`, `actions` or `github`. Retry an uncertain
create with identical arguments. Save the returned `subscription.subscription_id`.

In Code Mode, call `sessions__GetSubscription` with the receiving `session_id` and a
`subscription_id` from an inbox event's `subscription_ids`. Check the returned subscription's
`source`, `expires_at` and `cancelled`. An absent `accepted` means the decision is pending;
when present, `decision_cursor` points to the provider's explanation in the inbox.

For an active watch, check the sibling `provider_status` for `last_success_at` and a current
`error`. A successful check clears the error. Missing status means there is no report;
neither a quiet inbox nor a previous success proves delivery. Reports do not change the
subscription's renewal version.

To find a watch, call `sessions__ListSubscriptions` with the receiving `session_id`.
Pass the last `version` as a decimal string in `after_version` until the page is empty.
Versions are separate from inbox cursors. The list omits provider diagnostics.

To renew, call `sessions__RenewSubscription` with the two IDs nested under `subscription`
and the current `version` as a top-level decimal string. Creation and renewal accept
`lifetime_days` (1 to 30, default 7). On `ABORTED`, read the watch again.
To cancel, call `sessions__CancelSubscription` with top-level `session_id` and
`subscription_id`. To watch again after cancellation, use a new key.

## Follow another Session

From a shell, follow the worker's ended turns, closure, and failures in your current Session's inbox:

```bash
agentplane rpc sessions CreateSubscription '{
  "sessionId":"YOUR_SESSION_ID",
  "idempotencyKey":"follow-WORKER_SESSION_ID",
  "source":{"session":{"sessionId":"WORKER_SESSION_ID","events":[
    "SESSION_EVENT_NAME_TURN_ENDED","SESSION_EVENT_NAME_CLOSED","SESSION_EVENT_NAME_FAILED"
  ]}}
}'
```

Declare at least one interest by its exact protobuf enum name. Add enum values to `source.session.events` to select more:

- `SESSION_EVENT_NAME_TURN_STARTED`: a new active turn is observed.
- `SESSION_EVENT_NAME_TURN_ENDED`: a previously active turn is gone from observed activity.
- `SESSION_EVENT_NAME_CLOSED`: the Session closes or is archived.
- `SESSION_EVENT_NAME_FAILED`: a new materialization or setup failure, Central Sampler block, native harness launch
  failure or unexpected exit, or deletion of a required Environment.
- `SESSION_EVENT_NAME_STATUS_CHANGED`: the initial snapshot and every meaningful status change. This can be noisy.

Use the top-level `sessionId` to choose an inbox you own.
The two Session IDs must differ. You can follow a Session with your Identity UID automatically.
For another Identity, you need `session_access.read` on that Identity. A read grant never lets
you manage its inbox.

Keep the subscription ID and verify it separately with `GetSubscription` (template below).
Save your own stable key before sending. Retry the same request after an uncertain response. Use a fresh
`idempotencyKey` for different interests or after cancellation. Set `lifetimeDays` for a non-default lifetime.

The provider records a subscription decision once. After that, it appends a snapshot only when
one of your interests matches. A new payload contains `events` (matching enum names) and `session`
(the same protobuf JSON record as a Dispatcher read). Earlier entries may contain the bare Session.
These snapshots exclude History, conversation content and setup scripts. The first observation can
report an already closed or failed Session. Turn events skip gaps in activity observations. Closely
spaced changes can coalesce, including whole turns. A turn ending alone does not establish success. Check the
current Session before acting. Revoking read access stops new snapshots; past entries remain.

## Follow an Action

Keep the Action's actual request ID and original submission idempotency key. If submission is
uncertain, recover through the Actions API first; do not invent a request ID or submit another
Action. For an already-finished Action, read its result directly.

Create an Action subscription with `agentplane rpc sessions CreateSubscription @action-watch.json`.
The file contains a protobuf JSON `CreateSubscriptionRequest` with an `actions` source:

```json
{
  "sessionId": "YOUR_SESSION_ID",
  "idempotencyKey": "follow-YOUR_ACTION_REQUEST_ID",
  "source": { "actions": { "requestId": "YOUR_ACTION_REQUEST_ID", "afterSequence": "0" } }
}
```

Use the supplied Session ID (`AGENTPLANE_SESSION_ID`) and the real returned Action ID. Start
`afterSequence` at zero or the last Action event sequence you actually recorded; it is not an inbox
cursor. Action history replay covers approval/completion between submission and subscription creation.

Retry creation with the identical body and subscription key. Keys are local to the Session's inbox:
changing the body under the same key is refused with `ALREADY_EXISTS`, and reusing a cancelled
subscription's key returns that cancelled record. Confirm success and retain the returned
subscription `subscriptionId`, `sessionId`, and which task depends on it. A failed creation is not a subscription.

## Handle a notice

Read the inbox entries and check the source's current state. In Code Mode, call
`sessions__ReadMailbox` with your `session_id` and `after_cursor`. Then call
`sessions__AcknowledgeMailbox` with your `session_id` and `through_cursor`: acknowledge only the
contiguous prefix you handled. Do not skip an unhandled entry. From a shell:

```bash
agentplane rpc sessions ReadMailbox '{"sessionId":"SESSION_ID","afterCursor":"CURSOR"}'
agentplane rpc sessions AcknowledgeMailbox '{"sessionId":"SESSION_ID","throughCursor":"CURSOR"}'
```

Both cursor fields are decimal strings. See [inbox handling](/notifications/inbox_handling.md)
for cursor selection, paging, and how to verify the source before acting.
For pull request watches, see [GitHub notifications](/notifications/github.md).

## Wait without polling

Subscribe immediately when useful; a synchronous wait need not time out first. Prefer subscriptions
for approval waits, extended execution, or work that can proceed in parallel. Do independent work;
do not perform dependent steps until their prerequisites succeeded. If nothing useful remains,
report what is waiting and end your turn. A notice arrives as an automated user message, starting
another turn when your harness is idle. Read `/notifications/inbox_handling.md` on receipt.

A notice announces retained updates; check the originating service for current status and results
before proceeding. For Actions, approval is not execution success. For GitHub, an activity event is
not proof that the current head passed required checks.

## Health, expiry, and cleanup

Inspect a watch with `GetSubscription` below, or list your watches:

```bash
agentplane rpc sessions ListSubscriptions '{"sessionId":"YOUR_SESSION_ID"}'
```

Read `.subscriptions` and pass the last record’s version as `afterVersion` for the next page.
Each record is a Dispatcher `MailboxSubscription`. Keep its `subscriptionId` and check `expiresAt`
and `cancelled` (present when true). `accepted` is absent while the provider's decision is pending,
`true` when accepted, and `false` when refused. `decisionCursor` points to the inbox entry with the decision.

An accepted watch can still have a source failure. For an active watch, read the separate
`providerStatus` in the full Dispatcher response:

```bash
agentplane rpc sessions GetSubscription '{"sessionId":"SESSION_ID","subscriptionId":"SUBSCRIPTION_ID"}'
```

If reported, `providerStatus` carries the last successful check and the current source error.
If it is absent, health is unknown. For inbox delivery failures, call
`agentplane rpc sessions GetMailboxStatus '{"sessionId":"SESSION_ID"}'` and inspect `status.latestNotice.state`
and `status.latestNotice.reason`. If creation or delivery fails,
use a bounded status check or explain the limitation; do not claim monitoring is active.
A notice waits until the Environment runs again.
Automatic wake requires wake on send and cannot override a manual stop.

Renew a watch using the current `.subscription.version` from `GetSubscription`. Use the two IDs
nested under `subscription` and pass the version as a decimal string:

```bash
agentplane rpc sessions RenewSubscription '{"subscription":{"sessionId":"YOUR_SESSION_ID","subscriptionId":"SUBSCRIPTION_ID"},"version":"VERSION","lifetimeDays":7}'
```

On `ABORTED`, read the subscription again before deciding whether to renew. Cancel watches you no
longer need, including after a worker handoff:

```bash
agentplane rpc sessions CancelSubscription '{"sessionId":"YOUR_SESSION_ID","subscriptionId":"SUBSCRIPTION_ID"}'
```

Cancelling a watch does not cancel an Action or erase accepted notifications.
