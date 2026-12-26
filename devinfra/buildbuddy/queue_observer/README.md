# BuildBuddy KVM queue observer

This service estimates how many Firecracker and KubeVirt test actions are waiting for the
shared `kvm-vm` pool. It only reads BuildBuddy. It has no scaling or Kubernetes client.
The [week study](../debug/kvm_pool_week/README.md) describes the worker-side reservation
duplicates and the historical comparison.

## What the numbers mean

- Every 30 seconds, discover active Ducktape `test` invocations updated within a day,
  including developer and agent builds. Every 15 seconds, request just the two suite labels
  and keep TestRunner actions. Deduplicate by execution ID across all invocation links.
  Labels approximate routing. A platform override can route a test elsewhere. Experiments,
  manual actions and other repositories using the same pool can be invisible.
- BuildBuddy initially stores UNKNOWN before scheduling. Even during a 311-second wait,
  [a real VM execution](https://app.buildbuddy.io/invocation/e06786cd-b4bb-4303-a572-2da831e37714)
  had no explicit QUEUED stage in GetExecution. Count UNKNOWN and QUEUED as inferred pending,
  unless worker start is populated. EXECUTING takes precedence across links. The oldest age
  starts at first observation. A pending sample can include dispatch delay after claim.
  WaitExecution can stay silent until worker progress and supplies no pool inventory.
- Mark ambiguous stages and a regression from running to pending as uncertain.
  Missing executions remain uncertain for 75 seconds after last sighting. Completed IDs
  suppress stale links. State expires after two hours without updates. An internal retry
  sharing an execution ID cannot be counted as a separate attempt.
- Read `buildbuddy_observer_scan_complete` and `buildbuddy_observer_last_success_timestamp_seconds`
  alongside the gauges. Incomplete scans retain the previous sample and set completeness to zero.
  A successful scan covers only visible invocations. It cannot certify scheduler coverage.
  Discovery fails closed above 100 invocation links. Up to four lookups run concurrently
  with a 12-second total live scan budget.

## Check detection against completed executions

Every two minutes a separate SearchExecution query scans the last two hours by effective pool.
This includes executions missed by live discovery. Indexing delay, missing clocks, actions
without a worker start and actions outside that window limit the comparison. The process
counts a completed execution once if the worker started since process startup and timestamps
are ordered. Queue duration spans enqueue to worker start.

For every eligible execution observed pending, `buildbuddy_observer_first_pending_total`
classifies its first pending sample relative to the recorded interval, even for short waits.
`in_wait` spans enqueue (inclusive) to worker start (exclusive). `after_start` includes
observations at worker start and can reveal delayed stage updates. `before_queue` flags
inconsistent clocks or attempt histories. This counts one sample per execution. It excludes
executions never observed pending and cannot measure the accuracy of every subsequent poll.

For waits of at least 60 seconds,
`buildbuddy_observer_executions_total` distinguishes three outcomes.

- `seen_pending` means the first pending observation fell inside that wait.
- `missed_pending` means the observer had continuous successful scans covering the interval
  but did not record such an observation.
- `unknown` covers other waits, including startup and gaps over 35 seconds between successful
  scans. Check `buildbuddy_observer_last_history_success_timestamp_seconds` separately.

The process only stores IDs and observations in memory. Restarting resets the counters and
coverage window. IDs appear in transition logs. Metric labels are bounded.

## Run

Use a BuildBuddy key with read access to SearchInvocation, GetExecution and SearchExecution
on app.buildbuddy.io. Set `BUILDBUDDY_API_KEY` in the environment. For a local check run

```sh
bb run //devinfra/buildbuddy/queue_observer:buildbuddy-queue-observer -- -listen 127.0.0.1:8080
```

Scrape `/metrics`. The `/healthz` endpoint checks the HTTP server independently of upstream
availability. Run the tests with `bbr test //devinfra/buildbuddy/queue_observer:observer_test`.
