# Agentplane JSONB cleanup

After [MCP migration 8](https://github.com/agentydragon/ducktape/pull/24277) and
[Dispatcher migration 45](https://github.com/agentydragon/ducktape/pull/24283) merged, the
source migrations declare **10 persisted JSONB columns across two stores**: nine in Notifications
and one in App. The earlier audit at `9423b7335a9e` counted 19 across four stores; migration 8
removes seven and migration 45 removes two. These merges update source code and add startup
migrations; source status and deployment status are tracked separately below and in
[`AGENT_JSON_PERSISTENCE`](task_dag.md#agent_json_persistence--preserve-agent-controlled-json).
This count covers persisted columns, not temporary JSONB expressions.
The typed GitHub fields below leave all nine Notification payloads available for replay.
Keep the App’s pending login attempts together.

## 1. Dispatcher — typed service attribution

[Migration 45](https://github.com/agentydragon/ducktape/pull/24283) removed the two
`service_attribution` columns. Staging SQL checks on 2026-12-12 confirmed v45, both columns
and both sync triggers absent, and both service proof constraints validated. The database
held 26,157 dispatches and 272 Sessions. Keep service attribution separate from the Session
execution Identity.

Only roll back to a binary that reads and writes typed proofs (v44 or newer).
See the [attribution checks](../session_dispatcher/README.md#service-attribution-rollout).

## 2. MCP Edge — typed Identity references

[Migration 8](https://github.com/agentydragon/ducktape/pull/24277) removed seven JSONB
columns from `external_connection`, `external_connection_grant` and `connection_enrollment`.
Staging SQL checks on 2026-12-12 confirmed v8, all seven columns and three sync triggers
absent, and all three Identity pair constraints validated. The single connection and all
three grants had UID pins. Three of four enrollments had caller UIDs. The fourth had
neither caller field populated, which the pair constraint permits. Only the active binding
holds a deletion claim.

Only roll back to a binary that uses the typed name and UID pairs (v7 or newer).
See the [Identity storage rollout](../mcp_edge/README.md#identity-storage-rollout).
These checks cover stored data. They do not exercise consent, exchange, rebind, claim
repair or unbind against staging.

## 3. GitHub notifications — move comparisons and filters out of payloads (9)

- [x] **Commit observations in source.** [Migration 41](../notification_service/migrations/notifications/00041_github_commit_observations.sql)
      projects provider ID, check App ID, name, status, conclusion, commit state and observation
      time on current rows. Status context already lives in `entity_key`. Events carry check
      status for completed-only filters. Triggers project payload-only writes before the
      resumable 500-row backfill. Verify rerun selection, retention and delivery on rollout.
- [x] **PR observations in source.** [Migration 42](../notification_service/migrations/notifications/00042_github_pr_observations.sql)
      uses stored generated columns for lifecycle state, head SHA, base ref, reviewer ID,
      review state and commit SHA. Both current rows and events carry the action. PostgreSQL
      rewrites these two small tables when adding the columns. Verify that initial snapshots
      and later delivery agree and a dismissed review cannot be revived by a stale poll.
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

[Schema](../notification_service/migrations/notifications/00036_baseline.sql) ·
[Commit comparison](../notification_service/internal/sources/github/state/commit.go) ·
[PR comparison](../notification_service/internal/sources/github/state/pr.go) ·
[Lifecycle reads](../notification_service/internal/sources/github/state/mergeability.go) ·
[Filters](../notification_service/internal/sources/github/filters/filters.go) ·
[Snapshots](../notification_service/internal/sources/github/publication/subscription.go) ·
[Retention](../notification_service/internal/sources/github/publication/fanout/retention.go) ·
[Delivery fanout](../notification_service/internal/sources/github/publication/fanout/deliveries.go)

## 4. App — keep pending logins together (1)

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
[Policy trigger](../policy_controller/internal/identitystore/migrations/00019_baseline.sql) still
casts a binding to JSONB when an old writer omits `binding_projection_supplied`. Keep that fallback
until the older writers and rollback images drain; then retire the fallback and verify opaque status
strings survive expiry updates. Notification publication uses
`jsonb_to_recordset` on a query argument. Neither declares a persisted JSONB column.
