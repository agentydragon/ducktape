# K3s stack timings · October–November 2026

Sharing cut total suite time in both October comparisons. The slowest
suite and Bazel invocation took longer in each. Worker and cache state
varied, so these runs cannot isolate the effect on CI. Historical targets below. [Current suites](../../README.md)
· [earlier imports](https://github.com/agentydragon/ducktape/blob/7fd9f16f7d/agentplane/x/k3s_env/README.md) · [retained baselines](retained_baseline/README.md).

## Suite shape and concurrency

Bazel `TestResult` includes fixture setup and teardown. No test-result
cache hits for the compared suites. Single samples unless noted.

### Shared suites, 2026-10-30

16 targets [`40834883`](https://app.buildbuddy.io/invocation/303b29db-ab30-4858-88fc-f42bb22ddaa9) → seven suites
[`340372b6`](https://app.buildbuddy.io/invocation/520cadd0-f4cb-4000-a8bb-951027d2af8e), all passing. Pod became longest.
Messaging took 239 s Claude and 90 s Codex including initial setup.
MCP took 584 s including 280 s setup.

| Metric                         | Original targets | Shared suites | Change |
| ------------------------------ | ---------------: | ------------: | -----: |
| Sum of test execution, seconds |         3503.193 |      2977.788 | −15.0% |
| Longest test, seconds          |          520.977 |       670.706 | +28.7% |
| Bazel elapsed, seconds         |          621.070 |       678.909 |  +9.3% |

### Four shared stacks and ordinary VM supervision, 2026-10-30

Pod sampler joined MCP. VM sampler joined two credential guests.
Supervisor checks ran during Claude boot. Both harnesses exercised
ownership, credentials, limits and descendant cleanup through Session
setup. Six VM boots, at most three concurrent.

Full CI [`c70cebc9`](https://app.buildbuddy.io/invocation/0e2a2d5f-5370-5abb-b42f-2629caa2bb47) → [`7ba1d438`](https://app.buildbuddy.io/invocation/0a0a3a5b-11c3-58e9-b983-01dbf08d10dc).
MCP 10.8 min, Dispatcher 3.0 min. Pod remained longest. Other targets
could hit cache. Rebase onto `e2d26f48` also changed model routing.

| Metric                          | Seven stacks | Four stacks | Change |
| ------------------------------- | -----------: | ----------: | -----: |
| Sum of suite execution, seconds |     2968.011 |    2093.900 | −29.5% |
| VM suite, seconds               |      618.727 |     510.875 | −17.4% |
| Longest suite (Pod), seconds    |      726.915 |     751.619 |  +3.4% |
| Bazel test invocation, seconds  |      780.287 |     798.831 |  +2.4% |

Focused [before](https://app.buildbuddy.io/invocation/83882cff-d0ff-4f78-ab39-b316bc5b194e) → [after](https://app.buildbuddy.io/invocation/a2a03f15-d398-4a0f-947c-68a4b730d8a3) also passed.
Sum 3084.474 → 2087.000 s (−32.3%). Longest VM 803.810 → Pod 736.298 s.
Final VM 509.579 s, first case 281.848 s including startup,
Sandbox/OOM 197.677 s including Session and supervisor checks.

### Concurrent Pod and MCP harness pairs, 2026-10-30

Two runs each. Sequential [`ba7d657f`](https://app.buildbuddy.io/invocation/ff06ed1e-5845-44a5-9e65-b143d0deccc2) vs seven
[Pod pairs `8c026141`](https://app.buildbuddy.io/invocation/14bf838e-7721-4b37-8e36-edb3e37a3cef) and four
[MCP pairs `96cbd44e`](https://app.buildbuddy.io/invocation/6b324d31-8ac7-4d51-b7d2-5b05708c2612).
Both candidates passed their respective suite twice. The MCP invocation
also passed overlap and peer cancellation twice, but failed Pod on
command-ID collisions. Final candidate separated thread-stream IDs and
preserved intentional retries. [Driver constraints](../../driver/case_batch.py).

| Suite | Baseline action seconds | Candidate action seconds | Mean change |
| ----- | ----------------------: | -----------------------: | ----------: |
| Pod   |            526.6, 599.9 |             485.0, 592.7 |       −4.3% |
| MCP   |            498.8, 525.5 |             372.6, 377.0 |      −26.8% |

- MCP setup 199.9 → 69.9 s explains most of the action difference.
  Pod setup 93.3 → 118.4 s. Storage varied even without changes.
  The candidate also included kvm-clock work.
- Affected pytest totals, deducting shared setup from the first Pod case
  but keeping case setup/cleanup, fell 290.4 → 265.2 s (−8.7%) for Pod,
  220.6 → 209.1 s (−5.2%) for MCP. Launcher pair ~114 s concurrent
  vs 110 s summed sequential.

### Pod worker reuse, 2026-11-15

[`e5ebacbb29`](https://app.buildbuddy.io/invocation/13b2ce2e-95a3-4b3c-af00-9ed828921679) → [`07bded2614`](https://app.buildbuddy.io/invocation/59d77f6e-d592-4021-b006-3ec3074a4582) ·
one cached Sandbox per sequential worker. Same 22 cases passed. Both runs warm,
matching boot/process/node/fingerprint and fresh namespaces in
`persistence-suite.json`. Action −9.4% including 9.5 s less setup.

| Metric                                     |  Parent | Candidate |
| ------------------------------------------ | ------: | --------: |
| Test-action duration, seconds              | 399.576 |   361.866 |
| Stack setup span, seconds                  |  38.196 |    28.650 |
| First case start to last case end, seconds | 304.642 |   280.015 |
| Protocol Sandbox creations                 |       4 |         2 |
| All traced Sandbox creations               |      23 |        21 |
| Peak concurrent cases                      |       2 |         2 |

`system_test.sandbox.create` excludes the impostor's direct guest.
Storage finished first in both runs. Session spans and scripted requests
show Claude Messages and Codex Responses on each protocol Sandbox.
One Sandbox served proxy, reader-resume and unwatched-turn without replacement.
Nested cleanup `037992a34e` passed [worker, harness and batch](https://app.buildbuddy.io/invocation/ec4981fa-f947-4eb8-875c-888c81649f5d)
and [proxy only](https://app.buildbuddy.io/invocation/4d1cc67a-20c1-457e-a796-803f4afe2f99) (one case, 21 deselected).

## Image storage and import order

### Image layers in memory, 2026-10-21

[Profile](https://github.com/agentydragon/ducktape/blob/7fd9f16f7d/agentplane/x/k3s_env/README.md#containerd-import-tail) implicated unpack writes.
One `test_thread_stream` run per layout, same images, one import each.
First two ran alone. Last ran alongside MCP and VM, all on tmpfs.

| containerd storage                                 | Import, s | Action, s | Invocation                                                                            |
| -------------------------------------------------- | --------: | --------: | ------------------------------------------------------------------------------------- |
| Disk, every image streams all its blobs            |     107.7 |     235.0 | [10eae102](https://app.buildbuddy.io/invocation/10eae102-419a-45f1-8670-3868978cd6af) |
| Whole root on tmpfs, every image streams all blobs |      75.6 |     182.5 | [c78cffa4](https://app.buildbuddy.io/invocation/c78cffa4-7619-4420-945d-bf1c716d4d38) |
| Snapshotter root on tmpfs, shared blobs once       |      64.8 |     190.7 | [d1c5e40b](https://app.buildbuddy.io/invocation/d1c5e40b-d99b-40e4-9d9b-a6f802e69195) |

`free -m` at readiness, 9724 MiB total. Shared mostly layer tmpfs.
VM approached the half-memory tmpfs limit, leaving 2.4 GiB for guests
requesting 1.5 GiB each. Hence disk-backed VM layers.

| Target                   | Shared | Available |
| ------------------------ | -----: | --------: |
| `test_thread_stream`     |   3042 |      4991 |
| `test_mcp`               |   3520 |      4328 |
| `test_suspend_resume_vm` |   4521 |      2426 |

### Recycled runners, 2026-10-23

Successive invocations. Import spans node Ready to last image imported.
First three used earlier teardown (Pods removed with k3s paused).
Last node Ready at 33 s vs 9–17 s elsewhere. A Pod following a VM
rebuilt disk layers in memory. Worker history inferred for the last row.

| Target               | Runner                            | Import, s | Stack ready, s | Action, s | Invocation                                                                            |
| -------------------- | --------------------------------- | --------: | -------------: | --------: | ------------------------------------------------------------------------------------- |
| `test_thread_stream` | Fresh                             |     100.9 |          153.6 |     219.7 | [2cee4afd](https://app.buildbuddy.io/invocation/2cee4afd-2664-4bd2-8d96-8973b048a72b) |
| `test_thread_stream` | Recycled from a pod stack         |       9.9 |           49.5 |     114.4 | [989dde6f](https://app.buildbuddy.io/invocation/989dde6f-18a6-4a49-871a-48630a399397) |
| `test_thread_stream` | Recycled from a pod stack         |       9.5 |           50.4 |     125.1 | [34b657ed](https://app.buildbuddy.io/invocation/34b657ed-e240-4fdd-a57e-30212feee1d7) |
| `test_vm_sandbox_vm` | Not identified                    |         — |          196.9 |     380.4 | [5e4df251](https://app.buildbuddy.io/invocation/5e4df251-1f5b-46b2-8c7e-3217fd2fedac) |
| `test_thread_stream` | Recycled from a pod stack         |      11.5 |           53.0 |     136.4 | [d7529758](https://app.buildbuddy.io/invocation/d7529758-327e-4dcc-81ca-39566fe922d8) |
| `test_thread_stream` | Likely recycled from the VM stack |     196.6 |          336.4 |     461.5 | [8283cca5](https://app.buildbuddy.io/invocation/8283cca5-9dc0-402e-bed2-df32e4832b2a) |

### VM stack timings, 2026-10-21

Boot/suspend/resume action [pre-imported](https://app.buildbuddy.io/invocation/0929e52f-9074-4bf7-8565-7ee4c7720432) 350 s vs live
pulls 405 and 429 s. Temporary `stack.py` wall-clock markers.

| Seconds after k3s starts                                       |   s |
| -------------------------------------------------------------- | --: |
| k3s up                                                         |  19 |
| KubeVirt's and Kyverno's images imported, 1.15 GB of blobs     |  81 |
| Their releases applied                                         |  89 |
| The stack's own images imported, 1.52 GB                       | 167 |
| Every Deployment Available, KubeVirt and Kyverno already ready | 202 |

- [Parallel import](https://app.buildbuddy.io/invocation/a7f1a8e7-b891-4495-9252-a4327412d10b) 169/202 s vs sequential 58/78 s.
  Worker slower throughout (k3s up 47 s).
- [Separate workers](https://app.buildbuddy.io/invocation/b1635c1d-db13-4262-842f-cf07b912d07b) · `test_vm_sandbox_vm` 483 s
  (two VMs, one turn each), `test_storage_vm` 492 s,
  `test_suspend_resume_vm` 597 s, Pod `test_suspend_resume` 216 s.
- [Pull run](https://app.buildbuddy.io/invocation/989d9e78-957b-4e0c-8f54-717e5f679e59) · create through second Ready <2 min.
  VMI → resumed VM running 14 s. Prior run scheduled in 18 s, running
  3 s later, guest `/init` at 6 s, runner ~14 s after VM running.

### VM guest root import ordering, 2026-10-28

`9ab44ab64b` · candidate first (patch SHA-256
`0b06e1f5188b98ac7031b58244a1f4122d41599326248482630a577d806179c0`),
unchanged control second. `test_vm_sandbox_vm --nocache_test_results`
passed three cases each. Same worker ID, unknown guest and initial
containerd state. No digest/content/unpack evidence for skipping import.

| Seconds after stack start              | Candidate [b262742f](https://app.buildbuddy.io/invocation/b262742f-68dd-40ba-9bf4-17d6333c984f) | Control [6afbeff6](https://app.buildbuddy.io/invocation/6afbeff6-c996-4682-9e8b-291c4ec9cdcf) |
| -------------------------------------- | ----------------------------------------------------------------------------------------------: | --------------------------------------------------------------------------------------------: |
| Node Ready                             |                                                                                            11.4 |                                                                                          12.8 |
| KubeVirt and Kyverno applied           |                                                                                            26.3 |                                                                                          30.9 |
| Service and guest boot images imported |                                                                                            93.9 |                                                                                         122.9 |
| Fixture manifests applied              |                                                                                           100.1 |                                                                                         195.1 |
| Guest root import duration             |                                                                                            65.1 |                                                                                          64.9 |
| Guest root import ended                |                                                                                           165.2 |                                                                                         187.8 |
| Deployments Available                  |                                                                                           169.1 |                                                                                         220.9 |
| Stack ready                            |                                                                                           170.3 |                                                                                         221.8 |
| Whole test action duration             |                                                                                           600.4 |                                                                                         636.3 |
| Whole test action CPU seconds          |                                                                                          1217.9 |                                                                                        1261.5 |

Applying manifests first overlapped readiness with the 65 s import.
Deployments Available 3.9 s after import vs 25.8 s after apply in
control. The 51.5 s stack-ready gap includes 29 s before guest import.

## Fixture startup

### Phase timings and image bytes, 2026-10-21

Passing `test_lifecycle` runs (retired model-free bootstrap/suspend/resume
spike), pytest by UTC day. Mixed branches and occasional profilers.

| Day   | Landed that day                                            | Runs | Median s | Range s |
| ----- | ---------------------------------------------------------- | ---: | -------: | ------: |
| 10-14 | OCI-layout streaming                                       |    5 |      723 | 534–957 |
| 10-15 | shared Python interpreter layer                            |   13 |      721 | 336–874 |
| 10-16 | Go Gateway/Dispatcher fixture                              |    3 |      293 | 254–338 |
| 10-17 | harness-free runner, Go egress sidecar, Go LLM ingress     |   17 |      204 | 157–309 |
| 10-21 | Go History and Notifications, k3s 1.34, runner disk volume |    5 |      158 |  98–318 |

[`c0d2b833`](https://app.buildbuddy.io/invocation/703e55fa-95f8-41bc-9cc1-c8b6d9aeb2f1) · `--runs_per_test=3 --nocache_test_results`,
four cases passed each. Historical temporary wall-clock markers in
`stack.py`, RBE action boundaries.

| Seconds on each worker                              | Fast | Middle | Slow |
| --------------------------------------------------- | ---: | -----: | ---: |
| Before pytest starts                                |   27 |     78 |   41 |
| k3s up, CoreDNS moved to the node                   |   13 |     15 |   25 |
| Image import: streaming the blobs to containerd     |   21 |     30 |   54 |
| Image import: containerd finishing after the stream |   13 |     30 |   35 |
| CRDs and manifests applied                          |    3 |      5 |    7 |
| All Deployments Available                           |   31 |     35 |   53 |
| The four lifecycle cases                            |   40 |     40 |   42 |
| Teardown and upload                                 |    7 |      6 |   12 |
| Action execution                                    |  156 |    241 |  269 |

PostgreSQL started in ~2 s. Each migration init container missed its
first connection and waited 10 s for restart. Backoff reached 40 s in
[ffa9564c](https://app.buildbuddy.io/invocation/ffa9564c-3c9d-4937-b091-9fc8b191104d) (318 s pytest, 421 s action, 586 CPU-s).
Same fixture in [a973af66](https://app.buildbuddy.io/invocation/a973af66-e28b-48b9-8ae2-c1111feeb441) took 98 s, 131 s and 166 CPU-s.

84 distinct import blobs, 938,776,320 bytes. Layer sizes from build
outputs and pinned PostgreSQL descriptors. Python had 382.1 MiB exclusive
plus Debian shared with tools. Eight Go images shared <1 MiB. Remeasure
before using these shares. Actions and its migrator have moved to Go.

| Images                                                                                                          |   MiB |
| --------------------------------------------------------------------------------------------------------------- | ----: |
| Python: app, app migrate, Action Service, Action migrate                                                        | 410.7 |
| Go: Gateway, egress, Notifications, Sandbox Controller, History, Policy Controller, LLM ingress, egress sidecar | 313.0 |
| Goose migrators (4)                                                                                             |  24.9 |
| Runner disk image and the tools image's own layers                                                              |  68.0 |
| PostgreSQL                                                                                                      |  78.8 |

### Fixture chart rendered at build time, 2026-10-21

Three fresh runs [before](https://app.buildbuddy.io/invocation/0f6663f7-3cca-458b-b7f2-0cbfdb095df7) and [after](https://app.buildbuddy.io/invocation/94bb75ae-3b07-4f5e-8955-ba3788f2ebaf).
Moving cdk8s/jsii/Node out of test imports mattered more than the ~1 s
render. The fixture filled in CAs and model address at load time.

| Seconds per run                               | Before           | After            |
| --------------------------------------------- | ---------------- | ---------------- |
| Test module imports                           | 27.0, 42.8, 28.2 | 12.1, 12.6, 10.1 |
| Action start to `pytest_bazel.main()`         | 36.2, 52.6, 37.7 | 22.8, 23.5, 15.8 |
| Manifest ready in the fixture (render / load) | 1.5, 1.3, 0.9    | 0.1, 0.1, 0.1    |

Remaining pre-pytest costs included 5–10 s VM/workspace setup and
[bytecode compilation](../../deployment/README.md#rbe-executor-constraints).
[`--test_arg=-s`](https://app.buildbuddy.io/invocation/93bfc317-4354-46fd-b19b-fac04650fb20) worked once app Settings stopped parsing
pytest argv. The in-process `test_render` still rejected it in that trial.

### Migrators retrying their first connection, 2026-10-21

[Goose](../../../postgres/migrate/migrate.go) and [Alembic](../../../../util/db_migrations.py)
retried in process. Three fresh lifecycle runs per variant, temporary
`stack.py` markers. Readiness probes still had 3 s initial delay and
10 s period.

| Three fresh runs                              | Before ([0f6663f7](https://app.buildbuddy.io/invocation/0f6663f7-3cca-458b-b7f2-0cbfdb095df7)) | After ([6c7624c6](https://app.buildbuddy.io/invocation/6c7624c6-272c-4006-b012-250c6ab0cbbd)) |
| --------------------------------------------- | ---------------------------------------------------------------------------------------------: | --------------------------------------------------------------------------------------------: |
| Migration init container restarts, per run    |                                                                                      10, 10, 9 |                                                                                       0, 0, 0 |
| Manifests applied to Deployments Available, s |                                                                               61.8, 51.6, 36.2 |                                                                              39.7, 36.1, 30.8 |
| Last migrator done after PostgreSQL Ready, s  |                                                                                     14, 17, 15 |                                                                                       2, 3, 3 |
