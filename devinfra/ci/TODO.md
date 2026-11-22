# CI TODOs

## Reduce required feedback on ordinary PRs

Find a conservative, demand-driven Bazel selection path for inputs with provable
ownership. Resolve the exact base and candidate and retain the full selector for
ambiguous inputs. In shadow, compare affected labels and selected tests against
the full selector and check known gaps against configured actions, including
removed edges, `package(features)`, scalar `select`, generated inputs and external
resolution. Measure the required-gate maximum across normal PR classes. See the
[selection profiles](debug/bazel_diff_selection_latency.md) and
[known Starlark gaps](debug/bazel_diff_starlark.md).

Measure the independent lint and artifact/import paths in the same cohort.
[Pinned lint tooling #22123](https://github.com/agentydragon/ducktape/issues/22123)
tracks the design discussion for CI, Nix devshells and Nix-free agent pods.

## Recover automatically from lost publication evidence

Pin sync retains pins when its selected source's BuildBuddy evidence is lost;
recovery currently requires rerunning that push CI run. Add structured failure
classification before requesting automatic revalidation, with durable per-source
coalescing and bounded backoff. Service/authentication failures and provenance
mismatches must not trigger expensive CI loops. Preserve the push event's release
gates, and test source advancement, partial reruns and retry suppression.

Also recover when the planner skips a release that pruning removes before pin
sync can select it. A rerun of the selected push CI can recreate an absent
release. A remaining Git tag can still refer to the original source, and a
published release with missing assets can still trigger the publisher's skip
check. Classify and handle those states before triggering automatic recovery.

## Invalidate Nix image verification when its smoke test changes

The [publisher](nix_images.py) keys verification by image attribute and output path.
Editing [the website smoke script](../../website/image_smoke.sh) selects the image
for CI but leaves its output path unchanged. The environment-tools smoke script
also [builds a separate Nix check](../../agentplane/env/images/ducktape_image_smoke.sh).
Changing [that check](../../agentplane/env/images/ducktape_tools_check.nix) changes
its derivation independently of the image. In both cases a previous marker lets
the build skip the revised test and lets publication accept the old pass.

Two options for the two smoke-tested images:

- Include the smoke script and its test dependencies in the verification identity.
  For environment-tools this includes the evaluated Nix check output. Identical
  inputs can reuse a pass across revisions.
- Run the smoke script each time CI selects the image and pass the successful
  image names from that build to its publish jobs. This avoids tracking the test's
  dependencies and repeats the Docker load on selected revisions.

In either design, exercise a failing smoke-only change with an already verified
image. That image must stay out of publication while other successful images can publish.

## Fetch publication artifacts explicitly from BuildBuddy

Image publication and the release-artifact action still rely on `bb remote build`'s
post-run output download. Replace that dependency with explicit BEP-based fetching
through `bbapi`, preserving the exact target identity and source invocation for
each output. Resolve OCI layouts from their target's advertised files instead of
searching the local output tree by basename. Keep registry credentials on the
GitHub runner.

The Nix artifact gate already uses the batch-fetch path. Track the remaining
publication consumers and the upstream download investigation in
<../buildbuddy/debug/bb_remote_peers_exhausted.md>.

## Expand publication test-verdict reuse to suites and patterns

The publication planners now reuse a test verdict only for a literal workspace
test label with one passing attempt in the exact successful push-CI invocation.
They verify the deterministic run/attempt id, checked-out commit, Bazel command
and config flags, RBE image, terminal status, and per-test configuration id.
Cached one-attempt passes remain valid under Bazel's source/config keyed test
cache. Failed, retried, ambiguous, missing, or unreadable evidence keeps the
publication test step enabled.

Suite and pattern selectors still run in their publication jobs. The fast path
requires an exact label's own `testSummary`, so it does not infer suite expansion
from a partial affected-target stream or wildcard match. Extending it requires
reliable test-suite expansion and exact coverage evidence from BEP.

## Scope the undeclared-outputs download narrower than "every test"

`test:rbe --remote_download_regex=...` in <devinfra/bazel/rbe.bazelrc> forces
every test's `test.outputs/` tree onto the runner, though only visual tests need
it there. The cost is small and lands only on tests that wrote undeclared
outputs (<devinfra/docs/bazel_caching.md> § Undeclared test outputs under BwoB),
but the flag is global where the requirement is not.

Uncosted: a second `bazel test` pass over the visual targets carrying the
download flags, with the main `//...` sweep left on plain minimal; or giving
those targets a different execution path entirely.

## Evaluate full ansible-lint under Bazel/RBE

Decide whether Bazel can supply the Galaxy roles and collections needed by the
[full ansible-lint check](../docs/linting.md#ci-boundaries) and whether moving the
check is worth maintaining their Bazel inputs. Record the decision in the linting
guide.

## Validate the combined PR result before merging

The active `default-branch-protection` ruleset sets
`strict_required_status_checks_policy = false`; independently green PRs based
on the same old `devel` can therefore merge into a failing combined result.
Evaluate a merge train that checks each candidate against current `devel` and
earlier queued PRs before landing it.

GitHub documents native queues for public organization-owned repositories and
private organization-owned repositories on Enterprise Cloud. `ducktape` is
public but user-owned, so it falls outside that documented scope; GitHub's
authenticated user API does not expose the account plan. If ownership changes,
add `merge_group` triggers to the required workflows before enabling a queue;
otherwise evaluate a self-managed train. See [GitHub merge queue docs](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-a-merge-queue)
and the [managed ruleset](../../tf/gitops/github-branch-protection/main.tf).
