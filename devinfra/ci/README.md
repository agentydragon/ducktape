# devinfra/ci

CI-side utilities and configuration.

## Where Bazel CI runs tests

GitHub Actions drives [Bazel CI](../../.github/workflows/bazel-ci.yml). A BuildBuddy remote runner
runs Bazel, and Bazel schedules individual test actions on remote executors. PRs select affected
targets, while devel pushes and graph-wide changes select the full CI target set. A cached test
result can satisfy either selection.

A PR runs each `visual` test it edits three times: any that uses a changed file from its own package. If the
screenshots differ between runs, the visual review shows them as unstable. That doesn't fail CI, but a failing run does.

| Tests                                                                   | Executor and reason                                                                                                                                                                                                                                                                                                                 |
| ----------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Ordinary tests, including the Agentplane Pod, dispatcher and MCP suites | BuildBuddy-managed executors. These tests run without nested hardware virtualization.                                                                                                                                                                                                                                               |
| `//agentplane/system_tests/suites:test_vm`                              | Self-hosted `kvm-vm` pool. The cluster runs the BuildBuddy workers as KubeVirt VMs. Each worker exposes `/dev/kvm` to the Docker test action, so the inner KubeVirt guests for the Claude and Codex scenarios boot with hardware acceleration. The test requires KVM. Recycled Docker runners keep the image store and restart K3s. |
| `//agentplane/system_tests/suites:test_vm_tcg`                          | Managed BuildBuddy with QEMU software emulation. Run explicitly to compare the same VM cases with the hosted KVM suite.                                                                                                                                                                                                             |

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

## PR visual review

The publisher moved with its code to <../pr_visuals/README.md>.

## `artifact_targets.json`

[Artifact roster](artifact_targets.json) for releases and the [Nix artifact and application composition checks](../../.github/workflows/nix-wheel-check.yml).
The workflow assembles Rugged's Dashboard desktop client and Claude statusline together to catch profile path collisions.
Deployable skills have a [separate roster](../../skills/skills_registry.json). The external BuildBuddy
`bb` binary has a pin only. [Publication planning and downloads](docs/publish_planning.md)

### Schema

The `pins` table maps each asset to a row in `releases`.

```text
pins:
  <pin_name>:
    target:    Bazel label to build; external targets use the canonical `@@` spelling BES reports
    filename:  released asset name — the built file basename and download-URL component
    release:   release group this pin ships in
```

Every published pin corresponds 1:1 to a same-named entry in `nix/artifact-pins.json`. A new
release can be listed before its first publish. The PR gate checks packages with `nixPackage` enabled.
`sync-pins.yml` adds the pin after the release is reachable from `devel`.
`//devinfra/ci:test_artifact_pins` requires existing Ducktape pins to use canonical asset URLs for
the registered release group and filename in the `release/<group>/sha256-<hash>` namespace.

```text
releases:
  <release_name>:
    tests:             (optional) Bazel test targets to run before publishing
    nixPackage:        (optional, default false) enables the PR gate's Nix build check
                       for the release's package (see nix/flake/artifact-checks.nix)
```

All pins assigned to a release ship together. [Release identity](docs/publish_planning.md#which-bytes-count)
uses unstamped bytes. The uploaded files can differ after stamping. The
`dashboard-desktop` and `dashboard-extension` assets share one release group;
`nix/packages/dashboard-desktop.nix` consumes both.

The PR gate supplies source-built paths
through `DUCKTAPE_ARTIFACT_OVERRIDES` and also builds the pinned public bootstrap closures shared
with the Attic publisher (`atticPushTargets.x86_64-linux.public`). Binary drops such as `bbapi`
and `claude-hook` still publish with `nixPackage: false`.

See [pin selection and its evidence requirements](docs/publish_planning.md#pin-selection).

## Compatibility

- **Runs:** the GitHub workflows, always from `devel` or a PR.
- **Cut:** for a changed build command line that [pin sync](pin_publication.py) must recognize, 32 first-parent
  `devel` commits after the change. `publication_source` looks back no further.

## Release refs

Release tags use `release/<component>/sha256-<hash>`. If a component needs a
maintenance branch, name it `release/<component>/<release-line>`, for example
`release/agentplane/1.4`. A tag and a branch are separate Git refs.

## Release retention

[Pruning](../../.github/workflows/prune-releases.yml) runs daily. It deletes
non-draft, non-prerelease releases whose GitHub `published_at` is over 30 days old,
except pinned releases and the release with the newest source commit date per
component. Deletion removes the Git tag as well as the GitHub release. Only
`release/<component>/sha256-<hash>` tags are managed; historical flat tags are
left in place.

## Bootstrap dependencies

The shared [Bazel action](../../.github/actions/bb-remote/action.yml) invokes
`bb remote` directly. Runner defaults (including its image) come from the repo
`.bbrc`; the action image comes from `devinfra/image_pins.json`.
Keep that bootstrap command independent of the standalone `bbr` wheel when
changing CI prerequisites: an older pinned wheel cannot supply a newly added
entry point. The wheel pin is in
[`nix/artifact-pins.json`](../../nix/artifact-pins.json); interactive
[`bbr`](../buildbuddy/bbr/bbr.py) delegates repository defaults to the same native `.bbrc`.
