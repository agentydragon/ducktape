# Sampler effect JSON and recovery

December 4 and 10, 2026 — a tool printed executable bytes containing NUL. PostgreSQL rejected the result in `sampler.finish_nested` with `22P05` after the command ran. The next owner abandoned the unresolved work without replay. [Incident](../../debug/2026_12_12_staging_wedges.md#december-4-and-10--a-completed-effect-could-not-be-saved) · [Current schema](../migrations/00085_baseline.sql)

## What recovery needs

- Preserve opaque JSON in `sampler_intent.request_json` and `sampler_request_recipe.request_json`, the requests of sampling and compaction intents. Every other request, every intent result and every `sampler_interrupt` result is a binary message ([`executorintent`](../internal/executorintent/executor_intent.proto), [`intentrecord`](../internal/intentrecord/intent_record.proto)) in a `*_proto` column, holding opaque provider, tool and cell JSON as `bytes`; rows written before them keep their JSON. An intent or interrupt is unresolved while both of its result columns are NULL. JSON `null` can be a settled result. [`TestProviderResultEvidenceKeepsOpaqueJSON`](../internal/sessionstore/provider_attempt_test.go) checks escaped NUL and lone surrogates in a stored provider response.
- Keep scheduling and recovery independent of JSON decoding. Use typed kind, settlement presence and status, failure class, retry suppression and capacity deadline. Retry suppression can change after the result is written. Check [provider controls](../internal/sessionstore/provider_attempt_test.go) against their latest owner, including after a lost reply.
- A compatibility marker cannot recover a missing result. Check retained journal evidence. Older `jsonb` values can supply only normalized data. Never replay a command solely because persisting its outcome failed.

## Other callers

[Action settlement](../../action_service/internal/store/leases_integration_test.go) exercises opaque JSON. [History](../../history_service/internal/storage/store_integration_test.go) covers retained binary records. See [remaining input checks](../../plans/json_persistence.md) for text fields and webhook projections.
