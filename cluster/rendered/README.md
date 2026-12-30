# Rendered manifests

Dry run of deploying from a rendered branch. Today cdk8s output is committed on `devel`
beside its generator, and Flux reads `devel`. This pipeline renders the same tree in CI,
so that agents can later stop regenerating and committing manifests. Flux still reads
`devel`; nothing deploys from the branches below.

`.github/workflows/rendered-manifests.yml` runs two steps.

1. **Render**, on a BuildBuddy runner (`render.py`). It builds
   `//cluster/cdk8s:synthesized_manifests` and writes one tar per commit: the hand-written
   files under `FLUX_SOURCE_ROOTS` (`cluster/cdk8s/manifest_roots.py`) with the synthesized
   files laid over them.
2. **Publish**, on the GitHub runner (`publish.py`). It turns each tar into a commit.

| Event        | Branch            | Content                                                             |
| ------------ | ----------------- | ------------------------------------------------------------------- |
| `devel` push | `rendered`        | One commit per rendered push, each on top of the previous render.   |
| Same-repo PR | `rendered-pr/<n>` | The base render, then the render of the PR's merge commit above it. |
| PR closed    | `rendered-pr/<n>` | Deleted.                                                            |

The rendered tree has the same paths as `devel`, so repointing a `GitRepository` changes
its `ref.branch` and nothing else. Both branches have their own history, unrelated to
`devel`'s, so a clone of `rendered` is small.

Each rendered commit names its source in a `Rendered-From:` trailer. A rendered commit is
a function of its tar, its source commit and its parent, so a rerun produces the same
commit.

## Pull request diff

The publisher keeps one comment per pull request. It gives the count of changed files, a
file table, the diff when it is short, and a link to GitHub's compare view of the two
commits on `rendered-pr/<n>`. A pull request that never changes the rendered tree gets no
comment.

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
- Fork pull requests, including the agent fork's, get no render. The publisher runs the
  pull request's own copy of `publish.py`, which is acceptable only for same-repository
  pull requests.
- The comment lists files. It does not group changes by Flux Kustomization or expand
  `HelmRelease` changes.
- Every pull request pays for a BuildBuddy runner, including ones that cannot change the
  manifests.
- `cluster/terraform/main/talos-ccm.tf` and the tests that read committed manifests still
  need the generated files on `devel` (`cluster/cdk8s/TODO.md`).
