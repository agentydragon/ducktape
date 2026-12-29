# App TODOs

- [ ] Share and incrementally maintain PolicyService’s watches: each open stream currently rereads
      its whole catalog from PostgreSQL on every revision. Preserve authorization and stale-data fencing.
- [ ] Decide whether Environment presets are durable Environment metadata or app-owned creation and
      Session configuration. The Environment service stores the preset label and the app resolves Session
      defaults from it; preserve that behavior until the ownership and replacement data flow are settled.
- [ ] Investigate generated HTTP clients and reusable per-language reducers for protobuf watches.
      EnvironmentService clients repeat route spelling and snapshot, upsert and removal assembly;
      preserve authentication, cancellation, stream errors and reconnect behavior.

## Console capability scope

- [ ] Decide whether KubeVirt console access remains an app-owned browser capability or needs a
      backend API for non-app callers. Establish the intended callers and authorization boundary
      before introducing a shared capability; the current app route is in
      [`internal/environments/console.go`](internal/environments/console.go). A browser-facing streaming adapter may
      stay in the app either way; it does not decide who owns backend console access.

## Session and Environment listings

- [ ] Revisit Environment-filtered Thread listing with
      [`SESSION_HISTORY_PRESENTATION`](../plans/task_dag.md#session_history_presentation--represent-sessions-without-a-required-environment),
      once the central Session and principal/attachment contracts in the
      [Session and Environment model](../plans/session_environment_model.md#two-relationships-one-session)
      are reviewed. The browser joins Dispatcher Sessions with paged App metadata, counts archived
      Threads locally, and watches History summaries for the selected Threads. Design bounded
      pagination and counting for the selected Session and Environment relationships, preserving
      exact Environment UID attribution and each service's ownership.
