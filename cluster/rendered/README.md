# Rendered manifests

Dry run of deploying from a rendered branch. Today cdk8s output is committed on `devel`
beside its generator, and Flux reads `devel`. This pipeline renders the same tree in CI,
so that agents can later stop regenerating and committing manifests. Flux still reads
`devel`; nothing deploys from the branches below.

`.github/workflows/render-manifests.yml` runs two steps.

1. **Render**, on a BuildBuddy runner (`render.py`). It builds `//cluster/rendered:tree`
   for each commit: one tar of the hand-written files under `FLUX_SOURCE_ROOTS`
   (`cluster/cdk8s/manifest_roots.py`) with the synthesized files laid over them.
2. **Publish**, on the GitHub runner (`publish.py`). It turns each tar into a commit.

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
  there. Port the edit to the generator, then rerun the publisher with `--replace-hand-edit`.
  The workflow has no input for that flag yet.
- **Races.** The push is not forced. If the branch moved after the checks, the push fails
  and a rerun decides again.

## Dry-run check

While manifests are still committed, `--verify-committed` compares each Flux source root of
a render with the same root in its source commit. They must be identical trees. On `devel`
a difference fails the job after publishing; on a pull request it is also reported in the
comment. A difference means either stale committed manifests, which
`//cluster/cdk8s:test_generate_manifests` reports too, or a defect in this pipeline.

## Not done yet

- Flux does not read `rendered`. Before it does, the branch needs a protection rule that
  admits only the publisher, and image automation must keep writing its pins to `devel`.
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
