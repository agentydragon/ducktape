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

1. **Check publication correctness on new inputs.** Compare source and
   emitted modules in fresh Node processes. Start with live cells, indirect
   writes, closures, throws and queued jobs. Reduce any accepted difference
   to a standalone regression. The [trust boundary](lean/operations/debug/plain_trust/README.md)
   includes parsing and scope resolution shared by both reads.
2. **Split a previously untested library.** Acorn, Marked and Zod are
   [existing controls](lean/integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles).
   Use a complete minified entry, a handwritten layout and a public client.
   Report source ownership separately from certification. Record the first
   blocker on the unchanged input and reproduce it independently.
3. **Close the gap between fixtures and publication.** Follow the
   [Operations priorities](lean/operations/PLAN.md#current-priorities) for
   staged verification, exchange checks and evidence for a finite caller.
   Grow the [feature ladder](lean/operations/FEATURE_LADDER.md#safe-layouts-still-to-certify)
   with a nearby unsafe control for each safe layout.
4. **Explain resource limits at the failing operation.** The
   [CLI](lean/operations/README.md#certified-startup) distinguishes an
   export mismatch, a missing proof, a source stop and exhausted machine
   fuel or time. Some internal limits still appear as missing semantics.
   For example, [string replacement](lean/EsmSplit/CoreJS/Runtime/ECMAScript/String/Replace.lean)
   reports its work limit through a model stop. Preserve the source range,
   operation and exhausted resource through the verdict.

Keep [host interaction](lean/operations/PLAN.md#deferred-work) separate.
Use the [acceptance audit](docs/acceptance_gaps.md) as a historical
inventory and verify each candidate against the current implementation.

### Browser follow-up

**Excalidraw smoke coverage.** Exercise post-startup locale, font-subsetting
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
