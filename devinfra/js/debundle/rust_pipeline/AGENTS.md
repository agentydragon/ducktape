# Rust pipeline implementation constraints

Read <docs/design.md> (problem, correct emit strategies, the realizability theorem
the validator enforces) before working on the splitting pipeline.

## Spec authoring

- Follow <docs/module_proposals.md> for residual discovery and explicit batches.
  Start discovery unseeded. Review destinations in source, check and preview the
  complete plan, materialize, and run behavior checks. `--graph-only` returns
  no executable plan. Only a completed negative excludes the advertised
  baseline-preserving, append-one-owner family.
- Preserve the complexity bound in <docs/placement_algorithm.md>. Prepare the
  finest quotient once, derive feasibility for all seeds from closure SCCs and
  event bounds, then expand and certify one selected closure. Keep full graph
  copies, per-seed global checks and arbitrary partition/order searches out of
  this path. Retain real-source CLI tests and independent small subset and
  import-list oracles.
- Carry ownership and `import_order` together. The shared verifier must check
  the supplied priority over every nonentry owner exactly once, and emission
  must use it. Recheck changed snapshots and combined plans.
- Selected views use chunk-local paths and stage ordinary selectors in
  `placements`. Preserve the full premise/anchor tree and compare the realized
  assignment with the checked one before offering or applying a plan. Share
  corpus preparation only across identical verified captures, consume each
  prepared chunk once and keep candidate claims and priorities local. Retain
  multi-chunk runtime and input-invalidation tests.

## Profiling

`-c opt` binary, pre-staged inputs, `perf_wrapper.sh` (<docs/bazel_integration.md>
§ Profiling). Progress markers: `perf_record_stderr.txt`; self-cost:
`perf_report_flat_symbols.txt`; callgraphs: the children report. Keep production
telemetry coarse.

For measurements, use the public Excalidraw benchmark in
<docs/bazel_integration.md#public-performance-workflow>. Cite the BuildBuddy
invocation and inspect its raw tool outputs; analysis is a separate task.

## AST only

Transform JS via AST operations on the SWC parse — never text/regex rewrites or ad
hoc patching. Syntax-derived facts come from the single SWC parse in
`prepare_js_chunks` via `ChunkManifest` / the `ArtifactIndexes` query API, not
phase-local rescans; mutation passes use an AST visitor to apply a rewrite but take
the decision from the manifest. A question the manifest can't answer → extend the
shallow analysis once, don't re-derive it in another stage.

## Soundness over completeness

A validator-accepted spec must emit a bundle that runs correctly; over-restriction
is acceptable, under-restriction is a soundness bug. Conditionally-correct analyses
check their precondition and fall back conservatively — never widen a rule because
the common case is fine. Choose general inference, sound specific recognition or
an audited annotation using <../skills/shared/workflow.md#choose-the-solution-depth>.
A sound scoped solution can be the lasting choice. Theorem: <docs/design.md>
§ Soundness over completeness. Read <docs/purity_soundness.md> before touching
<analysis_domain/builtins.rs> or adding a purity annotation to a spec.

## Testing

- **Default: e2e through the `debundle` CLI** (`e2e/`, `e2e/support/`), even for a
  bug in one internal stage. Assert the external contract (module exports, entry
  output under Node, layout, source shape).
- **Gate fixes need a behavioral regression test.** For an incorrect acceptance
  or rejection, give a minimal bundle and spec to the real pipeline and assert
  the correct result: a valid split is accepted and emitted, or an invalid split
  is rejected with the relevant error. Verify that the same bundle and spec
  reproduce the bug before the fix. Check emitted behavior where relevant.
  Analysis reports and implementation-specific facts may supplement this test,
  but are not its sole oracle: internal representations and inference strategies
  can change without changing whether the split is valid.
- Use the assertion helpers re-exported by `e2e/support/mod.rs`
  (`assert_module_exports`, `assert_module_source`, `assert_entry_output`, …); add a
  helper for a repeated shape — a test is one or two helper calls, not `fs::read` +
  substring matches.
- Unit tests only for combinatorial corner cases of pure functions or invariants
  awkward to expose via the CLI.
- **Forbidden**: mocking the pipeline or a stage; hand-constructing intermediate
  artifact/manifest types when a real-pipeline fixture reaches the same path.

## Rust shapes

- Semantic passes take `AnalysisInputs`: keep author contracts in
  `AnalysisAssumptions`, separate from imported summaries and analysis policy.
  An asserted contract is not an inferred source fact.
