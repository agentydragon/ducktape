# BuildBuddy KVM shadow autoscaling evaluation

Read-only evaluation of `buildbuddy_kvm:shadow_target_workers` against the live
pool and BuildBuddy execution traces, covering 2026-12-19 05:15 through
2026-12-26 05:20 UTC. No autoscaling settings were changed.

## Assessment

Keep the recommendation in shadow mode for now. It held at eight workers in
all 193 sampled minutes where all eight were busy and the aggregate queue gauge
was nonzero. The raw target series recommends fewer replicas in many minutes,
but that difference is not realized savings: a replay with the live HPA
stabilization window and rate cap leaves only a small net change in requested
worker-hours, and is open-loop against historical recommendations.

The execution replay found a burst tradeoff for the serial `+1` scale-up
policy. At a modeled 120-second worker boot, its p95 queue delay was 240.4s,
108.2s above the all-queued-work comparator, for 13.4 fewer requested VM-hours
over the sample. A `+2` dry-run in the same replay reduced p95 to 145.2s at
29.3 more VM-hours than `+1`. This makes a pair-at-a-time shadow replay a
useful next comparison; it is not evidence to change live HPA policy.

## Live controller and scale-down behavior

The live KEDA ScaledObject was Ready with a healthy Prometheus metric and no
fallback. The pool bounds were 2–8. The HPA was configured for scale-up by at
most four workers per minute with no stabilization, and scale-down by one
worker per five minutes after a 900-second stabilization window.

The Mimir query at 2026-12-26 05:34:46 UTC returned a shadow target of 2. In a
nearby live HPA read around 05:28 UTC, the metric was 0 and the pool/HPA were at
7 replicas, with seven ready. The HPA had just scaled from eight to seven
(`lastScaleTime=05:27:16Z`) and reported `ScaleDownLimit`. This is a realized
one-worker down-step under the configured rate cap; it does not show that the
shadow target's instantaneous reduction to two could be applied immediately.

## Time-aligned Mimir comparison

Queried these series at one-minute resolution:

- `buildbuddy_kvm:shadow_target_workers`
- `kube_customresource_kubevirt_vmpool_desired_replicas{namespace="buildbuddy-executor",name="buildbuddy-kvm-worker"}`

There were 10,086 possible minute samples. The shadow series had 9,786 samples,
the pool series had 9,788, and 9,786 timestamps aligned (97.0% coverage). The
largest gap was 282 minutes; the remaining gaps were one-minute holes.

| Shadow target compared with live pool desired | Minutes | Share of aligned samples |
| --------------------------------------------- | ------: | -----------------------: |
| Lower                                         |   2,896 |                    29.6% |
| Equal                                         |   6,883 |                    70.3% |
| Higher                                        |       7 |                     0.1% |

The lower-target samples sum to 11,503 worker-minutes, or 191.7 nominal
worker-hours. The seven higher-target samples account for another seven
worker-minutes. These are differences between sampled desired counts, before
HPA stabilization, rate limits, boot time, readiness or draining. They are not
measured savings.

As a coarse idle-capacity check, the registered-worker count minus workers
with any assigned CPU gives 516.4 worker-hours of unassigned registered slots
in the 9,105 minutes where registration matched pool desired. Shadow target
minus that same busy-worker count gives 332.2 worker-hours, a nominal
184.2-hour difference. Assigned CPU is only a busy/idle proxy: it cannot prove
that an executor with zero assigned CPU was completely idle, and this
instantaneous calculation does not apply the HPA downscale policy. It should
not be reported as observed idle VM-hours saved.

In the 193 minutes when eight workers were all busy and the aggregate queue
was positive, the shadow target was eight every time. Across all 2,294
queue-positive aligned minutes, 94 one-minute samples had a target below the
live desired count. They were mostly isolated samples. The queue gauge counts
executor-local reservations, which can duplicate an action; the series were
sampled independently at minute resolution. Treat these overlaps as a prompt
for trace alignment, not as 94 proven delayed actions or a rule defect.

### Historical target replay with HPA limits

A separate open-loop replay applied the historical shadow target at 60-second
steps, then applied the live HPA policy: up by at most four per step; down by
one every five minutes only when the maximum recommendation over the prior 15
minutes was below current replicas. On a Mimir gap, it restarted at observed
pool desired and filled the downscale history with that observed count.

When the replay's policy-limited count was below the observed pool, it
requested 9.82 fewer VM-hours. When it was above, it requested 13.95 more. Net,
it requested 4.13 more VM-hours over the window. The replay was above the
observed pool in 662 aligned samples even though the raw shadow target was
above the pool in only seven; scale-down stabilization carries past
recommendations forward. This is far smaller than the 191.7-hour raw target
gap, but it is not a savings estimate: the historical recommendation depends
on observed worker capacity and load, which would change if the pool had
followed it.

## Queue-arrival replay

The input was a BuildBuddy `SearchExecution` query filtered to repository
`https://github.com/agentydragon/ducktape`, pool `kvm-vm`, and
`updatedAfter=2026-12-19T05:00:00Z` through `updatedBefore=2026-12-26T05:18:00Z`.
The query returned 1,340 records. Deduplicating by `executionId` and keeping
only records with valid timestamps (`0 < queued <= workerStart <
workerCompleted`) left 1,215 executions. The model used chronological queue
arrivals and each execution's observed `workerStart` to `workerCompleted`
duration. Observed queue delay (`workerStart - queued`) had a 0.18s median,
a 225.85s nearest-rank p95 (`ceil(1,215 * 0.95)`), and 152 executions waited
more than 60s.

Autoscaler decisions ran on 15-second ticks. FIFO dispatch happened
immediately when a task arrived or a running/booting worker became available.
The model used one slot per VM, fixed worker boot delays, up to four additions
per minute, one removal per five minutes, and the 900-second downscale
stabilization window. The serial shadow policy waited for a booting worker and
then added one more worker if work was still pending. The all-queued-work
comparator set desired capacity to busy plus pending work, subject to the same
scale-up limit. A separate `+2` variant added two workers when work was pending
and no worker was already booting. This comparator idealizes demand and can
overprovision.

| Modeled boot delay | All-queued-work p95 queue | Shadow `+1` p95 queue | p95 increase | Requested VM-hours saved by `+1` | Aggregate wait increase |
| -----------------: | ------------------------: | --------------------: | -----------: | -------------------------------: | ----------------------: |
|                60s |                     73.9s |                136.1s |        62.2s |                              5.2 |                    2.1h |
|               120s |                    132.2s |                240.4s |       108.2s |                             13.4 |                    3.8h |
|               240s |                    248.3s |                312.9s |        64.6s |                             25.2 |                    6.5h |

One time-aligned burst shows why reservation gauges and distinct waiting
executions need separate interpretation:

| UTC time         | Pool desired | Registered | Local reservations | Distinct actions waiting | Shadow target |
| ---------------- | -----------: | ---------: | -----------------: | -----------------------: | ------------: |
| 2026-12-20 16:29 |            2 |          2 |                  2 |                        0 |             2 |
| 2026-12-20 16:30 |            4 |          2 |                  2 |                        0 |             4 |
| 2026-12-20 16:31 |            6 |          3 |                 14 |                        3 |             6 |
| 2026-12-20 16:32 |            8 |          4 |                 26 |                        4 |             8 |

At 16:38 UTC, eight workers were registered and the local reservation count
was still 21, while the Ducktape trace had no distinct action waiting. The
reservations can therefore overstate waiting work in this burst.

These simulations are counterfactuals, not estimates of actual user-visible
queue delay or savings. They assume fixed boot time and healthy workers after
boot, one FIFO queue, no locality constraints, no external tasks, and no
reservation duplication. The minute-level Mimir observations only bound
registration lag coarsely (about 60–420 seconds from a full-pool scale-up to
registration at the requested count); they do not provide exact per-VM boot
times.

## Next evidence

The shadow PrometheusRule records `buildbuddy_kvm:shadow_pair_target_workers`
beside `buildbuddy_kvm:shadow_target_workers`. It also records
`buildbuddy_kvm:shadow_distinct_target_workers`, which uses the observer's
distinct pending and running execution counts together with the number of busy
workers. These quantities overlap, so the recommendation uses their maximum.
It clamps the result to 2–8 workers.

The observer scans every 15 seconds and discovers invocations every 30 seconds.
The distinct target requires a successful observer scan within 75 seconds and
exactly one fresh series for each suite and observer state metric. Missing,
stale, duplicate or failed observer data makes the target equal current desired
capacity and suppresses the intermediate demand signals. Uncertain executions
or incomplete worker metrics block downscaling, while a distinct pending
backlog can still request growth. The observer must be deployed before this
target can provide a distinct-work recommendation.

The existing +1 and +2 shadows continue to use local executor reservations and
worker fit. All three are recorded for comparison. None feeds KEDA, whose live
query remains unchanged.

The reservation gauge is not a distinct queued-job count. One action can reserve
on multiple executors, and these Prometheus metrics do not expose a pool-wide
distinct-job count. The dashboard labels the gauge as executor-local queue
reservations. Validate faithfulness by aligning it with distinct waiting
execution IDs from BuildBuddy `SearchExecution` traces.

Collect another trace-aligned window and compare all three recommendations with
the same arrivals and observed runtime. Measure distinct-work coverage,
detection delay, queue tails and requested VM-hours. Before using a recommendation
to drive KEDA, preserve the configured scale-down stabilization and rate cap in
the model. The existing tracking context is
[issue #15568](https://github.com/agentydragon/ducktape/issues/15568).
