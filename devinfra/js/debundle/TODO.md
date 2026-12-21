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

Start with a fixed source, authored owners and ordered requests. A strict
success must certify the installed files. Keep a native client and a nearby
unsafe control for every new rule. The [architecture](lean/ARCHITECTURE.md)
and [proof map](lean/PROOF_MAP.md) identify the checks to extend.

1. **Find wrong results on accepted splits.** Source and output share
   [parsing, binding resolution and lowering](lean/operations/debug/plain_trust/README.md).
   Compare them independently in fresh Node processes. Start with a saved
   closure that writes through an alias, throws and leaves a queued reader.
   Check identity, value and job order. Reduce the first difference to a
   public regression and block the affected path until it is fixed.
2. **Check the lifetime of host assumptions.** Exercise an intrinsic patched
   inside a startup call. Read it before and after, directly and through
   aliases. Trace [which assumptions the checker can still use](lean/plans/design_review.md#c-world-interface).
   Require the actual changed lookup, a justified independent proof or
   refusal. The current syntax filter alone cannot settle this question.
3. **Extend initializer coverage from real refusals.** The [four primitive layouts](lean/operations/fixtures/cli/arithmetic_primitives/)
   now guard number and string operations, calls and writes. Use the next
   missing expression from a complete input to extend the [shared proof](lean/operations/ALGORITHM.md#composition-of-exact-rows).
   Check the reached operands in each order and pair the split with an
   unsafe control.
4. **Certify the full editor.** [Excalidraw](lean/integration/excalidraw/README.md#browser-smoke)
   has two independent blockers. Check Window property membership against a
   browser, then follow the next source stop. Separately isolate the first
   missing all-outcomes proof for the fixed layout. Require a normal startup
   certificate and run drawing and undo on that certified tree.
5. **Try a new complete library.** The [nine strict examples](lean/integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles)
   are controls. Try a complete minified Immer entry. Call `produce` with
   a nested update and check that the original is intact and an untouched
   branch keeps its identity. Author the upstream layout, report source recovery
   separately from certification and reproduce any blocker on a synthetic
   input. [Lodash](lean/integration/library_splits/lodash/README.md) still
   needs implementation-defined function text for strict startup.
6. **Check a second stateful client.** The [held reader](lean/operations/PLAN.md#after-startup-a-stateful-caller)
   already covers one sequence. Reuse its proof on a different installed
   split with a saved callback and an intervening write. Check each result
   and the state after a throw. Require success on the source and transfer
   to the reinstalled output before reporting that specific claim.
7. **Make selector failures actionable.** Start with the first conflicting
   capture in a multi-statement template. Show its source span and the
   competing owners for the same input in the [diagnostics](#selector-outcome-diagnostics).
   Compare the Lean result with the [resolver oracle](lean/selector_oracle/README.md)
   and keep the interactive budget. The author chooses the fix.
8. **Identify exhausted resources.** Carry the source site, operation and
   limit through the [verdict](lean/operations/README.md#certified-startup).
   Start with [string expansion and Proxy dispatch](lean/TODO.md#implementation-limits-that-can-block-a-certificate).
   Distinguish exhaustion, unsupported semantics and a real throw.
9. **Measure scaling on changed orders.** Vary shared prefix length, crossings
   and live receivers independently. Include a late refusal. Count row
   evaluations and script visits, then measure time and peak memory on
   [complete entries](lean/integration/library_splits/PLAIN_COST.md#repeating-the-measurement).
   Optimize the dominant stage with identical verdicts and output.
10. **Check later loads in the deployed app.** Start with one
    [browser action](#browser-follow-up) that loads a locale. Compare the
    resolved URL, loaded module and visible result on both deployments.
    Change the referrer or remove the target in a standalone control.
    State which [loader assumptions](lean/docs/import_guarantees.md#deployment-realization)
    remain outside the proof.

Keep arbitrary [host interaction](lean/operations/PLAN.md#deferred-work)
as research. Recheck historical [acceptance findings](docs/acceptance_gaps.md)
before treating them as open bugs.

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
