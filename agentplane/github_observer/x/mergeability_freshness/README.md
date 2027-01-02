# Compare GitHub REST and GraphQL after a base-only push

Run this manually against a **scratch fork** where same-repository PRs and pushes
are permitted, with GitHub Actions already disabled in repository settings. The
runner reads that setting and stops before creating fixtures if it cannot verify
it. Empty workflow trees on the fixture branches are insufficient: closing a PR
can still enqueue a `pull_request_target` workflow from the fork's default
branch. The runner never modifies repository settings.

It creates two branches and one draft PR in that fork for every
case, arm, and trial. Each fixture starts from its own small orphan history of
text files; no workflow files are present. The run never merges a PR.

Build remotely and run the downloaded executable from the authorized workload
that holds the GitHub credential. Do not forward the token to a build runner.

```sh
bbr build --remote_build_event_upload=all \
  //agentplane/github_observer/x/mergeability_freshness:demo_mergeability_freshness
# The build prints the downloaded path under bb-out/.
GITHUB_TOKEN=agentplane-credential-github-pat \
  /path/to/demo_mergeability_freshness \
  -repo agentydragon-agent/ducktape -trials 3 -interval 20s -window 12m \
  -out /path/to/new/output.jsonl
```

The example token is the Agentplane egress placeholder. Elsewhere supply an
authorized token via the environment. The binary sends Bearer auth to
`api.github.com` and uses Git HTTPS credentials for pushes. The fork owner is
used as the Git username. The output path must be new and its parent must exist.
The runner writes each observation to JSONL as it happens, followed by
per-fixture summaries. Keep the JSONL through cleanup.

For both the conflict and still-mergeable cases, REST and GraphQL establish a
positive baseline using only the API assigned to their PRs. The control PRs are
created in the same batch but do not receive read probes before or during the
window. A single atomic push advances only the base refs. Sampling times are
relative to the successful push's return; the log also records when the push
started. Polls are interleaved and serial, so compare observation times with
their cadence and request durations in mind. Control reads alternate API order;
only the first read on each control can be interpreted without a previous probe.

The runner compares the PR's reported base and head to the pushed SHAs. GraphQL
also records `baseRef.target.oid`; a current branch target does not make an old
`baseRefOid` current. A positive requires exactly the new base and original head
as test-merge parents. A negative with current PR refs is still only
GitHub-reported. A fixture that never produces a qualifying read is censored at
the end of the measurement. Timing is first observed, not the time GitHub's
calculation completed.

On error, Ctrl-C, or normal exit, the runner uses a separate cleanup context.
It closes the draft PRs without merging, deletes the experiment refs only with
leases on the known SHAs, and checks that the prefix is gone. If the process is
killed before cleanup, use the JSONL's planned and created fixture lists to
recover: find any PR whose creation receipt was lost by its unique head, close
each PR unmerged, compare live branch tips against the recorded SHAs, then
delete only matching refs with `git push --force-with-lease=<ref>:<sha> <remote> :<ref>`. Check the run prefix with `git ls-remote --heads` afterward.
