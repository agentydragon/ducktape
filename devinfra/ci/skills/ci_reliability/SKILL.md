---
name: ci_reliability
description: Quantify CI flakiness and recurring failures, including screenshots that change when nothing relevant did (noisy PR visual diffs), trace their mechanisms through test internals, fixtures and infrastructure, and test coverage-preserving repairs. Publish evidence-backed reliability reports; use ci_latency for feedback-time analysis.
---

# CI reliability and flakiness

Produce a recent reliability diagnosis with failure frequencies, explicit
denominators, concrete culprits, and prioritized fixes. A red build is not by itself
a flaky test. Distinguish observed intermittent outcomes, sustained regressions,
infrastructure failures, and source patterns that are only hypotheses.

A screenshot that differs between passing runs is a flake too. Follow
[visual flakes](references/visual.md) for its leads, causes and proof. Keep the two
kinds apart in metrics, rankings and reports: a false red blocks a merge, a false
diff costs review time.

Test implementations and architecture are in scope: synchronization, fixtures,
setup/teardown, shared resources, target structure, parallelism, execution placement
and environment lifecycle.
Follow important failures to whatever depth produces a useful repair; failure
rankings, log signatures and successful retries are starting points, not diagnoses.

## Continue the previous investigation

Fetch the canonical [gh-pages branch](https://github.com/agentydragon/ducktape/tree/gh-pages)
into an isolated worktree. Read the complete `reliability/index.html`, its
`manifest.json`, and relevant `evidence.json` records before selecting a new sample.
For visual flakes, read the same files in `visual-reliability/`.
If the first report is still under review, inspect its PR and label it unmerged.
Use earlier commits when needed to recover prior diagnoses and experiments.

Verify proposed fixes against current source and merged PRs before recommending them
again. Distinguish a landed candidate fix from measured reduction in recurrence.
Keep prior measurements labeled with their original window and source revision.

## Build a defensible sample

Choose an explicit UTC window, normally seven recent days initially, and pin the
inspected devel SHA. Record repository, branches, workflow filters, collection time,
and missing coverage. The cluster stores GitHub job transitions by head SHA.
Check for missing attempts and conclusions before counting recoveries.
The [CDviz recipes](references/cdviz.md) list failed gates that later
passed on the same head as rerun-recovery leads. Keep mainline invocations, PR runs, and selected retry examples
as separate populations. Expand the window when low counts limit conclusions.

Use the `action_report` skill to plan and edit the dashboard.
Apply the [CI dashboard contract](references/reporting.md) to its PR sample and publication.
Lead with observed false-red PR heads and intermittent Bazel tests. Plot daily
affected heads out of all sampled heads. Count a head once even if several targets
flake. Verify that the failing required gate recovered on the same tested inputs,
and identify the fresh conflicting target verdicts or other demonstrated transient
cause. Keep unexplained rerun recoveries, real regressions and superseded heads
separate. Unretried failures make verified counts a lower bound. Keep ordinary
red/green outcomes as supporting context.

Also measure failures absorbed by Bazel inside a single invocation, including
green CI jobs. Pair fresh failing and passing TestResult attempts by target,
configuration, run and shard. Count recovered test sequences, distinct targets
and affected PRs, with fresh eligible sequences as the rate denominator. Separate
whole-job reruns, executor retries and cached verdicts. Check when the retry policy
was enabled and which targets it covered. Show the observed post-policy exposure
until there are enough comparable days for a trend.

Report the number of distinct test targets with confirmed intermittent failures
in the sampled PRs and how many heads they affected. Identify the counting unit
when case-level evidence is available. Verify fresh conflicting verdicts for the
same tested inputs and configuration, and separate test failures from runner or
service failures. Use a bounded PR sample if complete attempt histories are too
costly. State what was inspected and which counts remain unknown. Mainline target
statistics, latest workflow outcomes and red-at-merge counts answer different
questions and belong in the supporting breakdowns.

Use the `buildbuddy` skill for API/log/artifact recipes and the current `bbapi`
CLI help for filters. GitHub Actions supplies workflow attempts, jobs, and tested
revisions; BuildBuddy supplies invocation, target, shard, and attempt outcomes.

- Follow pagination on GitHub runs, jobs, and check runs and on BuildBuddy history.
  A `--count` cap is a collection limit, not proof that a time window is complete.
  Record earliest/latest timestamps, truncation, and unavailable pages/artifacts.
- Resolve runner/workflow invocations to child Bazel invocations. Deduplicate IDs
  so a parent and its child do not count as two independent builds.
- Reconcile success, test failure, build failure, cancellation, and incomplete
  states. A missing test result after a build/setup failure is not a failed test.
- Preserve test target, configuration, shard, run, attempt, cache status, and exact
  tested commit where available. Cached passes do not represent fresh execution.
- Use invocation details or checkout/job evidence for the actual tested full SHA.
  A PR head and its synthetic merge commit are not interchangeable.

### Query BuildBuddy's Flakes APIs

Use `GetTargetStats` to discover candidates and `GetTargetFlakeSamples` to inspect
the important candidates, alongside ordinary failure history and non-green merges.
The corresponding CLI commands are:

```bash
bbapi target stats --repo https://github.com/agentydragon/ducktape --json > target-stats.json
bbapi target flakes "$TARGET_LABEL" --repo https://github.com/agentydragon/ducktape --json > flake-samples.json
```

Select the canonical repository explicitly. Local `file://` checkout URLs and
forks have separate histories; automatic repo detection or a remembered UI
selection can query the wrong one. Verify the organization, recorded repository,
branch and time filters before interpreting an empty response. A missing branch
name in recorded invocations cannot match `devel`. These APIs default to seven
days when no window is supplied; use supported CLI filters or the RPC's
`started_after`/`started_before` fields for a different window, and record it.
Follow sample `nextPageToken` values; one page is not a complete sample set.

Keep Bazel-reported `FLAKY` verdicts separate from BuildBuddy's `likely_flaky_runs`
heuristic: an isolated failure/timeout bracketed by passing runs of the target.
That heuristic does not require the same commit or configuration and excludes
cached rows. It can miss repeated failures and does not establish a cause.
Check whether CI target tracking includes the relevant invocations (`ROLE=CI`
and target tracking enabled); this repository deliberately excludes PR invocations
from that mainline tracker, so reconcile the results with GitHub PR checks and
exact target histories. Report API candidates separately from independently
verified recoveries. Unavailable historical logs limit diagnosis; they do not
erase recorded outcomes.

### Find PRs merged without green checks

Enumerate PRs merged during the window, including those opened earlier, and find
ones merged while required checks were failing, timed out, cancelled or still
pending. In this repository, the owner sometimes force-merges because of flakes:
these are priority discovery leads even when the PR or mainline is now green.

The census includes all base branches. Verify the base before applying devel's
required gates, especially on stacked PRs. Both search bounds are inclusive.
For a half-open report window ending on a whole second, subtract one second
from the exclusive upper bound. Partition the UTC observation window by day and
compare each exact required CheckRun name's latest visible timestamps with the PR's
`mergedAt`:

```bash
LAST_SECOND=$(date -u -d "$UNTIL - 1 second" +%FT%TZ)
python3 scripts/merge_census.py "$REPO" "$SINCE" "$LAST_SECOND" "$OUT/merged-pr-census.json" \
  --gate "bazel-ci / Test & Build" \
  --gate "Lint and syntax checks" \
  --gate "Build artifacts + imports check" \
  --gate "rendered-manifests / Result"
```

The command cross-checks each day against both GitHub search and the PR listing,
and fails if either reaches the 1,000-result search cap or returns an incomplete
partition. Its classifications are candidates based on the current rollup; the
tool explicitly marks historical attempts incomplete because a later rerun can
hide the check state visible at merge.

Reconstruct check state **at merge time** from the PR's merged head, merge
timestamp, associated check/status and workflow-attempt history, and the actual
tested revisions. A later passing rerun must not erase a failure or pending check
at merge. Keep synthetic merge runs and PR heads correctly associated; record
missing historical state as unknown. Current rollups alone cannot establish what
was green when the PR merged. Call a merge an explicit bypass/force-merge only
when timeline/audit evidence or owner commentary supports it.

Inspect the failed targets and logs, bypass explanations and PR discussion for
each candidate. Correlate with same-source fresh recoveries and recurring failure
signatures, then investigate the mechanism. A non-green merge is evidence of
operator friction and a strong flake lead, not proof that the failure was flaky
rather than a source regression, infrastructure fault or an unrelated gate.
Report this candidate population separately from verified flakes and recoveries,
with PR links, merge-time check states and the diagnosis or visibility limit.

### Verify cache exposure and physical executions

Do not infer an uncached test run from target-history `startTime` versus invocation
creation time. A cached result can be indexed with a start time after the current
invocation was created. Query the exact target in each child Bazel invocation:

```bash
bbapi target "$INVOCATION_ID" --label "$TARGET_LABEL" --json > target.json
bbapi execution "$INVOCATION_ID" --json > executions.json
```

In the target response, inspect
`targetGroups[].targets[].testSummary.totalRunCount` and
`totalNumCached`, along with `testResultEvents[].testResult.executionInfo.strategy`.
When the summary is present, report cached runs and non-cached runs separately;
the latter is `totalRunCount - totalNumCached`. A missing target, summary, or
cache field is unknown unless another response field confirms the cache result.
The protobuf JSON encoder omits scalar `totalNumCached` when it has the default
value of zero. For example, when `totalRunCount` is present and every matching
test-result event has strategy `remote`, record the omitted cache count as zero
and cite the strategy as confirmation; do not mark it unknown solely because
the zero-valued field is absent. Conversely, do not silently coerce an absent
field to zero when result-event coverage or strategy is incomplete. Never infer
cache state from timestamps.

Keep three counts distinct: target verdicts, cached versus non-cached test runs,
and unique physical RBE execution IDs. A non-cached run is not automatically a
unique physical execution: action sharing or merging can link work across
invocations. Match exact target labels and deduplicate the execution IDs returned
by `bbapi execution`. Check the command and primary output against the shard and
attempt in the test-result event. Bazel can also schedule `test/generate-xml.sh`
with the same `TestRunner` mnemonic and label. Exclude that helper from physical
attempt and recovery counts. Leave physical exposure unknown when the matching
test execution cannot be identified. A cached pass is a recorded result, not a fresh execution or a same-
source recovery. Preserve the invocation ID, target, tested SHA, configuration,
cache fields, and execution IDs with the evidence.

## Quantify without overstating

For each ranked target or failure signature, show counts, exposure, time range,
first/last occurrence, affected commits, and representative links. State the unit:

| Measure                      | Numerator / denominator                                                                                            |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| Invocation failure frequency | Failed completed invocations / all completed invocations in the stated population                                  |
| Target failure frequency     | Failed target outcomes / observed completed outcomes for that target and configuration; distinguish cached results |
| Retry recovery fraction      | Verified recoveries / comparable failed runs that were retried and whose results were available                    |

Do not divide target failures by all repository builds: target selection varies.
Do not present recovery among selected retries as the repository's flake rate.
Co-failing targets overlap; their counts need not sum to failed invocations.
Keep raw shard/attempt failures separate from the final target verdict so automatic
retries cannot silently hide instability or multiply the denominator.

A verified same-source recovery needs a failure and later explicit `PASSED` result
for the same target/configuration on the same full tested SHA. A successful workflow
alone is insufficient: the target may have been skipped, filtered, or served from
cache. Label cached recoveries separately. Check changed toolchains, executor images,
external dependencies, credentials, and environment before calling the cause random.
Same-SHA recovery proves inconsistent outcomes under observed conditions, not an
intrinsically flaky test or a specific root cause.

Group log signatures to distinguish repeated symptoms from independent defects.
Use counts and sample limits prominently; where confidence intervals are useful,
state their assumptions rather than treating correlated retries as independent.
For post-fix comparisons, match target/configuration and execution exposure across
windows. Zero failures in a small sample is not proof of elimination.

## Diagnose the important failures

Inspect representative failing logs and at least one comparable pass for each major
cluster. Trace the first causal failure rather than the final timeout or wrapper
error. Link the workflow attempt, job, invocation, target, and relevant source.
Separate failures in dependency fetch, analysis/build, fixture startup, test logic,
assertions, teardown, and runner infrastructure. Repeated failures across consecutive
commits may be a sustained regression even if a later commit passes.

Inspect current source around the evidence: fixed sleeps, one-shot assertions on
eventually consistent state, readiness based on an earlier backend stage, port
reservation races, shared mutable fixtures, unbounded waits, external services,
and cleanup ordering. Explain a concrete failure mechanism and location for each
finding. Keep source-only risks separate from observed incidents; a grep match
does not establish causality or frequency.

### Follow the failure mechanism through the test

For each important failure cluster, reconstruct a causal timeline from a failure
and comparable pass. Trace the relevant fixture lifetimes, subprocesses, service
events, assertions and cleanup, following dependencies until the competing causes
can be distinguished. Identify the violated invariant and ordering or resource
condition that permits it. A timeout, idle period or racy-looking source pattern
does not by itself identify the cause.

When the test emits spans, inspect the exact failed physical attempt's trace
before adding diagnostics. Consult the component's tracing documentation or
producer code for artifact formats, clocks and execution lifetimes. Use the
execution system's artifact tooling (`buildbuddy` for BuildBuddy) to retrieve
the failing result and a comparable pass; retain each artifact's tested source,
target, and shard/run/attempt.
Find the earliest causal span/event, then correlate it with native, service and
guest logs to distinguish a slow producer, a late observer and queueing from the
final timeout. Do not sum nested or parallel spans: they are wall-time intervals,
not CPU or native-command durations. Account for host clock skew and tracing/export
overhead; use a real profiler if CPU or off-CPU time remains unexplained. The trace
helps explain the failure, while the test result/log establishes its verdict.

Inspect sleep/poll loops, read/subscribe gaps, wrong-stage readiness, stale reads,
shared mutable state, resource/port ownership, leaked processes and teardown that
overlaps the next case. Distinguish a slow producer from a late observer and an
application race from a harness race or infrastructure failure. Investigate
why a retry changes the outcome, including caches, retained state, execution order,
random seeds and external dependencies; do not assume independent attempts.

Evaluate changes to the test and harness as well as the application: event-driven
predicate waits, explicit happens-before relationships, fixture scope and ownership,
isolation, setup/cleanup ordering, target boundaries and safe concurrency. Preserve
the tested contract, failure sensitivity and real integration boundaries. Longer
sleeps/timeouts, more retries, weaker assertions, serialization, mocks and disabling
coverage are not equivalent repairs without evidence and explicit tradeoffs.

Derive architectural repairs from the violated invariant and the conditions that
permit the failure. Consider which changes to ownership, lifetime, decomposition,
placement or isolation could make that invariant easier to maintain. Justify
concrete candidates from the inspected system; past interventions are evidence
under their recorded conditions, not default solutions. Scope rejected experiments
to those conditions unless the failure mechanism supports a broader conclusion.

When a proposal redistributes work or changes retained/shared state, identify the
affected failure domains and test the relevant concurrency, reset/invalidation,
tested-input identity, resource ownership, cancellation, cleanup and recovery
conditions. Verify result-cache and retry semantics against any external state.
Distinguish fresh physical attempts, retained-state executions and cached verdicts
where applicable. Preserve the required lifecycle coverage and make any coverage
or scheduling change explicit. Include contention, admission and recovery costs
when assessing the proposal's feedback time under representative load.

When feasible, use a bounded isolated reproduction and candidate repair, retaining
the failing conditions. Exercise the relevant scheduling/order/resource variation
with fresh uncached executions and record actual exposure and failures before and
after. Use controlled scheduling or fault injection when it reproduces the race
more decisively than repetitions. A passing rerun alone does not validate a repair;
when the failure cannot be reproduced, label the change a candidate and state what
evidence is missing. Check latency/resource effects so reliability is not bought
with unexplained waiting or reduced coverage.

Continue available source/runtime investigation until there is a supported
mechanism and concrete repair, a rejected hypothesis, or a specific visibility or
resource boundary and next discriminating observation. Scale depth to decision
value; a flake ranking or "inspect fixture races" is not a finished diagnosis of
the major failures. Include the source location, causal evidence, preserved
coverage, reproduction/validation result and remaining uncertainty in the report.

Before adding diagnostics, inspect pytest captured logs, existing service logging,
and undeclared test outputs. Prefer enabling standard logs and reusing an existing
failure artifact fixture. Add only the missing command IDs, cursors, phase/progress,
or process state needed to distinguish competing explanations. Avoid a tracing
framework, HTTP-client monkeypatch, or tests of diagnostic plumbing when ordinary
logging answers the question.

### Raising a timeout

Don't propose or open a PR that raises a timeout unless it shows both of these for the
observed failures:

1. **What was running when the timer fired.** Name the operation from the failing
   attempt's logs, trace or profile. "The executor was busy" is a guess until
   measurements from that attempt show it.
2. **It would have finished.** Show that operation completing after the old limit, in
   the failing attempt or in a run that reproduces the same slowness.

A Playwright timeout often means the expected state never came, so treat it as a failed
expectation until the trace says otherwise. App browser and frontend visual tests save a
trace for every case in the test's undeclared outputs, with frames, DOM, network and
console. Read what the page showed when the wait expired. Recording continues through
teardown, so later frames can show whether the expected state arrived on its own. For a
suite that saves no trace, add one before arguing about its limit.

This covers every limit: Bazel `size` and `timeout`, test-runner and assertion
defaults, fixture waits and production deadlines. A pass on retry, a typical duration
near the limit, or no failures in runs that never passed the old limit proves neither
point.

If the operation was stuck, fix the hang. If it was slow for a reason you can remove,
remove it. If the evidence is missing, keep the limit, add the logging that would show
it next time, and list the failure as undiagnosed in the report.

Rank changes by observed recurrence, operator/retry cost, confidence in mechanism,
and implementation/review cost. Keep already-fixed incidents as historical findings.
An analysis request does not itself authorize test-policy changes, disabling tests,
or rerunning workflows. When fixes are requested, use independently reviewable PRs
and define the evidence needed to measure their effect. Do not claim scheduled
monitoring unless a schedule was actually configured.

## Tag the PRs

Send one PR per cause or closely related group. Tag every fix and report PR in both
places, because squash merges copy the PR description and not the commit messages:

- **Commits:** trailer `Goal: #ci-reliability`.
- **PR:** `#ci-reliability` on its own line in the description, and the label
  `ci-reliability`. Create the label if it is missing.

`git log --grep='#ci-reliability'` then finds the merged work. Visual fixes from
December 2026 carry `#visual-stability` instead.

## Publish the reliability snapshot

Apply the shared [reporting and publication contract](references/reporting.md)
when authoring or publishing this report. Include failure frequencies, evidence
links, diagnoses, fragile-pattern hypotheses, prioritized recommendations and
coverage limits. Exercise any report filters before publication.

Set `$SKILL_DIR` to this installed skill's directory. From the inspected
source checkout, with the reports worktree at `$HISTORY`, run:

```bash
python3 "$SKILL_DIR/scripts/publish.py" --kind reliability --source "$DEVEL_SHA" \
  --window-start "$SINCE" --window-end "$UNTIL" \
  --report "$REPORT" --evidence "$EVIDENCE" --out "$HISTORY"
```

Visual flakes have their own report, `visual-reliability/`. Publish it the same way
with `--kind visual-reliability`. Link the two reports to each other, and put a cause
that produces both kinds of flake in each, with its own effect.

This skill owns `reliability/` and `visual-reliability/` and keeps the remaining
unknowns and the next useful observation in each report.
