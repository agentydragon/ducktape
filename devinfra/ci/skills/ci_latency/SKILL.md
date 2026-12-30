---
name: ci_latency
description: Diagnose CI latency, executor routing and queueing across GitHub and BuildBuddy, unnecessary build/test invalidation, dependency graphs and environment lifecycles; test improvements with reproducible evidence and explicit coverage tradeoffs.
---

# CI latency analysis

Produce a **recent, representative, evidence-backed CI performance diagnosis**, not a
single score. Answer: from a new PR commit to **eligible for auto-merge under the current
rules**, how long does it take for different kinds of PRs? When do each status,
check result and diagnostic log become available to agents watching PR updates?
Where do runner time and remote compute go, what blocks the user-visible critical
path, and what changes offer the best payoff for the least cost/risk? Use reviewed
snapshots and their commit history in `latency/` on the canonical
[`gh-pages` branch](https://github.com/agentydragon/ducktape/tree/gh-pages) as
an existing investigation to continue, with historical measurements and conclusions
checked against current CI. Keep working reports and measurement snapshots out of
`devel`; publish each reviewed
run as the latest snapshot in that namespace (below). `cihealth` covers
release/pin currency and failed CI more broadly. Use the `action_report` skill to plan and edit the dashboard.
Apply the [CI dashboard contract](references/reporting.md) to its PR sample and publication.
Propose instrumentation only when it closes a decision-relevant evidence gap.

Test implementations, execution architecture and infrastructure are part of the
optimization scope. Treat target boundaries, environment lifetimes, executor
placement and hardware as design choices unless an actual requirement fixes them.
Follow measured bottlenecks to useful changes while preserving the tested contract.

## Start from the previous investigation

Before selecting new cohorts, collecting fresh measurements or choosing experiments,
fetch the canonical `gh-pages` branch and create a separate worktree at its tip. Read
the **complete latest report**, including expandable sections, and its manifest.
Inspect the supporting evidence for its substantive findings and experiments. Read
in bounded chunks when necessary: headings, search hits, truncated output and the
opening summary are insufficient. Follow relevant earlier snapshots when the latest
report omits the context or evidence needed to understand prior work.

Build a working inventory of:

- Findings and measurements, with their windows, source revisions, populations,
  clocks and limits on comparison.
- Experiments and interventions: what was tried, what passed or failed, what was
  rejected and why, what landed, and whether its expected benefit was measured.
- Unresolved diagnoses, pending decisions and promised follow-ups, with the evidence
  or changed conditions needed to advance them.

Use this inventory to choose the next investigation. Follow up on landed changes
whose effects remain unmeasured and unresolved questions that available evidence
can now answer. Reuse prior methods and artifacts where appropriate. Explain what
changed before repeating an experiment or reviving a rejected recommendation.
New incidents may change priorities; explicitly defer lower-priority prior work
with a reason. If historical access is incomplete, state what was read and what is
missing rather than claiming a complete baseline review.

## Identify the execution services and queues

Use the [executor and queue analysis guide](references/executor_queues.md) when
investigating feedback time, placement or capacity. Establish which work actually
runs on GitHub runners, BuildBuddy managed/shared capacity (including the account's
free tier where applicable), and our self-hosted BuildBuddy pools. Distinguish the
outer Remote Bazel runner from its inner RBE actions and any fixture admission.
Compare waiting, preparation and execution by service and eligible pool; a fast
test or an idle cluster does not establish a fast CI path. Show which queue blocks
required feedback, why work cannot start, and which concrete routing, capacity,
resource or workload change could remove that wait. Keep unknown routing and
unobserved provider limits explicit rather than pooling them into an average.
For recycled runners, measure the warm-hit rate per test from run receipts and pool-wide from
executor metrics ([runner reuse](references/executor_queues.md#measure-runner-reuse)).

## Compare execution architectures before narrowing the search

For an optimization investigation, state the workload classes, requested latency
objective and actual constraints. Evaluate alternatives against the requested
scale of improvement. Separate hard requirements from current implementation
choices and resources that could be provisioned. A routine status refresh can
reuse a still-valid comparison; revisit changed assumptions.

Before committing the investigation to detailed profiling of the current design,
derive architectural alternatives from the measured work and the system's actual
degrees of freedom. Use these questions to discover relevant options:

- **Execution structure:** what work must be serial, and what ordering comes from
  current boundaries or scheduling? Could changing grouping, granularity or
  placement expose useful parallelism or remove contention? Account for repeated
  setup, dependencies, stragglers and resources per unit of work. Distinguish
  concurrency within one execution unit from distribution across workers.
- **State and lifetime:** which costs repeat, what state must be fresh, and what
  can safely be retained or shared? Assess alternative ownership and lifetime
  boundaries, including their initialization, reset and invalidation costs.
  Preserve fresh-state and lifecycle behavior wherever it is part of the contract.
- **Resource organization:** which limits follow from necessary capabilities or
  capacity, and which belong to the current execution service or topology?
  Consider changes to placement, isolation, resource mix or provisioning where
  the evidence supports them. Include admission, transfer and queueing at realistic
  concurrent load, recurring cost and maintenance ownership.
- **Validation structure:** what guarantee does each costly operation establish?
  Could equivalent validation require less work through different dependencies,
  inputs or construction? Explain the assertions and real integration boundaries
  preserved. Changes to coverage or when it runs require explicit tradeoffs.

These are search dimensions, not prescribed solutions. Justify each concrete
candidate from the inspected system's evidence and constraints; do not turn an
example or a successful prior intervention into a default recommendation.

For promising alternatives and combinations, sketch the changed dependency graph
and estimate end-to-end feedback for representative PR classes. Include removed or
amortized phases, remaining serial work, duplicated setup, resource/queue costs and
the next bottleneck. Label measured inputs, assumptions and estimated ranges;
do not add overlapping savings. Compare absolute latency benefit alongside
engineering effort, recurring compute/idle cost and reliability. A larger change
with a credible path to the objective must remain visible beside cheap local fixes.

Choose experiments by which uncertainty can change that decision most. Test the
weakest assumption of a promising architecture without first requiring a complete
explanation of every internal delay in the current design. Preserve tested-input
identity and relevant isolation guarantees. Modeling and bounded experiments do
not imply authorization to change deployed infrastructure or validation policy.

Keep negative results scoped to the hypothesis, arrangement and conditions
actually tested. Record the constraint that defeated an option; reject a broader
family of designs only when the failure mechanism applies to that family. Revisit
an option when a proposed design changes the relevant constraint.

When the objective remains unmet, report which architectural options were
evaluated, rejected with evidence, or remain untested, and the next experiment
with the highest decision value. Small local gains or the current graph's
headroom alone do not establish that a larger speedup is unavailable.

## Investigate, don't just run a recipe

Treat the scripts and earlier history snapshots as **starting points**, not a
report generator or a fixed set of hypotheses. Decide what the operator actually needs to know;
follow surprising evidence across GitHub, BuildBuddy, Bazel and agent-visible
notifications. Inspect the live workflow/ruleset and representative invocations;
seek counterexamples and distinguish observation, inference and speculation. A
script may compute a correct aggregate but still omit the bottleneck or the
relevant PR class. Extend or bypass cookbook steps when needed, explaining data
coverage and why a different approach better answers the question.

Write the report yourself: name the main bottleneck(s), show why they matter to
auto-merge readiness or agent feedback, quantify what is known, identify what
remains unknown, and prioritize actionable changes. Compare with earlier entries
to explain what has improved or regressed, without blindly copying conclusions.
A generated JSON file, rendered HTML page or fresh commit **by itself is not a
completed analysis**. Do not publish a new history entry unless it contains a
substantive reviewed narrative and supporting evidence; when access is missing,
report the limitation rather than create a plausible-looking report.

## Finish the investigation and test the recommendation

Do the investigative work implied by your findings before handing over the report.
“Reduce fixed overhead,” “optimize caching,” and “investigate failure recovery” are
objectives or unfinished work, not concrete recommendations. If an important finding
still leads to wording like that, drill into the available logs, attempts, profiles,
workflow implementation and dependency graph until you can explain the mechanism
and propose a specific change. Do not delegate available analysis back to the user.

A recommendation should identify what to change and where, how that change removes
observed work or waiting, which workloads benefit, and what coverage or correctness
must be preserved. Separate implementation proposals from unresolved diagnoses.
For rerun delays, examine failure logs, attempt metadata and triggering actors;
do not label an unexplained interval an operator delay or scheduler bottleneck.

When feasible, try the proposed change in a bounded, isolated spike using the
available tools and credentials. Prefer an experiment that tests its weakest
assumption: reproduce the failure, change the suspected mechanism, and compare
behavior on the same input. Use real profilers for performance questions and the
repository's normal validation tools. Keep production workflows and deployed
settings unchanged unless their modification is authorized; an analysis request
can still include reversible local experiments and remote test execution.

For a hosted script experiment, use `bb remote --disable_retry=true --script "$script"`.
Otherwise the CLI can repeat the entire experiment after an observation error or
cancellation, changing the cache state and consuming additional workers. Track the
outer runner ID and each child Bazel ID so you can account for actual executions.

Record the hypothesis, source revision, experiment/command, observed result and
what it does and does not establish in the report or linked supporting evidence.
A rejected optimization is a useful result. Passing a narrow spike establishes
only the behavior it exercised; it is not a measured CI speedup. Quantify savings
from evidence or label them unmeasured. Account for the next-slowest required gate
before translating one job's improvement into end-to-end feedback savings.

Do not stop at “needs investigation” while the needed evidence or experiment is
available. If further progress requires unavailable logs, permissions, an external
service change or a disproportionate experiment, name that specific boundary,
what you already tried, and the smallest next step that would resolve it. Do not
invent a root cause or a saving to make the report look complete. The final report
should leave the user decisions to make, rather than routine investigative work
that the agent could have completed.

## Collect and reproduce

Scripts are relative to this skill directory. Run from a named-branch Ducktape
worktree with the Nix devshell loaded. Dependencies: Bash, GNU coreutils, jq, gh;
`inspect.sh` additionally uses bbapi with `BUILDBUDDY_API_KEY`. Follow the repository's
network/sandbox rules. These scripts read APIs; they do not rerun/cancel jobs or
change scanning settings.

Start a PR-feedback census from the cluster's stored GitHub webhooks
([CDviz recipes](references/cdviz.md)): per-head arrival clocks from
`opened`/`synchronize`, job attempts and receipt times for a week in one query.
Use the Actions API for what it lacks (check runs on fork heads, logs, pre-2026-11-06 history).

For a specific slowdown choose an explicit UTC window, initially 60–90 minutes.
For the general question of what _recent PRs_ experience, also sample a longer
period (e.g. several days to a week, split API windows below the search cap).
Stratify by changed paths/PR change class (including cdk8s vs previous cluster
configuration), size, fork/trust path, cold/warm cache where observable, and
completed/cancelled/superseded state. Sample fast, typical and slow PRs in each
relevant class rather than choosing only outliers. Record selection criteria and
sample counts; do not equate all runs with distinct PRs or reruns with new pushes.
Tie runs, attempts, head SHAs and check results to the _same_ PR head when
estimating feedback latency. Resolve the _current_ upstream ruleset/branch
requirements and auto-merge eligibility policy; branch/ruleset, required contexts,
review/code-owner approvals, merge conflicts, draft status, deployment gates and
synthetic merge/merge-queue behavior may matter. Do not confuse all visible checks
finishing, required checks succeeding, GitHub reporting mergeability, auto-merge
being enabled, and the eventual merge itself. If push timestamps or exact head
association cannot be recovered, say so and present a labeled proxy instead of
inventing a precise push-to-green percentile. Use a new output directory outside
the checkout. `collect.py` recursively partitions dense run windows by second,
checks every page against the API's reported total, and fails if even a one-second
partition reaches GitHub's 1,000-result cap. It pages jobs with `filter=all` to
preserve attempts, collects open-PR head checks, and sweeps older unfinished runs
separately. A collection is not atomic; preserve its start/end timestamps.

```bash
python3 scripts/collect.py agentydragon/ducktape "$SINCE" "$UNTIL" "$OUT"
bash scripts/evidence.sh "$OUT" > "$OUT/evidence.json"
```

To compare required-gate feedback for exact PR heads and completed runner occupancy
in the same snapshot, name the required job contexts explicitly. Verify the
example against `gh api repos/agentydragon/ducktape/rules/branches/devel` for
current heads. Check the [stored policy](references/cdviz.md) for historical
windows and split the sample if the requirements changed.

```bash
python3 scripts/snapshot_analysis.py "$OUT/snapshot.json" \
  --since "$SINCE" --until "$UNTIL" \
  --gate "bazel-ci / Test & Build" --gate "Lint and syntax checks" \
  --gate "Build artifacts + imports check" --gate "rendered-manifests / Result" \
  --output "$OUT/snapshot-analysis.json"
```

The feedback clock is a labeled proxy from the first observed PR workflow creation
to the latest visible successful required-gate completion for that repository and
head SHA. Each gate retains its own run and job clocks; missing, canceled, fork and
unknown states are surfaced instead of counted as green. This script groups
`pull_request` runs only. Reconcile trusted-fork `pull_request_target` jobs
separately before using its fork counts. Occupancy includes only
completed jobs assigned to a runner, clipped to the requested half-open window.
GitHub job timestamps are used directly; BuildBuddy cached durations are not a
freshness or occupancy signal.

`evidence.sh` runs the same jq recipes used for the report. `summarize.jq` produces
queue/runtime percentiles, occupied time and step totals. `contention.jq` attributes
CodeQL language cost and samples one-minute occupancy alongside queued Bazel jobs.
`checks.jq` counts visible unfinished checks on current PR heads. For a before/after
comparison, run the jq recipes again with narrower `--arg since` / `--arg until`
values on the same snapshot; collect older runs too if a complete interval census
is needed. Nearest-rank percentiles, seconds throughout.

For a slow job, take its ID from `html_url`, retrieve its log, and identify the
**inner** Bazel test/build invocation before asking BuildBuddy for a critical path.
Do not choose an arbitrary recent invocation: developer queries and tiny publisher
builds bias the apparent speed of PR CI.

```bash
gh api --allow-escape-sequences "repos/$REPO/actions/jobs/$JOB/logs" > "$OUT/job.log"
# Inspect Invocation ID / elapsed-time lines, then select the test/build invocation.
bash scripts/inspect.sh "$REPO" "$JOB" "$INVOCATION" "$OUT/inspect"
# Deeper phase diagnosis, only if needed:
bbapi tool-log download "$INVOCATION" command.profile.gz -o "$OUT/command.profile.gz"
bbapi execution "$INVOCATION" --json > "$OUT/executions.json"
```

`inspect.sh` also records generated workflows, CodeQL default setup and devel's
rulesets. An inaccessible endpoint or timeout fails visibly; record the visibility
limit and retain successful independent evidence. GitHub's legacy branch-protection
endpoint can return 404 while rulesets still require checks.

## Rank fresh test cost before choosing probes

Use originating remote executions, not cached target-summary durations:

```bash
bbapi execution "$INVOCATION" --json > executions.json
jq -f scripts/test_costs.jq executions.json
```

The recipe counts originating `TestRunner` actions (`invocationLinkType=1`, `NEW`).
Type 2 reuses work from another invocation. Bazel can run
`test/generate-xml.sh` under the same mnemonic and label after a shard finishes.
The recipe excludes that command from test costs. Its execution still consumes
worker capacity. If command snippets are missing, check the primary outputs
against test-result events before using the count as shard exposure. Process seconds sum
across shards, while `longest_action_seconds` is one action's duration; neither
is invocation critical-path time. CPU seconds are separate, and missing CPU
records are counted rather than assumed zero. A target's summary can retain
old cached durations and aggregate many shards, so do not rank fresh cost from
that field alone. Inspect the critical path before promising feedback savings.

For an offline cross-invocation stage and clock summary, save the
`bbapi invocation list --json` response and each selected
`bbapi execution <invocation-id> --json` response, then run:

```bash
python3 scripts/analyze_executions.py \
  --invocations "$OUT/invocations.json" \
  --executions "$OUT/execution-details" \
  --observed-at "$OBSERVED_AT" > "$OUT/execution-summary.json"
```

`--observed-at` is the explicit UTC snapshot time. The analyzer deduplicates
execution IDs and summarizes stages by mnemonic. Queue spans use
`queuedTimestamp` to `workerStartTimestamp`; worker preparation uses
`workerStartTimestamp` to `executionStartTimestamp`, which includes input-fetch
time and does not isolate VM allocation. Spans require valid, ordered clocks.
Partial rows are not aged to the observation time; span totals are action-seconds
and do not measure worker occupancy or quota capacity.
This analyzer groups by mnemonic, not executor pool. Join verified routing first
or partition the inputs before using its distributions to compare pools; it does
not identify hosted versus self-hosted execution by itself.

Before attributing costs to a landed optimization, verify the effective tested
source contains it: `git merge-base --is-ancestor "$FIX_SHA" "$TESTED_SHA"`
(exit 0: present; 1: absent; other: unavailable history). Use child invocation
metadata and any runner-applied patch to establish the tested tree. A recent
stacked PR may test an older base after the fix merged into devel. Stratify costs
by fix presence and corroborate with case counts or phase events; chronological
proximity alone is not a before/after comparison.

`GetTarget` pages each status group separately (currently 12 targets per page).
Check every `nextPageToken` before treating a listing as complete. For a cost
shortlist, collect `GetExecution` first and fetch logs/XML only for selected
labels; enumerating thousands of cached target/artifact pages is unnecessary.
When testing fewer shards, preserve every case and compare both process/CPU
totals and the slowest shard; repeated session setup may dominate cheap cases.

## Analyze build, test and process dependency graphs

For long poles, idle gaps (bubbles), parallelism, or change-triggered test fanout, read
[execution graph and trace analysis](references/execution_graphs.md). Follow the
dependencies across workflow jobs, Bazel build and test actions, and stages inside
tests or services, including VM startup and teardown. Inspect persisted OTel traces
before adding instrumentation; extend them when material phases or waits remain
unexplained, rerun through the normal test path, and analyze the resulting artifacts.
An instrumentation patch alone does not complete the latency investigation.

Audit whether representative changes select or invalidate tests whose contracts
do not depend on them. Trace the actual dependency paths, configured runtime inputs
and retained-state compatibility keys; distinguish selection, cache misses and cold
fixture setup. Propose narrower ownership boundaries that preserve coverage, and
verify that required tests still run. Rank the benefit by PR change class and the
remaining critical path rather than the number of dependencies removed.

## Identify benchmarks before optimizing them

During test-cost review, inspect test bodies and fixture helpers for benchmarks and
tests whose purpose is to measure or guard performance, resource use, or scalability
on large or complex inputs. Fresh execution time, including setup and teardown,
helps prioritize the review; it does not classify a test. Names, tags, loops and
input size are discovery hints, not enough to classify a test. A feature correctness
test remains one even if a large input or expensive setup makes it slow.

For these benchmarks, follow the convention in
[STYLE.md](https://github.com/agentydragon/ducktape/blob/devel/STYLE.md#testing):
recommend dedicated targets tagged `manual` and `bench` for explicit runs outside
routine PR/push CI. Document when they run; the tags do not schedule execution.
Make this recommendation before spending effort optimizing the stress fixture merely
to keep it in CI. Cite the target, source/fixture evidence, observed fresh runtime and
its purpose. Use actual execution and phase evidence, not a configured timeout,
budget constant or cached summary duration.

Identify the focused behavioral tests that remain automated. If a target mixes
stress and unique behavioral checks, propose splitting out small behavior cases
and making the volume workload manual; state any coverage/frequency tradeoff.
Estimate feedback savings against parallel work and the next required gate,
rather than claiming the entire removed test duration as a CI speedup.

## Explain what long build and test paths are doing

For the major contributors selected from fresh cost and critical-path evidence,
inspect the implementation, action/fixture dependency graph and runtime behavior. Follow
expensive or unexplained phases into subprocesses, services and dependencies.
Do not stop at "this test takes seven minutes" or "setup is expensive," or let
easy workflow tweaks substitute for investigating the dominant test work.

When a selected workload emits spans, use them as the primary phase evidence before
adding instrumentation. Consult the component's tracing documentation or producer
code for artifact formats, clocks and fixture/scenario lifetimes. Use the execution
system's artifact tooling (`buildbuddy` for BuildBuddy) to list the exact
invocation's outputs before downloading the relevant target and shard/run/attempt.
Tie the trace to the tested source and a physical execution; do not infer a trace
from a cached target summary.

Reconstruct parent/child span structure and concurrent intervals; identify a
critical path only where event dependencies establish it. Never sum nested or
overlapping spans. Correlate their wall-time intervals with
the test action, native command evidence, and service/guest logs. A span is not
CPU time or a native command duration. Account for clock skew across hosts and
the test time spent exporting spans. For a long wait, identify the queued work,
the state producer and the observer that notices it. If CPU or off-CPU time is
still unexplained, use a real profiler; do not add ad hoc timers.

- Reconstruct setup, readiness, scenario execution, assertions, diagnostics and
  teardown. Use existing phase artifacts, logs, traces and real CPU/off-CPU or
  sampling profilers as appropriate. Attribute elapsed time as well as CPU:
  distinguish useful computation, repeated work, I/O, contention and waiting.
  A Bazel action duration or a CPU profile alone cannot explain blocked time.
- For material waits, identify the predicate, its producer and wake-up mechanism.
  Inspect fixed sleeps, polling loops, backoff, debounce and sequential readiness
  checks. Determine whether the state is already ready while the test sleeps, or
  whether the producer itself is slow. Evaluate event/watch notifications or
  predicate-driven synchronization while preserving deadlines, cancellation,
  missed-event protection and any intentional stability-observation interval.
  Low CPU or a sleep call alone is not evidence of removable time.
- Explain what guarantee each costly operation buys. Look for unnecessarily large
  inputs, repeated serialization/copying/hashing, duplicated end-to-end proofs,
  excessive process launches and expensive fixtures for narrow assertions.
  Evaluate equivalent faster algorithms, inputs or fixture construction. Preserve
  the behavior and failure modes under test; equal test counts or passing results
  alone do not prove equal coverage. Replacing a real integration boundary with a
  mock is a coverage tradeoff, not an equivalent speedup.
- Treat fixture scope/lifetime, setup and teardown, resource reuse, test/target
  boundaries, target count, parametrization, batching, sharding and in-test
  concurrency as changeable. Measure repeated setup against the longest shard,
  invalidation/selectivity and scheduling overhead. Before sharing or overlapping
  work, establish state isolation, ordering, capacity and cleanup ownership; keep
  independent instances or cold starts where they are part of the test contract.
- Try promising changes in bounded same-input experiments. Compare the actual
  cases/assertions and exercised paths, wall/CPU/resource costs, reliability and
  required-gate critical path. Control or label cache, worker and ordering effects;
  faster tests that introduce flakes or merely move work are not established wins.

For each investigated bottleneck, report the operation and source location, why
it is needed, the measured work/wait mechanism, the proposed equivalent change
and its experiment or rejection. Mark unexplained time explicitly. Continue
until the evidence supports an actionable recommendation, a reason to retain the
work, or a specific visibility/resource boundary with the next discriminating
observation. Choose depth by whether further evidence can change the decision,
not a fixed layer count or a requirement to audit every test. "Profile fixtures"
is an unfinished investigation while the relevant source and runtime are available.

## Primary outcome: commit-to-actionable feedback

Measure clocks for **one PR head SHA at a time**, including superseded heads as
separate/censored observations:

- **Start:** new commit pushed to the PR head, or earliest observed head-change
  webhook if push timestamp is unavailable (label the proxy). CDviz stores that webhook's
  clock and its receipt time (`imported_at`). For an existing PR,
  PR creation time is not a substitute for that head's commit time.
- **Ready to auto-merge:** earliest _observed_ time that all actual policy gates
  for this SHA are satisfied, including required checks, applicable review and
  branch/mergeability conditions. If gates are unknown or not met, report
  pending/blocked/censored with reason, not an invented timestamp. Separate CI
  gating duration from review/merge-queue/human delay. A merge timestamp alone
  is not readiness time. Re-read the rulesets and current eligibility behavior,
  rather than assuming the historical report's required contexts still apply.
- **Agent-visible signals:** independently record when a run/job starts, the
  check/status becomes queryable, a terminal result is queryable, the corresponding
  webhook is accepted/delivered into an agent's subscription inbox, and the agent
  actually receives or reads it (if observable). Record when the job log and
  BuildBuddy invocation/target logs become _accessible_ to the relevant agent,
  not merely when a job ends or a log URL is advertised. Measure the observable
  hop(s) only; webhook creation, delivery, inbox read and harness receipt are
  distinct clocks. Discover subscribed event types and routing from the current
  notification system's configuration; account for installation, subject matching
  and delivery health. Never infer delivery from a provider's check timestamp alone.

Show a per-head timeline of these milestones and sample-size/p50/p90 for each
relevant interval where timestamps exist. Declare polling/sampling resolution,
clock skew and permission/availability limits. Do not publish raw webhook payloads,
logs or agent inbox contents into the public history. Use bounded status checks
when measuring availability; do not generate API request bursts or fabricate an
agent reception time from an inbox acceptance time.

## Diagnose end to end (do not stop at a queue chart)

For each representative slow/typical case, construct an annotated timeline from
PR head/push (if known) to required checks becoming terminal. Use the workflow
DAG and job attempts.

Apply the [pool inventory, queue evidence and reporting guidance](references/executor_queues.md)
to these layers. Attribute a queue to its actual scheduler and eligible capacity,
not merely to the service hosting the logs. For work routed to the in-cluster
`kvm-vm` pool, consult its executor dashboard as described in that guidance.

Break time into **observed** mutually exclusive intervals where possible; note
unknown and overlapping intervals explicitly:

1. **GitHub orchestration and runners:** workflow pending/concurrency gates,
   queued job awaiting a runner, runner start/image setup, checkout/tool/Nix setup,
   dependency waits, retries, and non-Bazel steps. Show both queue-tail percentiles
   and the age of jobs still queued. Occupied runner-minutes explain capacity
   demand; critical-path elapsed time explains user feedback. They differ.
2. **BuildBuddy remote runner:** time from request to allocated remote runner,
   VM queue versus boot/provisioning versus repo/tool setup, execution and teardown.
   Use timestamped job and BuildBuddy events if exposed; log gaps are not proof of
   a particular phase. Look across related invocations for remote VM reuse and
   reasons for a cold start (pool/instance, isolation, concurrency, image changes,
   idle expiration), but do not claim reuse failed without evidence that reuse was
   possible. Avoid confusing a GitHub runner with a BuildBuddy VM or an RBE action.
   For live diagnosis, compare the sampled BuildBuddy Active view and per-invocation
   execution/queue timestamps with GitHub job queuing and outer VM preparation.
   Track workflow/child invocation lineage and deduplicate physical execution IDs.
   `IN_PROGRESS` can outlive its VM; absent or epoch timestamps are unknown. Infer
   throttling only from explicit quota rejection or observed queueing with backlog
   and exhausted capacity.
3. **Bazel:** inner test/build invocation(s), startup, loading/analysis, execution,
   downloads/uploads, finalization. Inspect `command.profile.gz`, critical-path
   tool log, cache scorecard, target and execution records as needed (see the
   `buildbuddy` skill). Distinguish analysis time from executed actions;
   configured-target count or cache hit rate alone cannot diagnose analysis-cache
   reuse. Identify expensive actions/tests by label, frequency and _critical-path_
   contribution; include failures/retries and cache misses when relevant. Separate
   remote scheduling/queue time from worker provision, process execution and
   transfer. One slow execution does not necessarily extend the end-to-end path.
4. **Parallelism and bottlenecks:** draw the dependency/critical-path chain and
   compare its length with available work and executor saturation. Would more
   GitHub slots, remote VMs or Bazel parallelism actually shorten that chain?
   More concurrency can increase contention elsewhere. State which resource is
   saturated and what independent work was ready but blocked, or say it is unknown.

The report should include (1) a PR-class table with counts, commit-to-auto-merge-
readiness and agent-feedback p50/p90 (where actually observable), unfinished/
cancelled counts and definitions of the start/stop clocks; (2) a
phase-by-phase wall-clock timeline for a few linked cases with unknown intervals;
(3) runner occupancy and remote action cost in their own units; (4) the longest
confirmed critical-path contributors, by test/action/step; and (5) a ranked
impact/effort/confidence list of interventions with a validation plan. A ranked
list of total CPU users is _not_ a ranked list of feedback bottlenecks.
Compare distributions (p50/p90 and tails with sample sizes) and resource consumption
across PR classes; show direct job/invocation links and source SHA for cases. Do not
sum parallel step durations and call the result latency; label runner-minutes,
worker-seconds and wall-clock separately. When GitHub/BuildBuddy data cannot resolve
an interval, leave it unknown and identify the minimal additional trace needed.

## Prioritize by impact, cost and confidence

Rank _concrete_ interventions by likely impact on required-check feedback for common
PRs, engineering effort, recurring infrastructure cost, operational/security risk
and confidence. Pursue cheap demonstrated gains while evaluating architectural
options against the requested objective; ease of implementation must not define
the search space. Distinguish fixes to the long tail from fixes to a typical PR.
Estimate savings as ranges, test against matched PR classes and preserve required
coverage. Show both individual changes and combinations needed to reach the
objective, including how the bottleneck moves. State what would falsify each
proposal and choose instrumentation only when it can change a decision.

### Bound conditional gate headroom

When several measured gates overlap on the same PR head, use
`python3 scripts/gate_headroom.py reviewed_gate_heads.json gate_headroom.json`
to estimate how a fixed reduction to one or more gate offsets changes the observed
maximum. Input `heads` are exact head IDs with the same complete set of gate
completion offsets, in seconds from one labeled workflow-start proxy per head;
`scenarios` name proposed per-gate reductions in seconds. Inputs must be finite
and nonnegative. An empty reduction map is a valid no-change scenario. The script
clips adjusted offsets at zero, reports each head's gate headroom before another
gate becomes last, and summarizes per-head savings using nearest-rank p50/p90.
Tied last gates each count in `last_gate_counts`, so counts can exceed the head
population; tie-head counts are also reported.

Treat this as a conditional upper-bound sensitivity, not a treatment effect or
measured improvement. It holds other gate clocks and dependency structure fixed;
adjusted completion order may change. It uses only the supplied gate completion
clocks and does not establish actual auto-merge readiness.
This bounds the modeled change to the supplied graph; it is not a ceiling on
changes that shorten several paths, decompose targets or change environment setup.
`total_saved_wall_seconds` sums per-head savings across the sample; it is not one
elapsed cohort wall clock. Do not add worker seconds or CPU seconds to gate offsets.
Verify that offsets belong to the same exact PR head and a common labeled start
proxy before comparing them; if that clock cannot be reconstructed, do not run the
recipe on mixed clocks.

## Interpret correctly

- Discover default-setup CodeQL by `dynamic/github-code-scanning/codeql` or workflow
  ID, **not** display name: its runs are often named `PR #...` / `Push on devel`.
  The checked-in `.github/workflows/codeql.yml` ("CodeQL scheduled", nightly and
  manual) has its own run path, which `scripts/contention.jq` does not count.
- `run_started_at` is often equal to run creation even while jobs queue. Use
  **job** creation to assigned-runner start; separate workflow pending/concurrency,
  dependency/environment gates, and GitHub scheduling. Inspect the DAG before
  labeling all creation-to-start delay runner starvation.
- Skipped/cancelled jobs can have synthetic timestamps without a runner. Require
  a positive `runner_id` before counting occupancy or runtime. Exclude unfinished
  jobs from completed-duration percentiles; report their counts/ages separately.
  Never turn missing timestamps into zero durations.
- Occupancy uses `[started_at, completed_at)` and clips to the measurement window.
  Scripts exclude still-running jobs, including stale “in_progress” records months
  old: their occupancy is a **completed-job lower bound**, not live utilization.
  Runs completed before collection but created before the window can be absent.
- A peak near the published account concurrency limit plus queued independent
  jobs supports contention. It does not prove the account plan or scheduler
  priority. Check other owner repositories and GitHub Status if attribution is
  incomplete. Public `plan: null` does not identify the plan.
- A runner waiting on `bb remote` still consumes a GitHub slot. Split outer runner
  startup, Bazel analysis, action queue and action execution. Profile configured
  target counts do not alone prove analysis-cache recomputation.
- A cold A/B on `bb remote` needs cold runners: on a recycled runner, Skyframe kept
  the baseline's outputs valid regardless of `--nouse_action_cache`. The 2026-10-29
  pipelined-compilation pair used fresh `runner-recycling-key` values
  (`rust-spike-cold-*`) and `--noremote_accept_cached`.
- Keep required-gate feedback distinct from every visible check becoming terminal.
  Missing head checks, reruns, synthetic merge SHAs and fork trust paths need explicit
  treatment. Check ages start at check creation, not necessarily the latest push.
  Cancellation is terminal but is not a red/green verdict; missing checks are not green.

## Refresh the artifact

### Lead with PR feedback time

Show median and p90 time to required green for the recent PR heads. Name both
clock endpoints and show how many heads reached green, failed, were cancelled
or remained unresolved. If sampling balances PR classes,
lead with typical and tail times by class and show each class's sample size.
A pooled percentile needs a representative PR mix. Plot typical and tail time to
required green by workflow creation day using comparable clocks and cohorts.
Include successful reruns and disclose heads that never reached green. Choose
a percentile the daily sample supports. Use the class breakdown to explain the
trend, then show which gate finished last and how often. Tie a
proposed speedup to the wall time it could save before another gate becomes last.

### Preserve the evidence behind the presentation

Apply the shared [reporting and publication contract](references/reporting.md) for
provenance, privacy and history continuity. Include relevant PR-class feedback and
agent-availability distributions, runner and remote-compute breakdowns,
representative critical-path timelines, and current required checks where they
support the diagnosis. Keep supporting measurements in the evidence rather than
displaying every available metric. Do not invent findings or recommendations to
fill a section. Include CodeQL/queued-Bazel overlaps only when current evidence
supports that diagnosis. Generate `evidence.json` with `evidence.sh` as
**supporting data**; review the derived evidence and explain its significance
before publishing the report and evidence together as the latest history snapshot.
Publish small relevant excerpts and direct job/invocation URLs in the report.

Use the prior-work inventory to check that the refresh keeps decisions traceable.
Carry open work into the dashboard when it still merits action. For a resolved
or superseded finding that explains today's choice, link to the dated result
with its original window and source. The inventory belongs in working notes or
supporting evidence. Showing every disposition would turn the page into a log.

Re-evaluate recommendations against current YAML and GitHub settings. Already-landed
changes leave the recommendation list. If ongoing monitoring is warranted,
propose only decision-relevant Mimir metrics with bounded labels, collection
ownership, freshness and alert conditions; distinguish proposals from metrics
confirmed live. A metric proposal is not a prerequisite for the diagnosis. Do
not change workflow/scanning policy during an analysis-only request. If a mitigation is authorized later, compare matched workload
windows and verify latest-head PR feedback before calling it effective.

The package's Bazel tests execute these jq recipes against captured Actions metadata,
covering queue/runtime arithmetic and CodeQL contention. Package and tests are under
`//devinfra/ci/skills/ci_latency/...`; CI validates them on the PR.

## Durable history and test-cost attribution

Apply the shared [reporting and publication contract](references/reporting.md).
This skill owns the `latency/` namespace.

The `gh-pages` branch is not a mirror of `devel`. Its earlier commits preserve the
explicitly labeled _historical_ copy of the former maintained report, not a fresh
cdk8s comparison. Before migration, latency snapshots lived at the branch root;
earlier commits retain that layout. Read the current `latency/` snapshot as the
latest report and earlier history as a baseline for **methodology**, not proof of
current performance.

Use the `gh-pages` worktree and baseline review established at the start of the run.
Collect fresh evidence and read the current workflow/path filters and BuildBuddy
profiles. Pin the actual inspected devel SHA
(do not use a merge SHA, PR head or the `gh-pages` branch's HEAD). Publish into the
`gh-pages` worktree root:

```bash
python3 scripts/publish.py --source "$DEVEL_SHA" --kind latency \
  --window-start "$SINCE" --window-end "$UNTIL" \
  --report "$REPORT" --evidence "$EVIDENCE" --out "$HISTORY"
# Add --attribution "$ATTRIBUTION" only when measured attribution is available.
```

### Quantifying who triggered work

Rank directly measured costs and test-specific **avoidable** costs first:
removing one trigger may save nothing if another trigger still selects the same
test. The name for one optional allocation of shared costs across overlapping
causes is the **Shapley value**. `scripts/attribution.py` computes the exact Shapley value for a restricted
but useful counterfactual: each **measured additive cost unit** is incurred if
_any_ member of its independently verified `triggers` set is present. For that
OR game, the exact value is `seconds / number of triggers`, without enumerating
coalitions. A provisioning unit triggered by two tests splits its measured setup
cost equally; a test unit triggered by two changed-path groups splits its measured
execution cost equally. **Keep the player definition consistent** (either test
labels or disjoint changed-path groups) across all units in one calculation.
Never infer triggers solely from glob names; resolve actual changed paths against
filters, Bazel test selection and invocation evidence. When overlapping globs
match the _same_ path group, deduplicate it. If provisioning is triggered by
non-test build work, include that cause as a player rather than charging tests.

Reviewed JSON input example (one resource at a time):

```json
{
  "resource": "runner-seconds",
  "runs": [
    {
      "id": "github-job-id/attempt",
      "source_commit": "example-source-sha",
      "units": [
        { "name": "setup", "kind": "provision", "seconds": 90, "triggers": ["test-a", "test-b"] },
        { "name": "test-a", "kind": "test", "seconds": 30, "triggers": ["test-a"] }
      ]
    }
  ]
}
```

Use actual full SHA in place of the illustrative source field. Run
`python3 scripts/attribution.py reviewed.json attribution.json`; inspect that
sum of attributed seconds equals measured seconds. Include invocation/job URLs,
selection and timing methodology in the published HTML report. A runner step measures runner
occupancy; an RBE action measures remote worker execution. **Never add these two
resources**, or sum overlapping test wall times and call that feedback latency.
Do not allocate an entire job to tests when provisioning, analysis, download,
queueing, other build actions, or postprocessing cannot be separately timed.
Report unmeasured time as unallocated. Shapley shares are a counterfactual model
under stated assumptions, **not** causal evidence that deleting a test will save
that much CI wall time. For feedback latency, compare matched runs/critical paths,
parallelism and runner contention separately; rerun with and without a proposed
filter to validate savings.

To assess cdk8s: compare matched pre/post-deployment devel/PR change classes,
actual selected test targets and globs, provisioning/analysis/execution/queue
breakdowns, runner-minutes and required-check latency distributions. Track
sample sizes, cache state and canceled/unfinished runs; do not attribute a
changed p90 to cdk8s without checking workload composition and other changes.
If trigger/timing data is unavailable, publish the other measurements with
`attribution: not collected` instead of manufacturing percentages.
