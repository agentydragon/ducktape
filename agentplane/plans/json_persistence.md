# Preserve caller-controlled input

[`AGENT_JSON_PERSISTENCE`](task_dag.md#agent_json_persistence--preserve-agent-controlled-json) · [Storage rules](../AGENTS.md) · [Sampler failure and regression tests](../sampler/docs/effect_json_rollout.md)

## Check the text boundaries

Trace each field from admission through storage, retry and readback. Test literal NUL separately from the six characters `\u0000`. Valid UTF-8 can contain NUL. For opaque JSON also test escaped NUL and lone surrogate escapes. Protobuf strings can carry NUL but cannot represent a lone surrogate.

| Path                                                                                                                                  | Check                                                                                          |
| ------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------- |
| [Action request and decision](../action_service/migrations/actions/00025_baseline.sql)                                                | Title, description, decision note and idempotency keys independently of the execution profile. |
| [Policy receipts](../policy/internal/identitystore/policies.go) and [Identity create](../policy/internal/identitystore/identities.go) | Receipt keys and Identity description. Confirm keyed retry returns the original object.        |
| [Sandbox template lookup](../controlplane/environments/internal/recordstore/templates.go)                                             | Test the template reference from Sandbox creation through UID lookup.                          |
| [MCP enrollment](../mcp_edge/internal/authserver/authorize.go) and [Connection rename](../mcp_edge/internal/connections/service.go)   | Client name, OAuth state and trimmed display name independently of stored client metadata.     |
| [Dispatcher mailbox](../controlplane/session_dispatcher/internal/store/mailbox.go)                                                    | Message body and sender receipt key separately from binary provider events.                    |

Require deterministic coverage of exact readback or explicit rejection at the typed boundary before persistence. For schema changes use new migrations, compatible overlapping writers and bounded backfills. Compare missing or divergent values by count only. Verify rollback and old-reader retirement before removing a representation.

## GitHub deliveries

[Pending delivery tests](../github_observer/internal/sources/github/publication/fanout/github_ingest_integration_test.go) already cover ordered publication after body expiry. Verify escaped content from [fact projection](../github_observer/internal/sources/github/facts/project.go) to [fanout](../github_observer/internal/sqlcdb/fanout_deliveries.sql) after raw-body expiry. Include externally authored titles and bodies. Check retained event, current state and subscription-time snapshot independently. Keep [typed projections](../github_observer/docs/architecture.md#shared-github-state) separate from exact replay.

Reuse coverage for [signed bytes, redelivery and expiry](../github_observer/internal/sources/github/publication/fanout/github_ingest_integration_test.go) and [check names through polling and late snapshots](../github_observer/internal/sources/github/publication/fanout/github_commit_integration_test.go).

**Deferred.** Replace the [legacy JSON null marker](../github_observer/README.md#github-event-retention) with SQL NULL for no fact. Coordinate `github_delivery.fact_json` nullability, [both partial indexes](../github_observer/migrations/notifications/00063_baseline.sql) (`ix_delivery_json_event`, `ix_delivery_json_match`), fanout predicates and rollback readers. Preserve receipt deduplication and skip marker-only receipts. Measure rewrite cost before changing retained rows.

## Browser login

Revisit a child table keyed by session ID and state only if login attempts need independent expiry or consumption. Preserve concurrent [pending attempts](../app/internal/auth/session/store.go) and one-time completion.
