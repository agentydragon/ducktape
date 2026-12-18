# Debundler — Open Work Items

## Active work queue

This file is the dispatch queue, not a design record or changelog. Detailed
plans and evidence live here:

- [Lean Operations](lean/operations/PLAN.md) tracks the behavior proof, the
  checks on emitted files and the [test inputs](lean/operations/PLAN.md#test-inputs)
  from individual moves through complete libraries. Use that plan for checker work.
- <docs/selector_resolution.md> — how selectors resolve, and the measured reason
  the architecture is shaped that way.
- <plans/selector_language.md> — the remaining selector-language work.

Planning hygiene: keep active dispatch order here. When a plan's core work is
complete, summarize only its remaining tail here instead of leaving the plan as
a second priority queue.

### Remaining dispatch order

**First, check publication correctness for plain libraries.** Follow the
[Operations priorities](lean/operations/PLAN.md#current-priorities). Look for
accepted splits that change observable effects, extend the [feature ladder](lean/operations/FEATURE_LADDER.md)
and fix refusals of safe layouts. Rerun the [complete minified workloads](lean/integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles),
including Marked. Extend [Zod recovery](lean/integration/library_splits/zod/MULTIFILE_LAYOUT.md)
and try an unseen library. Keep [host interaction](lean/operations/PLAN.md#deferred-work)
separate. Use the [acceptance audit](docs/acceptance_gaps.md) for selector follow-ups.

**Explain refusals.** A long replacement template and an unsupported pattern
can both produce `unimplemented host function String.prototype.replace`.
Preserve the reason at the failing check and identify the source operation.
Distinguish an exhausted bound from missing semantics and a missing proof
of safe reordering. A refusal alone does not imply a move is unsafe.

1. **Excalidraw smoke coverage.** Exercise post-startup locale, font-subsetting
   and file-system imports. Capture a representative editor state with
   `VisualPage.capture()` for PR review. See the [public corpus and current
   browser checks](excalidraw/README.md).

### Selector outcome diagnostics

Resolver outcomes for one exact source/spec pair (<SPEC.md> § Input and spec
scope), held to the interactive budget in <docs/selector_resolution.md>
§ Interactive budget.

1. **Selector diagnostics.** Sharper first-mismatch reasons for `no_match`'s
   `nearest_unclaimed`: the first unmatched item of a multi-declaration range,
   the first incompatible identifier binding or sub-expression, a
   parameter-pattern mismatch, and list-hole binding spans; and near misses
   for multi-statement templates. Outcomes also do not yet record name-pin debt
   annotated with `note:`, or `alpha_all` readable names that are free
   references rather than local binders.
   Truncated `ambiguous` results should still show useful differentiators;
   `duplicate_claim` should distinguish binding-group collapse, cross-module
   group support and genuine ownership conflicts.
2. **Cross-module binding groups.** All captures listed under one
   `source_matches[]` entry's `bindings[]` list belong to the module containing
   that selector. Declarations present only in its `match:` context are not part
   of that ownership. Design a form for listed captures from one matched context
   to land in different modules, without repeating the selector body.
3. **Explain remaining reference contradictions.** Infeasible groups now
   report ownership witnesses from original candidate domains when available.
   For groups that need reference propagation to explain the failure, retain
   premises with domain reductions before attributing a smaller conflict.
   Assumption-core localization remains rejected for its measured cost
   (<docs/selector_resolution.md> § Unsatisfiable programs).

## Deferred architecture decisions

- **Serialization for generated spec types.** Check whether protobuf-aware
  serialization can replace `spec_wire_serde_enums` in `BUILD.bazel` while keeping
  authored YAML and JSON field presence, unknown-field rejection and snake_case
  names. Test schema-derived diagnostic spellings for `ReentryFreeOperation` and
  `InitializerExternalEffects` before removing their Strum `Display` derives.
