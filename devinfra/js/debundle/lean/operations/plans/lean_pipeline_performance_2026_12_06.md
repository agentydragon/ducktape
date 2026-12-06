# Lean pipeline performance opportunities (2026-12-06)

This report ranks potential improvements to the in-process Lean Debundle path.
The immediate targets are reusable move-checker data and selector source
projection. The impact estimates below are hypotheses, not benchmark results;
they overlap and must not be added together.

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

## Ranked opportunities

Ranges estimate end-to-end wall-time reduction from the optimized 36.2 s Tana
baseline unless stated otherwise. They express uncertainty, not guaranteed
minimum savings. An improvement that helps one component can reduce the value of
another; measure each change on the actual workload with output comparison.

1. **Cache syntax-derived names and scopes across move checks — 5–15%.**
   Reuse variable names, lexical declarations and scope indexes for unchanged
   statements instead of rebuilding them for candidate layouts. Prior
   [performance notes](../PLAN.md#reach-production-scale-application-bundles)
   found those calculations expensive; the current
   [graph checker](../Operations/Graph.lean) remains a sampled hotspot. Keep
   prefix- and state-dependent move checks intact. Medium effort; medium-low
   confidence.
2. **Reuse selector projections for unsplit statements — 3–8%.**
   [`sourceContext`](../Operations/SelectorCandidates.lean) projects a whole
   statement and then its units. When the single unit is the same statement,
   reuse the first projection and, where possible, the extracted features.
   Preserve split-declarator ordinals and conservative candidate sets.
   Small-to-medium effort; medium confidence.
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

Start with #1 and #2 as separate measured changes, then revisit #3 if checking
still dominates. Direct printing did not appear to be a leading sampled cost;
do not remove emitted-output readback or certification to optimize it.
