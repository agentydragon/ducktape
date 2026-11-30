# Sidekiq restart startup diagnosis: 2026-11-30

## Summary

The GitLab Sidekiq restart produced a slow cold start on the HDD-backed
`ovh-ns103711` node. The replacement container was running, but its health server
had not opened port `3808` by the liveness deadline. Kubernetes restarted it after
the liveness probe failed; the memory watchdog log was a consequence of that
shutdown, not evidence that the RSS limit had been exceeded.

The second container attempt completed startup. The replacement Pods are now
Ready on `ovh-ns102453` and `ovh-ns103711`.

## Observed rollout

The restart was requested by updating the `kubectl.kubernetes.io/restartedAt`
annotation on `deployment/gitlab-spike-sidekiq-all-in-1-v2`. The first replacement
Pod was `gitlab-spike-sidekiq-all-in-1-v2-75454d865b-ppqq6`.

Its container timeline was:

| UTC               | Event                                                                   |
| ----------------- | ----------------------------------------------------------------------- |
| 23:58:48–23:59:07 | Init containers rendered certificates, configuration, and dependencies. |
| 23:59:08          | Sidekiq container started.                                              |
| 23:59:22          | Sidekiq cluster and Prometheus metrics server on port `3807` started.   |
| 00:00:59          | Rails SLI registration began.                                           |
| 00:01:25          | Database capture tasks and the memory-watchdog handler started.         |
| 00:01:27          | Sidekiq reported queues `default` and `mailers`.                        |
| 00:02:00–00:04:25 | GitLab SLI and enterprise application classes continued registering.    |
| 00:06:29–00:06:39 | Dynamic PostgreSQL partition synchronization ran and finished.          |
| 00:06:53          | Kubernetes restarted the container after failed liveness probes.        |

The health server on port `3808` is opened only after Rails and Sidekiq startup
callbacks complete. Port `3807` being available did not mean that the Pod was
ready.

The liveness probe was:

```yaml
httpGet:
  path: /liveness
  port: 3808
initialDelaySeconds: 300
periodSeconds: 60
failureThreshold: 3
timeoutSeconds: 30
```

The Pod events explicitly recorded:

```text
Killing: Container sidekiq failed liveness probe, will be restarted
```

Readiness failures were connection refusals while the health server was still
closed. There was no `OOMKilled` termination.

## Memory-watchdog interpretation

The container environment included:

```text
SIDEKIQ_MEMORY_KILLER_MAX_RSS=2000000
SIDEKIQ_MEMORY_KILLER_CHECK_INTERVAL=3
SIDEKIQ_MEMORY_KILLER_GRACE_TIME=900
SIDEKIQ_MEMORY_KILLER_SHUTDOWN_WAIT=30
```

These values are inherited from the GitLab chart/image defaults. The repository
configures VPA request bounds (`25m` CPU floor, `3Gi` memory floor, `4Gi` memory
ceiling), but does not set `SIDEKIQ_MEMORY_KILLER_MAX_RSS`.

The terminated container logged:

```text
memwd_reason: background task stopped
memwd_rss_bytes: 1457045504
```

There is no log line stating that the RSS threshold was crossed. The surrounding
Pod event identifies the liveness probe as the termination cause. The watchdog
message is therefore interpreted as cleanup while Kubernetes stopped the process,
not as proof of a memory-limit kill.

## What startup was doing

Sidekiq loads the full GitLab Rails application, although it does not serve the
GitLab website. During this startup it loaded Rails and enterprise classes,
initialized database and Redis integrations, configured cron jobs, registered
metrics and SLI middleware, and ran GitLab's dynamic PostgreSQL partition manager.

Partition maintenance checked partitioned tables in the `main` and `ci` databases,
created future date partitions, and detached old ones. In this attempt the logged
partition synchronization itself took about ten seconds near the end of startup;
the longer delay was Rails dependency loading and initialization before that work.

Earlier profiling of the same deployment measured approximately 996 MiB of live
Ruby objects and about 1.46 GiB of private worker RSS after boot. The warm/SSD
startup profile attributed most CPU samples to `Kernel.require`, Rails initializers,
Zeitwerk eager loading, and garbage collection.

## CPU versus storage

The controlled startup investigation in
[`2026-10-26-startup-io.md`](2026-10-26-startup-io.md) measured two distinct costs:

| Environment                         |                   Wall time | CPU time |
| ----------------------------------- | --------------------------: | -------: |
| Warm application filesystem         |                       87.6s |    80.5s |
| Fresh NVMe diagnostic container     |                       81.3s |    76.6s |
| Fresh busy-HDD diagnostic container | 491.2s observed, incomplete |     7.4s |

The HDD reproduction repeatedly found Ruby in disk sleep while loading image and
Bootsnap files. This makes cold image-filesystem I/O the leading explanation for
multi-minute startup on the affected node. Feature flags might reduce CPU work, but
they would not remove this storage wait. An SSD-backed application/runtime
filesystem is the more direct infrastructure experiment.

## Limits and follow-up

- The restart attempt did not prove that the configured RSS threshold was exceeded.
- The partition manager was visible in the logs but accounted for only about ten
  seconds of the measured attempt.
- The exact contribution of each GitLab feature to Rails eager loading was not
  isolated. Disabling features should be tested in the disposable spike and checked
  against acceptance workflows.
- A separate startup probe or a longer liveness budget would prevent cold starts
  from being killed while Rails is still initializing; it would not reduce startup
  cost.
