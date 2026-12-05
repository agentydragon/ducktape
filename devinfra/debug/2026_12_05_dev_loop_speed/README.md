# Dev-loop speed, 2026-12-04/05

Status: open. Sample: 34 Bazel CI PR jobs of debundle/Lean PRs (#21494–#22063), 2026-12-04 10:29 → 2026-12-05 01:41 UTC; Nix check jobs and `bb remote` invocations over 2026-12-04 00:13 → 2026-12-05 02:18 UTC. Scratch data (not committed, `/tmp` is reaped): `/tmp/claude-agentydragon/agents/2026_12_05/workflow-speed/{bazelci,nixcheck,bbr}/`, `/tmp/claude-agentydragon/agents/2026_12_05/ci-select/{data,exp}/`.

## Ranked: expected time saved × frequency

| #   | Item                                                                | Saved per hit                                                                         | Frequency                                                            | State                                                         |
| --- | ------------------------------------------------------------------- | ------------------------------------------------------------------------------------- | -------------------------------------------------------------------- | ------------------------------------------------------------- |
| 1   | A: bazel-diff 81 bisects `bazel mod` calls                          | ~30 s per selection warm (measured); ~100–180 s on the slow 22:05+ runners (inferred) | every non-graph-wide PR Bazel CI job; ≤430 PR `remote run`s per 26 h | [#22125](https://github.com/agentydragon/ducktape/pull/22125) |
| 2   | Nix wheel check compiled codex from source                          | ~44 min per hit job; 35 jobs, ~1,530 runner-min lost                                  | every Nix check job while a Nixpkgs bump lacks a cache hit           | fixed by #22031; guards = proposals P1, P2                    |
| 3   | C: manual generated files still selected                            | up to the manual chain's critical path (172 s in #21962)                              | linked_certificate `.out` selected in 7 of 33 heads                  | [#22122](https://github.com/agentydragon/ducktape/pull/22122) |
| 4   | B, E                                                                | see `ci-build`                                                                        | see `ci-build`                                                       | `ci-build` agent                                              |
| 5   | D, F                                                                | TODO(lead)                                                                            |                                                                      | open                                                          |
| 6   | `bb remote` runner wait                                             | p90 87 s, p99 810 s before the inner command                                          | 13 % of agent `bbr` calls wait > 30 s                                | proposal P3                                                   |
| 7   | nix-attic-push fails on every devel push since 2026-12-04 20:49 UTC | reliability, no latency yet                                                           | every devel push                                                     | undiagnosed                                                   |

## Bazel CI job time

Per job (GitHub job start → end): p50 267 s, p90 557 s. By class, p50/p90:

| Class                   |   p50 |   p90 |
| ----------------------- | ----: | ----: |
| Lean                    | 208 s | 302 s |
| Rust                    | 323 s | 699 s |
| Full sweep (graph-wide) | 477 s | 697 s |
| Docs                    | 176 s | 273 s |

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

## B, E (with `ci-build`)

TODO(lead): one line each + PR links.

## D, F

TODO(lead).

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
