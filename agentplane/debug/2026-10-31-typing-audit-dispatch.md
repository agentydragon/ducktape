# Agentplane typing audit

Scan Agentplane for stringly control flow that an existing or idiomatic concrete type should carry.
Originated in review of PR #13428 (merged; its `agentplane/x/central_sampler` code no longer exists).

## Pinned inputs

- Devel: `30d01a2b9c51db28bc978d2b8df4bce8818eac93`; tracked `agentplane/**`.
- The original 2026-10-31 audit used `3531546cee7b2d8344a072288854ad13dfd2bbbc`. Every finding was re-checked at the pinned sha by reading source and `git grep`; fixed findings and findings whose code is gone were dropped. No runtime proof.

## Assignments

- `devel_agentplane_typing_services`: every Agentplane path except the runtime/UI paths below; findings use `DEV-S` IDs.
- `devel_agentplane_typing_runtime_ui`: `env`, `x`, `native`, `proto`, `system_tests`, `testing`, and `app/frontend`; findings use `DEV-R` IDs.

## Review criteria

Prefer existing generated/proto/SDK enums, named types/constants and typed variants over repeated domain strings, untyped maps driving decisions, silent assertions/defaults, duplicated schemas and invalid optional combinations. Preserve legitimate open external payloads, raw evidence, unknown variants, nulls, integer precision, and distinct request/process outcomes.

Reports record priority, confidence, file evidence, causal path, fix, validation and wire/storage implications. They are source audits.

- [Devel services](2026-10-31-agentplane-typing-services.md)
- [Devel runtime and UI](2026-10-31-agentplane-typing-runtime-ui.md)
