# Authored Threads

The [Thread API](api/threads.proto) stores operator and agent messages independently
of model context, History and Session lifetimes. [Staging workload and database](../../cluster/cdk8s/agentplane/threads.py) · [Launch flag](../../cluster/cdk8s/agentplane/staging_config.py) · [Messenger](../frontend/SPEC.md#authored-threads)

`//agentplane/thread_service/cmd:thread-service` reads [settings](config.proto) from
`AGENTPLANE_THREAD_SERVICE_CONFIG_FILE` and the PostgreSQL URL from
`AGENTPLANE_THREAD_SERVICE_DATABASE_URL`. Startup and `--migrate-only` use the same embedded
Goose migrations. The serving SVID is `spiffe://agentplane/threads`. The app SVID represents
the operator and alone can create Threads and revoke membership. Workload SVIDs resolve through
PolicyService. The actors `service_delegation` names, staging's Action Service, can delegate an exact live
Identity for the Action methods.
A Thread has at most one agent Identity. All its Sessions share authorship and edit rights.
MCP Edge and Central Sampler call Threads directly under the agent Identity.
[Actions](api/threads.proto) expose `ListThreads`, `ReadThread`, `ReadThreadMessage`,
`PostThreadMessage` and `EditThreadMessage`. Writes take an `idempotency_key` from the caller.
[Action provenance](../proto/delegation.proto) identifies the request and execution, without proving
which Session authored the message.

With `policy_namespace` configured, a current [Threads admin grant](../policy/SPEC.md#admin-grants)
gives a delegated Action the operator's read scope: it can list and read across Threads, including
operator-only Threads. The call must come from the Action Service with Action provenance. An
`admin {threads}` Action posts as the operator and may edit only operator-authored messages. Each
revision it writes keeps the Action's request and execution IDs. The App keeps its lifecycle
permissions. Reads of Identity bindings do not require
permission to watch workload-only bindings.

For an agent Thread, send `agent.uid` to `CreateThread` and `RevokeParticipant`. A supplied
`agent.name` must match. Omit `agent` entirely to create an operator-only Thread.
Creation resolves the UID through the current PolicyService Identity view and saves the
name for attribution. A missing or stale view cannot establish a new binding. Creation
retries and revocations use the retained binding even after Identity deletion. Recreating
the same name grants no access, and retrying creation never restores revoked membership.
The stored binding and response include both fields.

Operators use `SetThreadClosed` with the observed lifecycle version. Close and Reopen apply to
everyone, without checking or interrupting a Session. A closed Thread remains readable and
rejects new messages and edits with `FAILED_PRECONDITION`. Exact retries of committed writes
still return their original receipts. Lists and inventory watches omit closed Threads unless
`include_closed` is set. Individual watches with `include_thread` report lifecycle changes even
when no messages changed.

Use a fresh UUID for creation and keep it on retry. Posts and edits require a stable key per
participant and Thread (up to 200 bytes); bodies are nonblank Markdown up to 32 KiB. Exact retries
return the original revision. Changed input with the same key fails. An edit requires the current revision and preserves position.

`WatchThreads` follows the newest caller-visible Threads in `ListThreads` order. Subscribe with
a larger limit to expand the window. Stage the opening upserts until `caught_up`, then apply changes
at each checkpoint. A removal can mean loss of membership or displacement by newer activity.
Order by `last_activity_at` and Thread UUID, both descending; change numbers are local to a Thread.

Read the newest page with `ReadThread`. Page backward by the oldest position. Start `WatchThread`
after the snapshot's last change; resume after the last applied change on EOF. Merge by message ID
and retain the highest revision. For incremental reads with `after_change`, advance by the last
returned change, not the head of a partially read log. Pages default to 20 and cap at 100.
A caught-up watcher waits for a PostgreSQL notification naming its Thread, which each message
commit and revocation sends, or for a LISTEN reconnect. It then rechecks admission and membership
and reads the log again. The lease bounds idle streams across releases.
With `include_thread`, the service also sends a Thread checkpoint after initial catch-up and
after changes, including revocation without a message. Browser access is operator-only.

## Session delivery

The [launch instructions](../frontend/environments/environment_page.tsx) tell the agent when to
read, post and edit. [Setup](../frontend/thread_sessions/attachments.ts) pins separate
Session and Thread IDs, confirms the owner UID and retries creation and
[subscription](../controlplane/session_dispatcher/README.md#subscription-management)
without recreating the Session. Attachment controls delivery. Membership controls access.

The optional `dispatcher` settings enable the `threads` notification provider. Configure a
target, mTLS from the Threads SVID to the Session Dispatcher SVID and a reconciliation timeout.
Deploy Dispatcher support before enabling the provider or issuing Thread subscriptions.

The [shared provider client](../subscriptions/notificationprovider/client.go) reconciles subscriptions on
assignment, reconnect and its ten-second refresh. Allow for mailbox batching and wake after
that. Each subscription starts after its requested change and advances through revisions in
order, skipping the subscriber's own posts and edits. Each delivery carries the Thread and
message IDs, revision, change number and event kind. Markdown stays in Threads. [Delivery](internal/delivery/provider.go)
rechecks membership before each send. A lost receipt replays the same
`thread:<thread_id>:<change>` key and payload until Dispatcher confirms a settled outcome.
Close and Reopen have their own ordered lifecycle versions. A transition is recorded with
the message prefix it follows. Delivery reconciles both counters and publishes `thread_closed`
and `thread_reopened` with stable keys `thread:<thread_id>:lifecycle:<version>`, even when
both happened between refreshes. Their `change` is that prefix, not a new message or edit.
An inbox acknowledgement cannot prove the agent read that revision.

Threads can serve the messenger while Dispatcher is down. Closing the Session cancels the
subscription. Expiry and cancellation preserve membership. Reopening alone can leave a
[delivery gap](../x/feedback/thread_feedback.md#2026-12-22--open-bug-a-follow-up-went-unnoticed-after-session-closure).
