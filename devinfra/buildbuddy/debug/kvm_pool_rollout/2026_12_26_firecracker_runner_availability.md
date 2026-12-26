# Firecracker Docker runner availability on December 26, 2026

The required Agentplane Firecracker suite runs inside Docker on the self-hosted `kvm-vm`
pool. A fresh Docker runner can add minutes of K3s setup and image imports. In this
sample the pool repeatedly scaled down and back up, and new executors took cold
Firecracker work. One action also started cold while an existing worker held an idle,
compatible runner.

## Executions

I matched the live workers' console logs to 31 distinct retained BuildBuddy execution
responses from 02:53–04:46 UTC. All reported the same Firecracker Docker runner
platform hash. Twelve ran the first task of a new runner, and 19 reused a runner.
Three additional lease-replacement attempts lacked retained responses. The timing table
uses successful attempts with a matching uncached Bazel result and nonempty test spans.
Pool and attempt selection limit these observations to this sample.

| Docker runner | Attempts | Median queue | Median worker preparation | Median test process |
| ------------- | -------: | -----------: | ------------------------: | ------------------: |
| First task    |       11 |       28.4 s |                    4.38 s |            492.48 s |
| Reused        |       13 |       0.11 s |                    2.92 s |            316.22 s |

The process medians differ by 176 s across different revisions, workers, and load.
Those medians do not measure savings from a routing change. A reused Docker runner
can still rebuild its K3s baseline after a fixture fingerprint change, as in
[6b15705d](https://app.buildbuddy.io/invocation/6b15705d-1947-5d2a-9b58-69492fd82324).

### A cold assignment with a matching runner elsewhere

In [c4f12881](https://app.buildbuddy.io/invocation/c4f12881-30cb-5e1f-9ca4-bf975a03dd4f),
all times are UTC on December 26.

| Time         | Evidence                                                                                                                                                                                    |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 03:48:28.560 | Worker 7 parked a Firecracker runner after [b14e36ec](https://app.buildbuddy.io/invocation/b14e36ec-0c0b-5867-9bfe-5488e309445c).                                                           |
| 03:52:17.405 | BuildBuddy queued Firecracker.                                                                                                                                                              |
| 03:52:17.571 | Worker 3 looked up a KubeVirt runner for the same invocation. Its lookup listed a paused Firecracker runner, but the KubeVirt action occupied the worker's only action slot.                |
| 03:52:24.416 | The actual Mimir scrape recorded zero executing tasks on worker 7. Later query evaluation timestamps reused this sample.                                                                    |
| 03:52:27.161 | Worker 1 looked up Firecracker with a paused KubeVirt runner only. BuildBuddy assigned Firecracker to a fresh Docker runner there. The test reported `missing_marker` and ran for 632.18 s. |
| 03:52:41.922 | Worker 7's next logged lookup was for KubeVirt. Its pool still listed the same paused Firecracker runner.                                                                                   |

The console identifies the available runner but does not expose scheduler reservation
candidates, preference rank, or queue dispatch decisions. It also cannot establish
continuous idleness between scrapes. A short wait for worker 3 in this case would not
have produced a warm start. Its KubeVirt action recycled at 03:58:53.066, over six
minutes after Firecracker queued.

## Pool churn and cleanup

Mimir recorded 25 distinct worker pod incarnations between 22:00 and 04:36 UTC.
Desired capacity fell to three at 03:34:30, climbed to seven at 03:38:30 and reached
eight at 03:39:30. Three fresh Firecracker attempts claimed newly registered workers
4, 6, and 7 during that burst. Their queues were 104, 98, and 148 s, respectively.
Their runner lookups found empty pools. [Worker 4](https://app.buildbuddy.io/invocation/dcf23976-95ea-5dba-b874-89fe35623292),
[worker 6](https://app.buildbuddy.io/invocation/b9d16a52-fe32-5128-8354-afa94b5f3858),
[worker 7](https://app.buildbuddy.io/invocation/b14e36ec-0c0b-5867-9bfe-5488e309445c).

Across every recycling key, the sampled counters recorded four LRU evictions and 25
failed recycling attempts, all labeled `execution_error`. This label can also follow a
lost task lease or an intentional disposal request. No memory-limit, disk-limit, or
workspace-cleanup failure appeared in the recorded series. The executor console showed
an effective limit of two paused runners per worker, with 2 GiB per runner and 2 GiB
total. Its one eviction during the case study removed a third platform key from worker
3 at 03:58:53, after Firecracker had already started. For the 29 completed actions whose
worker logged successful recycling, the interval from worker completion to that log
had a 0.29 s median and a 1.63 s maximum. Those observations do not support raising
retention caps or removing cleanup to address these starts.

## Routing follow-up

Ask BuildBuddy for reservation traces for the linked case. Join the Firecracker
execution to the scheduled executor IDs, preferred-node rank, reservation delay, and
claim timestamps. Determine whether the scheduler offered worker 7 the task. If the
scheduler only prioritizes its last successful executor, try ranking multiple
registered executors that retain a matching runner, with fallback to a cold worker
when the warm choices are busy. Compare admission plus test process time and the
required CI gate during comparable bursts. Measure new worker starts separately.

The [public scheduler](https://github.com/buildbuddy-io/buildbuddy/blob/v2.321.0/enterprise/server/scheduling/scheduler_server/scheduler_server.go)
probes three workers by default and clamps the non-preferred executor delay to five
seconds by default. The [public task router](https://github.com/buildbuddy-io/buildbuddy/blob/v2.321.0/enterprise/server/scheduling/task_router/task_router.go)
uses one preferred executor by default for output-based affinity. Cloud owns the
scheduler settings for this pool. Increasing `runner-recycling-max-wait` in Bazel
changes the Docker runner's platform key and might leave the hosted delay unchanged.

## Reproduction

Use the Ducktape devshell and the existing read access to the executor namespace.
Inspect the linked invocation's native metadata and Bazel events. Filter for a
`TestRunner` action on `//agentplane/system_tests/suites:test_firecracker`, check
`isolationType` and `runnerMetadata`, and join by the complete execution ID. For a
saved execution response, `bb execution get EXECUTION_ID --output=json` accepts the
same ID. A cached Bazel result can repeat the original test artifacts. Use the
execution ID once and match the uncached TestResult by its duration and test spans.

```sh
inv=c4f12881-30cb-5e1f-9ca4-bf975a03dd4f
bbapi execution "$inv" --runner --json
bbapi target "$inv" --label //agentplane/system_tests/suites:test_firecracker --json
kubectl -n buildbuddy-executor get vmi -o json
kubectl -n buildbuddy-executor get pods -l app.kubernetes.io/part-of=buildbuddy-kvm-worker
kubectl -n buildbuddy-executor logs POD -c guest-console-log --timestamps
```

Join `executorHostname` to `spec.domain.firmware.uuid` on the worker VMI. Look for
`Looking for match`, `Reusing existing runner`, `Evicting runner`, and `Successfully
recycled runner` in the guest console. De-duplicate journal lines by timestamp,
execution ID, and message. `guest-console-log` is attached to the current launcher pod,
so collect it before scale-down removes that pod.

Query Mimir over the UTC interval above. Use `timestamp(metric)` to distinguish sample
time from query evaluation time. Count counter increments separately for each pod,
accounting for resets and absent first samples. The counters have no recycling-key
label. The [executor pool dashboard](../../../../cluster/cdk8s/monitoring/dashboards/buildbuddy_executor_pool.py)
uses the same selectors.

```promql
buildbuddy_remote_execution_runner_pool_evictions{namespace="buildbuddy-executor",service="buildbuddy-kvm-worker-metrics"}
buildbuddy_remote_execution_runner_pool_failed_recycle_attempts{namespace="buildbuddy-executor",service="buildbuddy-kvm-worker-metrics"}
buildbuddy_remote_execution_runner_pool_count{namespace="buildbuddy-executor",service="buildbuddy-kvm-worker-metrics"}
buildbuddy_remote_execution_runner_pool_memory_usage_bytes{namespace="buildbuddy-executor",service="buildbuddy-kvm-worker-metrics"}
buildbuddy_remote_execution_tasks_executing{namespace="buildbuddy-executor",service="buildbuddy-kvm-worker-metrics",pod=~"virt-launcher-buildbuddy-kvm-worker-7-.*"}
kube_customresource_kubevirt_vmpool_desired_replicas{namespace="buildbuddy-executor",name="buildbuddy-kvm-worker"}
```
