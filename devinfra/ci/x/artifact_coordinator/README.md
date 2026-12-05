# Artifact release coordinator experiment

The release planner can skip publishing A when a revert builds A again. If A is
old and unpinned, retention can delete it before pin sync uses it. Promoting
from the desired tag and protecting that tag during pruning closes this window
in the simulated ordering, including when the pin write fails.

Run `bbr test //devinfra/ci/x/artifact_coordinator:test_coordinator`. The tests
use in-memory release lookups, pin commits, inventory and deletion. The
production identity, asset resolution, pin URL and retention helpers are shared.

## Evidence and ordering

`ci.yml` forwards build and test IDs from the same push run. The normal build
ID is also deterministic from GitHub's run ID, the owning attempt, and the
`build` role. `bazel-ci.yml` uploads the per-attempt linkage artifact. A
cross-run reader should select the trusted `ci.yml` devel push run before
checking its terminal state, then read the matching unstamped BuildBuddy
invocation. [Release planning](../../docs/publish_planning.md)

The experiment takes the selected CI-eligible source and the observed branch
head separately. The current pins must come from that observed head.
[PR #15544](https://github.com/agentydragon/ducktape/pull/15544)
proposes the reader for intentional `[skip ci]` ancestry, exact run and attempt,
Bazel flags, RBE image, and manual, external and custom-config packages. This
experiment checks the supplied normal invocation's source, identity, command,
target pattern and terminal state. A hosted reader must still validate workflow
identity, Bazel flags and the RBE image before supplying evidence. Packages
whose normal outputs are absent or ambiguous are unknown. A manual dispatch
cannot supply desired identity, but an existing release from a feature branch
can satisfy exact devel content.

1. Derive desired content tags. Check the observed head before reading release
   assets. Unknown identities leave that package's pins and releases alone.
2. Apply the current release planner's per-package test gate before looking up
   each desired tag. This experiment also defers promotion of existing content
   when push CI verified a failure in that package's gate. This extends the
   publication-only gate in the current planner and proposed PR #15544.
   Retention still protects existing pins and desired tags. Only a
   known-missing tag can enter publication. The simulated
   publisher receives the exact eligible source and expected tag. Read the
   published release again after a successful publish. Require every pinned
   asset's digest to match downloaded bytes or its current pin hash. Already
   published releases can have incomplete assets. They retain their pins and
   require separate repair. The published bytes can be stamped. Their identity
   under the unstamped tag trusts the repository's release publisher contract.
3. Push pin changes with the observed head as the comparison value. An ordinary
   fast-forward push based on that head rejects a concurrent push. A no-op
   creates no commit. Independent groups can progress when another release is
   absent, partial, or unverifiable.
4. When retention is due, protect every current pin and desired tag before
   applying the existing age and newest-release protections. Check the head
   after scanning and before deletion. The scan uses UTC day and one configurable
   delete cap across all packages.

## Integration limits

- Keep publication running through merge bursts. A queued run may be coalesced.
  The reader classifies cancelled, pending, and expired run evidence. The
  experiment consumes the resulting evidence and simulates publication from
  that source. A hosted publisher still needs dispatch, completion, retry and
  cancellation policy. A revert pushed after deletion can require republishing
  that content.
- The simulated pin compare-and-set is atomic. The retention recheck detects
  a head change during listing, including a pin push, but GitHub ref reads
  cannot fence a subsequent release DELETE atomically. A shared writer lock
  must cover release deletion and pin edits by participating workflows. It
  cannot serialize arbitrary branch pushes or direct edits. Release and tag
  deletes are also separate API requests. The experiment does not validate
  those races or recovery from an interrupted pair of deletes.
- Retention claims a day before reading inventory and never starts another scan
  that day. A production scheduler would need durable admission and cancellation
  policy. An interrupted scan here leaves work for tomorrow. Existing grouped
  wheel compatibility checks still belong in the promotion path.
- A reconciliation needs one exact REST release lookup per known group, another
  after each successful publication, and downloads for changed pins. Retention
  needs `ceil(releases / 100)` listing requests once daily with GitHub's maximum
  page size, plus at most the cap's worth of paired release and tag delete
  requests. Devel head reads, CI source discovery and publication are additional.
  These counts model requests. Hosted timing and quotas remain unmeasured.
