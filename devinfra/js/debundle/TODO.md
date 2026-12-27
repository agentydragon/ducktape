# Debundler — Open Work Items

## Active work queue

This file is the dispatch queue, not a design record or changelog. Detailed
plans and evidence live here:

- [Checker steps not built yet](plans/checker_steps.md). Take one only when a split we need runs
  into the limit.
- <docs/selector_resolution.md> — how selectors resolve, and the measured reason
  the architecture is shaped that way.
- [Model and proof review](plans/design_review.md) — CoreJS, worlds and post-startup clients.
- [Selector language](plans/selector_language.md) — proposals for owner review.

Planning hygiene: keep active dispatch order here. When a plan's core work is
complete, summarize only its remaining tail here instead of leaving the plan as
a second priority queue.

### Remaining dispatch order

For [real bundles](README.md#getting-started), use `--equivalence-only`.
Start with a fixed source, authored owners and ordered requests. A strict
success must certify the installed files. The [architecture](docs/architecture.md)
shows where each check lives.

1. **Find wrong results on accepted splits.** Source and output share
   [parsing, binding resolution and lowering](cli/examples/plain_trust/README.md).
   Compare them independently in fresh Node processes. Start with a saved
   closure that writes through an alias, throws and leaves a queued reader.
   Check identity, value and job order. Reduce the first difference to a
   public regression and block the affected path until it is fixed.
2. **Try a new complete library.** The [nine strict examples](integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles)
   are controls. Try a complete minified Immer entry. Call `produce` with
   a nested update and check that the original is intact and an untouched
   branch keeps its identity. Author the upstream layout, report source recovery
   separately from certification and reproduce any blocker on a synthetic
   input. [Lodash](integration/library_splits/lodash/README.md) still
   needs implementation-defined function text for strict startup.
3. **Make selector failures actionable.** Start with the first conflicting
   capture in a multi-statement template. Show its source span and the
   competing owners for the same input in the [diagnostics](#selector-outcome-diagnostics).
   Keep the interactive budget. The author chooses the fix.
4. **Identify exhausted resources.** Carry the source site, operation and
   limit through the [verdict](cli/STARTUP.md).
   Start with [string expansion and Proxy dispatch](TODO.md#implementation-limits-that-can-block-a-certificate).
   Distinguish exhaustion, unsupported semantics and a real throw.
5. **Measure scaling on changed orders.** Vary shared prefix length, crossings
   and live objects independently. Include a late refusal. Measure time and
   peak memory on [complete entries](debug/operations_perf/README.md#compare-two-builds).
   Optimize the dominant stage with identical verdicts and output.
   [CLI experiments to try](plans/performance.md) · [Profiling](debug/operations_perf/README.md)
6. **Check later loads in the deployed app.** Pick a public
   app that loads a chunk on demand (the [Kanban client](integration/kanban/README.md)
   does not). Trigger one such load. Compare the resolved URL, loaded module and
   visible result on both deployments.
   Change the referrer or remove the target in a standalone control.
   State which [loader assumptions](docs/import_guarantees.md#deployment-realization)
   remain outside the proof.

### Maybe: let one row stand for the bundle-file imports

A split file can import hundreds of other bundle files, and its spec names each one. The rows mostly repeat the
imports of the original file. If keeping them up to date becomes a burden, add a row such as
`bundle_files: in_source_order`. The author places it in the list, and it stands for the files that the original
imported, or for those that a module uses. Lists without it must keep their meaning.
[PR 28061](https://github.com/agentydragon/ducktape/pull/28061) has a tested implementation.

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
   (<docs/selector_resolution.md> § Rejected: finding the smallest conflicting set).

## Implementation limits that can block a certificate

These bounds come from the implementation, not ECMAScript. Reaching a model bound gives no evidence about how the JavaScript would finish. Keep that outcome distinct from a JavaScript exception or a successful comparison.

- [String replacement](corejs/Runtime/ECMAScript/String/Replace.lean): report expansion work separately from a missing `Symbol.replace` assumption. Preserve the operation and source site through the CLI.
- [Proxy property access](corejs/Runtime/Property/Basic.lean): `proxyGetDispatchLimit` and `proxySetDispatchLimit` each allow 32 Proxy dispatches. A longer chain can be valid. Replace the fixed depth with an explicit evaluation budget and test exhaustion separately from exceptions thrown by a trap.
- [Typed array allocation](corejs/Runtime/ECMAScript/TypedArrays/Operations.lean) now checks `maxBufferBytes`. Keep [allocation and copy](model/TypedArraysTest.lean) distinct from invalid lengths when surfacing the budget through the verdict. [Apply](corejs/Runtime/ECMAScript/Function/Apply.lean) already meters visited indices; keep the [early getter and fuel controls](cli/tests/reporting/resource_limits_test.mjs).
- [Comparing orders](checker/Compare/Certify.lean): a refusal with `why: "work"` means the checker's own bound ran out, not that the orders differ.

## Other work

- **Reserve local file URL aliases.** [`reservedResource?`](checker/Graph/Module.lean) skips every request starting with `//`. Before changing it, reproduce a collision with an emitted `new.mjs` under `file:///app/`: literal imports of `//localhost/app/new.mjs` and `///app/new.mjs` should reserve that file. Keep `//app/new.mjs` as a nonlocal control (host `app`).

- **Report actual `root_url` use.** [Host diagnostics](checker/Graph/HostUse.lean) search raw source for the root. With `root_url: /app/`, a comment containing `/app/` can count as a use while `import "/a\x70p/new.mjs"` can be missed. Test both and derive usage from resolution decisions on decoded specifiers.

- **Name the conflicting CLI flag.** For `--equivalence-only --keep-going`, [the CLI](cli/Application/Run.lean) gives different refusal reasons on stderr and stdout. Emit the same reason naming `--keep-going` in both and check that `--equivalence-only --host` still works with a valid host file and no spec.

- **Selector regex search (low priority).** Revisit [the matcher](selector/Regex.lean) if a real spec stalls on a long string. In a copy of [syntax_ranges](cli/fixtures/syntax_ranges/), replace the first regex with `a+b` and its input string with only `a`s. At `ff128927`, a no-match took about 0.09 s for 256 characters, 0.30 s for 512 and 2.06 s for 1,024 (whole CLI, one run each). Search starts over at every offset and scans lists of positions to discard duplicates. Try carrying active positions across the input in one pass, preserving anchors and Unicode digit matching.

- **Order-independent class selectors (deferred).** `ANYTHING;` already skips unrelated members while matching named methods in source order. Revisit [#27566](https://github.com/agentydragon/ducktape/pull/27566) if a selector needs to recognize a class across versions that reorder methods. Preserve the input order when emitting the class: `Object.getOwnPropertyNames` can expose method order.

- **Deferred async functions and methods.** An async function body whose `await`s are all top-level statements (`await e;`, `x = await e;` for a local `x`, `const x = await e;`) runs to its first `await` and leaves the continuation as a Promise reaction; the continuation does not run yet. Other `await`s, async methods and async arrows with expression bodies stay deferred until the general suspension design. Stack and callable-source inspection need their own later contract.

- **Lean formatter and optional linter.** Evaluate [`lean-fmt`](https://github.com/jcreinhold/lean-fmt), pinned to the project's Lean toolchain ([`lean-toolchain`](lean-toolchain); `v4.36.0` has matching releases). As of 2026-11-21, nixpkgs code search finds no package and our pinned nixpkgs lacks `pkgs/by-name/le/lean-fmt/package.nix`; package it through the shared Nix tool environment if still absent. Check idempotence and compile the formatted corpus before adding pre-commit hooks; land the reformat separately from proof changes. Assess lint rules individually. Keep compilation and axiom audits in Bazel/CI. Existing hooks already check trailing whitespace and final newlines.
- **Incomplete remote proof-build logs.** On 2026-11-21, `bbr` exited 1 with its streamed log ending during runner cleanup of the checkout, while [invocation c308531d](https://app.buildbuddy.io/invocation/c308531d-d73d-4f83-9b7b-16dc12991c4b) had completed with Lean errors. BuildBuddy's `GetInvocation` and `GetLog` recovered the diagnostics. A later run also lost its execution-tool websocket; the failing layer is not established. Investigate the execution transport and CLI stream; until then, check authoritative invocation logs before classifying a silent exit as a runner failure.

- **Generator construction.** Calling a generator whose parameters are plain identifiers makes a generator object suspended at its start (`Invocation.suspended`); resuming it stops. Still open: parameters whose binding runs code (defaults, destructuring), which need a concrete parameter prologue beside the opaque body, resumption itself, and async generators.

- **Split the CLI manual.** Break [`cli/README.md`](cli/README.md) up by topic under `cli/docs/`.

## Retired Rust pipeline

`devinfra/js/debundle/rust_pipeline/` was deleted after [`c9c6b1c577`](https://github.com/agentydragon/ducktape/tree/c9c6b1c577f658b63314dbe25b40a87259d18fe2/devinfra/js/debundle/rust_pipeline); consider porting to the Lean path. Paths are relative to that tree.

- **Placement search + spec writing.** `modules propose` searched a checked placement for residual units; `modules apply` wrote synthesized selectors back into YAML. `cli/module_proposals.rs`, `cli/module_apply.rs`, `cli/source_unit_apply.rs`, `peel/`.
- **Spec edit commands.** `bindings assign/unassign/rename`, `modules merge/delete/comment`: gated YAML edits carrying selectors and notes. `cli/binding.rs`, `cli/module.rs`, `cli/comment.rs`, `cli/edit_gate.rs`.
- **Spec queries.** `bindings list`, `modules list`, `spec stats`, `describe`, `inspect-source`: members, homes and source by ID. `cli/bindings_commands.rs`, `cli/modules_commands.rs`, `cli/inspection_commands.rs`; `spec_stats` lived in `devinfra/js/debundle/spec/`.
- **Selector authoring.** `synthesize-selectors` (codemod name pins → `source_matches`), `selector-debt` (fragile-selector inventory), `match-selector` (test or explain one selector). `cli/spec_commands.rs`, `cli/selector_explanation.rs`; libraries lived in `devinfra/js/debundle/selectors/{authoring,diagnostics}/`. A port keeps candidates as suggestions: each repair or synthesized selector names its target, evidence and skip reason, passes the shared resolver on the same source and spec before it is written, and is re-resolved if either changed since review.
- **Residual atomic-group inventory.** `atoms`, `--full-report residual_atomic_groups`: what must move together. `cli/inspection_commands.rs`, `peel/plan`.
- **Split unclaimed source into as many files as a correct order needs.** Today it goes to one file (or stays in the entry), so a claimed module that runs between unclaimed statements is refused until the spec claims more around it. Cutting the unclaimed source before every claimed module that runs code needs no new analysis but makes extra files. The smallest set needs the order dependencies between statements. Decide whether debundle writes the files or prints the statements to claim, and keep file names stable when a claim changes.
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
