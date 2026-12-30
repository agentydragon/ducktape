# Firecracker rejects saved vCPU state on hosted K3s tests

Open investigation, 2026-12-12. BuildBuddy sometimes fails to resume the outer Firecracker VM
before the test process starts. Cross-host CPU compatibility is the leading hypothesis.
We have no failed snapshot ID or CPU feature masks to confirm it.

## Which pool?

The affected [pod](../../../suites/BUILD.bazel) and [MCP](../../../suites/mcp/BUILD.bazel) tests
run K3s inside BuildBuddy's hosted Firecracker VMs. At Ducktape revision `c271a0423d`,
[K3S_PERSISTENCE_PROPERTIES](../../defs.bzl) enables remote snapshot sharing and requests
the newest snapshot. That permits reuse across executors. It does not establish which
snapshot a failed execution selected.

The hardware-accelerated [test_vm](../../../vm/defs.bzl) and [test_firecracker](https://github.com/agentydragon/ducktape/blob/c271a0423dc719a78e567e0e99fc974c25b60602/agentplane/system_tests/firecracker/defs.bzl)
targets requested our self-hosted `kvm-vm` pool with Docker isolation. Neither appeared in
this sample. The KVM error comes from the host restoring BuildBuddy's VM. It gives us
no evidence of a stall on Atlas or a problem with KEDA.

## One identical action failed twice and then passed

[Run 48953790843](https://github.com/agentydragon/ducktape/actions/runs/48953790843)
ran `//agentplane/system_tests/suites/mcp:test_services` at `ae60a8d85685`.
The action digest was `86913af928c5e269403a4f58de44879c91738409d387fa88c1c56e2d34c8999c/1216`.

- [First attempt](https://app.buildbuddy.io/invocation/4529e315-394d-5127-915a-36a31da52d19)
  had two restore failures on workers `bcb806aa-5e44-40d1-b95b-4bdad108c736` and
  `caf0217b-d366-494e-bf64-02c17b2d1ae5`. At 08:49:16 UTC Firecracker 1.18.0
  rejected `PUT /snapshot/load` with HTTP 400 on the second worker.
- [Retry](https://app.buildbuddy.io/invocation/9699fe46-79a3-50b3-99f3-d84a53348c5a)
  passed in 2.9 minutes on `sjc-prod-r2205m02vm5ktj`. It resumed a 30-minute-old
  snapshot. The [previous task](https://app.buildbuddy.io/invocation/f53634fd-b7d8-5885-8f62-d6d428b90fda)
  ran on the same host. The matching action digest holds the test inputs constant,
  but does not imply all three attempts used the same snapshot.

The job log identifies the rejected register state.

```text
Failed to restore vCPUs: Failed to run action on vcpu: Failed to set KVM vcpu xcrs: Invalid argument (os error 22)
```

[Firecracker 1.18.0](https://github.com/firecracker-microvm/firecracker/blob/v1.18.0/src/vmm/src/arch/x86_64/vcpu.rs#L730)
restores extended control registers from the snapshot.
[Linux KVM](https://github.com/torvalds/linux/blob/master/arch/x86/kvm/x86.c#L699-L731)
can reject unsupported XCR0 bits or invalid combinations. All 59 matching job logs
reported GenuineIntel for both host and snapshot. Vendor equality leaves feature
compatibility open. [BuildBuddy's public source](https://github.com/buildbuddy-io/buildbuddy/blob/17909a2a4055207caeebb8707870eff5766ad6dd/enterprise/server/remote_execution/containers/firecracker/firecracker.go#L5246-L5253)
includes CPU vendor and family in the VM configuration and deliberately omits model.
The deployed executor revision and actual rejected bits are unknown.

## Frequency and scope

From 2026-12-05 11:00 through 2026-12-12 11:00 UTC, CDviz recorded 452 failed
Bazel CI job attempts across PRs and devel. We searched the same-run recovery sample
and additional failures without a first failing test indexed by BuildBuddy.
These are lower bounds because some records expired and we did not inspect every job log.

- **59 job attempts across 48 commits** contained the exact XCR error, 50 on PRs and
  nine on devel. Of these, 17 later passed in the same workflow run. The failed jobs
  occupied 332 runner-minutes including unrelated work.
- **296 distinct execution IDs** across 65 invocations reported a vCPU snapshot
  restore failure. The 339 execution rows include 43 repeated IDs. The execution
  summary truncates the error before the register name, so the table counts the
  broader restore failure. A job can recover from an action retry and fail elsewhere.

The [job ledger](firecracker_xcr_jobs.csv) records both signals. To recount, use
`gh run view RUN_ID --attempt ATTEMPT --log` for the exact error and
`bbapi execution INVOCATION_ID` for `loadSnapshotBadRequest` with
`Failed to restore vCPUs`. Deduplicate by full execution ID across invocations
before grouping by label. Use `bb execution get EXECUTION_ID` promptly to capture
the untruncated response before eviction.

Labels are relative to `//agentplane/system_tests/suites` during the sample.
[Parent delegation](https://github.com/agentydragon/ducktape/pull/23446), for example,
has since moved out of K3s.

| Target                        | Distinct restore failures |
| ----------------------------- | ------------------------: |
| `mcp:test_services_central`   |                        34 |
| `mcp:test_parent_delegation`  |                        32 |
| `mcp:test_sampler_roll`       |                        25 |
| `mcp:test_actions`            |                        24 |
| `mcp:test_gateway_crash`      |                        23 |
| `mcp:test_gateway_budget`     |                        21 |
| `:test_pod_storage`           |                        17 |
| `:test_dispatcher`            |                        17 |
| `mcp:test_services`           |                        16 |
| `:test_pod`                   |                        16 |
| `:test_session_deletion`      |                        16 |
| `:test_pod_platform`          |                        14 |
| `mcp:test_services_mcp`       |                        13 |
| `mcp:test_delegation`         |                        12 |
| `:test_workload_reader_roll`  |                        12 |
| `mcp:test_inventory_profiles` |                         4 |

## Next checks

1. Ask BuildBuddy to trace the failed execution
   `/uploads/79c6f1c0-0664-47a0-8bad-19663561adcc/blobs/86913af928c5e269403a4f58de44879c91738409d387fa88c1c56e2d34c8999c/1216`.
   Compare the snapshot producer and restore host, CPU models, saved XCR0, allowed
   guest XCR0 and host kernel versions. A same-host failure with identical CPU
   features would weaken the cross-host hypothesis.
2. Trial local-only reuse on hosted K3s targets. Disable remote snapshot eligibility
   and remove the newest-read override while keeping recycling, baseline checks and
   test coverage unchanged. Verify actual snapshot origins from runner metadata.
   A local-first preference alone still allows remote fallback.
3. Compare matched revisions and targets. Report failures per restore attempt,
   warm restores versus cold boots, and median and p95 setup times. A run with no
   restores cannot establish that local restores are reliable. Keep the
   [retained baseline measurements](k3s_persistence.md) separate from this trial.
