# Agentplane system-test CI feedback

Use the [latency report](https://agentydragon.github.io/ducktape/latency/#opportunities) for the required-check clock and parallel gates. These 2026 experiments isolate parts of that graph. [Open CI work](../../TODO.md#reduce-required-feedback-on-ordinary-prs).

## Which edits need a live rollout?

- [December selector replay](selector_fanout_2026_12_12.md). Separating manual OOM diagnostics from runner identity removed `test_vm` from App schema edits. Three other representative selections held steady.
- Check the dependency edge, rendered inputs and affected labels at the same merge tree. Move steady-state behavior to service fixtures where possible ([Dispatcher authentication](https://github.com/agentydragon/ducktape/pull/22086), [unknown History session](https://github.com/agentydragon/ducktape/pull/22087)). Keep live mixed-version and credential-continuity coverage for affected changes.
- Other changes to the measured graph include [separate workload-reader roll](https://github.com/agentydragon/ducktape/pull/22110), [narrower Pod images](https://github.com/agentydragon/ducktape/pull/22157) and [handoff fixture retirement](https://github.com/agentydragon/ducktape/pull/22271).

## What finished last?

Even with K3s hits, [#22262](https://github.com/agentydragon/ducktape/actions/runs/47515322812/job/145659446456) and [#22275](https://github.com/agentydragon/ducktape/actions/runs/47517174164/job/145665217497) took 150 and 143 s from Bazel job creation, ~65 s before test start. Deployment render (generated YAML) and manifest-generator mypy (34.1 worker s) finished last, respectively. An uncached 34-case relay replay took [54.5 s in one shard](https://app.buildbuddy.io/invocation/d1019c57-0956-4ab6-80da-176f31fab6bb) vs [78.7 s in three](https://app.buildbuddy.io/invocation/565a0beb-f33a-44e6-adc6-d9ceb83e3e37).

The [four-minute model](four_minute_system_test_graph.md) uses November traces. Selected graphs below include Pod, MCP Actions and VM. They omit other required checks and GitHub admission.

| Trial                                                                    | Finding                                                                                      |
| ------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------- |
| [Fixture image overlap](fixture_overlap_three_suite_graph_2026_11_12.md) | Pod last in both graphs. Different VM baseline warmth and concurrent load.                   |
| [TLS-only stack](pod_split_controlled_experiment.md)                     | Variable TLS tail. Both Pod-only Bazel invocations disconnected.                             |
| [Balanced pair](pod_balanced_split_experiment.md)                        | Pod finished 98.744 s earlier. VM last in both.                                              |
| [Three stacks](pod_three_stack_partition_2026_11_12.md)                  | VM last at 357.487 s graph elapsed. Control retried VM.                                      |
| [KVM pilots](kvm_pilots_2026_11_22.md)                                   | Cleanup overlap lengthened cleanup. Image seeding shortened setup but increased worker time. |
