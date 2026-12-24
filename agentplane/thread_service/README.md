# Authored Threads

The [Thread API](api/threads/threads.proto) stores operator and agent messages independently
of model context, History and Session lifetimes. This binary is not deployed yet.

`//agentplane/thread_service/cmd:thread-service` reads [settings](config.proto) from
`AGENTPLANE_THREAD_SERVICE_CONFIG_FILE` and the PostgreSQL URL from
`AGENTPLANE_THREAD_SERVICE_DATABASE_URL`. Startup and `--migrate-only` use the same embedded
Goose migrations. The serving SVID is `spiffe://agentplane/threads`. The app SVID represents
the operator and alone can create Threads and revoke membership. Workload SVIDs resolve through
PolicyService. Actions can delegate an exact live Identity for the four participation methods.
A Thread has at most one agent Identity; all its Sessions share authorship and edit rights.

Use a fresh UUID for creation and keep it on retry. Posts and edits require a stable key per
participant and Thread (up to 200 bytes); bodies are nonblank Markdown up to 32 KiB. A retry
returns the original revision. An edit requires the current revision and preserves position.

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

The optional `dispatcher` settings enable the `threads` notification provider. Configure a
target, mTLS from the Threads SVID to the Session Dispatcher SVID and a reconciliation timeout.
Deploy Dispatcher support before enabling the provider or issuing Thread subscriptions.

The [shared provider client](../subscriptions/notificationprovider/client.go) reconciles subscriptions on
assignment, reconnect and its ten-second refresh. Allow for mailbox batching and wake after
that. Each subscription starts after its requested change and advances through revisions in
order, skipping the subscriber's own posts and edits. Each delivery carries the Thread and
message IDs, revision, change number and event kind. Markdown stays in Threads. A lost receipt
replays the same event key and payload until Dispatcher confirms a settled outcome.

Threads can still serve the messenger while Dispatcher is down. Closing the Session cancels
the subscription; expiry and cancellation leave Thread membership intact. TODO after the trial:
revisit operator setup, renewal and delivery after reopening.
