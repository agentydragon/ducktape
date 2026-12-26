# KVM pool workload and fixed-RAM placement replay

Keep Firecracker and KubeVirt on the shared `kvm-vm` fleet. For this week of arrivals, a fixed 4+4 split at the current eight-worker ceiling increased fleet p95 queue time from 26s to 69s, even with identical workers and immediate dispatch. The strongest next locality experiment is to give BuildBuddy more than one eligible warm executor to try before dispatching cold. The [observed cold assignment with an idle compatible runner](../kvm_pool_rollout/2026_12_26_firecracker_runner_availability.md#a-cold-assignment-with-a-matching-runner-elsewhere) provides a trace to investigate.

## Runner and fixture reuse

The pool-scoped BuildBuddy export covers December 19 05:18 through December 26 05:18 UTC, 2026. It contained 1,343 execution links and 1,233 distinct execution IDs. Of these, 1,218 had a queue arrival inside the window and valid queue, worker start, and worker completion clocks. The export includes 593 Firecracker tests, 608 KubeVirt tests, and 17 other actions on the pool. Recorded worker time totals 138.62 hours. The search filters on update time as well as pool. Executions that completed after the upper bound or returned incomplete clocks can be absent. BuildBuddy's execution ID retains the latest recorded attempt and aliases can cite the same execution.

| Required suite | Valid arrivals | Reused Docker runner among classified | Executor-only reused | Complete coverage from Dec 24 00:00 UTC |
| -------------- | -------------: | ------------------------------------: | -------------------: | --------------------------------------: |
| Firecracker    |            593 |                       137/197 (69.5%) |       81/112 (72.3%) |                          96/133 (72.2%) |
| KubeVirt       |            608 |                       152/227 (67.0%) |       81/129 (62.8%) |                         101/156 (64.7%) |

The BuildBuddy runner result is `taskNumber > 1`. Where this metadata was unavailable, the test's private Docker receipt reported whether it saw a previous action. Receipt and executor metadata agreed in 233 overlapping cases. The report joins the receipt to an uncached remote test event whose spans fit wholly inside that execution's test process interval. It deduplicates by execution ID and leaves ambiguous or missing rows unclassified. Most unknowns are from December 19–23. The classified rates describe the available evidence, with complete coverage only over the last 53 hours of this trace. [Receipt implementation](../../../../agentplane/system_tests/k3s/recycling_probe.py)

Firecracker reused its running K3s baseline in 122 of 192 executions with a recorded fixture outcome (63.5%). Its 60 classified first-runner actions all recorded a cold baseline. Of 137 reused-runner actions, 122 reported a warm baseline, 10 rebuilt it (nine fingerprint changes and one health failure), and five had no recorded outcome. Median test process time was 399s on the first Docker task and 297s with a reused runner. Observed differences mix revisions, placement, load, failures, and retention, so they cannot quantify savings from a routing change. [Fixture outcome recording](../../../../agentplane/system_tests/k3s/baseline.py)

During the measured week, ordinary KubeVirt CI preserved the image store in Docker and started K3s afresh on each action. Its first-runner and reused-runner median process times were 384s and 270s. The two retained-baseline outcome spans in the KubeVirt export came from experiment invocations, one of which measured reuse of a live baseline. [Production target during the sample](https://github.com/agentydragon/ducktape/blob/ba059c44ecf/agentplane/system_tests/suites/BUILD.bazel#L333-L340) · [Retained control-plane experiment](../../../../agentplane/system_tests/k3s/debug/retained_baseline/stopped_control_plane_2026_12_26.md)

## VM-hours and placement

One-minute Mimir samples with fresh input series give the following integrals. Intervals with missing series contribute no hours. A series must be fresh, report positive registration and a healthy scrape, and correspond to a known launcher pod for registration to count. Idle and busy require an assigned-milliCPU sample for every registered worker present at the tick. A zero assignment indicates an unassigned slot. A VM may still be recycling a Docker runner or handling guests and background services.

| Measurement                             |   Time coverage | VM-hours |
| --------------------------------------- | --------------: | -------: |
| Pool desired replicas                   | 163.00h of 168h |   729.63 |
| Desired on ticks with registration data |         162.15h |   726.35 |
| Registered                              |         162.15h |   711.43 |
| Assigned registered slots               |         162.15h |   166.97 |
| Unassigned registered slots             |         162.15h |   544.47 |

Unassigned slots account for 76.5% of covered registered capacity. Some of those slots preserve warm runners or cover the next burst. At 8,465 MiB per launcher, the sampled requested, registered, and unassigned hours correspond to about 6,032, 5,881, and 4,501 GiB-hours of requests, respectively. The aligned 14.92 VM-hour gap between desired and registered also includes boot, health, and sampling effects. The 138.62 worker-hours from BuildBuddy span recorded executions only, while the capacity integral uses worker assignment gauge samples. Neither difference is a measure of immediately reclaimable VM-hours.

The guest has 8 GiB. BuildBuddy advertises 7 GiB and one active slot. Each suite estimates 5 GiB and 4 vCPUs. The guest permits up to 2 GiB for paused runners. Kubernetes requests 8,465 MiB including launcher overhead and 2 CPU per VM. Eight workers therefore request 66.13 GiB and 16 CPU. Two permanent extra workers would require another 16.53 GiB and 4 CPU, plus 336 VM-hours (2,778 GiB-hours) per full week. This also applies to increasing the shared floor of two to dedicated floors of two per suite. [VM template](../../../../cluster/cdk8s/buildbuddy_kvm_worker.py) · [Executor config](../../kvm/worker/executor.yaml)

The December 26 05:56 UTC node snapshot put eight workers on `wyrm2`, `ovh-ns1001419` and `ovh-ns104963`. `wyrm2` had 2.20 GiB of unrequested memory, and `ovh-ns104963` had only 298 mCPU of unrequested CPU. `ovh-ns1001419` had 30.19 GiB and 2,007 mCPU, enough for one more on requests alone. Three other nested-KVM nodes had 9.92–12.10 GiB and 2,396–3,903 mCPU free. That snapshot establishes possible placement, subject to local SSD capacity, storage topology, and concurrent workloads. It does not establish sustainable CPU or memory headroom. [Placement requirements](../../../../cluster/k8s/buildbuddy-kvm-worker/README.md)

## Shared and split fleets at the same memory budget

The replay preserves observed arrival and worker service times, dispatches FIFO onto fixed counts of healthy one-slot VMs, and routes only the required Firecracker target to the dedicated lane. The KubeVirt lane handles the other pool actions. Slots are immediately available and there is no simulated warm-runner routing, boot, failure, or autoscaling cost. Every eight-slot row uses the same 66.13 GiB peak request and 1,344 requested VM-hours. These fixed fleets compare dispatch under the same resource budget. The [same-week fidelity check](fidelity.md) evaluates the live KEDA input and both shadow expressions against execution timestamps.

| Eight-slot allocation   | Fleet p95 queue | Firecracker p95 queue | KubeVirt p95 queue | Queued >60s | Idle VM-hours while other lane queued |
| ----------------------- | --------------: | --------------------: | -----------------: | ----------: | ------------------------------------: |
| Shared                  |             26s |                   31s |                17s |          52 |                                     0 |
| 3 Firecracker / 5 other |            176s |                  402s |                 0s |          88 |                                  8.06 |
| 4 Firecracker / 4 other |             69s |                  129s |                18s |          63 |                                  1.47 |
| 5 Firecracker / 3 other |            152s |                    0s |               271s |          86 |                                  5.20 |

4+4 was the best fixed split by fleet queue p95 among all seven allocations. With four total workers, splitting 2+2 increased fleet p95 queue from 938s to 1,236s. This models holding four workers throughout the replay, including bursts, and illustrates the contention risk when pools cannot borrow from one another. It does not estimate actual queue delay under the shared 2–8 policy.

A sensitivity run gives the split an immediate 180s service credit on every classified cold Firecracker action, with no equivalent credit for the shared fleet. The 4+4 queue p95 falls from 69s to 56s, still above the shared 26s. Firecracker p95 arrival to worker completion is 807s under that split versus 799s shared. This is a deliberately favorable sensitivity case for the split, based on observed runner classifications. Unclassified actions retain their observed service times. It supplies a size for the locality tradeoff, without predicting a hit-rate improvement or a PR gate duration.

Separate pools would reserve capacity for each queue and reduce the number of runner keys on those VMs. The present fleet already uses separate recycling keys, can hold multiple paused runners per worker, and can lend any idle slot to either suite. The existing [runner-availability trace](../kvm_pool_rollout/2026_12_26_firecracker_runner_availability.md#pool-churn-and-cleanup) observed no retention-limit failure and did observe cold assignments through autoscaling churn and while a matching runner was elsewhere.

## BuildBuddy locality and queue interfaces

- BuildBuddy supports one configured named pool per executor and target-level `test.Pool` selection. The public scheduler selects the pool by executor group, OS, architecture and pool name. That makes a split a hard routing boundary without automatic cross-pool spillover. [Executor pool docs](https://www.buildbuddy.io/docs/rbe-pools/) · [Scheduler pool key](https://github.com/buildbuddy-io/buildbuddy/blob/1d2cfd8b2b8e3c37342c68b972f1218247ff00d4/enterprise/server/scheduling/scheduler_server/scheduler_server.go#L2880-L2909)
- The installed executor reported `v2.321.0` at `1d2cfd8b`. Its Docker runner lookup is local and exact over organization, remote instance, platform properties, and any persistent-worker key. The public scheduler at that revision ranks a preferred executor for regular output affinity and recognizes a hosted target/package-affinity experiment with two preferred executors. That ranking remembers successful executors. It has no evidence of a live compatible paused runner on each candidate. The public server defaults to three probes and zero scheduling delay, capping `runner-recycling-max-wait` at five seconds. Both suites already request five seconds. The hosted flags and experiment rollout are unverified. Changing the platform wait property changes the Docker recycling key. [Local runner key](https://github.com/buildbuddy-io/buildbuddy/blob/1d2cfd8b2b8e3c37342c68b972f1218247ff00d4/enterprise/server/remote_execution/runner/runner.go#L1245-L1283) · [Task router](https://github.com/buildbuddy-io/buildbuddy/blob/1d2cfd8b2b8e3c37342c68b972f1218247ff00d4/enterprise/server/scheduling/task_router/task_router.go#L513-L542) · [Platform options](https://www.buildbuddy.io/docs/rbe-platforms/)
- The executor queue gauge counts local reservations. Multiple executors can have a reservation for one task. The scheduler internally tracks distinct unclaimed IDs in pool-keyed sets and removes them on lease claim. Its public executor inventory RPC would return nodes and last check-in, and the read credential received HTTP 403. The documented Cloud metrics request succeeded and returned 616 queue series with only the `pod_name` label. None matched the KVM launcher pod names. The pool-filtered execution search gives retrospective arrivals and worker-start timestamps. The tested interfaces expose neither a live distinct count of waiting `kvm-vm` IDs nor candidate ranking and reserve/claim traces. [Unclaimed task set](https://github.com/buildbuddy-io/buildbuddy/blob/1d2cfd8b2b8e3c37342c68b972f1218247ff00d4/enterprise/server/scheduling/scheduler_server/scheduler_server.go#L1259-L1281) · [Claim path](https://github.com/buildbuddy-io/buildbuddy/blob/1d2cfd8b2b8e3c37342c68b972f1218247ff00d4/enterprise/server/scheduling/scheduler_server/scheduler_server.go#L2544-L2574) · [Cloud metrics interface](https://www.buildbuddy.io/docs/prometheus-metrics-for-cloud/)
- The next BuildBuddy-side comparison needs per-execution reservation targets, affinity rank, claim timestamps, and a way to identify candidates that still hold a compatible runner. For autoscaling, ask for a distinct waiting-task count per pool, oldest wait age, and timestamp/coverage semantics. Compare a shared-pool locality trial at the same 2–8 limit on Docker and fixture reuse, p95 queue and queue-plus-action time by suite, requested and registered VM-hours, and the required CI gate. Record failed actions and cold starts on newly registered workers separately.

## Reproduce

Use the Ducktape devshell, `BUILDBUDDY_API_KEY` with execution/artifact read access, and Kubernetes read access to the Mimir service proxy. The scripts make read-only RPCs and queries. The capture directory is a fresh scratch directory. Mimir samples use a 60-second step.

```sh
study=devinfra/buildbuddy/debug/kvm_pool_week
capture="${TMPDIR:-/tmp}/agents/2026_12_25/kvm-pool-week/capture"
python "$study/collect.py" --start 2026-12-19T05:18:00Z --end 2026-12-26T05:18:00Z --output "$capture"
python "$study/collect_fixtures.py" "$capture"
python "$study/report.py" "$capture"
python "$study/report.py" "$capture" --cold-firecracker-credit 180
python "$study/fidelity.py" "$capture"
```

`collect_fixtures.py` supplements retained executor responses with artifact evidence. Missing artifacts stay unknown. Keep raw captures in scratch. Use `kubectl describe nodes` and the launcher pods' effective request fields to refresh the placement snapshot before changing the memory budget.
