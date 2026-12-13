# How publishing decides what to publish

This is how CI identifies the release artifacts and images whose content changed.

## The rule

**Use the devel build to plan, then build only what a publish job needs.**
`bazel-ci` runs `bazel test //...` and `bazel build //...` on each devel push.
The planners read those invocation streams to skip items already published. A
release job rebuilds changed release assets; an image job builds its image
before pushing. For a literal workspace test label, the publish job can reuse
the `testSummary` from that same successful push-CI test invocation when its
source, Bazel configuration, RBE image, terminal status, and one-attempt result
all match. Otherwise the publication job runs its own tests, except when the
invocation proves a repeatable failure and the planner leaves that item out.

The image planner runs only on `refs/heads/devel`. The GitHub runner holds
registry credentials and publishes the image. The BuildBuddy runner builds the
OCI layout.

BuildBuddy keeps that invocation's Build Event Protocol stream and serves it as
JSON. Each stream carries three things at once:

- every output file, with its content digest, path prefix and producing label;
- a `testSummary` verdict per test target;
- `bytestream://` URIs for fetching any of those files.

`devinfra/buildbuddy/ci/bes.py` reads it. `plan_releases.py` and `plan_image_pushes.py`
consume it. `bazel-ci` publishes its invocation ids as a workflow output and
`ci.yml` passes them down. The test invocation also retains its lossless per-
configuration summaries and provenance; the merged output view is never used as
test-gate authority.

The reuse boundary is deliberately small. Only literal `//package:test` labels
with exactly one `PASSED` summary, a configuration id, and one attempt are
eligible. The CI command must request the current push's deterministic test
invocation ID, carry the current checkout's `COMMIT_SHA`, request `//...`, finish
successfully, and match the publication job's `--config=rbe`, `--config=ci`
and RBE image. A cached one-attempt pass is accepted because Bazel keys test
results by source and configuration. Missing or unreadable evidence, custom
release flags, ambiguous results, suites, external labels, wildcards, PR runs and
dispatch runs preserve the publication test step. Verified repeatable failures
are handled separately.

The workflow's test ID names the initial invocation. After `REMOTE_CACHE_EVICTED`,
the loader follows its `PARENT_INVOCATION_ID` to the runner's ordered
`ChildInvocationsConfigured` events. A cache retry has a new `Started.uuid` but
retains the original requested `--invocation_id`. Every linked attempt must keep
the same parent, command, source, requested targets and explicit options; only
cache-evicted attempts may precede the final result. The final attempt supplies
both reusable passes and recorded failures. The initial attempt's failures do
not suppress publication after a successful retry.

An unfinished runner, unreadable child, contradictory lineage or missing final
result preserves the publication test step without suppressing it from an
earlier attempt's failures. The `bbapi invocation export` contract carries the
attempt and parent IDs, ordered children and terminal exit-code name. Failed
invocations with no exit-code evidence keep their test gates enabled.

## Identity

A release's tag is `release/<pkg>/sha256-<first 12 of its content hash>`. For a single-asset
release the full hash is the unstamped artifact's SHA-256, which the stream
already reports — so no bytes are fetched at all. Multi-asset releases compose the same
hash from the same digests via
`release_content_hash_from_digests`, byte-identically to hashing the files. It
has to stay byte-identical between the planner and release job. A change to the
content identity republishes every package once under a new tag.

An image is different. Its identity is the _contents_ of its
`<name>.json.sha256` file, not that file's own digest, so those ~70 bytes are
fetched. That is the only download in either planner.

The digest that decides is the **unstamped** one. `release-artifact` builds each
release twice: unstamped first, whose hash becomes the tag and the skip
decision, then stamped only if that tag is new, because stamping embeds the
commit and would make every build's bytes differ. `bazel-ci` does not pass
`--stamp` either, so the stream the planner reads reports exactly the digests
build 1 would have produced. That correspondence is what lets the planner skip
the build at all.

Outputs are located **by label** (`//pkg:image.digest`), never by deriving a
path. An external repository's directory name is mangled by bzlmod and cannot be
reconstructed, and most image targets here are literally named `image` — a path
or basename guess resolves to a different image's file, quietly. Where only a
path is available, it is `pathPrefix` + `name`: a source file and the generated
file of the same name differ only by prefix.

The publish side resolves the same way: `artifact_targets.json` names targets
and released filenames, never Bazel output paths, and after each build
`release_assets.py` reads that build's own stream to find where the assets
landed. The planner, release job, and Nix overrides use the same resolver for a
label's single default-group, non-aspect output and its expected filename.
Unlike the planner it fails loud, because it runs in the job about to publish.

## When an image or release stays in the matrix

`release` and `push-images` can run after an unrelated Bazel CI failure. Each planner checks the evidence for
the individual item. On a push, if `bazel test` fails during target building (exit 1) or reports failed tests
(exit 3), CI still runs its normal artifact build before returning the original failure. The build is
best-effort and does not turn the failed CI result into a pass; it gives both planners completed build outputs.

| Evidence                                                                            | Publication decision                                                                          |
| ----------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| Missing CI invocation, missing target output or unreadable digest blob              | Keep the candidate. Its publication job builds the target and checks its content again.       |
| Push CI recorded a failure for a literal test in the item's gate                    | Omit the item from the matrix. An unproven pass keeps the publication test step enabled.      |
| The release's content-addressed GitHub release already exists                       | Skip the release. If the lookup fails, keep the candidate.                                    |
| The Bazel image digest equals the registry's `latest` digest                        | Skip the image. A missing repository or tag allows a first push.                              |
| The image planner has a local digest but registry authentication or transport fails | Fail the plan. The push job also fails if its own digest comparison cannot read the registry. |

The final digest comparison matters for images outside the devel sweep. Before its retirement,
`manifold-mcp-server` rolled on every merge because CI could not see its nested-module target. A new pinned
tag can make Flux roll a workload even when its bytes match a previous push.
[Image planner](../plan_image_pushes.py) · [Push job](../push_image.py) ·
[Release planner](../plan_releases.py)

## What a `//...` sweep cannot cover

Some rows are outside the sweep, and no amount of care here brings them in:

| Row           | Why                                                                        |
| ------------- | -------------------------------------------------------------------------- |
| `aw-importer` | `@ducktape_activitywatch//importer:…` — external repo; `//...` misses it   |
| `gterm-theme` | `tags = ["manual"]` (needs libgirepository, libdbus), so wildcards skip it |
| `debundle`    | builds under `-c opt`, a different configuration                           |

**Rows in that table are slow paths:** the default devel sweep cannot prove
their identity. They stay in the publish matrix, where their own jobs build and
check the required artifact before publishing.

Test selectors have a separate boundary: exact test labels may reuse verdicts;
suite selectors (including current `:all` and `:tests` rows), patterns, and
external labels stay on the publication test path because they have no matching
test summary of their own. A passing child label is not evidence that a selected
suite or pattern had complete coverage.

## Alternatives, and why not

**Rebuild in the plan job.** What this replaced. `bb remote build`'s post-run
download returns an arbitrary subset of the requested outputs and exits 0 — 12
files for 50 targets on devel `d4e6fe42`. The planners could not see what they
had built, so they fell through to fail-open for 38 of 50 rows and published
them anyway. See <../../buildbuddy/debug/bb_remote_peers_exhausted.md>.

This is the recurring failure of this pipeline, not a one-off: nearly every time
the publish path has depended on `bb remote build` carrying bytes back across the
GitHub↔BuildBuddy boundary, it has broken. The fix that stuck for `bazel-ci`
(moving to `--script`) stuck because it deleted that download, not because it
moved work. Reading the event stream deletes it from the other side.

**Print the facts from the runner's stdout.** Works — `bb remote --script` can
compute digests on the runner and print them for the workflow to parse out of the
step log. But it invents a channel for data BuildBuddy already serves
structurally, and still costs a runner VM per planner.

**`bazel test <pattern> --experimental_remote_require_cached`.** Genuinely
useful: it succeeds only if every test in the pattern is already cached-passing
_for this commit's action keys_, so it proves freshness rather than provenance,
and it takes about a second. Verified to gate test actions, not just build ones.
Rejected here only because it costs a Bazel invocation — and therefore a runner
VM — to learn what `testSummary` in the stream already says for free. Worth
remembering if provenance ever stops being good enough.

**Push from the plan job, dropping the per-image fan-out.** Tempting once the
planner works: a merge typically needs zero or one image published, so `push`
allocates a runner mostly to discover it has nothing to do, and its ~45-60s of
checkout-and-devshell setup dwarfs the push. Rejected because the fan-out is not
there for the typical merge. Each push job builds its image's OCI layout and
downloads it before pushing, and that download is irreducible; one job doing it
for every changed image serialises them onto one runner's disk. The burst is real
and not hypothetical — 8 images in one run on 2026-08-27, after a string of
superseded runs left their changes outstanding, and a base-image bump can move the full image roster. `fail-fast: false` also keeps one image's failing test gate from taking the
other publishes down with it.

The two modules stay separate for the same reason and no other: `plan_image_pushes`
runs once, `push_image` runs per image, and what they share is already in
`image_registry`, leaving one comparison line apiece. Reconsider if the
`testSummary` gate below lands, which deletes the per-image `bb remote test` and
so most of what the fan-out buys.

**Fetch the runner's own uploaded artifacts.** The hosted-runner action is
created with `DoNotCache: true`, and its blobs become unreachable within about a
second. That is the "Exhausted all peers" bug; the inner Bazel invocation's
outputs are ordinary cached actions and are not affected.

**Publish from inside the runner VM.** Deferred, not rejected — see
<../TODO.md>. Pushes stay on the GitHub runner, so no registry credential enters
a recycled Firecracker VM.

## What this leans on

- **BES retention.** If BuildBuddy ages a stream out before the planner reads
  it, the planner fails open and publishes everything. Unmeasured; publishing
  runs minutes after the build, so it has not bitten.
- **Provenance, not freshness.** The planner trusts that the invocation it was
  handed is this commit's build. The id comes from `bazel-ci` in the same run,
  which is as direct as it gets, but it is an assumption where
  `--remote_require_cached` would be a proof.
- **Stream size.** The planners read a large stream from both the test and build
  invocations. Re-measure if `//...` grows enough for the API request to become
  a material part of publish latency.
- **`bazel-ci` staying unstamped.** Stamping it, or moving `release-artifact`'s
  hash onto its stamped build, breaks the correspondence above. Neither
  mis-publishes — every tag would simply stop matching and every release would
  be republished once per commit — but that is this document's whole subject
  undone, and silently.
