# Self-hosted BuildBuddy experiments

Evaluate extra cluster capacity against the [current routes](../../ci/README.md#where-bazel-ci-runs-tests). Keep hosted fallback. Apply the [deployment gates](../docs/deployment_options.md#decision-gates) before expanding any cohort.

## Ordinary actions

1. Check [the opt-in OCI pilot](https://github.com/agentydragon/ducktape/pull/14471) against the [GitOps owner](../../../cluster/cdk8s/buildbuddy_executor/helmrelease.yaml) and actual worker capacity. Start on Linux/amd64 workers outside the control plane and exclude roaming nodes. Leave default CI routing unchanged.
2. Run one small test on hosted and candidate executors with the same hosted outer runner. Confirm physical placement by TestRunner worker ID and effective execution properties.
3. For one expensive daemon compare cold setup, a compatible second run and a different compatible target. Retain only infrastructure under a versioned family key. Record process identity and health, fresh fixture identities and cleanup. Test invalidation, concurrency, eviction, worker restart and unhealthy state against the [reuse contract](../docs/service_reuse.md#three-separate-compatibility-boundaries).
4. Confirm organization concurrency, cache traffic charges and supported overflow with BuildBuddy. Matching pool names alone cannot prove shared capacity.

## Outer Bazel runner

Trial the [runner image](../images/runner/) separately from inner action placement. Check Git authentication, checkout, Nix tooling, warm analysis, cancellation, log/artifact publication and inner pool routing against the [hosted settings](../../../.bbrc). Verify [recycling](https://github.com/buildbuddy-io/buildbuddy/blob/master/enterprise/server/remote_execution/runner/runner.go) on authenticated tasks. Evaluate workspace retention separately.

## Choosing an isolation model

| Option                            | Evidence to collect                                                                                                                                                        |
| --------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Per-executor OCI/Docker recycling | Daemon survival after pause, health/reset, idle RAM, eviction and cold fallback on another worker.                                                                         |
| Dedicated Firecracker pool        | Host KVM, flags, persistent storage, local vs remote restore, publication and transfer cost. Follow the [snapshot plan](snapshot-reuse/README.md). Leave forced saves off. |
| Shared cluster service            | Ownership, network reachability, concurrent isolation, per-test databases or namespaces and cleanup.                                                                       |

Compare queue, setup and action time, idle/peak CPU and RAM, disk, cache traffic and snapshot costs. Size against headroom after existing workloads. Consider a separate VM pool or shared service if container reuse falls short.

## Upstream references

- [Execution properties and self-hosted runtimes](https://www.buildbuddy.io/docs/rbe-platforms/)
- [Daemon reuse across Firecracker test actions](https://www.buildbuddy.io/docs/rbe-microvms/#preserving-microvm-state-across-actions)
- [Remote runner recycling and snapshots](https://www.buildbuddy.io/docs/remote-runner-introduction/)
- [Executor configuration, including snapshot-sharing flags](https://www.buildbuddy.io/docs/config-all-options/)
