# Agentplane system-test CI feedback

Start with the [four-minute system-test graph investigation](four_minute_system_test_graph.md) for the full-gate objective, observed limiting paths and the [initial Pod split patch](four_minute_system_test_graph.pod_split.patch).

## December 2026 follow-up

The [current selector replay](selector_fanout_2026_12_12.md) measures four
representative source edits after splitting the VM's App-independent runner
identity checks from its manual OOM scenario. App schema edits no longer select
the required VM suite; the other three representative selections are unchanged.

[#22110](https://github.com/agentydragon/ducktape/pull/22110) gave the live
workload-reader roll its own target. Dispatcher caller authentication and the
unknown History session check moved to service fixtures in
[#22086](https://github.com/agentydragon/ducktape/pull/22086) and
[#22087](https://github.com/agentydragon/ducktape/pull/22087).
[#22157](https://github.com/agentydragon/ducktape/pull/22157) narrowed the tool
images in the Pod fixtures. The completed registration cutover retired its
handoff fixture in [#22271](https://github.com/agentydragon/ducktape/pull/22271).

The original [#22262](https://github.com/agentydragon/ducktape/actions/runs/47515322812/job/145659446456)
and [#22275](https://github.com/agentydragon/ducktape/actions/runs/47517174164/job/145665217497)
Bazel jobs took 150 and 143 s from job creation, with about 65 s before Bazel test
started inside the driver. Both reused their k3s results. Deployment render
finished last on #22262 and consumes generated YAML. Manifest-generator mypy
finished last on #22275 and spent 34.1 s in the worker. An uncached relay replay
took 54.5 s in one shard and 78.7 s in three shards with the same 34 cases.
[One shard](https://app.buildbuddy.io/invocation/d1019c57-0956-4ab6-80da-176f31fab6bb) ·
[Three shards](https://app.buildbuddy.io/invocation/565a0beb-f33a-44e6-adc6-d9ceb83e3e37).

For receiver-only edits that still invalidate a full rollout, use the current
target graph to identify the edge. Move steady-state request and authorization
proof to service fixtures where possible. Retain live mixed-version and
credential-continuity checks for changes that can affect them. Compare the
rendered fixture inputs and the affected labels at the same merge tree before
estimating latency savings. See the
[CI latency report](https://agentydragon.github.io/ducktape/latency/#opportunities)
for the required-check clock and parallel gates.

## Earlier fixture experiments

- [Fixture image overlap](fixture_overlap_three_suite_graph_2026_11_12.md) compares deferred image imports on the selected Pod, MCP Actions and VM graph.
- [Controlled Pod TLS-tail split](pod_split_controlled_experiment.md) covers case selection, fixture isolation and the physical comparison. See the [manual-target patch](pod_split_controlled_experiment.patch) and [results](pod_split_controlled_experiment.results.json).
- [Balanced two-stack Pod partition](pod_balanced_split_experiment.md) and its [results](pod_balanced_split_experiment.results.json) compare the two-stack and unchanged Pod paths in the selected graph.
- [Three-stack Pod partition](pod_three_stack_partition_2026_11_12.md) records a different partition of Pod cases using the [manual-target patch](pod_three_stack_partition.patch).
- [Firecracker cleanup overlap and cold K3s image seeding](kvm_pilots_2026_11_22.md) records the measured timings and why both pilots were retired.
