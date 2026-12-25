# Balanced Pod partition

Keep this [manual split](https://github.com/agentydragon/ducktape/commit/6cdcf3ba05537deb4a2efe246b1d779e564bf249) retired. Pod finished 98.744 s earlier, but VM finished last in **both** selected graphs. Holding the control's other branches fixed, shortening Pod alone saves zero wall time.

## Five and sixteen cases

[Earlier spans](https://app.buildbuddy.io/invocation/1f32be52-d51a-44ff-b5e5-ab83a579cc92) projected 211.9 and 228.3 summed case seconds. Both stacks keep declaration order, two slots, fresh Sessions, assertions and cleanup.

- A runs storage exclusively first, then idle Pod resume (full 60 s wait), agent messaging, model proxy and Pod mTLS. At most one shared harness pair precedes the later open case.
- B runs the other 16. Only one shared case precedes its final open case. Adjacent shared security/thread cases follow it.

This avoids the [five-Sandbox limit](pod_split_controlled_experiment.md#coverage-and-isolation) that two retained pairs plus an open case could exceed.

## Reproduction and evidence

Use the linked revision for retired targets. Tested source `5354b836af88ee17fbabc65c20666f90a0e6216c` plus its two-file spike. Under `//agentplane/system_tests/suites`, compare `:test_pod` with `:test_pod_balanced_a_spike` + `:test_pod_balanced_b_spike`:

1. Collect each arm with `bbr test` and `--test_arg=--collect-only --test_arg=-q --test_output=all --nocache_test_results`. [Lane](https://app.buildbuddy.io/invocation/e9a0c08e-411f-49a8-a205-9e6b8b8388cb) node IDs partitioned the [original](https://app.buildbuddy.io/invocation/1096f224-98a0-49c1-963f-e5de1e415c29) 21 without fixtures.
2. Add `//agentplane/system_tests/suites/mcp:test_actions` and `//agentplane/system_tests/suites:test_vm` to each arm. Run control then split with `bbr test` and `--nocache_test_results --keep_going --test_output=errors`.

[Action records](pod_balanced_split_experiment.results.json) include execution IDs, fixture UIDs, JUnit names, timings and CPU. Both invocations passed with seven fresh `doNotCache=true` actions, no skips and complete cleanup. JUnit confirmed the same disjoint Pod partition. Pod and MCP Actions were warm, VM cold. Each Pod stack had distinct namespace, PostgreSQL Pod, root certificate, Secret and collector namespace UIDs.

Different patched runner bases. MCP Actions and VM action digests matched across arms. Pod shared the same 4 CU, 50 GB, Firecracker image, persistence and recycling key. Each lane matched control on 123 CAS subtrees, every common-path file and image-manifest content. Target-specific launchers, selection, command and input roots differed.

## Selected graph

| Invocation                                                                           | Bazel elapsed | First TestRunner queued | Last Pod worker done | Last worker done (VM) |
| ------------------------------------------------------------------------------------ | ------------: | ----------------------: | -------------------: | --------------------: |
| [Control](https://app.buildbuddy.io/invocation/0c4b1ad2-fed1-4ee0-97db-040151a659e0) |     548.370 s |                38.252 s |            462.175 s |             548.170 s |
| [Split](https://app.buildbuddy.io/invocation/c0bd6ca1-f87a-41ff-ac9d-3f5838dda2e7)   |     493.956 s |                32.695 s |            363.431 s |             493.703 s |

Times from Bazel start. The slower lane took 329.154 s vs 422.720 s for control, with a 133.211 vs 248.625 s case envelope. Across Pod stacks, setup rose from 105.173 to 202.024 s, cleanup from 33.464 to 59.706 s, requested execution from 28.181 to 38.907 CU-min and observed CPU from 1224.900 to 1716.414 s. Billing unknown.

The 54.414 s elapsed difference includes independent variation. VM ran 41.599 s faster and MCP Actions 64.100 s slower. A [4-CU probe](https://app.buildbuddy.io/invocation/1235175c-a8c4-431d-acb6-13fc3283847b) overlapped control alone (01:49:02–01:56:29 UTC). This pair excludes other required suites, GitHub admission and checks.
