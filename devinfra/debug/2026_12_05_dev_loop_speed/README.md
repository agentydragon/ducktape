# Dev-loop speed, 2026-12-04/05

Status: open — owner decisions P1–P5, items D and nix-attic-push undiagnosed. Sample: 34 Bazel CI PR jobs of debundle/Lean PRs (#21494–#22063), 2026-12-04 10:29 → 2026-12-05 01:41 UTC; Nix check jobs and `bb remote` invocations over 2026-12-04 00:13 → 2026-12-05 02:18 UTC. Bazel CI job p50/p90 then: 267/557 s (Lean 208/302, Rust 323/699, full sweep 477/697, docs 176/273), down from p50 9.4 min on 2026-11-30.

Landed: bazel-diff 81 `bazel mod` bisection removed (#22125; 37 → 6 Bazel commands, ~21 s → ~6 s per warm selection pass), manual generated files no longer selected (#22122), Rust tools in the target configuration at opt-level 1 (#22192; rationale and numbers in `.bazelrc`; gaffer-private carries the same line), Nix wheel check no longer compiles codex (#22031).

## Open owner decisions

| #   | Proposal                                                                                                                                                         | Why                                                                                                                                                                                                                                                       |
| --- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| P1  | Block Nixpkgs bumps whose Nix checks fail or exceed a cache-miss budget.                                                                                         | Bump #21355 made "Check generated command policies" compile codex-0.172.0 from source on hosted runners until #22031: 35 jobs, ~1,530 runner-min lost.                                                                                                    |
| P2  | 10-minute step timeout on "Check generated command policies", or a `nix build --dry-run` guard failing when the closure needs a source build of a large package. | Same incident.                                                                                                                                                                                                                                            |
| P3  | Size the `bb remote` runner pool to the agent peak, or cap concurrent agent `bbr` calls; measure `pre` p90 after.                                                | 3,514 hosted `bb remote` invocations: `pre` (runner wait + git sync) p50/p90/p99 7.0/87/810 s, 54 % of the median round trip; 464 calls (13 %) waited > 30 s, 37 h total.                                                                                 |
| P4  | Narrow the `*.bzl` graph-wide fallback (`graph_wide_change_reason`, `devinfra/ci/bazel_ci.py`) to `.bzl` files that can reach the bazel-diff gaps.               | Any `.bzl` edit forces a full sweep (~270 s extra; 4 of 33 heads). Gaps: [bazel_diff_starlark.md](../../ci/debug/bazel_diff_starlark.md) (`.bzl` constants reaching rules through `package(features=…)`). Needs a probe set rerun on bazel-diff 81 first. |
| P5  | Report the hung Execute stream to BuildBuddy support.                                                                                                            | See § E.                                                                                                                                                                                                                                                  |

**Gotcha (Nix checks):** "Re-run failed jobs" reuses the old synthetic merge commit, so it rebuilds the same broken input. Push or rebase instead.

## E. Hung Execute stream (BuildBuddy)

One incident, 2026-12-04 12:48–12:54 UTC; 3 stalled spawns of ~400k (`execute_stalls.py` scan of 852 invocations, 2026-12-03 → 12-05):

- [6b802717](https://app.buildbuddy.io/invocation/6b802717-41ea-542a-b951-57053ba507fa) `//devinfra/js/debundle/e2e:commuting_statements_test` test.xml spawn (action `b42ecff5158f…/494`): Execute at 12:48:30, no execution recorded by BuildBuddy, resent at 12:54:34, finished in 1 s. Held the critical path 373 s.
- Same invocation, `:imported_primitive_test`: worker done ~12:48:24, result reached Bazel 311 s later.
- [98cecae7](https://app.buildbuddy.io/invocation/98cecae7-47f4-5de0-ac3d-35106aa111ba) `export_reentry_report_test` test.xml spawn: Execute at 12:49:01, no execution recorded, resent at 12:53:25.

No client fix: Bazel 9's `GrpcRemoteExecutor` has no per-stream deadline, `--remote_timeout` does not bound Execute/WaitExecution, and keepalive kept the connection up. Not the [action-merge hedge hang](../../buildbuddy/debug/ci_remote_cancellation/action_merge_hedge_hang.md). The resends recovered only because `build:ci --remote_retries=1` (`.bazelrc`).

## Undiagnosed

- **D. Base churn rebuilt Rust.** #21986 head `9c0ef3a2` touched no Rust but rebuilt 130 s of Rust crates (1 of 33 heads). Next: compare action keys of one rebuilt crate against the previous head's invocation.
- **nix-attic-push** ("Nix Attic push") fails on every devel push since 2026-12-04 20:49 UTC, still on 2026-12-06. No latency cost yet, but devel stops populating Attic, so later Nix jobs lose cache hits.

## Follow-ups

- Re-time CI selection now that #22125 landed. If passes stay > 15 s, look at runner speed: per-command cost was ~2 s after 22:00 UTC vs ~0.55 s on the probe runner, unexplained. [bazel_diff_selection_latency.md](../../ci/debug/bazel_diff_selection_latency.md).
- CI guard: fail when `bazel mod graph` exits non-zero, so a new failing extension cannot silently restore the bisection.
- bazel-diff 81 `--partialGraph` + `--baseHashes` derive head hashes without `bazel query` when a diff edits only regular source files; worth one matched experiment ([bazel_diff_base_hash_cache.md](../../ci/debug/bazel_diff_base_hash_cache.md)).
