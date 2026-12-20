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
Watchers poll the durable log at the configured interval when caught up, rechecking admission
and membership each page. The lease bounds idle streams across releases.
