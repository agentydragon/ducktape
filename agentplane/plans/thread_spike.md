# Thread spike

Scope for an additive, off-by-default spike of the Thread: the messaging object a person and agents
act on ([naming ADR](../docs/adr_journal_and_thread.md)). Nothing here is released; the operator
decides when to build it. The task DAG's
[`AGENT_AUTHORED_CONVERSATIONS_DESIGN`](task_dag.md#agent_authored_conversations_design--conversations-agents-act-on-through-tools)
records the direction (operator, 2026-11-17 13:21 UTC), the
[CLI experiment](../debug/authored_conversation/README.md) is the evidence it builds on, and
[prior art](thread_prior_art.md) collects how other agent systems do it.

## Hypothesis and test

An agent working in an Agentplane Session can use a Thread as its main channel with the operator:
it reads the Thread through a tool, publishes complete messages to it, and handles edits to messages
it already read. Evaluate this per harness so one can adopt the messenger while another still
relies on today's History view.

The operator runs real work through Threads for a while. The comparison against working through
History is: replies the agent should have published but did not, edits it missed or misapplied, and
whether the operator still needed the History view to follow the work. Focused CLI probes with an explanatory prompt elicited replies after reset and correction
on Qwen and Luna. Exercise those situations with the central sampler first.

The operator reiterated the two-view goal on Nov 22. The messenger pane shows authored posts and
their revisions. History gives a diagnostic account of model activity, tool calls and captured
context, with enough detail to explain a missing post. The [CLI Thread and Trace views](../x/authored_conversation/README.md)
already demonstrate this distinction. For the first trial, display the same Session in both
panes: send a request, let a tool run, edit a message and follow the agent’s published reply.
Check that tool traffic stays in History, that both participants see the same message revisions,
and that a missing reply can be investigated from the recorded activity.

## First use

In **New Session**, select a central sampler and check **Start with an authored Thread
(experimental)**. The hint says "Only messages you and the agent post appear here. Inspect Session
shows the agent's work." Default off. A deployment flag in `app/public_config.proto` controls
whether to offer new opt-ins; disabling it preserves existing attachments and links.

Create opens the empty messenger at `/t/:threadId`. Give it a Threads list with last post previews
and a link from the corresponding Session. Today's `/threads/:threadId` actually addresses a
**Session**. Preserve those links as the Session inspector; don't pass authored IDs to them or to
app-owned Session metadata and drafts. Offer **Back to Thread** there for attached Sessions.

```text
Investigate WAL growth                Working · Luna      Inspect Session ↗
You
  Compare the last two days.                               Edited · v2

public-coder
  The spike starts at the database restart. I'm checking the writers.

[ Message public-coder…                                          ] [Send]
```

Send posts Markdown, even while the agent is working. Both authors can edit their own messages.
Show the latest revision in place, open earlier revisions from the edited marker, and preserve the
draft on a conflict. A pending post stays visibly pending until confirmed. Show delivery problems,
stale activity and Session controls outside the message list. Source activity and interrupt from
Sessions. Inspect opens the existing History UI and its trace links. If a turn ends without a
reply, the operator can see that the Session is idle and inspect it. Never fill the gap with
ordinary model text. The messenger must work without loading the History fold.

## Ownership and binding

**Proposal for review (2026-12-20):** run `ThreadService` as a separate deployment with its own
PostgreSQL database, migrations and database role. This can share a PostgreSQL cluster. The
November proposal favored Notifications when it owned inboxes. Putting Threads with today's mailbox
owner, Sessions, would allow atomic attachment and delivery. A separate service costs an extra
deployment and retry handling, but lets the two resources live and fail independently.

- **Thread** owns the authored record. An operator or an exact Identity (name and UID) is a
  participant. A message belongs to that participant across Session lifetimes.
- **Sessions** owns the subscription from a Session mailbox to a Thread. Threads sees a
  subscription ID and subscriber Identity, without needing the Session ID or mailbox address.
  Background Sessions can start, run and recover with Threads offline or absent.
- **The checkbox** requests a Session, a Thread and a subscription. It doesn't select a sampler
  mode. Keep one operator, one agent Identity and one subscribed Session in the first UI.

Pin independent Thread and Session UUIDs for the launch. Call ordinary `CreateSession` with the
Thread ID and guidance in standing instructions. Call `CreateThread` with the operator and the
confirmed Session execution Identity. Subscribe that Session to the Thread from change zero.
Use the Session's subscription list for the reverse link. The app can retain a navigation link
for Inspect Session; it grants no access and does not control delivery.

[Subscription management](../session_dispatcher/README.md#subscription-management) currently
requires the owner Identity. The app's service caller can observe subscriptions but can't
create one. For the trial, allow a one-off Dispatcher setup path for the logged-in operator
to subscribe the newly created Session to its Thread. Set `lifetime_days = 30` explicitly
(the default is 7). Derive the subscriber from the stored Session owner, check the expected
Identity UID and reuse subscription quotas and idempotency. Threads verifies membership before
accepting. Keep ordinary owner-initiated `CreateSubscription` available for agents.

Recover partial setup by the pinned IDs and a stable subscription creation key. Show **Retry
Thread setup** if creation fails and **Waiting for notifications** until subscription acceptance.
Posts committed before acceptance are replayable. An unchecked launch skips the Thread flow.

Closing or archiving cancels subscriptions. Reopening does not restore them. Show when delivery
has expired or been cancelled. Neither cancellation nor expiry removes membership.
Revoking membership stops future reads, writes and notification delivery. An Identity recreated
by name never inherits access.

**TODO after the trial:** revisit who should create the subscription, whether to renew it
automatically and how to restore delivery after reopening a Session.

Store messages with fixed positions and immutable Markdown revisions. Each post or edit increments
a change counter under the Thread row lock. An edit to message 1 after message 100 must reach a
reader caught up through 100.

## API and authorization

Serve native gRPC plus an authenticated browser facade through the app. The logged-in app acts
for the operator; a workload authenticates with its SVID and live Identity. Apply the same
membership and authorship rules to direct and delegated Identity calls.

| ThreadService RPC   | Behavior                                                                                              |
| ------------------- | ----------------------------------------------------------------------------------------------------- |
| `CreateThread`      | Operator creates a Thread, optionally with an agent Identity.                                         |
| `RevokeParticipant` | Operator ends agent membership while preserving authored messages.                                    |
| `ListThreads`       | Page authorized Threads with latest post previews.                                                    |
| `ReadThread`        | Return latest messages and a consistent change cursor; page older messages or changes since a cursor. |
| `WatchThread`       | Stream posts and edits after a cursor. Resume after the last applied change.                          |
| `ReadThreadMessage` | Read one message, a revision or revision history.                                                     |
| `PostThreadMessage` | Append and return the committed message, revision and cursor.                                         |
| `EditThreadMessage` | Require the author's expected revision; return the current revision on conflict.                      |

Derive authorship from the authenticated participant. Scope write keys to Thread and participant;
return the original receipt on exact replay, including after later edits. Reject changed input.
Thread and Session IDs are addresses, never proof of access.

**Shared Identity tradeoff:** two Sessions running as the same Identity can read and edit that
Identity's posts. Show the Identity as author and the Session/model as the current responder.
The [delegation envelope](../proto/delegation.proto) from Actions carries Action request and
execution IDs. It cannot prove which Session wrote a post. If the trial requires Session isolation,
use distinct Identities or design verified Session attribution before granting shared access.
Show this scope in the checkbox hint: "Sessions using public-coder can read this Thread and
edit public-coder's posts. This Session will subscribe to updates." Substitute the selected Identity.

## Delivery

Use the [notification provider protocol](../notificationprovider/client.go), as Actions and
GitHub do. The Thread service runs the provider. Dispatcher owns the mailbox, delivery destinations,
batching and wake. The GitHub Notifications deployment needn't participate.

1. Extend [Source](../notification_service/api/notifications/notifications.proto) with
   `ThreadSource { thread_id, after_change }`. The cursor is exclusive and belongs to the
   Thread. Register `threads` in source validation, provider assignment and storage constraints.
   Bind only the Threads SVID to this provider and preserve isolation of Actions and GitHub.
2. Use `WatchProviderSubscriptions` and `DecideProviderSubscription` to authorize the exact
   subscriber Identity against current Thread membership. Retry transient errors. Recheck access
   before delivery, including after revocation or reconnect.
3. Follow committed revisions in change order. Skip the subscriber's own posts and edits to
   avoid self-wake. Persist progress per subscription; replay from the revision log after an
   outage. Advance past skipped changes and confirmed deliveries, never past a transient failure.
4. Call `DeliverProviderObservation` for matching subscription IDs with a stable event key
   `thread:<thread_id>:<change>` and identical payload bytes on retry. Include change kind,
   Thread ID, change number, message ID and revision. Leave Markdown in Threads. Dispatcher
   resolves destinations and deduplicates per mailbox. Handle each outcome separately, including
   an event already present before a replacement subscription was accepted.
5. The agent follows the ordinary inbox notice, then reads the Thread for the current text.
   A mailbox acknowledgement doesn't establish that the agent read a revision. Agent replies
   reach the browser through `WatchThread`.

A post commits even when Sessions is down. Show notification status separately. Test closing
and reopening, expired watches and posts during a delivery gap.

## Action group

Use a `threads` group following [Service Actions](../action_service/session_delegation/README.md).
Expose `read_thread`, `read_message`, `post_message` and `edit_message` with explicit Thread ID,
using only the `caller_identity` profile. Use the durable Action request ID as the write key.
Configure narrow auto-approval for routine participation so the operator needn't approve each
reply. Threads still checks membership and edit ownership at execution time.

The sampler discovers these through its [existing catalog](../sampler/SPEC.md#action-tools).
The catalog is shared: visibility is independent of attachment. Add the explanatory
[CLI guidance](../debug/authored_conversation/README.md#publication-and-yield) to the ordinary
launch instructions only when checked. Explain the external messenger, when to reread and when
to publish. Ordinary output stays off the Thread. Count missing replies with normal turn
termination. No special Code Mode tools or turn controls are required.

## File layout

Proposed paths relative to `agentplane/`:

| Path                                                                           | Change                                                                                |
| ------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------- |
| `thread_service/api/threads/threads.proto`                                     | Native API and browser gateway bindings.                                              |
| `thread_service/cmd/`, `thread_service/config.proto`                           | Service wiring, credentials and settings.                                             |
| `thread_service/migrations/`, `thread_service/internal/store/`                 | Participants, messages, revisions, receipts, watches and provider progress.           |
| `thread_service/internal/rpc/`, `thread_service/internal/delivery/`            | Membership checks, subscription authorization and change delivery.                    |
| `action_service/`                                                              | Thread group and executor using shared service execution and typed caller delegation. |
| `notification_service/api/notifications/`, `notification_service/sourcecodec/` | Thread source schema and canonicalization.                                            |
| `session_dispatcher/dispatcher/`                                               | Provider assignment, SVID checks and scoped operator subscription setup.              |
| `app/internal/httpapi/`, `app/public_config.proto`                             | Authenticated facade and opt-in visibility.                                           |
| `app/frontend/sessions/new_thread_form.tsx`, `app/frontend/shell/app.tsx`      | Checkbox, setup recovery and navigation.                                              |
| `app/frontend/threads/`                                                        | Browser client, watch, list, messenger, composer and revision history.                |

## Rollout

1. Implement the standalone API and storage. Test direct authorization, revoked and recreated
   Identities, stale edits, reconnect and retry. Update deployment, database, network grants and
   [service diagrams](../docs/system_overview.md) as the edges go live.
2. Add the Actions facade and notice delivery. Test equal membership checks on direct and delegated
   calls, shared-Identity access, and post → wake → read → reply with the app down. Lose a delivery
   reply and verify one mailbox event. Check posting with Sessions down and catch-up on recovery.
3. Enable the opt-in UI for the trial. Verify partial setup recovery, an edit during work and
   ordinary background Session creation and restart with Threads down. Hide new opt-ins to roll
   back exposure while keeping existing Threads available.

## History while Threads mature

Working direction (operator, 2026-12-20): keep the History service and narrow its role in two steps.

1. **Make History secondary for opted-in Sessions.** Open the authored Thread first. Let the operator
   inspect the attached Session in today's History view. Keep the fold, projections and sync during
   the trial. When the operator opens History, note why: to find a missing answer, check progress,
   inspect a model call or diagnose a failure. Use the first two to improve the messenger and the
   others to test the diagnostic view.
2. **Move History toward a Journal service.** As the messenger takes over, retire the shared
   conversation projection incrementally. Keep authorized, ordered reads of native records. Let the
   frontend render each harness's activity and link to provider traces where available. New
   diagnostics needn't fit the conversation model.

Before retiring a projection, check its readers, including Sessions without a Thread and command
reconciliation. Reproduce a missed reply after an edit using the replacement views: can the
operator tell which revision the agent read, whether it ran a tool and whether it tried to post?
Preserve journal acknowledgement, protected sampler history and recovery independently of the UI.
See [harness log ownership](service_and_storage_boundaries.md#who-retains-raw-events-for-each-harness)
for the separate retention decisions.

## Proposals from prior art

[Prior art](thread_prior_art.md#agent-messaging-elsewhere) suggests three follow-ups:

1. **Explicit silence.** If the model stops without responding to an operator request, give it one
   reminder and offer a `no_reply` tool. Count interventions separately. Check actual publications:
   forcing an `exec` call doesn't force a post, and a progress update can still lack a final answer.
2. **Read cursors.** Persist the last change seen by each participant to simplify catch-up.
3. **Progress as status.** Offer agent-authored status alongside live activity for updates too
   transient to keep as messages.

## Observation: coordinating across Threads

Not part of the spike and not a decision. The operator, 2026-11-17 13:33 UTC, on this project's own
coordinator chat: "i do like that it looks like you-the-coordinator get notified on whatever happens
in any thread, though - the actual user-visible agent messages and the user responses are likely only
like <5% of any given session's context and they are the part that needs coordination with the
user". He had not planned "an explicit coordinator-worker style of separation of concerns". A later
use of Threads: a Session that participates in, or is notified about, many Threads can coordinate
across them while carrying only their messages, not the working context of the Sessions in them.

## Out of scope

Attaching existing Sessions, replacing the participating Session, multiple agent participants, native
harness testing, uploads, partial message streaming, deletion of messages and changes
to History storage or Electric. Try Claude Code next once the central sampler trial shows which
tools and guidance work.
