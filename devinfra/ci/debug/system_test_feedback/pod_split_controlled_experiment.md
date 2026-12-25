# Pod TLS split, 2026-11-12

Keep the original target. The [initial traces](four_minute_system_test_graph.md#initial-pod-split-and-admission) showed 67.9 s then 16.722 s of removable TLS tail. Here TLS took 16.181 s in control and **finished 14.601 s before** `every_tab_follows_one_log_and_a_reconnect_resumes_after_its_last_event`. The extra fixture bought no stable tail reduction.

## Coverage and isolation

`e5d91616108c45a962830ccd32de291bb836b9b8` plus the [manual patch](pod_split_controlled_experiment.patch). [Original](https://app.buildbuddy.io/invocation/cb0b960b-128e-400f-97da-894af7938e18) collection preceded patching. [Split](https://app.buildbuddy.io/invocation/edd30c0f-459b-4065-87c8-e03e2f52eeb2) pytest node IDs partitioned the same 21 cases, 20 + 1. Collection used `--test_arg=--collect-only --test_arg=-q --test_output=all --nocache_test_results` without fixtures.

Physical runs used the patched tree, `bbr test` with `--nocache_test_results --test_output=errors`, in this order (seed `202611122321`):

1. [Split](https://app.buildbuddy.io/invocation/5fda9605-f7bd-4c04-9581-b3dab7a9f9fa) — `//agentplane/system_tests/suites:test_pod_main_spike` and `:test_pod_gateway_tls_spike`.
2. [Control](https://app.buildbuddy.io/invocation/92e207d1-4e49-4a17-927d-82146fb5d0cd) — `//agentplane/system_tests/suites:test_pod`.

JUnit confirmed the disjoint partition with all cases passing. Each warm fixture certified cleanup with distinct namespace, PostgreSQL Pod, root certificate, Secret and collector namespace UIDs. Storage ran once, exclusively before the two-slot main batch. Extracting the last case preserves order. Arbitrary splits can put two shared cases together, retaining four Sandboxes until teardown. A subsequent open case can need two more against a five-Sandbox cap. See the [balanced partition](pod_balanced_split_experiment.md).

## Returned actions

[Original records](pod_split_controlled_experiment.results.json) include exact operation IDs, JUnit digests, case names, fixture identities, timestamps and stage costs. Both Bazel invocations disconnected. The first split action started 36.50 s from Bazel start, inside the 40 s budget. Last TestRunner worker completion still took 469.46 s (control 1330.74 s). Neither clock measures the complete gate.

| Record         |   Process |     Setup | Case envelope |  Cleanup |        CPU | Requested CU-min |
| -------------- | --------: | --------: | ------------: | -------: | ---------: | ---------------: |
| Main           | 430.477 s | 112.542 s |     248.954 s | 34.134 s | 1189.115 s |            28.70 |
| TLS            | 171.751 s |  92.911 s |      23.608 s | 29.253 s |  421.315 s |            11.45 |
| Control, final | 469.744 s | 116.576 s |     263.375 s | 38.458 s | 1317.766 s |            31.32 |

Split total 602.227 process s, 1610.430 CPU s and 40.15 requested CU-min (4 × process minutes). Billing and total control cost remain unknown.

## Input and load controls

- Split runner base `96253f5e48ad065ab967ff0c56735314330dc18a`, cumulative patch `4371dd4621ba9ad637e46963bda96912ff5004513317df4e2ec8eac0dcd25337`. Control runner `f609e1dd-23d8-43b8-ae51-1ca187712362`, base `022c3c9d4fb59587c582a5efa3a7a4087baba346`, patch `87bb052369c6673e9ee23eefcec2dadbb436c01efbe9da67683b8551d9bd938d` plus two note/patch artifacts. Neither remote tree was independently hashed.
- Fresh `doNotCache=true` executions shared the 4-CU, 50 GB Firecracker platform, persistence and recycling key. Target-specific commands, launchers, paths and input roots differed (main `dbf5c23a…/165`, TLS `ba2ecdb8…/165`). Main passed its `-k` expression as one argument.
- Recursive CAS comparisons of main with TLS and control each found 123 common subtrees, identical common-path contents and matching image manifest bytes. `test_pod.py`, `pod_cases.py` and `pod_runners.py` matched local files.
- Split overlapped browser validation `da2d88f3-f894-4a34-ae1b-55eeef5de9de` (~23:24 UTC), probe builds `b9863a10`, `5b5b1d64` (~23:24–23:30) and bbapi validation `097090f3` (~23:28). Control followed browser completion. Load effects remain unmeasured. No cold pair.

## Unresolved attempt history

After split `RST_STREAM INTERNAL_ERROR` and control `Internal: stream closed with task still claimed`, [recover by exact ID](../../../buildbuddy/debug/2026_11_12_exact_execution_result_recovery.md) before considering replay. No resubmission or cancellation here. Main's `GetExecution` showed epoch clocks and stale `EXECUTING`. Direct `WaitExecution` and the original ExecuteResponse established completion.

Control `WaitExecution` at 23:43:04 UTC reported an `EXECUTING_COMMAND` heartbeat from 23:42:10 for the same operation and action digest. No worker clocks or live stream names. The successful record instead shows:

- Queued 23:33:08.606655703, `workerQueuedTimestamp` 23:46:40.634616416, worker start 23:46:40.677287035.
- Command 23:46:41.173521517–23:54:30.917787143, worker done 23:54:31.890726351. VM snapshot load 23:46:41, usage 23:46:51, JUnit 23:47:08 and OTel 23:47:09 agree with this record.

The 812.071 s interval may include work. The [execution schema](https://github.com/buildbuddy-io/buildbuddy/blob/879c2cdfc08b7d432394c3eea7b2fd6e41328cbf/proto/execution_stats.proto#L73-L114) permits a latest-attempt row after an internal retry. One row, `taskNumber=1` and only the final VM log cannot distinguish retry, retained progress or clock differences. A reverse-order pair would leave provider attempt/lease history unknown. No reverse pair or full-gate trial ran.
