# bazel-diff selection latency

Status: open. Most of each selection pass is `bazel-diff`'s own `bazel mod graph` call. The `--watchfs` probe is pending.

## Where the time goes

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

Each gap is bazel-diff v47's `BazelModService` running `bazel mod graph`. That call does not go through `-b`, and it doesn't upload to BuildBuddy, which explains the `NotFound` invocation IDs in CI logs. The call only checks whether Bzlmod is enabled, and it runs even with `--excludeExternalTargets`. [Source at v47.0.0](https://github.com/Tinder/bazel-diff/blob/57ca4c9bc2009f452dbdc34ce758415da494d73e/cli/src/main/kotlin/com/bazel_diff/bazel/BazelModService.kt).

On a lightly used warm server the same `mod graph` took 0.2–0.3 s, and a whole warm `generate-hashes` took 4–5 s. That was measured on a fresh BuildBuddy runner after one cold pass. CI's servers have also analysed full `//...` sweeps on earlier jobs.

The hypothesis is per-command file-change checking (`handleDiffs`) over that much larger Skyframe graph. The push job's test-command profile showed `handleDiffs` at 12.4 s. This has not been verified.

## Ruled out

- **Fetch and checkout:** the runner already holds the merge commit at depth 1, so `git fetch --depth=2` costs about 0.4 s. It cost 7.7 s only in a probe without that sync.
- **Cold disk:** reading every tracked file took 0.3 s on a freshly resumed runner.
- **Option alternation:** bazel-diff calls plain `bazel`, while tests use `--config=rbe --config=ci`. A warm server kept its state across that switch: a test, then `generate-hashes` in 5.1 s.
- **Base-hash caching:** still deferred; see [bazel_diff_base_hash_cache.md](bazel_diff_base_hash_cache.md).

## Module lockfile

`bazel mod graph` evaluates every module extension. On fresh runners, from experiment PR [#20831](https://github.com/agentydragon/ducktape/pull/20831), first command in each case:

| Command                                         | No lockfile                                                      | Lockfile committed                                            |
| ----------------------------------------------- | ---------------------------------------------------------------- | ------------------------------------------------------------- |
| `bazel mod graph`                               | 60.8 s (`pip` 43.6 s, `conda` 47.0 s, `apt` 24.3 s; overlapping) | 34.7 s (`crate` + Rust host tools about 20 s, `conda` 12.9 s) |
| `generate-hashes`                               | 45.1 s, 49.1 s                                                   | 39.3 s, 38.8 s                                                |
| `bazel test //devinfra/ci/reports:test_publish` | 38.1 s, 39.2 s                                                   | 36.7 s, 36.7 s                                                |

A committed lockfile is 19.3 MB, 16.1 MB of it `rules_distroless` APT metadata. It mainly helps cold runners, and the runner cache in `bazel_ci.py` already covers warm ones. On warm CI it changed nothing (table above).

## Next step

[#20838](https://github.com/agentydragon/ducktape/pull/20838) adds `common --watchfs` to the probe base. If the `mod graph` gaps collapse, enable `--watchfs` for CI commands and re-time the test command too.

If they don't, profile one CI `bazel mod graph`. Neither the BES upload nor the `-b` wrapper sees it, so capture it with `--profile` from inside the driver on a probe branch.
