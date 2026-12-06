# Lean pipeline performance opportunities (2026-12-06)

This report ranks potential improvements to the in-process Lean Debundle path.
It tracks implementation separately from measured impact. The estimates below
are hypotheses; they overlap and must not be added together.

## Measurements

The comparison used the same Tana Web Operations source and 125-module spec on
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
Operations report. The source and spec were from Gaffer commit
`fca582d1971952609c972ddc61669fa501ea7d88`. The Ducktape versions were
`f2f53d3bfaa9291c88be1751fe60e73ba921d05c` for the old path,
`65ee9d38aa13fbc148141319492da3bed1127fa3` for the initial Lean path, and
`0a03281d1b2e53d5777e35f4d5773155026da7ec` ([#22491](https://github.com/agentydragon/ducktape/pull/22491))
for the optimized Lean path. The Gaffer Operations spec was later pinned to the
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

## Ranked opportunities

Ranges estimate end-to-end wall-time reduction from the optimized 36.2 s Tana
baseline unless stated otherwise. They express uncertainty, not guaranteed
minimum savings. An improvement that helps one component can reduce the value of
another; measure each change on the actual workload with output comparison.

1. **Cache syntax-derived bindings across move checks — implemented.**
   [`GraphState.check`](../Operations/Graph.lean) reuses the ordered initial
   bindings of unchanged source statements. The checked linker proves that
   the cached declarations agree with the candidate syntax; it still
   allocates cells, resolves imports, and checks the schedule for each
   candidate. Reusing linked scopes across candidates is outside this change.
   Neither workload showed an isolated speedup.
2. **Reuse selector projections for unsplit statements — implemented.**
   [`sourceContext`](../Operations/SelectorCandidates.lean) reuses the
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
   The [authored path](../Operations/Main.lean) starts a parse for rename/output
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
