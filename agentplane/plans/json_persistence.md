# Agentplane JSONB cleanup

After [MCP migration 8](https://github.com/agentydragon/ducktape/pull/24277) and
[Dispatcher migration 45](https://github.com/agentydragon/ducktape/pull/24283) merged, the
source migrations declare **10 persisted JSONB columns across two stores**: nine in Notifications
and one in App. The earlier audit at `9423b7335a9e` counted 19 across four stores; migration 8
removes seven and migration 45 removes two. These merges update source code and add startup
migrations; source status and deployment status are tracked separately below and in
[`AGENT_JSON_PERSISTENCE`](task_dag.md#agent_json_persistence--preserve-agent-controlled-json).
This count covers persisted columns, not temporary JSONB expressions.
The next persisted-data work is in GitHub notifications. Keep the App's pending login attempts
together.

## 1. Dispatcher — roll out merged rollback-storage removal (2)

Implementation merged in [#24283](https://github.com/agentydragon/ducktape/pull/24283), which
adds migration 45 to drop both `service_attribution` columns, compatibility triggers, legacy checks
and conversion functions. Keep the typed proof constraints and independent Session execution
Identity. The staging rollout and pending postflight are recorded in
[`AGENT_JSON_PERSISTENCE`](task_dag.md#agent_json_persistence--preserve-agent-controlled-json).

- [ ] Verify that no supported rollback image predates the typed-proof
      reader/writer (v44 minimum) and the
      [attribution checks](../session_dispatcher/README.md#service-attribution-rollout) find zero
      missing or divergent proofs. Migration 45 independently repeats the data preflight; it does
      not inspect deployed or supported image versions.
- [ ] Complete the SQL postflight and verify version 44 startup and typed reads against the upgraded
      schema.

## 2. MCP edge — roll out merged rollback-storage removal (7)

[Migration 7](../mcp_edge/README.md#identity-storage-rollout) moves the active binding, original
grant and pending consent to typed Identity name and UUID pairs. Only the active binding holds
a deletion claim. The staging inventory on 2026-12-12 found no legacy ServiceAccount records.

Implementation merged in [#24277](https://github.com/agentydragon/ducktape/pull/24277), which adds
migration 8 to remove seven JSONB columns. The staging rollout and pending postflight are recorded
in [`AGENT_JSON_PERSISTENCE`](task_dag.md#agent_json_persistence--preserve-agent-controlled-json).

- [ ] Verify that every supported rollback binary uses the typed name and
      UID pairs; v7 is the oldest supported version after this gate. Migration 8 locks all three
      tables and refuses to drop data if any of the three JSONB Identity documents differs from its
      typed pair, any of the four retired caller fields holds legacy consent, or a document equality
      or typed pair completeness constraint is absent or unvalidated. It does not inspect deployed
      or supported image versions. It drops `external_connection`'s `bound_identity`, `bound_caller` and
      `legacy_bound_caller`, `external_connection_grant`'s `original_identity` and `original_caller`,
      and `connection_enrollment`'s `caller_identity` and `caller`, plus the equality checks, legacy
      caller checks, compatibility functions and triggers. It keeps all three typed pair constraints.
      After rollout, verify exchange, rebind, consent history, claim repair and unbind on the upgraded
      schema.
- [ ] Complete the SQL postflight before marking the migration complete.

## 3. GitHub notifications — move comparisons and filters out of payloads (9)

- [ ] **Commit observations.** Extract provider ID and check app ID (bigint), check name,
      status and conclusion or commit status context and state, plus observed time
      (timestamptz) from `github_commit_current.payload`. Reuse the existing head SHA and
      entity key. Project check status on `github_commit_event` for completed-only filters.
      Test legacy key aliases, missing app ID fallback, rerun selection, retention cutoff and
      equivalent REST/webhook observations with different timestamps or URLs.
- [ ] **PR observations.** Extract state, action, head SHA and base ref for lifecycle rows
      and reviewer ID, review state and commit SHA for reviews from `github_pr_state_current.payload`.
      Reuse entity ID. Project action on `github_pr_state_event` for filters. Verify close,
      reopen, dismissal and stale review handling. A changed reviewer login or review body
      alone must not advance the sequence. Compare initial snapshots and subsequent fanout.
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
[Retention](../notification_service/internal/sources/github/publication/fanout/ingest.go) ·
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
