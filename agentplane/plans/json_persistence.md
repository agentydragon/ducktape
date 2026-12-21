# Agentplane JSON persistence inventory

Source migrations declare **10 persisted JSONB columns across two stores**: nine in Notifications
and one in App. Dispatcher (migration 45) and MCP Edge (migration 8) retired theirs; their
rollback floors are in the [Dispatcher](../session_dispatcher/README.md#service-attribution-rollout)
and [MCP Edge](../mcp_edge/README.md#identity-storage-rollout) READMEs. This count covers persisted
columns, not temporary JSONB expressions. Status is tracked in
[`AGENT_JSON_PERSISTENCE`](task_dag.md#agent_json_persistence--preserve-agent-controlled-json).

## Staging type inventory

A read-only `pg_catalog` check at 2026-12-18 06:52 UTC found 25 `json` columns, the intended
type for opaque payloads, and the 10 `jsonb` columns below across all ten staging Agentplane
databases. It read column metadata only, no rows. It excludes JSON stored as `text` or `bytea`
and temporary query expressions such as `jsonb_to_recordset`. A Sampler-only recheck at
23:04 UTC after migration 0065 found seven `json` columns and no `jsonb` columns. The
typed recipe route adds four text columns.

### PostgreSQL `jsonb` columns (10)

| Database      | Table                                   | Column    |
| ------------- | --------------------------------------- | --------- |
| App           | `operator_browser_session`              | `payload` |
| Notifications | `github_commit_current`                 | `payload` |
| Notifications | `github_commit_event`                   | `payload` |
| Notifications | `github_commit_subscription_snapshot`   | `payload` |
| Notifications | `github_delivery`                       | `fact`    |
| Notifications | `github_delivery`                       | `payload` |
| Notifications | `github_mergeability_event`             | `payload` |
| Notifications | `github_pr_state_current`               | `payload` |
| Notifications | `github_pr_state_event`                 | `payload` |
| Notifications | `github_pr_state_subscription_snapshot` | `payload` |

## GitHub notifications — remaining payload work

Typed commit and PR observations ([migration 41](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/github_observer/migrations/notifications/00041_github_commit_observations.sql),
[migration 42](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/github_observer/migrations/notifications/00042_github_pr_observations.sql))
now carry comparisons and filters; staging has both.

- [ ] **Delivery retention, lower priority.** Replace the JSON null sentinel in
      `github_delivery.fact` with SQL NULL for no fact. Change both partial indexes and
      fanout predicates together. Keep the signed `github_delivery.payload` as opaque bytes
      if exact replay is needed. Existing JSONB cannot recover original bytes. Keep derived
      facts as JSON where needed and test escaped NUL, lone surrogates, redelivery and
      fanout after body expiry. Measure rewrite cost before touching retained bodies.
- Keep display and replay data in the two event payloads, `github_mergeability_event.payload`,
  `github_commit_subscription_snapshot.payload` and `github_pr_state_subscription_snapshot.payload`.
  Preserve immutable event and subscription-time values. Once predicates use typed columns,
  test plain JSON for externally authored content through every copy.

[Schema](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/github_observer/migrations/notifications/00036_baseline.sql) ·
[Commit comparison](../github_observer/internal/sources/github/state/commit.go) ·
[PR comparison](../github_observer/internal/sources/github/state/pr.go) ·
[Lifecycle reads](../github_observer/internal/sources/github/state/mergeability.go) ·
[Filters](../github_observer/internal/sources/github/filters/filters.go) ·
[Snapshots](../github_observer/internal/sources/github/publication/subscription.go) ·
[Retention](../github_observer/internal/sources/github/publication/fanout/retention.go) ·
[Delivery fanout](../github_observer/internal/sources/github/publication/fanout/deliveries.go)

## App — keep pending logins together

[Browser sessions](../app/internal/auth/session/store.go) read and merge
`operator_browser_session.payload` as a map keyed by generated OAuth state. Each attempt
contains a nonce, PKCE verifier and expiry. There is no per-attempt SQL lookup. Revisit a
child table keyed by session ID and state if independent expiry or consumption becomes
necessary. Preserve concurrent login attempts and one-time completion.

## Rollout and scope

For each change, add a new migration, support overlapping writers, backfill in bounded
batches and compare old and new reads before switching. Count missing and divergent values
without logging credentials or payloads. Retire old columns only after rollback readers
are gone. Add indexes for demonstrated query patterns.

The [storage inventory](../sampler/docs/effect_json_rollout.md#related-storage-cutovers)
tracks plain JSON, bytes and remaining text input risks separately. The task DAG records the
staging inventory for Policy references and Environment references; those checks do not establish
that all clients and supported rollback images are direct-only. The
[Policy trigger](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/policy_controller/internal/identitystore/migrations/00019_baseline.sql) still
casts a binding to JSONB when an old writer omits `binding_projection_supplied`. Keep that fallback
until the older writers and rollback images drain; then retire the fallback and verify opaque status
strings survive expiry updates. Notification publication uses
`jsonb_to_recordset` on a query argument. Neither declares a persisted JSONB column.
