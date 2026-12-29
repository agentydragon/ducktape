# Sampler effect JSON and recovery

December 4 and 10, 2026 — a tool printed executable bytes containing NUL. PostgreSQL rejected the result in `sampler.finish_nested` with `22P05` after the command ran. The next owner abandoned the unresolved work without replay. [Incident](../../debug/2026_12_12_staging_wedges.md#december-4-and-10--a-completed-effect-could-not-be-saved) · [Current schema](../migrations/00085_baseline.sql)

## What recovery needs

- Preserve opaque JSON in `sampler_intent.request_json`, `sampler_intent.result_json` and `sampler_interrupt.result_json`. Executor intents store binary [`executorintent`](../internal/executorintent/executor_intent.proto) `Request`/`Result` in `request_proto`/`result_proto` instead. An intent is unresolved while both result columns are NULL. JSON `null` can be a settled result. [`TestInterruptOutputRetainsRawJSON`](../internal/sessionstore/integration_test.go) checks escaped NUL and lone surrogates in both result copies.
- Keep scheduling and recovery independent of JSON decoding. Use typed kind, settlement presence and status, failure class, retry suppression and capacity deadline. Retry suppression can change after the result is written. Check [provider controls](../internal/sessionstore/provider_attempt_test.go) against their latest owner, including after a lost reply.
- A compatibility marker cannot recover a missing result. Check retained journal evidence. Older `jsonb` values can supply only normalized data. Never replay a command solely because persisting its outcome failed.

## Rollback boundary

The December 11 staging checks verified [effect migrations 37–39](https://github.com/agentydragon/ducktape/pull/23298), both typed constraints and removal of the three legacy columns. The [pending ID and kind](https://github.com/agentydragon/ducktape/pull/23353) had zero mismatches before [migration 46](https://github.com/agentydragon/ducktape/pull/23377) removed the old pending column.

Images requiring the old columns cannot serve these schemas. The dispatch fence was the [last pending reader](https://github.com/agentydragon/ducktape/pull/23369). Check [current rollback requirements](../SPEC.md#continuation-and-schema-compatibility) before selecting an image.

## Other callers

[Action settlement](../../action_service/internal/store/leases_integration_test.go) exercises opaque JSON. [History](../../history_service/internal/storage/store_integration_test.go) covers retained binary records. See [remaining input checks](../../plans/json_persistence.md) for text fields and webhook projections.
