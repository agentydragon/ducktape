# Four-minute system-test feedback, 2026-11-12

The [November report](https://github.com/agentydragon/ducktape/blob/c342162ca9d66f0be60534a588dcaf137e6e1ef0/latency/index.html) measured 10m03s median and 23m30s p90 across green Agentplane service heads. Its [evidence](https://github.com/agentydragon/ducktape/blob/c342162ca9d66f0be60534a588dcaf137e6e1ef0/latency/evidence.json) spans workflow creation to the last visible successful required gate. Push and agent notification clocks were unavailable. The two Bazel runs below illustrate obstacles to a four-minute **mean**.

| Fresh Bazel invocation                                                                | Source    | Elapsed | Limiting paths (s)                                                                                                             |
| ------------------------------------------------------------------------------------- | --------- | ------: | ------------------------------------------------------------------------------------------------------------------------------ |
| [3f16749b](https://app.buildbuddy.io/invocation/3f16749b-55cb-517e-a66d-39d1e8237f79) | `27331cf` | 816.4 s | Start + process from invocation start. Pod 276.7 + 539.4, VM 213.9 + 562.2, MCP services ~203 + 371, Gateway budget ~272 + 352 |
| [2e817264](https://app.buildbuddy.io/invocation/2e817264-db20-5c8e-82a1-5faf0bcc781e) | `66379de` | 571.3 s | Process only. MCP Actions 467.8, Pod 405.1, VM 293.6, MCP parent delegation 370.4                                              |

Cutting VM alone saves zero wall time on the first run. Pod needs ~576 s off its path. MCP Actions limits the second. Its advertised MCP trace blobs returned 404, leaving individual case costs unknown.

## Conditional budget

Suppose analysis, [exact inputs](https://github.com/agentydragon/ducktape/blob/66379dee99a78de6ee16059ee46e3fdfb082ce0f/agentplane/system_tests/k3s/defs.bzl) and admission take 40 s. Every path has at most 200 s left, even before GitHub and outer runner costs. On frozen durations the first run needs ~339 s off Pod, ~362 s off VM and ~171 s off MCP services. The second needs ~268 s off [MCP Actions](https://github.com/agentydragon/ducktape/blob/66379dee99a78de6ee16059ee46e3fdfb082ce0f/agentplane/system_tests/suites/mcp/test_actions.py) (three cases across two slots, OAuth linkage serial).

[Pod](https://github.com/agentydragon/ducktape/blob/66379dee99a78de6ee16059ee46e3fdfb082ce0f/agentplane/system_tests/suites/test_pod.py) on `2e817264` took 111.01 s setup and 30.25 s cleanup. The 21 cases summed to 430.44 s (longest 81.03). Even ideal scheduling takes at least the summed case time divided by the slot count. Exclusive storage, contention and changing durations limit that model. A prior 2→3-slot trial showed no full-CI gain.

| Pod at assumed 40 s start                | Earliest modeled finish from Bazel start |
| ---------------------------------------- | ---------------------------------------: |
| Measured 405.1 s process                 |                                  445.1 s |
| Four slots, observed setup and cleanup   |                                 288.87 s |
| Two slots, 50 s setup, measured cleanup  |                                 335.47 s |
| Four slots, 50 s setup, measured cleanup |                                 227.86 s |

Even four ideal slots with observed setup need 248.87 s **after** admission. Setup alone reached 153.02 s on `3f16749b`.

[VM](https://github.com/agentydragon/ducktape/blob/66379dee99a78de6ee16059ee46e3fdfb082ce0f/agentplane/system_tests/suites/test_vm.py) on `2e817264` had 77.23 s setup, concurrent Claude (160.38 s), Codex (139.16 s) and Codex tool OOM (154.66 s) scenarios, then 30.65 s cleanup. Making [OOM manual](https://github.com/agentydragon/ducktape/pull/15897) leaves Claude last on those durations.

A same-source pilot took 262.3 s on KVM vs 474.5 s on managed TCG with different resources and cleanup. At a 40 s start, KVM finishes at 302.3 s, or ~224 s if setup drops from 128 to 50 s. That combination was hypothetical. Historical #15822 requested 10 GB against a 7 GiB worker. The subsequent manual pilot requested 7 GiB on four CPUs.

## Initial Pod split and admission

Uncached, overlapping on `630fd860`, November 12 UTC. The [corrected patch](four_minute_system_test_graph.pod_split.patch) passes `args` through `k3s_suite`, excludes TLS from main with one quoted `-k` argument and adds a manual TLS target.

| Action                                                                                      |    Queue | Execution | Setup / case envelope / cleanup (s)          | JUnit     |
| ------------------------------------------------------------------------------------------- | -------: | --------: | -------------------------------------------- | --------- |
| [Control](https://app.buildbuddy.io/invocation/88924b1e-808c-4da9-89ec-3ac634268d6c)        | 536.82 s |  366.64 s | 71.234 / 232.686 / 31.301                    | 21 passed |
| [Initial main](https://app.buildbuddy.io/invocation/34d911a5-ebfa-4040-b7d7-b59ccd4880ec)   |  25.7 ms |         — | Two-token exclusion failed before collection | —         |
| [TLS](https://app.buildbuddy.io/invocation/34d911a5-ebfa-4040-b7d7-b59ccd4880ec)            |        — |  188.77 s | 101.57 / 22.16 / 29.59                       | 1 passed  |
| [Corrected main](https://app.buildbuddy.io/invocation/fa944edd-c4a0-4c18-b576-1f0ac09d5e58) | ~0.064 s |  ~388.2 s | 95.921 / 229.566 / 32.901                    | 20 passed |

Control queued 22:31:16.974–22:40:13.796, executed 22:40:18.119–22:46:24.758, uploaded by 22:46:27.929. Initial main queued 22:39:46.619 and started at 22:39:46.644 with the same 4 CU, 50 GB, Firecracker isolation, recycling key and input root. That admission while control waited rules out simple FIFO. Neither these clocks nor the ~0.06 s queues above establish quota, capacity or placement policy.

Control and corrected main lost the outer stream (`Internal: stream closed with task still claimed`). Control returned outer code 13 after 592 s of buffered progress. [Exact-ID recovery](../../../buildbuddy/debug/2026_11_12_exact_execution_result_recovery.md) established physical passes only. Both fixtures were warm with completed cleanup. Case sums were 424.949 and 432.549 s respectively. TLS ran 24.506 s in control with 16.722 s beyond other cases, down from ~91.7 s with a 67.9 s tail in the older trace. See the [subsequent manual-target trial](pod_split_controlled_experiment.md).

CAS digests recovered via `ExecuteResponse.outputDirectories[].treeDigest` (control then corrected main)

- `test-spans.jsonl` — `33f09fd1aad51808c6ecc7c23e27caf3c8a6176e5a6995553fadd2667c75e03f/308174`, `337123852c5000a4f636224321ceedf62db58713ce28d29d08d94a3ee9e96d89/296237`
- Fixture evidence — `554597833b6633066502de18542777cb181261e0b179dea44051a0814ddacb66/1128`, `d4713cb467d78c1310160af27fb2ab11b25a5d87942eaa05b51b7cbe08b10b42/1128`

## What a full comparison needs

- Compare exact-source input readiness, admission, worker time and the last required gate under concurrent demand. [Narrower image layers](https://github.com/agentydragon/ducktape/pull/15214) measure bytes. Keep real KubeVirt, systemd and kernel assertions and account for KVM memory, placement and draining.
- Stratify warm hits, cold starts and forced resets. [Firecracker image reuse](https://github.com/agentydragon/ducktape/pull/15188) was separate from existing Pod/VM K3s persistence. Preserve fresh databases, namespaces, PKI, workspaces and case resources. A standing pool also needs versioned image/CRD identity, crash isolation and idle cost.
- Include duplicated stacks, case isolation, aggregate CU-minutes and non-test gates. [Trial results](README.md#what-finished-last) cover individual parts of that comparison.
