# How CI chooses releases and image pushes

On a push, [CI](../../../.github/workflows/ci.yml) passes two kinds of BuildBuddy evidence to
[release](../../../.github/workflows/release.yml) and [push-images](../../../.github/workflows/push-images.yml).
The normal **build** supplies content digests. The **test** invocation can supply a verdict for each
publication's test selector. A planner never runs Bazel.

On test exit 1 or 3, [bazel-ci](../bazel_ci.py) still attempts the build and returns the original test
failure. Completed outputs can identify unchanged artifacts even when an unrelated target failed.
Cancellation stops publication. The image planner accepts only `refs/heads/devel`, including manual
dispatches. The release planner skips commits marked `[skip ci]`.

## Why did this item get a job?

| Evidence                                                      | Decision                                                                                           |
| ------------------------------------------------------------- | -------------------------------------------------------------------------------------------------- |
| Missing build, missing output or unreadable digest blob       | Keep the candidate. Its job rebuilds and checks the content again.                                 |
| Exact GitHub release already exists                           | Skip. A failed lookup keeps the candidate. Only a confirmed 404 in the release job permits upload. |
| Image digest matches that registry's `latest`                 | Skip that destination. A missing repository or tag permits a first push.                           |
| Local image digest known but registry access fails            | Fail the plan. A failed registry lookup in the push job also stops publication.                    |
| Verified repeatable failure of a literal test in the selector | Omit the candidate, even when other tests passed.                                                  |
| Verified pass of every test in the selector                   | Keep the candidate and skip its test step.                                                         |
| Any other test evidence                                       | Run the configured tests in the publication job.                                                   |

[Release planner](../plan_releases.py) · [Image planner](../plan_image_pushes.py) ·
[Test decisions](../publication_test_verdicts.py) · [Registry lookup](../image_registry.py)

A missing build stream can increase the number of jobs. The final lookup still prevents a new release
or rollout of identical bytes. For example, the retired `manifold-mcp-server` used to roll on every
merge because the sweep missed its nested module. Current examples outside `//...` include
[`aw-importer`](../artifact_targets.json) (external repository) and
[`gterm-theme`](../../../gnome/gterm_theme/BUILD.bazel) (manual targets requiring system libraries).

## Which bytes count?

**Releases.** [The roster](../README.md#artifact_targetsjson) names each target and released filename.
The [resolver](../release_assets.py) requires one distinct non-aspect output in the default output
group with that basename. Look up the exact label, including the canonical external repository name.
Bzlmod can change the output directory, and source and generated files can share a basename.

The [release hash](../release_content_hash.py) uses the **unstamped** build. One asset contributes its
SHA-256 directly. Multiple assets contribute their names and digests in filename order. The planner
computes the same `release/<component>/sha256-<12 hex>` tag from build events that the
[release action](../../../.github/actions/release-artifact/action.yml) computes from files.
Stamping before that decision would make commit metadata count as a content change.

The release action builds and fetches the unstamped assets, checks the tag, then builds and fetches
stamped assets only for a new release. Each fetch uses its own invocation and fresh directory.
The [Nix imports check](../../../.github/workflows/nix-wheel-check.yml) uses the same downloader.
Both ask [bb-remote](../../../.github/actions/bb-remote/action.yml) for `download_outputs: "false"`
to run the build through `bb remote --script`. A single `bbapi blob download` request names each
file's URI, destination and producing invocation. A missing file or SHA-256 mismatch stops the job
before any paths are emitted. [Pin selection](#pin-selection) separately verifies published bytes
against GitHub's asset digests.

**Bazel images.** Resolve `//pkg:image.digest` by label. Read the **contents** of its
`.json.sha256` file, about 70 bytes, from the reported bytestream URI. The file's own digest
identifies the text file. Only the contents identify the image. This is the only blob download
in either planner. The [push job](../../../.github/workflows/publish-oci-image.yml) still needs the
OCI layout on the GitHub runner. [Directory fetching remains open](../TODO.md#fetch-publication-artifacts-explicitly-from-buildbuddy).

## Which test results count?

[The loader](../publication_evidence.py) keeps verdicts separate from merged build outputs.
[Verification](../publication_test_verdicts.py) checks the deterministic ID for this push run and
attempt, checkout and reported commit, `test //...`, explicit CI options, RBE image and terminal
status. A PR, manual dispatch, missing evidence or conflicting identity cannot supply a verdict.

- A terminal invocation can block a literal label with `FAILED`, `TIMEOUT` or `FAILED_TO_BUILD`.
  A failed invocation cannot supply reusable passes.
- A successful invocation can cover a list of literal workspace labels. Each needs exactly one
  `PASSED` `testSummary` with a configuration ID and one attempt. A cached pass counts because the
  action key includes source and configuration. Missing or repeated attempts retain the test step.
- Suites and patterns need expansion. A passing child cannot prove complete coverage. External labels
  also keep their test step. [Remaining work](../TODO.md#expand-publication-test-verdict-reuse-to-suites-and-patterns)

After `REMOTE_CACHE_EVICTED`, Bazel changes `Started.uuid` but retains the requested
`--invocation_id`. Follow `PARENT_INVOCATION_ID` to the finished runner's ordered
`ChildInvocationsConfigured` events. Linked attempts must agree on parent, command, source, targets
and explicit options. Only cache-evicted results may precede the final attempt. Only the final
attempt supplies passes or failures. An unreadable child, ambiguous lineage or missing terminal
result keeps the publication tests enabled. [Export adapter](../../buildbuddy/ci/bes.py)

## Pin selection

[`sync-pins.yml`](../../../.github/workflows/sync-pins.yml) runs every 30 minutes. It selects the
newest completed push-CI source on `devel`'s first-parent history. A commit whose only run is an
initial pending or cancelled attempt is ineligible, so sync can use an ancestor's evidence. Commits
marked `[skip ci]` are also unbuilt. A missing ordinary run, pending or cancelled replacement run,
or the 32-commit scan limit retains the pins. A replacement run may supersede CI that already
selected the pins, including a source whose sync was a no-op. A completed failure remains the
authority for its source; cancelled Bazel jobs provide no normal-build evidence.

The selected immutable SHA supplies the artifact registry, skills registry and RBE image pin through
GitHub's read API. If it precedes current `devel`, a release group is eligible only when its artifact
rows and pin ownership match at both revisions. The workflow reads the existing pins at the current
tip. Partial reruns use each release record in GitHub's latest-job view and that job's own
attempt. A newer release matrix invalidates an older package job it omitted; historical job lists
are not combined to recover omitted rows. Release creation dates do not order promotions: an A → B →
A revert selects the existing A content again. Old and feature-branch runs cannot select pins, even
after a newer CI source requests the same content.

| Artifact category                   | Evidence for the selected release content                                                                                            |
| ----------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| Normal workspace targets and skills | Deterministic normal-build invocation, exact source, full-sweep patterns, Bazel options and RBE image                                |
| Manual and external targets         | Same run/attempt's successful release job and deterministic unstamped build, with exact source, targets and observable Bazel options |
| Multiple assets in one release      | Complete target, filename and digest set from one invocation; pins update together                                                   |
| Stamped assets                      | Unstamped bytes determine the tag; downloaded assets must match GitHub's published SHA-256                                           |

A terminal failed workspace build can identify complete outputs already in a published release, as
the release planner skips unchanged content. It does not provide a per-target pass verdict. New
content still goes through the per-release publication gate. Custom Starlark options are not in
Bazel's explicit command line; their provenance comes from the successful package job and its
registered configuration.

Pin sync trusts the repository publisher's immutable content-tag contract. GitHub's asset digest
verifies downloaded bytes, not equality between stamped bytes and the unstamped tag hash. A complete
release first created on a feature branch is reusable when exact `devel` evidence selects that
content; unrelated feature releases are not eligible.

Before promoting content, sync checks the selected Bazel job's terminal test invocation, following
verified cache retries. A recorded failure, timeout, or failure to build in a configured test holds
the release group's current pins. This applies to explicit labels and recursive package patterns
such as `//pkg/...`; named external repositories must match the recorded spelling. Selectors that
need Bazel expansion to map a failure to a release, such as test suites and repository aliases, can
hold a pin only when the mapping is explicit in the selector. Missing, unverified or ambiguous test
evidence leaves build-based selection in effect. Skills without configured release tests keep their
existing selection. Sync reuses CI; it launches no tests.

Missing or expired BuildBuddy evidence, missing assets or digests, and failed verification retain the
affected pins. An unrelated CI failure does not block successful package jobs. Pins can advance to
the last eligible source while a later first attempt is pending. API failures before the final write
leave the pin file untouched. GitHub appends the pin commit only while `devel` remains at the
expected tip; a stale-head response restarts selection, up to four attempts per run.

Convergence depends on readable retained CI evidence; no hosted BuildBuddy retention duration is
assumed. Service outages retry on the next sync. If pruning removes an unpinned release after the
planner skips republishing it, sync retains the current pin. A later ordinary `devel` push can
republish the content. Permanent evidence loss or a pruned release requires rerunning the selected
**push CI run** or completing CI for a newer ordinary `devel` push. `workflow_dispatch` does not
replace that recovery path because the main CI release job requires a push event. Sync does not
launch builds for an unclassified read failure.

No-op syncs write neither pins nor provenance metadata. A pin-only commit runs CI normally and
settles without another pin commit when artifact content is unchanged. Pin writes require the
expected branch tip; sync retries a moved tip up to four times. The workflow has a 10-minute budget,
and the next schedule retries after a timeout.

Inspect a checked-out source without writing pins:

```bash
uv run devinfra/ci/sync_pins.py --source-commit "$(git rev-parse HEAD)" --dry-run
```

This needs `GH_TOKEN`, `BUILDBUDDY_API_KEY` and the devshell's pinned `bbapi`. A dry run may inspect
a historical `devel` snapshot; the selected CI source supplies its registries and image pin, while
the comparison uses the checked-out pin file.

## Why keep separate publication jobs?

An image burst once reached eight after superseded runs on 2026-08-27. A base-image update can affect
the entire roster. Separate jobs distribute downloads across runner disks and isolate failures with
`fail-fast: false`. Registry credentials stay on the GitHub runner, outside recycled Firecracker VMs.

- `bb remote build` returned just 12 files for 50 requested targets on devel `d4e6fe42` and exited
  successfully. Rebuilding in the planner left 38 candidates unresolved. See the
  [download investigation](../../buildbuddy/debug/bb_remote_peers_exhausted.md) for missing uploads,
  directory limits and the earlier `DoNotCache` hypothesis.
- Parsing runner stdout adds a protocol and a runner VM per planner. Reading the inner Bazel invocation
  gives the target, output group, URI and verdict directly.
- `bazel test --experimental_remote_require_cached` checked fresh test action keys in about a second
  in the experiment. It still needs a runner VM; the current selector reads the original push's test
  invocation and any verified cache-retry lineage.
