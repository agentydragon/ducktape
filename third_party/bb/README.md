# Unreleased `bb` CLI pin

<!-- CLEANUP(added 2026-12-29): Delete this directory and
  .github/workflows/bb-unreleased.yml, and repoint the `bb` entry in
  nix/artifact-pins.json and the version in nix/packages/bb.nix at the stock
  buildbuddy-io/bazel release, once a bb CLI release (> 5.0.518) contains
  buildbuddy#14097 (merge commit 6f32c5939f41). -->

`bb remote` treated a log-stream reset (`RST_STREAM`) as a failure of an
already-accepted run and replayed it; stock 5.0.512–5.0.518 still do. Upstream
fixed it in [buildbuddy#14097](https://github.com/buildbuddy-io/buildbuddy/pull/14097)
(merged 2026-12-17, after 5.0.518). Tracking issue: #13270. Until a release
carries it, the `bb` pin ships our own build of that commit.

`build_bb.sh` runs the same Bazel invocation as the linux-amd64 leg of upstream's
`release-cli.yaml` (`--stamp -c opt --strip=always --config=static`, musl-static).
`bb version` reports `5.0.518-6f32c59`.
`.github/workflows/bb-unreleased.yml` builds it and publishes the binary as a
content-addressed release (`release/bb-unreleased/sha256-<hash12>`), which
`nix/artifact-pins.json` points at.

**Deviation:** not a row in `devinfra/ci/artifact_targets.json`: the input is
upstream BuildBuddy source, not a ducktape Bazel target, and their module graph
only builds with their repo as the Bazel root.
