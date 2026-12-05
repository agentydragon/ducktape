# devinfra/ci

CI-side utilities and configuration.

## Where Bazel CI runs tests

GitHub Actions drives [Bazel CI](../../.github/workflows/bazel-ci.yml). A BuildBuddy remote runner
runs Bazel, and Bazel schedules individual test actions on remote executors. PRs select affected
targets, while devel pushes and graph-wide changes select the full CI target set. A cached test
result can satisfy either selection.

| Tests                                                                   | Executor and reason                                                                                                                                                                                                                                                                                                                                 |
| ----------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Ordinary tests, including the Agentplane Pod, dispatcher and MCP suites | BuildBuddy-managed executors. These tests run without nested hardware virtualization.                                                                                                                                                                                                                                                               |
| `//agentplane/system_tests/suites:test_vm`                              | Self-hosted `kvm-vm` pool. The cluster runs the BuildBuddy workers as KubeVirt VMs. Each worker exposes `/dev/kvm` to the Docker test action, so the inner KubeVirt guests for the Claude and Codex scenarios boot with hardware acceleration. The test requires KVM. The measured configuration permits recycling the K3s fixture between actions. |
| `//agentplane/system_tests/suites:test_firecracker`                     | The same hosted pool supplies the KVM device needed to boot Firecracker guests.                                                                                                                                                                                                                                                                     |
| `//agentplane/system_tests/suites:test_vm_tcg`                          | Managed BuildBuddy with QEMU software emulation. Run explicitly to compare the same VM cases with the hosted KVM suite.                                                                                                                                                                                                                             |

The hosted VM route was faster and had fewer first-attempt failures in paired runs of the same
source revisions. The [latency report](https://agentydragon.github.io/ducktape/latency/#vm-shadow)
and [reliability report](https://agentydragon.github.io/ducktape/reliability/#vm-shadow) track
the sample, uncertainty and follow-up evidence. Test execution time and time spent waiting for a worker
are separate measurements.

To compare the two [VM targets](../../agentplane/system_tests/suites/BUILD.bazel) on demand,
run both at the same revision and force fresh test results:

```sh
bbr test --test_tag_filters= --nocache_test_results --flaky_test_attempts=2 \
  //agentplane/system_tests/suites:test_vm //agentplane/system_tests/suites:test_vm_tcg
```

The completed devel experiment recorded pairs in `vm-pair-<run_id>-<run_attempt>` Actions artifacts.
Version 2 of `pair.json` identifies the executor directories with `required_route` and `shadow_route`.
Earlier artifacts stored the required managed results under `managed/` and the hosted KVM results under `shadow/`.

## PR visual review

The publisher moved with its code to <../pr_visuals/README.md>.

## `artifact_targets.json`

Single source of truth for Bazel targets, released filenames, and release
grouping for every artifact pinned in `nix/artifact-pins.json` (except `bb`,
which is an external buildbuddy-io binary). Consumed by:

- <../../.github/workflows/release.yml> — publishes each release group. Its
  `matrix` job builds nothing: `plan_releases.py` turns this file into a
  `matrix.include` of only the groups whose content changed, reading what
  bazel-ci already built. How that works, and what was rejected on the way:
  <docs/publish_planning.md>.
- <../../.github/workflows/nix-wheel-check.yml> — the PR-time nix
  imports-check gate. Rebuilds artifacts from PR source and feeds them into
  `nix build .#packages.x86_64-linux.<pin>` via `DUCKTAPE_ARTIFACT_OVERRIDES`
  (see `flake.nix`).

### Schema

Two tables, symmetric on pins:

```text
pins:
  <pin_name>:
    target:    Bazel label to build; external targets use the canonical `@@` spelling BES reports
    filename:  released asset name — the built file basename and download-URL component
    release:   release group this pin ships in
```

Every published pin corresponds 1:1 to a same-named entry in `nix/artifact-pins.json`. A new
release can be listed here before its first publish; PR-time source overrides build and check the
new package, then `sync-pins.yml` adds its pin after the release is reachable from `devel`.
`//devinfra/ci:test_artifact_pins` requires existing Ducktape pins to use canonical asset URLs for
the registered release group and filename. This is the release-tag cutover gate. It fails until
`sync-pins.yml` has moved every Ducktape pin to the `release/<group>/sha256-<hash>` namespace.

```text
releases:
  <release_name>:
    tests:             (optional) Bazel test targets to run before publishing
    nixPackage:        (optional, default false) has a `.#packages.x86_64-linux.<release_name>`
                       flake output the PR gate builds + imports-checks
    bazelFlags:        (optional) extra flags passed to bazel build
    releaseMetadata:   (optional, default false) upload a <binary>.release.json per release binary
    metadataPlatform:  (optional) `platforms` string in that release.json
```

Every pin assigned to a release has equal standing. `release-artifact` hashes
the complete, filename-addressed asset set to build the release tag suffix and
uploads every asset. A one-asset release uses that asset's SHA-256 as its release
identity.

`release_assets.py` resolves each asset path from the build event stream by target
label and checks its basename against `filename`. The planner uses the same
target/name pair to derive release identities; uncertain results stay in the
matrix for the asset job to resolve after building.

`nixPackage: false` means release.yml still publishes it but the PR gate
skips it — typical for binary drops (bbapi, claude-hook, debundle,
skills) whose nix package is a trivial `install`/`autoPatchelfHook`;
bazel-ci already rebuilds them from source so the gate would be redundant.

### Notes on specific entries

**`debundle.bazelFlags: "-c opt --@rules_rust//:extra_rustc_flag=-Cdebuginfo=1"`**

Ship an optimized binary — opt-level=3 LLVM optimizations, debug-assertions
off. Cuts `modules propose` wall on the tana corpus from ~5 min to ~45 s
(7x). `-Cdebuginfo=1` (line tables only) preserves addr2line + inlined-frame
resolution for downstream perf profiling at ~5–10% size cost.

**`aiquota` / `aiquota-extension`**

Two pins ship on one release tag: the Python wheel and the GNOME Shell
extension zip come out of one `bazel build //aiquota:aiquota_wheel
//aiquota/gnome:aiquota_zip` invocation, and `nix/packages/gnome-shell-aiquota.nix`
consumes both via `artifacts.aiquota` and `artifacts.aiquota-extension`.
Changing either asset changes the release identity and publishes both assets.

## Removing legacy release tag support

Confirm the latest full publication run on `devel` succeeded. Check for blocked
or failed rows, including any omitted from the publish matrix. Then run the
read-only cutover gate with a GitHub token that has Contents read access.

```sh
GH_TOKEN="$(gh auth token)" bb run //devinfra/ci:verify_release_cutover_bin
```

The gate reads the release roster and Nix pins at one GitHub `devel` commit. It
requires an asset-complete published `release/<component>/sha256-<12 lowercase hex>`
release per component, including skills with no Nix pin. The tag must point to
a commit reachable from `devel`. Each managed pin must use a new-format release
of the expected component and match the corresponding uploaded asset's GitHub
SHA-256 digest. The check fails when a required digest is unavailable.

This is a point-in-time check. An earlier release commit can satisfy it, so
the successful full publication run is the separate check for current content.

## Bootstrap dependencies

The shared [Bazel action](../../.github/actions/bb-remote/action.yml) invokes
`bb remote` directly. Runner defaults (including its image) come from the repo
`.bbrc`; the action image comes from `devinfra/image_pins.json`.
Keep that bootstrap command independent of the standalone `bbr` wheel when
changing CI prerequisites: an older pinned wheel cannot supply a newly added
entry point. The wheel pin is in
[`nix/artifact-pins.json`](../../nix/artifact-pins.json); interactive
[`bbr`](../buildbuddy/bbr.py) delegates repository defaults to the same native `.bbrc`.
