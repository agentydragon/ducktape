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
before any paths are emitted. [Pin selection](../README.md#automatic-pin-selection) separately verifies
published bytes against GitHub's asset digests.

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
  in the experiment. It still needs a runner VM. Reconsider it if evidence from the original push
  becomes insufficient. Recheck stream size and retention if planner reads become slow or unavailable.
