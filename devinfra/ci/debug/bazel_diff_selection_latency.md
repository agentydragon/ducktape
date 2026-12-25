# bazel-diff selection latency

[PR #22125](https://github.com/agentydragon/ducktape/pull/22125) restored successful module evaluation for bazel-diff 81.1.0 on 5 December 2026. The warm pass went from 37 Bazel commands to six. Recent slow selections still contain cold repository work. Keep the runner-local `MODULE.bazel.lock` cache. The matched GitHub experiment below found 1–2 s of required-job improvement from tracking the file.

## 22 December 2026 — reuse the base query within a PR run

For edits to existing Go, Lean, Markdown, Python and TypeScript sources, including TSX,
run both hash commands with `--partialGraph` and give the second command the first
command's `--baseHashes`. The base is still the verified first parent of the synthetic
merge. Both files live in the same temporary directory and expire together. bazel-diff
can reject derivation and run a full query, for example when a module input changes.

Two hosted cProfile replays compared the original driver with these flags using the
same merge commits and runner-local lockfile cache. Times cover selection through the
final test query. They exclude test and build execution, queueing and GitHub overhead.
The first run on each runner took 54–57 s and is excluded from the warm comparison.
Ranges show repeated measurements on the same runner.

| Replay                                                                              | Build targets | Tests |  Full (s) | Partial (s) |
| ----------------------------------------------------------------------------------- | ------------: | ----: | --------: | ----------: |
| [#27397](https://app.buildbuddy.io/invocation/38f4d5b6-03c8-4aa5-8f98-193f08bed8b8) |             3 |     2 |      19.3 |   13.3–13.4 |
| #27395                                                                              |            13 |     4 | 18.9–19.3 |   13.0–13.3 |
| #27404                                                                              |            29 |    21 |      18.9 |        12.9 |
| [#27402](https://app.buildbuddy.io/invocation/5dccf032-86cc-444b-a989-37f6c4b923f7) |         1,605 |   623 |      21.2 |   14.8–15.4 |
| #27349                                                                              |           158 |    23 |      22.0 |        16.1 |
| #27391                                                                              |            30 |    15 |      25.4 |        14.5 |
| #27411 (BUILD edit)                                                                 |           965 |   420 |      21.9 |        23.0 |

Sorted raw affected labels, filtered build targets and test labels matched in every
pair. The BUILD edit forced another query and still paid for recording recipes
(43 MB per file versus 14 MB). Keep the regular two-query path for mixed, structural
and unclassified changes. Graph-wide inputs retain the full sweep. Use
`git diff --no-renames` so the old path of a renamed manifest also participates.

## 5 December 2026 follow-up

On exact Agentplane changes [#22262](https://app.buildbuddy.io/invocation/c59aee94-ced6-46ff-9880-4c3f543eccf6) and
[#22275](https://app.buildbuddy.io/invocation/4c231960-0378-43fa-b611-96d36ee4d932), the first
`bazel mod graph` took 33.42–33.88 s and the candidate command took 0.29–0.30 s in
the same server. Sharing that first mod result between the base and candidate
can save only the latter interval on these runs. With repository caches already
populated and a fresh output base, the first mod command dropped from 30–31 s
to about 7 s across three matched inputs. That isolates repository warmth as a
promising input to cold setup. A representative end-to-end comparison would need
the production cache-hit rate and the cost of restoring repository content.

### Tracked module lockfile versus the current runner cache

Two matched fresh-runner pairs used the same Go source diff, five affected build
labels, and one cached test. The treatment base added a 19 MB tracked lockfile.
Both variants ran through normal GitHub PR CI.

| Clock                                    | Runner-local cache |  Tracked lockfile |
| ---------------------------------------- | -----------------: | ----------------: |
| Required Bazel job, created to completed |          96 / 98 s |         94 / 97 s |
| Base hash generation                     |  45.040 / 42.822 s | 40.151 / 40.271 s |
| Complete CI driver                       |  74.046 / 71.320 s | 68.985 / 72.085 s |

[Control PR #22309](https://github.com/agentydragon/ducktape/pull/22309) ·
[Tracked PR #22308](https://github.com/agentydragon/ducktape/pull/22308) ·
[Control Actions](https://github.com/agentydragon/ducktape/actions/runs/47521969522) ·
[Tracked Actions](https://github.com/agentydragon/ducktape/actions/runs/47521966070).

With the server retained, two alternating driver runs per variant took
15.710 / 16.085 s with the runner cache and 17.569 / 16.939 s with the tracked
file. One cold Git transfer grew from 90.10 to 92.30 MiB.
[Warm runner](https://app.buildbuddy.io/invocation/118c4b81-03a5-478a-a530-3adff175ec22).

In separate fresh-clone profiles, first mod took 30.24 s with the runner cache
and 26.61 s with the tracked file. Tracking skipped 22.63 s of APT extension
evaluation. This evaluation overlapped Rust repository work, including
17–20 s in the Rust host-tools repository, much of it archive extraction.
Measure how often that extraction lands on the current critical path before
changing the runner or repository-cache transport.
[Control profile](https://app.buildbuddy.io/invocation/72ee4ee4-a114-429f-a2bd-a0158d394351) ·
[Tracked profile](https://app.buildbuddy.io/invocation/fc41673b-8d75-4a3d-b10a-cf4d292cdb53).

Both scratch PRs are closed. Keep the existing disposable runner lockfile cache.
For changes that can prove a narrower input closure, prioritize reducing graph
work on the normal PR path. The
[base-hash replay](bazel_diff_base_hash_cache.md#5-december-2026-follow-up)
quantifies the smaller local-hit opportunity.

## bazel-diff 81: failing extensions cost ~35 Bazel commands per pass

Each `generate-hashes` pass fingerprints module repositories through `bazel mod`, even with `--excludeExternalTargets`. When `mod graph` reports a failed extension, bazel-diff cannot prefetch repository mappings in one call. It instead splits its `mod dump_repo_mapping` batches, retrying each half that fails (exit 37). [Source at v81.1.0](https://github.com/Tinder/bazel-diff/blob/v81.1.0/src/bazel.rs) (`prefetch_module_mappings`, `run_mod_over_repos`).

Matched passes on one runner, alternating configurations three times. `before` is devel `4d39f6a9`. `after` is the prototype with both dependency patches. [Runner log](https://app.buildbuddy.io/invocation/9d3fa22b-b581-4d3d-ac9a-4ed064b31f54).

| Pass (warm server) | Bazel commands |    Duration |
| ------------------ | -------------: | ----------: |
| before             |             37 | 20.1–22.2 s |
| after              |              6 |   5.4–7.2 s |

A single 4-language edit selected the same 864 targets with and without the prototype ([equivalence run](https://app.buildbuddy.io/invocation/dedc6cdc-7161-46ee-b8b2-6c5815221f72)).

In CI, all 7 PR selections between 22:05 and 01:50 UTC (2026-12-04/05) took 174–259 s, against 46–78 s on v47 earlier that day. The time sat before each pass's `bazel query`, where the `bazel mod` calls run: 58–165 s per pass, or about 2 s per command if each pass ran the same 37. Two v81 selections at 14:46–14:57 UTC (#22012, #22014) took 50–64 s, close to the runner measurement above. Why per-command cost rose after 22:00 is not established; the fix removes 31 of the 37 commands either way.

The failing extensions:

- protobuf 36.2 calls `crate.from_specs()` from the deprecated `@rules_rust//crate_universe:extension.bzl` without a lockfile. crate_universe rejects that in a non-root module.
- envoy_api `0.0.0-20251216-6ef568c` imports `com_google_googleapis_imports`, which googleapis' `switched_rules` no longer generates.

The fix patches Protobuf 36.2 to drop the failing call and pins [Envoy API `0.0.0-20260130-84e8436`](https://github.com/bazelbuild/bazel-central-registry/pull/8946), which uses per-language Google APIs modules. Keep `bazel mod graph` exiting 0 to avoid bringing back bisection.

## bazel-diff 47: where the time went

On a PR with nothing affected, `bazel_ci.py` spends about 44 s between driver start and runner completion. Example: [no-op job](https://github.com/agentydragon/ducktape/actions/runs/46331603145/job/141562515563), 30 Nov 2026.

That driver runs `bazel-diff generate-hashes` twice, once for base and once for head. CI's Bazel servers were warm in all 36 sampled PR jobs: server age 49–109 min, no restarts. Probe PRs [#20838](https://github.com/agentydragon/ducktape/pull/20838) (no lockfile) and [#20839](https://github.com/agentydragon/ducktape/pull/20839) (lockfile committed) timed each command. Each probe edited the driver in its base branch, so its head selected normally.

| Step                                           | No lockfile | Lockfile committed |
| ---------------------------------------------- | ----------- | ------------------ |
| `git fetch --depth=2` + checkout               | 0.5 s       | 0.6 s              |
| base `generate-hashes`                         | 20.2 s      | 22.2 s             |
| └ gap between `bazel info` and `bazel version` | 12 s        | 13 s               |
| └ `bazel query //...:all-targets`              | 3.8 s       | 6.4 s              |
| head `generate-hashes`                         | 14.1 s      | 22.2 s             |
| └ gap between `bazel info` and `bazel version` | 10 s        | 16 s               |
| └ `bazel query //...:all-targets`              | 2.3 s       | 3.6 s              |

Each gap is bazel-diff v47's `BazelModService` running `bazel mod graph`. The call runs through `-b`, but bazel-diff discards its stderr, and `mod` doesn't upload to BuildBuddy (the `NotFound` invocation IDs in CI logs). A third probe logged to a file instead: `mod graph` took 2.85 s and 1.40 s and **exited 2** both times. The `info`-to-`version` gaps were 3 s and 2 s on that run, so the call's cost varies widely between runners.

bazel-diff uses that call only to check whether Bzlmod is enabled, and it runs even with `--excludeExternalTargets`. A non-zero exit makes it conclude Bzlmod is off. [Source at v47.0.0](https://github.com/Tinder/bazel-diff/blob/57ca4c9bc2009f452dbdc34ce758415da494d73e/cli/src/main/kotlin/com/bazel_diff/bazel/BazelModService.kt).

`bazel mod graph` evaluates every module extension, including two that no build needs and that fail at `devel` 6ff4846d:

- `@@rules_rust+//crate_universe:extension.bzl%crate`: "crate_universe extension call `crates` is in a non-root module but has no lockfile".
- `@@googleapis+//:extensions.bzl%switched_rules` does not generate `com_google_googleapis_imports`, which `envoy_api` 0.0.0-20251216 imports.

Bazel itself spent 1.2 s inside one profiled CI `mod` command. The rest of each gap is the failed extension evaluation, or bazel-diff's own work around the call. `--watchfs` on the probe base left the gaps at 9 s and 11 s, so per-command file-change checking (`handleDiffs`) is not the cause.

## Ruled out

- **Fetch and checkout:** the runner already holds the merge commit at depth 1, so `git fetch --depth=2` costs about 0.4 s. It cost 7.7 s only in a probe without that sync.
- **Cold disk:** reading every tracked file took 0.3 s on a freshly resumed runner.
- **Option alternation:** bazel-diff calls plain `bazel`, while tests use `--config=rbe --config=ci`. A warm server kept its state across that switch: a test, then `generate-hashes` in 5.1 s.
- **File-change scan:** `--watchfs` didn't shorten the gaps (above).
- **Base-hash caching:** still deferred; see [bazel_diff_base_hash_cache.md](bazel_diff_base_hash_cache.md).

## Pre-v81 module lockfile experiment

`bazel mod graph` evaluates every module extension. On fresh runners, from experiment PR [#20831](https://github.com/agentydragon/ducktape/pull/20831), first command in each case:

| Command                                         | No lockfile                                                      | Lockfile committed                                            |
| ----------------------------------------------- | ---------------------------------------------------------------- | ------------------------------------------------------------- |
| `bazel mod graph`                               | 60.8 s (`pip` 43.6 s, `conda` 47.0 s, `apt` 24.3 s; overlapping) | 34.7 s (`crate` + Rust host tools about 20 s, `conda` 12.9 s) |
| `generate-hashes`                               | 45.1 s, 49.1 s                                                   | 39.3 s, 38.8 s                                                |
| `bazel test //devinfra/ci/reports:test_publish` | 38.1 s, 39.2 s                                                   | 36.7 s, 36.7 s                                                |

A committed lockfile is 19.3 MB, 16.1 MB of it `rules_distroless` APT metadata. The runner cache in `bazel_ci.py` already covers warm runners. The v81 GitHub experiment above measures the marginal value on the current path.
