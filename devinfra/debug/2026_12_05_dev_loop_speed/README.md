# Dev-loop speed, 2026-12-04/05

Status: open. Sample: 34 Bazel CI PR jobs of debundle/Lean PRs (#21494–#22063), 2026-12-04 10:29 → 2026-12-05 01:41 UTC; Nix check jobs and `bb remote` invocations over 2026-12-04 00:13 → 2026-12-05 02:18 UTC. Scratch data (not committed, `/tmp` is reaped): `/tmp/claude-agentydragon/agents/2026_12_05/workflow-speed/{bazelci,nixcheck,bbr}/`, `/tmp/claude-agentydragon/agents/2026_12_05/ci-select/{data,exp}/`.

## Ranked: expected time saved × frequency

| #   | Item                                                                | Saved per hit                                                                                    | Frequency                                                            | State                                                                                             |
| --- | ------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| 1   | A: bazel-diff 81 bisects `bazel mod` calls                          | ~30 s per selection warm (measured); ~100–180 s on the slow 22:05+ runners (inferred)            | every non-graph-wide PR Bazel CI job; ≤430 PR `remote run`s per 26 h | [#22125](https://github.com/agentydragon/ducktape/pull/22125)                                     |
| 2   | Nix wheel check compiled codex from source                          | ~44 min per hit job; 35 jobs, ~1,530 runner-min lost                                             | every Nix check job while a Nixpkgs bump lacks a cache hit           | fixed by #22031; guards = proposals P1, P2                                                        |
| 3   | F: any `.bzl` edit forces a full sweep                              | ~270 s (full sweep p50 477 s vs Lean 208 s)                                                      | 4 of 33 heads                                                        | proposal P4; layout move alone does not help                                                      |
| 4   | B: Rust crates compile in target and exec configuration             | −172 remote actions, −27 % Rust compile and −48 % test executor time; critical path within noise | Rust class, 9 of 33 heads (p50/p90 323/699 s)                        | [#22192](https://github.com/agentydragon/ducktape/pull/22192); gaffer-private needs the same flag |
| 5   | C: manual generated files still selected                            | up to the manual chain's critical path (172 s in #21962)                                         | linked_certificate `.out` selected in 7 of 33 heads                  | [#22122](https://github.com/agentydragon/ducktape/pull/22122)                                     |
| 6   | E: hung BuildBuddy Execute stream                                   | ~6 min                                                                                           | 1 incident in 3 days (2 of 852 invocations, 3 of ~400k spawns)       | proposal P5 (BuildBuddy support); no config change                                                |
| 7   | D: base churn rebuilt Rust                                          | 130 s                                                                                            | 1 of 33 heads (#21986)                                               | uninvestigated                                                                                    |
| 8   | `bb remote` runner wait                                             | p90 87 s, p99 810 s before the inner command                                                     | 13 % of agent `bbr` calls wait > 30 s                                | proposal P3                                                                                       |
| 9   | nix-attic-push fails on every devel push since 2026-12-04 20:49 UTC | reliability, no latency yet                                                                      | every devel push                                                     | undiagnosed                                                                                       |

## Bazel CI job time

Per job (GitHub job start → end): p50 267 s, p90 557 s. By class, p50/p90:

| Class                   |   p50 |   p90 |
| ----------------------- | ----: | ----: |
| Lean                    | 208 s | 302 s |
| Rust                    | 323 s | 699 s |
| Full sweep (graph-wide) | 477 s | 697 s |
| Docs                    | 176 s | 273 s |

Down from p50 9.4 min on 2026-11-30. Docs PRs select 0 targets but still cost 104–299 s. 28/33 runners were warm; a fresh VM added ~7 s. Bazel CI was the last required gate in 25/33 heads.

Phases per job: `phases.tsv` (`scripts/parse.py`); critical paths `cp_<PR>.txt`; child invocations `children.tsv`.

## A. Selection overhead (bazel-diff 81)

Selection = runner start → end of the third `bazel query` (affected filter); from child-invocation timestamps (`ci-select/data/runners.txt`).

| Window (UTC)                      | bazel-diff                  | Selection |
| --------------------------------- | --------------------------- | --------: |
| 12-04 10:29–14:57, 22 jobs        | 47, or 81 for #22012/#22014 |   46–78 s |
| 12-04 22:05 → 12-05 01:41, 7 jobs | 81                          | 174–259 s |

Slow time sat before each pass's `bazel query`: base 97–165 s, head 58–90 s, vs 20–54 s and 3–19 s before. `bazel query` itself 3–5 s throughout.

Cause: bazel-diff 81.1.0 (#21639, landed 2026-12-04 14:28) fingerprints module repositories with `bazel mod` even under `--excludeExternalTargets`. Two dependency extensions fail (protobuf's lockfile-less non-root `crate.from_specs()`; envoy_api importing `com_google_googleapis_imports`), so bazel-diff cannot prefetch mappings and bisects `mod dump_repo_mapping`: 37 Bazel commands per pass. Wrapper trace: [runner](https://app.buildbuddy.io/invocation/e51b4e30-7374-442c-9b7c-32079f7f0512).

Fix #22125: `single_version_override` patches drop both usages (neither repository can exist today). Matched passes, one runner, 3 alternating rounds ([log](https://app.buildbuddy.io/invocation/9d3fa22b-b581-4d3d-ac9a-4ed064b31f54)): 37 → 6 commands, 20.1–22.2 s → 5.4–7.2 s per warm pass. Same 864 targets for a Python+Lean+Go+Rust edit ([log](https://app.buildbuddy.io/invocation/dedc6cdc-7161-46ee-b8b2-6c5815221f72)).

Not established: why per-command cost was ~2 s after 22:00 vs ~0.55 s on the probe runner and in #22012/#22014. Re-time CI selection after #22125 lands; if passes stay > 15 s, look at runner speed next.

Ruled out this round: Bazel server restart from the per-run `--bazelrc` startup option (server age at `before-test` 896–1760 s on slow runs, longer than the selection itself).

Follow-ups (not in #22125):

- CI guard: fail when `bazel mod graph` exits non-zero, so a new failing extension cannot silently restore the bisection.
- bazel-diff 81 `--partialGraph` + `--baseHashes` derive head hashes without `bazel query` when a diff edits only regular source files. Worth one matched experiment now that a pass is ~6 s; cross-run base caching stays deferred ([bazel_diff_base_hash_cache.md](../../ci/debug/bazel_diff_base_hash_cache.md)).

Details: [bazel_diff_selection_latency.md](../../ci/debug/bazel_diff_selection_latency.md).

## C. Manual targets built through generated files

bazel-diff reports generated files; the driver's `attr("tags", "manual", …)` filter cannot see them (no `tags` attribute). `lean_proof_test`'s `*_0__deps` genrules are `manual`, so their `.out` files dragged manual proof chains into `bazel test`.

- #21962 head [6bc65fc9](https://app.buildbuddy.io/invocation/6bc65fc9-c840-51d4-89c4-2d58dfd96df5): the 172 s critical path was `approaches/linked_certificate` (`linked_certificate_{quote_corejs,probe,examples}` → `axioms_test_check` → `axioms_test_0__deps`).
- `approaches/linked_certificate:axioms_test_0__deps.out` also selected in #21986, #21996, #21997, #22001, #22011, #22018 (critical paths 4–191 s; chain membership not captured).

Fix #22122: drop a generated file when its generating rule (`deps(file, 1)`) is `manual`. Recomputed on #21962 (base `ef32d2f7`, merge `7abf2342`; [log](https://app.buildbuddy.io/invocation/415531f8-97fd-4e82-8e49-e89004317c92)): 737 → 634 targets; removed = 103 `*_0__deps.out`, nothing added; `tests()` scope 217 → 217. At that merge no non-manual rule depends on `linked_certificate_examples` ([log](https://app.buildbuddy.io/invocation/dedc6cdc-7161-46ee-b8b2-6c5815221f72)), so the 172 s chain leaves the run.

## B. Rust crates built twice

The Rust tests build every Debundle crate in the target configuration (`k8-fastbuild`). The pipeline rules (`pipeline.bzl`: `analyzer`, `projector`, `runner`, `_apply_projector`, `resolver`) and `debundle_cli.bzl`'s `debundler` took the tools with `cfg = "exec"`, so the same crates built a second time in `rbe_linux_x64-opt-exec` (opt-level 3). In #22017 head `d088c299`, `//devinfra/js/debundle/cli:cli` took 24.6 s in the target configuration and 60 s in exec, and the exec chain set the critical path: 13–53 metadata actions (6–30 s each) → `cli` (21–66 s) → bin (45–88 s).

Fix [#22192](https://github.com/agentydragon/ducktape/pull/22192) builds the tools in the target configuration. It also sets `.bazelrc` `extra_rustc_flag=-Copt-level=1` for target Rust, because opt-level 0 tools ran 2–4× slower.

Each run below was `bbr test --config=ci //devinfra/js/debundle/...` on `2d3a04c1f0`, with a fresh comment appended to `source/js_ast.rs` (a core-crate PR). There was one run per variant; the critical path varies by about ±25 s between runs.

| Variant                | Invocation                                                                            | Remote actions |          Rust compile (worker-s) | Test runs (worker-s) | Critical path | Elapsed |
| ---------------------- | ------------------------------------------------------------------------------------- | -------------: | -------------------------------: | -------------------: | ------------: | ------: |
| devel                  | [df9ee1a3](https://app.buildbuddy.io/invocation/df9ee1a3-7ce3-43f5-882d-77c5ac136769) |           1149 | 6088 (exec: 175 actions, 1707 s) |                 2103 |         401 s |   430 s |
| target, opt 0          | [f07f10b6](https://app.buildbuddy.io/invocation/f07f10b6-ebc1-485d-8573-c68d85db8b13) |            973 |                             3907 |                 1825 |         355 s |   372 s |
| target, opt 1 (#22192) | [7d39c895](https://app.buildbuddy.io/invocation/7d39c895-f557-4851-a604-64364389367d) |            977 |                             4437 |                 1085 |         377 s |   404 s |

Excalidraw tool actions, devel / opt 0 / opt 1: `DebundleAnalyze` 21.8 / 86.1 / 21.5 s, `DebundleApply` 11.5 / 30.7 / 16.3 s, `DebundleExportGraphs` 18.5 / 39.9 / 17.1 s.

- The critical path barely moved. On the current layout it already ran through the target-configuration chain (metadata → `cli` → test binary), so what #22192 saves is executor time, which reduces queueing when the pool is busy.
- Evidence of the overlap: an opt-level 0 run that reused devel's perturbation token ([4d41103b](https://app.buildbuddy.io/invocation/4d41103b-5da4-4e56-b0e2-b467f2a139c5)) ran only 19 remote actions. Every target-configuration crate was already cached from the devel run.
- One-time cost: the flag changes the cache keys of all target Rust, so the first run rebuilds third-party crates ([cc9e7a4e](https://app.buildbuddy.io/invocation/cc9e7a4e-22fd-4c3a-936c-5fcf4e82968c)).
- gaffer-private uses these rules without ducktape's `.bazelrc`. Its tools would run at opt-level 0 (2–4× slower on Tana) with no compile saving. It needs the same `.bazelrc` line before its next ducktape pin bump.

## D. Base churn

#21986 head `9c0ef3a2` touched no Rust but rebuilt 130 s of Rust crates. Uninvestigated; likely a changed base or an invalidated cache key. Next: compare action keys of one rebuilt crate against the previous head's invocation.

## E. Hung Execute stream (BuildBuddy)

#21971 head [6b802717](https://app.buildbuddy.io/invocation/6b802717-41ea-542a-b951-57053ba507fa): `commuting_statements_test` held the critical path 373 s; its test ran 6.9 s. The follow-up test.xml spawn sent `Execute` at +329.7 s, got nothing until a second `Execute` at +693.8 s; BuildBuddy has no execution for the first request. `imported_primitive_test` (off the critical path) finished on the worker ~12:48:24 UTC and reached Bazel 311 s later. Both started in the 12:48 burst of ~350 test dispatches.

- Rate: 1 of 30 profiled PR test invocations (no profile: 21954, 22035, 22038, 22063). The 21494 hits were real long system tests.
- No client fix: Bazel 9's `GrpcRemoteExecutor` has no per-stream deadline; `--remote_timeout` does not bound Execute/WaitExecution; `--grpc_keepalive_time` defaults to 60 s, so the connection stayed up while the stream hung. Not the [action-merge hedge hang](../../buildbuddy/debug/ci_remote_cancellation/action_merge_hedge_hang.md): all 1,007 executions `COMPLETED`, link type `NEW`.
- Proposal P5 (owner): report to BuildBuddy support with the invocation and both actions (`//devinfra/js/debundle/e2e:commuting_statements_test`, action `b42ecff5158f…/494`, first Execute ~12:48:31 UTC absent from their records; `:imported_primitive_test`, worker done ~12:48:24, delivered ~12:53:35).

Recurrence scan, 2026-12-03 00:00 → 2026-12-05 ~08:00 UTC: 852 inner `bb remote` invocations with remote execution running > 3 min. The scan read 399,511 `execute remotely` spans from their profiles with [`execute_stalls.py`](execute_stalls.py) and checked each candidate against `bbapi --json execution`.

- 3 stalled spawns, all in one incident on 2026-12-04 12:48–12:54 UTC:
  - [6b802717](https://app.buildbuddy.io/invocation/6b802717-41ea-542a-b951-57053ba507fa) `commuting_statements_test` test.xml spawn: Execute at 12:48:30, no execution recorded, resent at 12:54:34, which finished in 1 s.
  - Same invocation, `imported_primitive_test`: the worker finished at 12:48:24 and Bazel got the result 311 s later.
  - [98cecae7](https://app.buildbuddy.io/invocation/98cecae7-47f4-5de0-ac3d-35106aa111ba) (`debundle-delete-unused-selectors`) `export_reentry_report_test` test.xml spawn: Execute at 12:49:01, no execution recorded, resent at 12:53:25.
- 30 invocations overlapped that window and sent ~1,500 Execute requests in it. The 3 above were the only ones that stalled.
- The other candidates were explained by an execution that was running in the gap: long system tests, test timeouts (`excalidraw_pipeline_*`, executor status 14), and sequential spawns.
- The two resends recovered only because `build:ci --remote_retries=1` is set. With 0 retries, those actions would have failed. Keep at least 1 retry when the CLEANUP in `.bazelrc` returns the setting to Bazel's default.
- Client mitigation: none worth making. The streams ended on BuildBuddy's side after 264 s and 364 s, not on a client timer. At one incident in three days, there is no case for a Bazel-side deadline even if one existed. Proposal P5 stands: file it with BuildBuddy, and include 98cecae7.

## F. `.bzl` edits force a full sweep

#21939 373 s and #22013 581 s, both edits to `devinfra/js/debundle/pipeline.bzl`; full-sweep class p50/p90 477/697 s (n=4).

The trigger is `graph_wide_change_reason` in `devinfra/ci/bazel_ci.py`: any changed path matching `*.bzl` anywhere is graph-wide (plus manifests, `MODULE.bazel`, `.bazelrc`, the driver). Moving the pipeline into `rust_pipeline/` (#22076, #22118) keeps it a `.bzl` file, so the move does not change F.

The fallback exists for bazel-diff gaps recorded in [bazel_diff_starlark.md](../../ci/debug/bazel_diff_starlark.md): `.bzl` constants reaching rules through `package(features=…)` change outputs without changing hashes. Macro, helper and constant edits that change rule attributes are selected correctly with the synthetic attribute hash.

Proposal P4: narrow the fallback to `.bzl` files that can reach those gaps (loaded by a `package()` call, or defining rules/aspects/transitions) and let other `.bzl` edits go through bazel-diff. Needs a probe set like the 4 November one, rerun on bazel-diff 81, before landing.

## Nix wheel check

Nixpkgs-master bump #21355 made "Check generated command policies" compile codex-0.172.0 from source on hosted runners, until #22031 removed the overlay. 35 jobs and ~1,530 runner-minutes lost. Data: `workflow-speed/nixcheck/{steps.tsv,steps.py}`.

**Gotcha:** "Re-run failed jobs" reuses the old synthetic merge commit, so it rebuilds the same broken input. Push or rebase instead.

Proposals for owner approval (workflow changes, not PRs):

- P1: block Nixpkgs bumps whose Nix checks fail or exceed a cache-miss budget.
- P2: 10-minute step timeout on "Check generated command policies", or a `nix build --dry-run` guard that fails when the closure needs a source build of a large package.

## nix-attic-push

Fails on every devel push since 2026-12-04 20:49 UTC (`workflow-speed/nixcheck/attic_runs.tsv`). No latency cost yet: devel pushes stop populating Attic, so later Nix jobs lose cache hits. Undiagnosed.

## `bb remote` round trip (`bbr`)

3,514 hosted `bb remote` build/test invocations, 2026-12-04 00:13 → 2026-12-05 02:18 UTC (`workflow-speed/bbr/all.jsonl`, `stats.jq`). `pre` = runner invocation start → inner Bazel command start (runner wait + git sync).

|             |    p50 |    p90 |   p99 |
| ----------- | -----: | -----: | ----: |
| outer       | 18.2 s |  208 s |       |
| pre         |  7.0 s |   87 s | 810 s |
| inner Bazel |  9.8 s | 70.5 s |       |
| post        |  0.5 s |  1.3 s |       |

- `pre` is 54 % of the median round trip; 464 calls (13 %) waited > 30 s, 37 h of waiting in total.
- Debundle subset (253 calls, `dbx.jsonl`): `pre` p50 8.2 s, p90 22 s.
- The most frequent command was `remote build //devinfra/gc:workspace_gc_wheel` (628 of 9,320 invocations in the window).

Proposal P3 (owner approval, runner/cluster config): size the remote-runner pool to the agent peak, or cap concurrent agent `bbr` calls; measure `pre` p90 after.
