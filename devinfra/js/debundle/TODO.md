# Debundler — Open Work Items

## Active work queue

This file is the dispatch queue, not a design record or changelog. Detailed
plans and evidence live here:

- [Lean Debundle](cli/PLAN.md) tracks the behavior proof, the
  checks on emitted files and the [test inputs](cli/PLAN.md#test-inputs)
  from individual moves through complete libraries. Use that plan for checker work.
- <docs/selector_resolution.md> — how selectors resolve, and the measured reason
  the architecture is shaped that way.
- <plans/selector_language.md> — the remaining selector-language work.

Planning hygiene: keep active dispatch order here. When a plan's core work is
complete, summarize only its remaining tail here instead of leaving the plan as
a second priority queue.

### Remaining dispatch order

For [real bundles](README.md#getting-started), use `--equivalence-only`.
Start with a fixed source, authored owners and ordered requests. A strict
success must certify the installed files. Keep a native client and a nearby
unsafe control for every new rule. The [architecture](ARCHITECTURE.md)
and [proof map](PROOF_MAP.md) identify the checks to extend.

1. **Find wrong results on accepted splits.** Source and output share
   [parsing, binding resolution and lowering](cli/debug/plain_trust/README.md).
   Compare them independently in fresh Node processes. Start with a saved
   closure that writes through an alias, throws and leaves a queued reader.
   Check identity, value and job order. Reduce the first difference to a
   public regression and block the affected path until it is fixed.
2. **Check the lifetime of host assumptions.** Exercise an intrinsic patched
   inside a startup call. Read it before and after, directly and through
   aliases. Trace [which assumptions the checker can still use](plans/design_review.md#c-world-interface).
   Require the actual changed lookup, a justified independent proof or
   refusal. The current syntax filter alone cannot settle this question.
3. **Extend initializer coverage from real refusals.** The [four primitive layouts](cli/fixtures/cli/arithmetic_primitives/)
   now guard number and string operations, calls and writes. Use the next
   missing expression from a complete input to extend the [shared proof](cli/ALGORITHM.md#composition-of-exact-rows).
   Check the reached operands in each order and pair the split with an
   unsafe control.
4. **Try a new complete library.** The [nine strict examples](integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles)
   are controls. Try a complete minified Immer entry. Call `produce` with
   a nested update and check that the original is intact and an untouched
   branch keeps its identity. Author the upstream layout, report source recovery
   separately from certification and reproduce any blocker on a synthetic
   input. [Lodash](integration/library_splits/lodash/README.md) still
   needs implementation-defined function text for strict startup.
5. **Check a second stateful client.** The [held reader](cli/PLAN.md#after-startup-a-stateful-caller)
   already covers one sequence. Reuse its proof on a different installed
   split with a saved callback and an intervening write. Check each result
   and the state after a throw. Require success on the source and transfer
   to the reinstalled output before reporting that specific claim.
6. **Make selector failures actionable.** Start with the first conflicting
   capture in a multi-statement template. Show its source span and the
   competing owners for the same input in the [diagnostics](#selector-outcome-diagnostics).
   Keep the interactive budget. The author chooses the fix.
7. **Identify exhausted resources.** Carry the source site, operation and
   limit through the [verdict](cli/README.md#certified-startup).
   Start with [string expansion and Proxy dispatch](TODO.md#implementation-limits-that-can-block-a-certificate).
   Distinguish exhaustion, unsupported semantics and a real throw.
8. **Measure scaling on changed orders.** Vary shared prefix length, crossings
   and live receivers independently. Include a late refusal. Count row
   evaluations and script visits, then measure time and peak memory on
   [complete entries](integration/library_splits/PLAIN_COST.md#repeating-the-measurement).
   Optimize the dominant stage with identical verdicts and output.
9. **Check later loads in the deployed app.** Start with one
   [browser action](#browser-follow-up) that loads a locale. Compare the
   resolved URL, loaded module and visible result on both deployments.
   Change the referrer or remove the target in a standalone control.
   State which [loader assumptions](docs/import_guarantees.md#deployment-realization)
   remain outside the proof.

Keep arbitrary [host interaction](cli/PLAN.md#deferred-work)
as research. Recheck historical [acceptance findings](docs/acceptance_gaps.md)
before treating them as open bugs.

### Browser follow-up

**Excalidraw smoke coverage.** Exercise post-startup locale, font-subsetting
and file-system imports. Capture a representative editor state with
`VisualPage.capture()` for PR review. See the [public corpus and current
browser checks](integration/excalidraw/README.md).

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

## Implementation limits that can block a certificate

These bounds come from the implementation, not ECMAScript. Reaching a model bound gives no evidence about how the JavaScript would finish. Keep that outcome distinct from a JavaScript exception or a successful comparison.

- [String replacement](EsmSplit/CoreJS/Runtime/ECMAScript/String/Replace.lean): report expansion work separately from a missing `Symbol.replace` assumption. Preserve the operation and source site through the CLI.
- [Proxy property access](EsmSplit/CoreJS/Runtime/Object/Properties.lean): `proxyGetDispatchLimit` and `proxySetDispatchLimit` each allow 32 Proxy dispatches. A longer chain can be valid. Replace the fixed depth with an explicit evaluation budget and test exhaustion separately from exceptions thrown by a trap.
- [Typed array allocation](EsmSplit/CoreJS/Runtime/ECMAScript/TypedArrays/Operations.lean) now checks `maxBufferBytes`. Keep [allocation and copy](model/TypedArraysTest.lean) distinct from invalid lengths when surfacing the budget through the verdict. [Apply](EsmSplit/CoreJS/Runtime/ECMAScript/Function/Apply.lean) already meters visited indices; keep the [early getter and fuel controls](cli/tests/reporting/resource_limits_test.mjs).
- [Exchange checking](checker/Checker/Schedule.lean): measure time and peak memory on long schedules with many crossing pairs and live receivers. Check that adding unrelated declarations cannot change the verdict.

## Other work

- **Order-independent class selectors (deferred).** `ANYTHING;` already skips unrelated members while matching named methods in source order. Revisit [#27566](https://github.com/agentydragon/ducktape/pull/27566) if a selector needs to recognize a class across versions that reorder methods. Preserve the input order when emitting the class: `Object.getOwnPropertyNames` can expose method order.

- **Partial summary of a statement that calls the host.** `constructor?` ([Host/Allocation.lean](checker/Checker/Host/Allocation.lean)) is the only rule that lets a row move ahead of `const sizes = new Set([holder.size])` when `holder` also leads to that row. The general rule treats everything that a pending statement can reach as visible, although the host only receives a number here. A general replacement would interpret the statement up to its first host request and keep its exact reads. Then only the values it passes and the variables its remaining frames capture are visible. It needs a theorem about what a stack of frames can reach; today's frame covers a whole statement. Weigh that against keeping one rule.

- **Deferred async functions and methods.** An async function body whose `await`s are all top-level statements (`await e;`, `x = await e;` for a local `x`, `const x = await e;`) runs to its first `await` and leaves the continuation as a Promise reaction; the continuation does not run yet. Other `await`s, async methods and async arrows with expression bodies stay deferred until the general suspension design. Stack and callable-source inspection need their own later contract.

- **Lean formatter and optional linter.** Evaluate [`lean-fmt`](https://github.com/jcreinhold/lean-fmt), pinned to the project's Lean toolchain ([`lean-toolchain`](lean-toolchain); `v4.36.0` has matching releases). As of 2026-11-21, nixpkgs code search finds no package and our pinned nixpkgs lacks `pkgs/by-name/le/lean-fmt/package.nix`; package it through the shared Nix tool environment if still absent. Check idempotence and compile the formatted corpus before adding pre-commit hooks; land the reformat separately from proof changes. Assess lint rules individually. Keep compilation and axiom audits in Bazel/CI. Existing hooks already check trailing whitespace and final newlines.
- **Incomplete remote proof-build logs.** On 2026-11-21, `bbr` exited 1 with its streamed log ending during runner cleanup of the checkout, while [invocation c308531d](https://app.buildbuddy.io/invocation/c308531d-d73d-4f83-9b7b-16dc12991c4b) had completed with Lean errors. BuildBuddy's `GetInvocation` and `GetLog` recovered the diagnostics. A later run also lost its execution-tool websocket; the failing layer is not established. Investigate the execution transport and CLI stream; until then, check authoritative invocation logs before classifying a silent exit as a runner failure.

- **Generator construction.** Calling a generator whose parameters are plain identifiers makes a generator object suspended at its start (`Invocation.suspended`); resuming it stops. Still open: parameters whose binding runs code (defaults, destructuring), which need a concrete parameter prologue beside the opaque body, resumption itself, and async generators.

## Retired Rust pipeline

`devinfra/js/debundle/rust_pipeline/` was deleted after [`c9c6b1c577`](https://github.com/agentydragon/ducktape/tree/c9c6b1c577f658b63314dbe25b40a87259d18fe2/devinfra/js/debundle/rust_pipeline); consider porting to the Lean path. Paths are relative to that tree.

- **Placement search + spec writing.** `modules propose` searched a checked placement for residual units; `modules apply` wrote synthesized selectors back into YAML. `cli/module_proposals.rs`, `cli/module_apply.rs`, `cli/source_unit_apply.rs`, `peel/`.
- **Spec edit commands.** `bindings assign/unassign/rename`, `modules merge/delete/comment`: gated YAML edits carrying selectors and notes. `cli/binding.rs`, `cli/module.rs`, `cli/comment.rs`, `cli/edit_gate.rs`.
- **Spec queries.** `bindings list`, `modules list`, `spec stats`, `describe`, `inspect-source`: members, homes and source by ID. `cli/bindings_commands.rs`, `cli/modules_commands.rs`, `cli/inspection_commands.rs`; `spec_stats` lived in `devinfra/js/debundle/spec/`.
- **Selector authoring.** `synthesize-selectors` (codemod name pins → `source_matches`), `selector-debt` (fragile-selector inventory), `match-selector` (test or explain one selector). `cli/spec_commands.rs`, `cli/selector_explanation.rs`; libraries lived in `devinfra/js/debundle/selectors/{authoring,diagnostics}/`. A port keeps candidates as suggestions: each repair or synthesized selector names its target, evidence and skip reason, passes the shared resolver on the same source and spec before it is written, and is re-resolved if either changed since review.
- **Residual atomic-group inventory.** `atoms`, `--full-report residual_atomic_groups`: what must move together. `cli/inspection_commands.rs`, `peel/plan`. Debundle refuses `per_atomic_group` for unclaimed units.
- **Gate diagnosis with suggested cuts.** `gate list/describe/cut/diagnose` over saved reports. `cli/gate.rs`.
- **Skills.** `debundle_{architect,explain,intake,integrator,lane_worker,mint_names,orchestrator,plan_work,stabilize}`, built on the commands above. `skills/`.

The standalone Rust resolver and its libraries (`resolver/`, `selectors/`, `spec/`, `source/`, `artifacts/`) were deleted after [`953b1bcb86`](https://github.com/agentydragon/ducktape/tree/953b1bcb86/devinfra/js/debundle). Debundle resolves selectors in Lean; these resolver outputs have no Lean equivalent yet:

- **Outcome report.** `--outcomes-out`: one record per spec entity, including near misses for `no_match`.
- **Static spec-gap report.** `--spec-gaps-out`: owners reading bindings left unclaimed (`unclaimed`), declared by a later owner (`later`), or runs of unclaimed units between one owner's units (`sandwiched`, a hint); `--proposal-fragments` ordering.
- **Ownership subset export.** `--ownership-subset`/`--canonical-out`: resolved placement JSON for a named subset of owners.
- **Independent selector oracle.** `lean/selector_oracle/` compared Lean placements and outcomes against the Rust resolver.

## Lean build and runtime wiring

- **Runtime module granularity.** Revisit whether small builtin families read better as one module, such as `Runtime/ECMAScript/Array.lean` or `Runtime/ECMAScript/Function.lean`. Compare which operations callers import and how a representative edit affects Lean rebuilds before consolidating.

- **Typed frontend conformance tests.** Evaluate moving existing Node.js conformance and differential tests to the typed Lean entry point. Compare typed parser results in memory and use Node.js for reference behavior. Keep ESTree JSON coverage for the supported interchange paths.

- **Test262 conformance coverage.** Use a pinned revision of [Test262](https://github.com/tc39/test262) as an independent oracle for the native JavaScript frontend and, separately, modeled module behavior. Extend the [required subsets and unsupported controls](model/README.md#test262-execution) with a parser census and separate lowering checks. Respect module and strict-mode flags, feature metadata, and parse versus resolution versus runtime negative phases. Report supported passes, expected refusals or unsupported features, and unexpected mismatches separately; turn mismatches into minimal regression cases. Keep the existing Acorn differential and emitted-JavaScript tests. A passing subset does not establish full ECMAScript conformance.

- **Remove the [rules_lean patch](../../../third_party/rules_lean/proof_gates.patch) one hunk at a time.** When upstream can pass `--error=hasSorry` to each Lean compile, configure it there and drop the compiler hunk. Drop the audit hunks when upstream can check the transitive axioms of each named declaration (including imported definitions) and reject missing names and empty import-only audits. Verify those cases with the unpatched rules before removing the patch from [MODULE.bazel](../../../MODULE.bazel). These checks still apply to proofs compiled at build time.
