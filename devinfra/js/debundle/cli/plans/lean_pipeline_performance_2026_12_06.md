# Lean pipeline performance opportunities (2026-12-06)

This report ranks potential improvements to the in-process Lean Debundle path.
It tracks implementation separately from measured impact. The estimates below
are hypotheses; they overlap and must not be added together.

## Measurements

The comparison used the same Tana Web Debundle source and 125-module spec on
the same host, with rename output enabled. The old path generated a placement
with Rust and applied it with Lean; the new path resolved the authored spec and
applied it in Lean. Times include resolution, checking and output, but exclude
compilation and browser startup. Each figure is the mean of three warm runs.

| Path                                    |      Wall time | Relative to old |
| --------------------------------------- | -------------: | --------------: |
| Rust resolution + Lean application      | 30.46 ± 0.68 s |        baseline |
| Lean authored spec before context reuse | 50.24 ± 1.62 s |    64.9% slower |
| Lean authored spec after context reuse  | 36.20 ± 1.47 s |    18.8% slower |

The optimized path was 28.0% faster than the initial Lean path. The old and
optimized paths produced byte-identical 127-file output trees, including the
Debundle report. The source and spec were from Gaffer commit
`fca582d1971952609c972ddc61669fa501ea7d88`. The Ducktape versions were
`f2f53d3bfaa9291c88be1751fe60e73ba921d05c` for the old path,
`65ee9d38aa13fbc148141319492da3bed1127fa3` for the initial Lean path, and
`0a03281d1b2e53d5777e35f4d5773155026da7ec` ([#22491](https://github.com/agentydragon/ducktape/pull/22491))
for the optimized Lean path. The Gaffer Debundle spec was later pinned to the
optimized commit in
[#1611](https://github.com/agentydragon/gaffer-private/pull/1611). The spec had
no deferred-selector guards, so this measurement does not characterize their
replay cost. The exact-head Gaffer browser gate passed in BuildBuddy invocation
`091886b6-31db-400f-8524-68b2d572a703` (cached).

For the optimized path, an existing GDB stack sampler captured 66 snapshots at
0.5-second intervals. Move checking appeared in 27 snapshots; selector
`sourceContext` appeared in 12, and its feature-position index in 11. These
counts overlap, can include multiple threads, and are stack presence rather than
exclusive CPU percentages. They guide the ranking, not the size of a speedup.
The host allowed `perf stat` but denied `perf record`; see the
[profiling tools](../../debug/operations_perf/README.md) for the sampler.

An independent Excalidraw comparison, before the context-reuse optimization,
had median wall times of 26.57 s for the old combined path and 31.56 s for the
Lean path. Individual paired deltas ranged from 14% to 24%. Its samples also
showed substantial graph and move-checking work. Re-measure the optimized path
before drawing a conclusion about Excalidraw's current regression.

## Selector and binding reuse follow-up

The four-way Tana comparison reused the pinned 125-module snapshot and enabled
renames. It compared Ducktape `1e6ab55d`, selector reuse at `a7797bfa`,
binding reuse at `6a9675ee`, and both patches applied to the same baseline.
Prebuilt binaries ran sequentially in rotating order, one of each per round,
on the same two-CPU sandbox. These times should not be compared directly to
the earlier Rust-versus-Lean times from a different runner.

| Tana variant  | Median wall | Median CPU | Median peak RSS | Median paired wall reduction | Range of paired reductions |
| ------------- | ----------: | ---------: | --------------: | ---------------------------: | -------------------------: |
| Baseline      |     29.35 s |    31.49 s |       2,846 MiB |                            — |                          — |
| Selector only |     28.13 s |    29.73 s |       2,848 MiB |                         3.2% |              −1.8% to 6.7% |
| Bindings only |     30.02 s |    32.07 s |       2,850 MiB |                        −2.0% |              −8.1% to 0.6% |
| Both          |     28.63 s |    30.29 s |       2,850 MiB |                         4.4% |              −7.6% to 5.7% |

All 20 runs accepted 125 moves and applied 408 renames. Each emitted the same
127 files byte for byte and returned the same CLI report. Selector reuse saved
CPU time in all five paired rounds. Binding reuse alone did not show a win on
Tana, and the combined runs do not establish that binding reuse improves on
selector reuse alone. Keep the wall-time variability in view.

The [Excalidraw matrix](https://app.buildbuddy.io/invocation/a42cc33c-9a0a-4fa4-989d-15cc15048ff9)
used the full authored spec with the existing `operations_resolved_bench`
harness. It ran five rotating rounds on one BuildBuddy runner, timing only
the CLI. All 20 runs emitted the same 34 files and reported 25 accepted and
61 refused owners. The reports matched after removing the timing field.

| Excalidraw variant | Median wall | Median paired wall reduction | Range of paired reductions |
| ------------------ | ----------: | ---------------------------: | -------------------------: |
| Baseline           |     39.30 s |                            — |                          — |
| Selector only      |     39.99 s |                        −1.7% |              −4.6% to 1.9% |
| Bindings only      |     40.67 s |                        −3.1% |             −7.5% to −1.8% |
| Both               |     40.24 s |                        −2.4% |             −5.3% to −0.2% |

Selector reuse helped Tana but did not help Excalidraw in this comparison.
Binding reuse alone had a negative median in both workloads and was slower
in all five Excalidraw rounds. These results do not justify expanding the
declaration cache into linked-scope reuse.

In the combined Excalidraw build, a
[flat CPU profile](https://app.buildbuddy.io/invocation/4495cc58-beca-4f3b-b693-104f441ba612)
found `Expr.free` (8.5%), filtering within `freeFunctionNames` (4.5%), and
`Stmt.free` (2.3%) among the sampled symbols. The indexed scope lookup symbol
accounted for 1.9%. A separate attempt to
[unwind caller stacks](https://app.buildbuddy.io/invocation/edabbc4c-64ff-4fd3-9504-94bae2ad0894)
did not recover usable Lean caller chains. The flat profile supports
investigating repeated free-name analysis; it does not tell us which caller to
change or how much a change would save.

### Skip empty-import free-name scans in refusal diagnostics

The opt-in frame-pointer profile
([BuildBuddy invocation](https://app.buildbuddy.io/invocation/78e0eda3-fe72-4edc-ba02-0c9f2441df1f))
captured 1,812 samples containing free-name frames. Of these, 1,209 also
contained refusal-diagnostic `backEdges` frames and 1,307 contained
`GraphState.check`. These stack-presence counts overlap; they are not exclusive
CPU shares. They identify the refusal diagnostic as the narrow next caller to
measure.

[`GraphState.backEdges`](../../checker/Checker/Graph.lean) now skips a module's body
when that module does not import the candidate's new public name. Previously,
the diagnostic still visited every statement and computed `Stmt.free`, even
though `.any` against the empty import-alias list could never match. Modules
with an import keep the same ordered statement traversal and exact alias test.
This retains lexical shadowing and context-dependent-name handling, and still
scans importer synthetic statements. The change is diagnostic-only: it does not
alter the check result, proof or certificate path, refusal category, or ordered
refusal contents. Modules skipped before produced no back-edge readers.

The Excalidraw `operations_resolved_bench` comparison used five sequential
single-run invocations per variant. All ten TestRunner actions used the same
physical BuildBuddy executor (verified from execution metadata). Only the CLI
`elapsedMs` field is timed; Bazel setup and test-runner startup are excluded.
The baseline runs came first, then the candidate runs. A temporary SHA-256
output-tree report was removed after collecting parity evidence.

| Pair | Baseline CLI time / BuildBuddy invocation                                                        | Candidate CLI time / BuildBuddy invocation                                                       | Paired reduction |
| ---: | ------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------ | ---------------: |
|    1 | 28.871 s / [c1bcebba](https://app.buildbuddy.io/invocation/c1bcebba-3c8f-4914-b651-7f07dded70f8) | 18.782 s / [9dc93cbe](https://app.buildbuddy.io/invocation/9dc93cbe-1197-4b22-9f01-58b472d77f3e) |            34.9% |
|    2 | 27.743 s / [a8d45330](https://app.buildbuddy.io/invocation/a8d45330-6131-4e99-aa16-dddee841dbd7) | 18.863 s / [e2fea90a](https://app.buildbuddy.io/invocation/e2fea90a-bb0e-4bee-98e2-863f0fd8119f) |            32.0% |
|    3 | 30.469 s / [b1fdb6ee](https://app.buildbuddy.io/invocation/b1fdb6ee-9590-4f61-b002-a6095267b04c) | 18.860 s / [c9bfbd5a](https://app.buildbuddy.io/invocation/c9bfbd5a-8b22-4adc-b351-ad07df98efb7) |            38.1% |
|    4 | 31.739 s / [148a8113](https://app.buildbuddy.io/invocation/148a8113-ff95-48d1-896f-ddb4079566da) | 19.044 s / [7aed23f2](https://app.buildbuddy.io/invocation/7aed23f2-dc6d-4ede-ae88-93c492184bcb) |            40.0% |
|    5 | 29.947 s / [15c39816](https://app.buildbuddy.io/invocation/15c39816-9089-4c12-b502-ba8f32ae3d23) | 19.508 s / [1f703519](https://app.buildbuddy.io/invocation/1f703519-e376-47d6-bec6-e6b3bbfd10da) |            34.9% |

Baseline median/mean/sample SD were 29.947/29.754/1.526 s; candidate
18.863/19.011/0.294 s. The median paired reduction was 34.9% (32.0–40.0%).
Every run reported 25 accepted and 61 refused owners. Report JSON matched
exactly after removing `elapsedMs`; all output trees matched at 34 files and 52
entries (18 directories), including file SHA-256 values. The paired reduction
exceeds the observed run noise.

Focused checks passed in
[BuildBuddy invocation a87ac3b1](https://app.buildbuddy.io/invocation/a87ac3b1-3644-4970-87c7-e218eacc8acb):
`static_graph_test` and the then-current `placement_input_test` (retired with
the external placement-input path).

**Pending profile follow-up:** the candidate has not been stack-profiled. This
checkout has no local `gdb`, so `pmp.py` could not run here. Re-run the opt-in
frame-pointer profile on the patched workload; candidate benchmark invocation
[9dc93cbe](https://app.buildbuddy.io/invocation/9dc93cbe-1197-4b22-9f01-58b472d77f3e)
is the first same-host reference. No schedule-check follow-up is supported by
the current caller evidence.

## Ranked opportunities

Ranges estimate end-to-end wall-time reduction from the optimized 36.2 s Tana
baseline unless stated otherwise. They express uncertainty, not guaranteed
minimum savings. An improvement that helps one component can reduce the value of
another; measure each change on the actual workload with output comparison.

1. **Cache syntax-derived bindings across move checks — implemented.**
   [`GraphState.check`](../../checker/Checker/Graph.lean) reuses the ordered initial
   bindings of unchanged source statements. The checked linker proves that
   the cached declarations agree with the candidate syntax; it still
   allocates cells, resolves imports, and checks the schedule for each
   candidate. Reusing linked scopes across candidates is outside this change.
   Neither workload showed an isolated speedup.
2. **Reuse selector projections for unsplit statements — implemented.**
   [`sourceContext`](../../checker/Checker/Selector/Candidates.lean) reuses the
   statement projection and its features for an unchanged unit. Split
   declarators still get their own projections, and the two indexes retain
   their own positions. Tana used less CPU in all five rounds.
3. **Incrementally link and check changed graph regions — 5–20%.**
   Retain validated information for unchanged modules and recompute the part
   affected by a proposed move. Certificates must still tie the result to the
   actual candidate graph and retain current linkage and refusal guarantees.
   This larger change overlaps #1. Large effort; low confidence until scoped
   profiles and equivalence checks establish the reusable boundary.
4. **Parse the entry once for rename-enabled runs — 0–8%.**
   The [authored path](../Cli/Main.lean) starts a parse for rename/output
   checking and separately loads the same source for the graph. Share a resolved
   AST with the required identifier spans and import-write metadata, without
   weakening source authentication or output certification. The parses run
   concurrently, so saved CPU time need not translate directly to wall time.
   Medium-to-large effort; low confidence.
5. **Share source-unit splitting and indexing — 2–6%.**
   [`Selector.Source.index`](../../selectors/Selector/Source.lean) and selector
   context construction both derive units from the program. Build a reusable
   decomposition once and feed both consumers. This overlaps #2. Medium effort;
   medium-low confidence.
6. **Cache the changing capture window in schedule checks — 0–5% now.**
   Maintain crossed units' capture and region information incrementally rather
   than rescanning the window for each pivot. The payoff may grow with the
   spec. See the [schedule scaling plan](schedule_check_scaling.md); it records
   an earlier 497-unit batch where schedule checking itself was only about 1.5%
   of the run. Medium effort; low confidence on the present workload.
7. **Use typed selector-feature keys — 0–3%.**
   Feature indexing formats structural values into strings. A local typed-key
   experiment passed focused parity tests but was not timed; structural hashing
   may offset the allocation savings. Small effort; low confidence.
8. **Intersect selector feature postings — 0–2% here.**
   `candidatePositions` selects the rarest required feature, then runs full
   matching on its candidates. Intersecting required-feature postings may
   cheaply rule out more candidates. It could help selector-heavy specs more;
   collect posting-size and matcher-work evidence first. Medium effort; low
   confidence.
9. **Improve native lexer lookahead and punctuation dispatch — 0–3%.**
   The [lexer](../../native_js/NativeJs/Lexer.lean) searches punctuation
   candidates, and parser lookahead can scan a token again. Direct dispatch or
   cached lookahead could reduce parsing work. Preserve longest-token behavior
   and run the parser differential corpus. Small-to-medium effort; low
   confidence.
10. **Cache prepared source data across partial rebuilds — 10–40% on eligible
    spec-only reruns, 0% cold.** Key parsed source and deterministic indexes by
    input content and parser version. Bazel already caches fully unchanged
    actions; this targets a changed spec with unchanged source. The cache must
    preserve or recheck the same correctness guarantees. Large effort; low
    confidence until an incremental-workload benchmark exists.

**TODO (pipeline, opportunity 10): cache dependency summaries across spec edits.**
Today `startSummarizeModules` parses unchanged dependencies again when an
authored spec changes. Split dependency summarization out of the
`lean_debundle` materialization action. Give Bazel a declared summary output
per dependency, keyed by the source bytes, frontend and summarizer version, and
any options that affect the summary. Keep the spec out of that action's inputs.
Debundle must associate each summary with the exact source it represents and
retain current import-write evidence and refusal behavior.

Benchmark a spec-only edit separately from a cold build. Verify that unchanged
dependencies hit the cache, that changing one dependency invalidates its
summary, and that replay produces the same verdict and output tree as in-process
summarization.

The schedule plan also describes block-footprint checks and conflict-order
proofs. They could improve scaling as the spec approaches the whole ~9,700-unit
chunk, but need proof work and could change which moves are accepted. A stack
containing `checkSchedule` includes work called beneath it; it does not by itself
establish the schedule algorithm's exclusive cost. Measure the real workload
and refusal deltas before adopting that architecture.

Attribute the free-name samples to their callers before selecting a cache
boundary. Revisit #3 only if a profile shows substantial work rebuilding
unchanged parts of the linked graph. Direct printing did not appear to be a leading sampled cost;
do not remove emitted-output readback or certification to optimize it.
