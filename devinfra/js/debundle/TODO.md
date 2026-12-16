# Debundler — Open Work Items

Rust analysis pipeline work items: <rust_pipeline/TODO.md>.

## Active work queue

This file is the dispatch queue, not a design record or changelog. Detailed
plans and evidence live here:

- [Lean Operations](lean/operations/PLAN.md) tracks the behavior proof, the
  checks on emitted files and the [test inputs](lean/operations/PLAN.md#test-inputs)
  from individual moves through Excalidraw. Use that plan for checker work.
- <docs/selector_resolution.md> — how selectors resolve, and the measured reason
  the architecture is shaped that way.
- <plans/selector_language.md> — the remaining selector-language work.
- <plans/automated_spec_workflows.md> — single-input selector authoring and
  diagnostic workflows.

Planning hygiene: keep active dispatch order here. When a plan's core work is
complete, summarize only its remaining tail here instead of leaving the plan as
a second priority queue.

### Remaining dispatch order

**First: publication correctness.** Verify the fixes for the [four reproduced
failures](docs/acceptance_gaps.md#reproduced-at-the-normal-gate) together.
The [next Operations milestone](lean/operations/PLAN.md#next-milestone)
combines a move, a rename and callback reentry on the emitted graph.
Keep the minified Acorn, SemVer, D3 Shape, D3 Array and partial Zod splits
certified. Use the [browser-free milestone](lean/operations/PLAN.md#browser-free-milestone)
to extend startup coverage on Marked and recover whole source files on Zod.
Use the same audit for selector and Rust pipeline follow-ups.

**Explain refusals.** A long replacement template and an unsupported pattern
can both produce `unimplemented host function String.prototype.replace`.
Preserve the reason at the failing check and identify the source operation.
Distinguish an exhausted bound from missing semantics and a missing proof
of safe reordering. A refusal alone does not imply a move is unsafe.

1. **Single-input spec assistance.** Keep selector synthesis and repair
   diagnostics scoped to one configured input program and one exact spec.
   Prioritize correct edits and explicit skipped-candidate reasons. Proposed
   selector edits are proved by the shared structural resolver; diagnostics
   remain suggestions, and the author decides what to apply. Keep
   gate-before-write, atomic writes and dry-run reporting.
2. **Excalidraw smoke coverage.** Exercise post-startup locale, font-subsetting
   and file-system imports. Capture a representative editor state with
   `VisualPage.capture()` for PR review. See the [public corpus and current
   browser checks](excalidraw/README.md).
3. **Remaining selector authoring gaps.** Follow the selector diagnostics above
   and minimizer work below. Keep near-miss ranking heuristics distinct from
   boolean backtracking.

### Automation product flows over the solver

Design and milestones: <plans/automated_spec_workflows.md> — single-input
selector synthesis, diagnostics and reviewed edits. Every candidate is scoped
to one exact source/spec pair and held to the interactive budget in
<docs/selector_resolution.md> § Interactive budget.

1. **Selector diagnostics.** Sharper first-mismatch reasons for `no_match`'s
   `nearest_unclaimed`: the first unmatched item of a multi-declaration range,
   the first incompatible identifier binding or sub-expression, a
   parameter-pattern mismatch, and list-hole binding spans; and near misses
   for multi-statement templates. Outcomes also do not yet record name-pin debt
   annotated with `note:`, or `alpha_all` readable names that are free
   references rather than local binders.
2. **Selector-debt ranking improvements.** Extend `debundle spec selector-debt`
   with source-aware ranking for multi-statement windows and "stable literal by
   value" candidates. Prefer output that can feed the patch-plan dry-run.
3. **Cross-module binding groups.** All captures listed under one
   `source_matches[]` entry's `bindings[]` list belong to the module containing
   that selector. Declarations present only in its `match:` context are not part
   of that ownership. Design a form for listed captures from one matched context
   to land in different modules, without repeating the selector body.
4. **Explain remaining reference contradictions.** Infeasible groups now
   report ownership witnesses from original candidate domains when available.
   For groups that need reference propagation to explain the failure, retain
   premises with domain reductions before attributing a smaller conflict.
   Assumption-core localization remains rejected for its measured cost
   (<docs/selector_resolution.md> § Unsatisfiable programs).

### Test infrastructure

1. **Ground selector-stabilization skill fixtures.** Add tested, anonymized
   fixtures for the common anchor-choice cases of the `debundle_stabilize`
   playbook so its guidance is executable rather than only prose.

### Read-off minimizer polish

1. **Dogfood-apply on the private downstream repo.** Run `synthesize-selectors --apply` on
   the real spec to convert the large set of fragile name-pins into robust
   `source_match` selectors, review for over-pin, and PR the beneficial ones.
   Revert any converted selector whose `match` block is >40 lines and has <=2
   holes back to a name pin. Keep pin-compatible with the released debundler
   expected by the downstream corpus validation flow, regenerate goldens, and
   re-measure selector debt after each batch.
2. **Undo-log alpha bindings in the matcher.** `selector_match`'s `Bindings`
   (a stack of `AlphaScope` frames of `HashMap`s) is cloned to snapshot before
   each backtracking alternative. If fresh profiles of whole-spec
   `synthesize-selectors --apply` show that cloning hot, replace
   clone-on-snapshot with an undo log and switch the maps to `FxHashMap`.
3. **Skip neighbor-borrowed uniqueness.** When a candidate's uniqueness comes
   only from a non-target neighbor (the target's own body fully holed, a
   neighboring declaration pinned), skip it with a reason instead of reporting
   `would_change`. Key the check on that property, not on selector length:
   neighbor-borrows as short as two lines slip under the >40-line over-pin
   heuristic.
4. **Say why a `--candidates N` menu is short.** `synthesize-selectors
--candidates N` returning one candidate does not say whether only one anchor
   exists or the menu is not enumerated for that shape (seen on an empty
   `class X extends Y {}`). Distinguish the two in the JSON.

## Deferred architecture decisions

- **Serialization for generated spec types.** Check whether protobuf-aware
  serialization can replace `spec_wire_serde_enums` in `BUILD.bazel` while keeping
  authored YAML and JSON field presence, unknown-field rejection and snake_case
  names. Test schema-derived diagnostic spellings for `ReentryFreeOperation` and
  `InitializerExternalEffects` before removing their Strum `Display` derives.
