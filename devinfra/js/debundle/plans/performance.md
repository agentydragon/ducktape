# Debundle CLI performance

Follow the [work queue](../TODO.md#remaining-dispatch-order).
Profile a complete entry with a changed order and a late refusal.
Keep source, spec, host promises and flags fixed. Compare CPU, elapsed time,
peak RSS, verdicts, ordered refusal details and emitted bytes. Keep output
readback and certification. Separate cold builds, spec-only edits and
[trials on one loaded graph](../cli/README.md#try-layouts-interactively).

[Profiling tools](../debug/operations_perf/README.md)

## Choose an experiment from a fresh profile

Vary shared prefix length, crossings and live objects one at a time.
Record the commit, workload and baseline with each profile. Use the
following experiments only if the corresponding cost dominates.

- **Move checks.** Attribute free-name scans to callers.
  Test incremental linking only if unchanged regions dominate. Bind
  certificates to the actual candidate and preserve linkage, schedule
  and refusal guarantees. A schedule frame alone includes its callees.
- **Selector matching.** Measure posting lengths and full matches after
  [`candidatePositions`](../checker/Ownership/Candidates.lean)
  picks the rarest feature. Compare intersecting postings on selector-heavy specs.
- **Parsing.** The [parser](../native_js/Parser.lean) caches the current token
  and one token of lookahead. Measure rescans after backtracking or a change
  of lexical goal before extending the cache or changing
  [punctuation dispatch](../native_js/Lexer.lean). Test longest
  matches and optional chaining before digits against the parser corpus.

## Spec-only rebuilds

- Compare [`lean_debundle`](../cli/materialize.bzl) with the in-process
  [trial cache](../cli/Application/RunAuthored.lean). If cross-process
  reuse pays, key prepared source and indexes by content, parser version,
  host and relevant options. Recheck source identity and import writes.
- Measure [opaque dependencies](../cli/README.md#untouched-modules-as-opaque-stand-ins)
  separately. [`startSummarizeModules`](../split_plan/ModuleFiles.lean)
  only handles [untouched files](../checker/Graph/Discover.lean) in
  [previews](../cli/Application/Run.lean). For a costly preview, test a declared Bazel
  summary per dependency. Include its path, bytes, base URL, frontend,
  summarizer and relevant options. Exclude the layout. Require reuse after
  a spec edit, invalidation of the changed dependency and parity with
  in-process summaries. Keep full lowering for equivalence checks.
