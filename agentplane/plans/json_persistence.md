# Agentplane JSONB cleanup

Source audit on 2026-12-12 at `9423b7335a9e`. The migrations declare **19 JSONB columns**
across four stores. This counts nullable and retired columns, regardless of row count.
Start with Dispatcher and MCP. Both have small, fixed records whose invariants currently
depend on Go decoding. GitHub has the most SQL reaching into documents.

## 1. Dispatcher — enforce attribution in PostgreSQL (2)

- [ ] Replace `dispatch.service_attribution` and `session.service_attribution` with a service
      actor SPIFFE ID (text) and an optional delegation tuple (Identity name, Identity UUID,
      Action request UUID and execution UUID). Constrain the tuple to be complete and require
      the actor when present. A service acting directly has only the SPIFFE ID.
- [ ] Preserve the existing exclusion with actor/creator Identity and Pod attribution.
      Session execution Identity is independent. Backfill from recorded proofs, never from
      today's Identity lookup. Report incomplete records before enforcing constraints.
- [ ] Round-trip direct service, delegated service, workload and absent attribution through
      dispatch and Session reads. Reject mixed and partial proofs. Verify a lost reply and
      retry return the original attribution.

[Schema](../session_dispatcher/migrations/dispatcher/00042_baseline.sql) ·
[Go validation and decoder](../session_dispatcher/internal/store/service_attribution.go)

## 2. MCP edge — retire rollback storage (7)

[Migration 7](../mcp_edge/README.md#identity-storage-rollout) moves the active binding, original
grant and pending consent to typed Identity name and UUID pairs. Only the active binding holds
a deletion claim. The staging inventory on 2026-12-12 found no legacy ServiceAccount records.

- [ ] After the rollback window, verify the typed pairs match the three retained Identity
      documents and the four retired caller fields remain empty. Drop `external_connection`'s
      `bound_identity`, `bound_caller` and `legacy_bound_caller`, `external_connection_grant`'s
      `original_identity` and `original_caller`, and `connection_enrollment`'s `caller_identity`
      and `caller`. Remove the compatibility functions and triggers. Verify exchange, rebind,
      consent history, claim repair and unbind on the upgraded schema.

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
tracks plain JSON, bytes and remaining text input risks separately. The [Policy trigger](../policy_controller/internal/identitystore/migrations/00019_baseline.sql)
still casts a binding to JSONB when an old writer omits `binding_projection_supplied`.
After those writers drain, retire the fallback and verify opaque status strings survive
expiry updates. Notification publication uses
`jsonb_to_recordset` on a query argument. Neither declares a persisted JSONB column.
