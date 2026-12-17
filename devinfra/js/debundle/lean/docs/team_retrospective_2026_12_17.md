# Debundle team retrospective, 17 December 2026

Give one person responsibility for landing each set of overlapping changes.
Keep peer review and parallel work on independent paths. Use BuildBuddy to check work already in flight before reserving more
builds.

We asked 13 workers what repeatedly slowed them down and what the lead
should change. Twelve replied. Eleven of those twelve
described a cost of splitting related changes or reconstructing ownership.
The prompt suggested grouping related changes, so treat the responses as
examples of friction, not a vote. Times below are worker estimates unless
attributed to GitHub.

## What the lead should change

We divided work by theorem. Several authors then needed the same checker,
the same test fixture and adjacent lines in the same build target. They had
to wait for one another after doing most of the work. One follow-up waited
about two hours for [ordered publication](https://github.com/agentydragon/ducktape/pull/25770).
Another author repeated 22 checks after one overlapping change landed.
Our progress log hit the same problem when two authors inserted entries
under the same heading.

In a sample of 20 merged PRs, 19 changed fewer than 400 lines. The median
was 105 lines and the median time from opening to merge was about six
minutes. That excludes waiting before opening and excludes abandoned
heads. We should count both in the next sample.

The useful exception was [#25764](https://github.com/agentydragon/ducktape/pull/25764).
It combined four changes to linked calls and the graph checker in 1,688
lines. Each previous head merged cleanly into the base. Squashing any one
of them made the other three conflict because they shared commits. A
reviewer had to reconstruct the ancestry. Both merge orders of the two
maximal heads produced the same tree as the four linear commits. The
combined PR passed CI and landed.

For the next round:

1. The lead names the production path, shared files, owner through landing,
   reviewer, base commit and acceptance test. A contributor can own a
   lemma, a counterexample or an independent measurement without opening a
   competing PR. The owner chooses the order and sends one review request
   with the candidate commit and scope. The lead resolves cross-team
   overlaps. Routine sequencing and review go directly between peers.
2. Aim for 400–3,000 changed lines where a rule, its caller, proof and
   positive and negative controls fit together. Keep unrelated work
   separate. A small independent fix can ship on its own.
3. Before opening a fork PR, check the candidate against current trunk
   and any pending change touching the same code. For shared ancestry,
   simulate landing the first change as a squash and then applying the
   second. After opening, check GitHub's `canBeRebased` as well as
   `mergeable`. Wait for a computed result when GitHub reports unknown.
   On replacement, tell downstream owners the old and new pins once.

Sample: GitHub additions plus deletions and creation and merge timestamps
for PRs #25736, #25738–#25741, #25743–#25744, #25750, #25756–#25759,
#25763–#25765 and #25768–#25772. This is a snapshot of one team, not a
comparison of small and large PR performance.

## Build tooling

**Separate our own waits from BuildBuddy's.** One retry waited roughly six minutes for a
two-minute run. Another worker reported a twelve-minute wait. A worker
with a single library test saw three handoffs in fourteen minutes without
knowing their place. Two collaborators each thought the other owned an
idle runner. Direct handoffs helped, but a message is a poor record of
who has the next turn.

We run Bazel through `bbr` on BuildBuddy. The lead asked groups of
workers to take turns **before submission**. These waits do not measure
BuildBuddy scheduling latency. First check existing work:

```sh
bbapi invocation list --repo "$(git remote get-url agent-fork)" --status in-progress
bbapi invocation list --repo "$(git remote get-url agent-fork)" --count 80 \
  --updated-after 2026-12-17T11:30:00Z --updated-before 2026-12-17T11:50:00Z
bbapi invocation status "$invocation_id"
bbapi target "$child_id"
bbapi execution "$invocation_id" --json
bbapi execution "$child_id" --json
```

The repository spelling matters. In a query for updates between 11:30
and 11:50 UTC on 17 December, the fork URL with the explicit `:443`
returned 35 records. Omitting the port returned zero. These include
18 hosted Bazel records and 17 others. A runner and its child are
separate records for one request. Check the child for target results.
One worker checked five labels individually to establish whether CI
already covered a run.

### What actually waited

For the first two independent submissions, subtract `queuedTimestamp`
from `workerStartTimestamp` in each execution's `executedActionMetadata`.
The hosted runner executes Bazel. Its child invocation records individual
build and test actions. Measure those queues separately.

| Check             | Hosted runner wait | Child actions | Median action wait | Longest action wait |
| ----------------- | -----------------: | ------------: | -----------------: | ------------------: |
| Zod registry      |              62 ms |             6 |            60.5 ms |             64.0 ms |
| Suspended aliases |              61 ms |            67 |            57.7 ms |             68.4 ms |

The child builds ran for 17 and 195 seconds respectively. They exposed
an unmatched spec selector and a Lean type error. The two runs did not
overlap each other.

The suspended-alias run did overlap four other builds. Between 11:55:16
and 11:56:26 UTC, at least four of these five runners were active for
about 70 seconds. Count a runner as active from `workerStartTimestamp`
until `workerCompletedTimestamp`. Of 180 child actions, 78 entered the
queue while at least four runners were active. Their median wait was
59 ms, the 95th percentile was 68 ms and the longest wait was 95 ms.

Keep independent focused checks concurrent. This short sample gives
us no reason to serialize them. Track longer busy periods before
estimating peak capacity. Record time waiting for a teammate separately:
it never appears in the execution timestamps.

Two workers also hit the local `bbr` stale-base check before any
invocation existed. The fork's `devel` and upstream had diverged.
Fetching the fork ref alone cannot make its history current. For a clean
commit pushed to the configured fork, verify the remote SHA and use
`bbr --run_from_commit` with that SHA. Check this before reserving a
runner. Give the preflight error the two relevant revisions and this
recovery path.

Credit existing CI when the commit, patch, configuration and targets
match. Reconcile an interrupted
watcher against the remote invocation before retrying. If a concurrency
limit proves necessary, keep one visible list of outstanding requests,
with an owner, labels and claim time. Release running slots on confirmed
completion and expire unclaimed reservations.

**Make `bbr` report the child build.** A runner log appeared stuck at
checkout for nearly four minutes while child events showed 12, 17 and
then 21 passing tests. Show both invocation IDs, last activity and test
counts. If log streaming reaches its index limit, use the failed action's
recorded stdout and stderr digests to retrieve the Lean diagnostic. Keep
the failing label and source location visible even when the parent log
is unavailable. Compare this with the separate [Lean CI measurements](lean_ci_speed.md).

## Agentplane

- **Recover work after interruption.** Several workers lost process
  handles. A branch ref saved one change and an invocation ID recovered
  another passing run. Persist a small per-task record of the branch,
  base and head, worktree, active checks and subscriptions, next owner and
  pending action. On resume, show which handles are gone and which remote
  jobs still exist. A ref protects committed work only.
- **Reduce redundant wakeups.** One reviewer got the same instruction
  from three sessions within a minute. The lead should contact affected
  reviewers once and name any necessary relay. Preserve the original
  message ID across forwarding. Group CI activity by PR and head, retain
  the detailed events, and wake on a new actionable failure, requested
  review, conflict or final result. Suppress repeated notices for an
  unchanged inbox cursor.
- **Track worktree lifetime.** Show free bytes and free inodes, the task
  owning each temporary checkout and whether its commit is preserved.
  Offer cleanup of completed, verified clean worktrees and a preview of
  stale registrations. Keep active and dirty worktrees out of cleanup.
  Missing directories can still have staged data in the Git index.

## Capacity and follow-up

The shared workspace fell to 716 MiB and 1,845 free inodes. Removing
completed clean checkouts and pruning 311 registrations for missing
temporary directories restored about 5 GiB free and over 340,000 free
inodes. We saved the affected metadata and staged changes first. Bound
the number of retained checkouts before increasing disk. Add capacity
if the active working set alone approaches either limit.

The lead container's cgroup showed an 8 GiB limit, a 4.6 GiB peak and
zero OOM kills at inspection. That says little about other workers or
earlier container lifetimes. Collect their peaks and OOM counters before
changing RAM. More workers on the same files would add contention.

For the next 20 changes, record time from ready to first build, queue
wait versus run time, repeated tests, replacements, review wait and
wakeups per head. Include superseded attempts. If the median queue wait
still exceeds run time while runners stay busy, trial one extra concurrent
build and compare completion times. If slots sit idle while requests
wait, fix handoff first.
