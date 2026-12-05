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
the registered release group and filename in the `release/<group>/sha256-<hash>` namespace.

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
uploads every asset. The identity uses the unstamped build; for a one-asset
release it is that build's SHA-256. Uploaded stamped assets may hash differently.

`release_assets.py` resolves each asset path from the build event stream by target
label and checks its basename against `filename`. The planner uses the same
target/name pair to derive release identities; uncertain results stay in the
matrix for the asset job to resolve after building.

`nixPackage: false` means release.yml still publishes it but the PR gate
skips it — typical for binary drops (bbapi, claude-hook, debundle,
skills) whose nix package is a trivial `install`/`autoPatchelfHook`;
bazel-ci already rebuilds them from source so the gate would be redundant.

### Automatic pin selection

`sync-pins.yml` runs every 30 minutes. It promotes the latest CI-eligible
first-parent source on current `devel`, using that source's newest push CI run
and attempt. It walks past a missing or skipped run only when the commit
explicitly carries `[skip ci]`, as Flux deployment pins and runner/freecad
image pins do. Those commits remain **unbuilt**, even if they change code; this
does not prove an ancestor's artifacts match arbitrary later skipped changes.
A missing ordinary run (including delayed GitHub event creation), pending run,
or 32-commit traversal limit retains pins instead of selecting older evidence.
Failed or cancelled newer runs also never fall through to an older source.
Cancelled workflow runs and cancelled Bazel jobs cannot promote normal-build
evidence, matching the existing publication cancellation policy.
The RBE image pin continues to require its normal CI sweep.

The selected immutable SHA supplies the artifact registry, skills registry and
RBE image pin through GitHub's read API; discovery does not change the checkout.
Partial reruns use each record in GitHub's latest-job view and that job's own
attempt. A newer release matrix invalidates an older package job it omitted;
historical job lists are never stitched together to recover omitted rows.
Release creation dates never order promotions: an A → B → A revert selects the
existing A release again. Old or feature-branch CI runs cannot select pins,
including after a newer CI source requested A without changing any pins.

| Artifact category                                       | Evidence for the desired release tag                                                                                                                    |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Normal workspace targets and skills                     | Deterministic normal-build invocation, exact source, full-sweep patterns, Bazel options and RBE image                                                   |
| Manual targets, external targets, custom configurations | Same run/attempt's successful package release job and successful deterministic unstamped build, with exact source, targets and observable Bazel options |
| Multiple assets on one release                          | Complete target/filename/digest set from one invocation; all pins in the group update together                                                          |
| Stamped assets                                          | Tag identity comes from the unstamped build; downloaded bytes must match GitHub's published asset SHA-256                                               |

A terminal failed workspace build can identify complete outputs already present
in a published release, just as the release planner skips unchanged content.
This is not a per-target passing-build verdict: the export does not expose that
bit. New content still goes through the existing per-release publication gate.
Custom Starlark options are not exposed in Bazel's explicit command line; their
provenance comes from the successful package job and its registered configuration.

Pin selection trusts the repository publisher's immutable content-tag contract.
GitHub's asset digest verifies the downloaded asset bytes, not equality between
stamped bytes and the unstamped tag hash. A matching complete release originally
created on a feature branch is reusable when exact devel evidence independently
selects its content; unrelated feature releases cannot enter the selection.

Pending CI, missing/expired BuildBuddy evidence, missing assets or asset digests,
and failed verification retain the affected pins. An unrelated CI failure does
not block successful package jobs. API failures before the final write leave the
pin file untouched. Once devel is stable, CI completes, and its releases and
evidence are available, a later scheduled sync converges automatically. A
continuously moving devel can postpone convergence; expired evidence requires a
rerun of the selected CI source. A concurrent devel advance rejects the push;
sync never rebases an old decision and recomputes next cycle.

Automatic convergence is conditional on retained, readable CI evidence; no
hosted BuildBuddy retention duration is assumed. A service outage retries on
the next sync. Content may become desired again after its release was pruned.
Pin sync keeps the current pin until a later CI run republishes the missing release.
Permanent evidence loss or a pruned release requires rerunning the selected
**push CI run** or letting a newer ordinary devel push finish CI.
Standalone `workflow_dispatch` does not replace that recovery path because the
main CI release job requires a push event. Sync does not launch builds on an
unclassified read failure.

No-op syncs write neither pins nor provenance metadata, avoiding a commit/CI
loop. A pin-only sync commit runs CI normally and settles without another pin
commit when the artifact content is unchanged. Sync reads one normal build and
only necessary package builds (four concurrent reads, 45 seconds per read).
Source discovery makes at most two API calls per examined commit, plus three
registry/image reads and one exact-tag lookup per release group. Unchanged pins need no asset downloads.
The workflow retains its 10-minute budget; a timeout leaves the remote pins
unchanged and the next cycle retries.

To inspect a checked-out source without writing pins:

```bash
uv run devinfra/ci/sync_pins.py --source-commit "$(git rev-parse HEAD)" --dry-run
```

This needs `GH_TOKEN`, `BUILDBUDDY_API_KEY`, and the devshell's pinned `bbapi`.
Dry runs may inspect a historical devel snapshot. The selected CI source
supplies its own registries and image pin; the plan compares against the
checked-out pin file.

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

## Release refs

Release tags use `release/<component>/sha256-<hash>`. If a component needs a
maintenance branch, name it `release/<component>/<release-line>`, for example
`release/agentplane/1.4`. A tag and a branch are separate Git refs.

## Release retention

[Retention](../../.github/workflows/prune-releases.yml) reports a batch of up to
25 deletion candidates daily, oldest publication first, with a read-only token.
It lists releases once over REST after selecting the same CI-eligible source as pin sync. Candidates are
public, non-prerelease `release/<component>/sha256-<hash>` releases whose GitHub
`published_at` is over 30 days old. The newest release by source commit date per
component, current pins and verified desired tags are protected. A component
without a verified desired identity keeps every release, including retired
components that no longer appear in the selected registry.

The source and pins must come from the same observed devel checkout. Retention
checks the devel head again after the inventory and discards the plan if it
changed. The workflow shares `release-pin-retention` with pin sync. A manual
devel edit after the last ref read can still race an explicitly enabled apply.
Apply deletes the GitHub release and Git tag in separate operations, which can
leave the tag behind if deletion is interrupted. The scheduled workflow runs
without `--apply`.

## Bootstrap dependencies

The shared [Bazel action](../../.github/actions/bb-remote/action.yml) invokes
`bb remote` directly. Runner defaults (including its image) come from the repo
`.bbrc`; the action image comes from `devinfra/image_pins.json`.
Keep that bootstrap command independent of the standalone `bbr` wheel when
changing CI prerequisites: an older pinned wheel cannot supply a newly added
entry point. The wheel pin is in
[`nix/artifact-pins.json`](../../nix/artifact-pins.json); interactive
[`bbr`](../buildbuddy/bbr.py) delegates repository defaults to the same native `.bbrc`.
