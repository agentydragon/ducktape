# bazel-diff selection latency

Status: open. Most of each selection pass is `bazel-diff`'s own `bazel mod graph` call, which fails in this repository (exit 2). Its result is therefore wrong as well as slow.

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

## Module lockfile

`bazel mod graph` evaluates every module extension. On fresh runners, from experiment PR [#20831](https://github.com/agentydragon/ducktape/pull/20831), first command in each case:

| Command                                         | No lockfile                                                      | Lockfile committed                                            |
| ----------------------------------------------- | ---------------------------------------------------------------- | ------------------------------------------------------------- |
| `bazel mod graph`                               | 60.8 s (`pip` 43.6 s, `conda` 47.0 s, `apt` 24.3 s; overlapping) | 34.7 s (`crate` + Rust host tools about 20 s, `conda` 12.9 s) |
| `generate-hashes`                               | 45.1 s, 49.1 s                                                   | 39.3 s, 38.8 s                                                |
| `bazel test //devinfra/ci/reports:test_publish` | 38.1 s, 39.2 s                                                   | 36.7 s, 36.7 s                                                |

A committed lockfile is 19.3 MB, 16.1 MB of it `rules_distroless` APT metadata. It mainly helps cold runners, and the runner cache in `bazel_ci.py` already covers warm ones. On warm CI it changed nothing (table above).

## Next step

Make the probe unnecessary, or make it succeed:

1. **Stop the wasted call.** bazel-diff's answer is wrong anyway, because `mod graph` fails. Upstream, ask for a flag that declares Bzlmod state, or that skips `BazelModService` when `--excludeExternalTargets` is set. Until then, a `-b` wrapper could answer `mod graph` itself, but that adds a shim to maintain.
2. **Fix the failing extensions.** Find the module that uses `crate_universe` without a lockfile (`bazel mod show_extension @@rules_rust+//crate_universe:extension.bzl%crate`), and the `envoy_api` import of `com_google_googleapis_imports`. Override or patch them so that `bazel mod graph` exits 0.

Either change should save 3–30 s per PR selection. Re-time with the probe PRs afterwards.
