# CDviz: stored GitHub CI webhooks

The cluster stores Ducktape's GitHub `workflow_run`, `workflow_job` and `pull_request`
webhooks in TimescaleDB, from 2026-11-06 with 90-day retention. Component docs:
[`cluster/cdk8s/cdviz/README.md`](https://github.com/agentydragon/ducktape/blob/devel/cluster/cdk8s/cdviz/README.md).
Use it before paging the Actions API: one query covers a week of exact-head clocks
without the 1,000-result cap or rate limits.

## Access

Read-only queries with your own kubeconfig against the CNPG primary. Long scans
on the replica fail with `canceling statement due to conflict with recovery`.

```bash
PRIMARY=$(kubectl -n cdviz get cluster.postgresql.cnpg.io db -o jsonpath='{.status.currentPrimary}')
q() { kubectl -n cdviz exec "$PRIMARY" -c postgres -- psql -d cdviz -Atc "$1"; }
csv() { kubectl -n cdviz exec "$PRIMARY" -c postgres -- psql -d cdviz -c "\copy ($1) to stdout with csv header"; }
```

## Data model

`cdviz.cdevents_lake` holds one CDEvent per transition:

| Column / path                      | Meaning                                                                             |
| ---------------------------------- | ----------------------------------------------------------------------------------- |
| `timestamp`                        | The transition clock GitHub reported (e.g. `workflow_run.updated_at`), not receipt. |
| `imported_at`                      | Database insert time ≈ webhook receipt (collector batches ≤1 s).                    |
| `predicate`                        | `queued` / `started` / `finished` / `created` / `updated`.                          |
| `payload #> '{customData,github}'` | The webhook body's `action`, `sender`, `repository` and object.                     |

The stored `workflow_job` keeps `head_sha`, `run_id`, `run_attempt`, `conclusion`,
`created_at`/`started_at`/`completed_at`, `runner_name`, `labels` and `steps`.
`workflow_run` keeps `event`, `head_sha` and `pull_requests`, which GitHub leaves
empty for fork heads. Views `cdviz.pipelinerun`/`cdviz.taskrun` normalize runs/jobs.
The webhook does not subscribe to `check_run`, `check_suite` or `status` events, so
the live BuildBuddy commit status and its early-red clock are absent.

## Recipes

### Per-head feedback

`cdviz.ci_feedback(p_from, p_to)` returns one row per exact PR head occurrence:
arrival (`PR head event` = GitHub's `opened`/`synchronize` clock, else `Workflow
creation proxy`), first red/green, `state` and `missing_gates`. It reads events
only up to `p_to`, so a cut at the window end censors late verdicts. Query
per day with trailing events and keep that day's arrivals:

```bash
for d in 15 16 17; do
  csv "select * from cdviz.ci_feedback('2026-12-${d}T00:00Z', '2026-12-$((d+1))T06:00Z')
       where arrived_at >= '2026-12-${d}T00:00Z' and arrived_at < '2026-12-$((d+1))T00:00Z'"
done
```

**Fork heads:** a fork PR's skipped `CI` `pull_request` run outranked the trusted-fork
result until migration `003_ci_feedback_absent_gates.sql` (#20523, live 2026-11-27).
The view recomputes from raw events, so older windows are corrected too. To classify
forks, use `workflow_run.head_repository`: every PR triggers the trusted-fork workflow,
so its presence does not identify a fork.

### Required gates, webhook delivery and rerun leads

Verify the observed `devel` policy before reusing a list of check names.
For example, `Pre-commit checks` became `Lint and syntax checks` on 2026-12-05
(#22133). Check for a supported poll at or just before the start and regular
coverage throughout.
Split on changes or gaps. An absent poll does not establish an empty gate set.

```sql
with polls as (
  select timestamp as t, payload #> '{customData,ci_policy}' as policy
  from cdviz.cdevents_lake
  where timestamp >= '2026-12-14T23:00Z' and timestamp < '2026-12-22T00:00Z'
)
select policy->'supported', policy->'contexts', min(t), max(t), count(*)
from polls where policy->>'repository' = 'agentydragon/ducktape'
  and policy->>'branch' = 'devel'
group by 1, 2 order by min(t);
```

For a stable policy interval, use those contexts to measure job completion
to collector receipt and identify same-run recoveries. The denominator here
is distinct heads with a completed job for that gate. The run join excludes
pushes. It includes other PR bases, so verify the PR and base on each lead.
Missing run webhooks and completions beyond the cutoff can hide recoveries.

```sql
with events as materialized (
  select predicate, imported_at, payload #> '{customData,github}' as g
  from cdviz.cdevents_lake
  where timestamp >= '2026-12-15T00:00Z' and timestamp < '2026-12-22T00:00Z'
    and payload #>> '{customData,github,repository,full_name}' = 'agentydragon/ducktape'
), pr_runs as (
  select distinct g #>> '{workflow_run,id}' as run_id from events
  where g #>> '{workflow_run,event}' in ('pull_request', 'pull_request_target')
), jobs as (
  select j->>'head_sha' as sha, j->>'name' as job, j->>'run_id' as run_id,
         (j->>'run_attempt')::int as attempt, j->>'conclusion' as result,
         (j->>'completed_at')::timestamptz as done, imported_at
  from (select g->'workflow_job' as j, imported_at from events where predicate = 'finished') e
  join pr_runs r on r.run_id = j->>'run_id'
  where j->>'name' in ('bazel-ci / Test & Build', 'Build artifacts + imports check', 'Lint and syntax checks')
)
select f.job, count(distinct f.sha) as heads,
       percentile_disc(array[0.5, 0.9, 0.99]) within group
         (order by extract(epoch from f.imported_at - f.done)) as receipt_seconds,
       count(distinct f.sha) filter (where f.result = 'failure') as failed_heads,
       count(distinct f.sha) filter (where f.result = 'failure' and exists (
         select 1 from jobs s where s.sha = f.sha and s.job = f.job
           and s.run_id = f.run_id and s.attempt > f.attempt
           and s.result = 'success' and s.done > f.done)) as recovered_heads
from jobs f group by f.job;
```

Receipt measures collector delivery. Agent notification and read clocks need
their own evidence. Before counting a false red, confirm the exact tested
revision in both attempts and establish a transient cause from the logs.

## Limits

- `pull_request.updated_at` stands in for a `synchronize` push; it is not the push time.
- Missed job webhooks are not repaired: the 15-minute REST poll restores run summaries only.
- A successful webhook response is not durable storage; a hard collector failure can drop events.
- Job completion clocks have one-second resolution.
