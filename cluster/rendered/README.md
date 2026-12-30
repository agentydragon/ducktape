# Rendered manifests

Dry run of deploying from a rendered branch. Today cdk8s output is committed on `devel`
beside its generator, and Flux reads `devel`. This pipeline renders the same tree in CI,
so that agents can later stop regenerating and committing manifests. Flux still reads
`devel`; nothing deploys from the branches below.

`.github/workflows/render-manifests.yml` runs two steps.

1. **Render**, on a BuildBuddy runner (`render.py`). It builds `//cluster/rendered:tree`
   for each commit: one tar of the hand-written files under `FLUX_SOURCE_ROOTS`
   (`cluster/cdk8s/manifest_roots.py`) with the synthesized files laid over them.
2. **Publish**, on the GitHub runner (`bb run //cluster/rendered:publish_bin`). It turns each
   tar into a commit, authored by the `user.name` and `user.email` of the clone it is given.

A Bazel glob stops at a package boundary, so every package with files under the roots
calls `flux_source_files()` (`defs.bzl`) and the target lists each one.

**Gotcha:** a new package under a root is missing from the tree until it calls
`flux_source_files()` and is listed. The dry-run check below reports it.

## Pull request diff

The publisher keeps one comment per pull request. It gives the count of changed files, a
file table, the diff when it is short, and a link to GitHub's compare view of the two
commits on `rendered-pr/<n>`. A pull request that never changes the rendered tree gets no
comment.

## The pull request check

Every pull request reports `rendered-manifests / Result`. It fails unless the render and
its publication both succeeded. It is a
[required check](../../tf/gitops/github-branch-protection/README.md).

| Pull request from                       | Caller                   | Publisher code   |
| --------------------------------------- | ------------------------ | ---------------- |
| This repository                         | `rendered-manifests.yml` | The pull request |
| A fork whose author runs without review | `trusted-fork-pr-ci.yml` | `devel`          |
| Any other fork                          | `trusted-fork-pr-ci.yml` | None             |

The publisher holds a write token, so for a fork it runs `devel`'s copy and treats the
tars as data. A fork whose CI needs review gets no render: the check passes with a notice
and the pull request has no diff. A fork pull request with a merge conflict has no merge
commit, so it reports no check.

## Guards on `rendered`

- **Order.** The publisher only moves the branch to a source commit that descends from the
  last rendered one. A rerun of an older push is skipped.
- **Hand edits.** A tip without the trailer is a break-glass edit, and publishing stops
  there. Port the edit to the generator, then run the `Rendered manifests` workflow by hand
  on `devel` with `replace_hand_edit`, which passes `--replace-hand-edit`.
- **Races.** The push is not forced. If the branch moved after the checks, the push fails
  and the publisher decides again from the new tip, `--push-attempts` times in all.

## Image pins

A pin is the value on a line with a Flux `$imagepolicy` marker. On the `rendered` branch,
pins under `cluster/k8s` have two writers:

| Writer           | Writes                         | When           |
| ---------------- | ------------------------------ | -------------- |
| Publisher        | Everything except pin values   | After a merge  |
| Image automation | Pin values, as its own commits | On a new image |

With `--carry-pins-under cluster/k8s` the publisher sets each pin under that directory, the
image automation's update path, to the value at the branch tip, keyed by the marker's policy
reference (`pins.py`). Pins elsewhere, such as under `cluster/parked`, keep the value from
`devel`: nothing updates them. A merge therefore never changes an
image. A reference the branch has not seen keeps the value from `devel`, so a pull request
that adds a pin commits a real tag as its seed.

Neither writer forces its push. A publisher that loses the race reads the new tip and
renders again; the automation retries on its next pass. A tip that differs from the last
render only in pin values under that directory counts as a render for the guards below.

**Gotcha:** every line that mentions the marker must be a pin line. Any other mention
fails the render, pull request renders included.

## Dry-run check

While manifests are still committed, `--verify-committed` compares each Flux source root of
a render with the same root in its source commit. They must be identical trees. On `devel`
a difference fails the job after publishing; on a pull request it is also reported in the
comment. A difference means either stale committed manifests, which
`//cluster/cdk8s:test_generate_manifests` reports too, or a defect in this pipeline.

## Lag

`rendered-branch-lag-exporter` in `monitoring` (`cluster/exporters/rendered_branch_lag`)
exports `rendered_branch_lag_seconds`: the age of the oldest `devel` commit that no render
records, 0 when `rendered` is caught up. It grows whatever stopped the render: a failed or
hung workflow, a publisher refusing a hand edit, or Actions not running.

During the trial the metric also counts `all-images`' commits on `devel`. Those skip CI,
so each stays unrendered until the next ordinary push.

## Not done yet

- Flux deploys from `devel`. Pins are written twice during the trial: `all-images` writes
  them to `devel`, which deploys, and `all-images-rendered` writes them to `rendered`. The
  two branches' pins under `cluster/k8s` should agree once both automations have run.
  The cutover removes `all-images` and points the `flux-system` and `ducktape-flux`
  sources at `rendered`; `devel`'s pins are then seeds only.
- No alert on `rendered_branch_lag_seconds`. It can only come with the cutover, which ends
  the skip-CI commits on `devel` that the metric counts (§ Lag).
- Drop `--verify-committed` when the committed manifests go. A check that the tree holds
  every hand-written file must replace it.
- Pull requests and pushes still render on their own runner, not in `bazel-ci`.
- No fork pull request has run the pipeline yet; the fork caller is unobserved.
- The comment lists files. It does not group changes by Flux Kustomization or expand
  `HelmRelease` changes.
- Every pull request pays for a BuildBuddy runner, including ones that cannot change the
  manifests.
- `cluster/terraform/main/talos-ccm.tf` and the tests that read committed manifests still
  need the generated files on `devel` (`cluster/cdk8s/TODO.md`).
