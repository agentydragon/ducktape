# Dev-loop speed, 2026-12-04/05

Sample of 34 debundle and Lean PR jobs (#21494–#22063), December 4
10:29 to December 5 01:41 UTC. Nix and remote-call data span 00:13 to
02:18 UTC over the same dates.
Bazel CI p50/p90 was 267/557 s overall, 208/302 s for Lean, 323/699 s for
Rust, 477/697 s for full sweeps and 176/273 s for docs.

## Open owner decisions

- **P1–P2. Nix cache misses.** #21355 made hosted runners build Codex
  0.172.0 from source until #22031, costing ~1,530 runner-minutes across 35
  jobs. Decide whether to block Nixpkgs bumps over a cache-miss budget,
  set a ten-minute [policy check](../../../.github/workflows/nix-wheel-check.yml)
  timeout or detect large source builds with `nix build --dry-run`.
  Retrying the same synthetic merge reuses the broken input.
- **P3. Runner contention.** Of 3,514 hosted `bb remote` calls, 464 waited
  over 30 s (37 h total). Runner wait plus Git sync had p50/p90/p99 of
  7/87/810 s. Compare peak pool sizing with limiting concurrent agent
  `bbr` calls. Measure the effect on `pre` p90.
- **P4. Starlark selection.** Four of 33 heads incurred a full sweep
  (~270 s extra). Before narrowing the [`.bzl` fallback](../../ci/bazel_ci.py),
  rerun the [selection probes](../../ci/debug/bazel_diff_starlark.md)
  including `package(features=…)` on the installed bazel-diff.
- **P5. BuildBuddy.** Decide whether to send the December 4 stalls below to support.

## E. Hung Execute stream (BuildBuddy)

One incident, 2026-12-04 12:48–12:54 UTC; 3 stalled spawns of ~400k (`execute_stalls.py` scan of 852 invocations, 2026-12-03 → 12-05):

- [6b802717](https://app.buildbuddy.io/invocation/6b802717-41ea-542a-b951-57053ba507fa) `//devinfra/js/debundle/e2e:commuting_statements_test` test.xml spawn (action `b42ecff5158f…/494`): Execute at 12:48:30, no execution recorded by BuildBuddy, resent at 12:54:34, finished in 1 s. Held the critical path 373 s.
- Same invocation, `:imported_primitive_test`: worker done ~12:48:24, result reached Bazel 311 s later.
- [98cecae7](https://app.buildbuddy.io/invocation/98cecae7-47f4-5de0-ac3d-35106aa111ba) `export_reentry_report_test` test.xml spawn: Execute at 12:49:01, no execution recorded, resent at 12:53:25.

No client fix: Bazel 9's `GrpcRemoteExecutor` has no per-stream deadline, `--remote_timeout` does not bound Execute/WaitExecution, and keepalive kept the connection up. Not the [action-merge hedge hang](../../buildbuddy/debug/ci_remote_cancellation/action_merge_hedge_hang.md). The resends recovered only because `build:ci --remote_retries=1` (`.bazelrc`).

## Open investigations

- **D. Rust rebuild.** #21986 head `9c0ef3a2` changed no Rust but rebuilt
  130 s of crates. Compare a rebuilt crate's action key with the previous head's.
- Evaluate a CI guard for failed `bazel mod graph` runs. A broken extension
  can send bazel-diff back into bisection. The [selection measurements](../../ci/debug/bazel_diff_selection_latency.md)
  cover the post-#22125 timings and December 22 base-hash reuse experiment.
