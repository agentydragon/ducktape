# KubeVirt execution environments

[VM contract](../controlplane/environments/docs/vm_sandboxes.md) · [Scheduling](task_dag.md#4-vm-environment-phases)

Warm pools, snapshots, live migration and arbitrary user VM specs remain out of scope.
The operator [waived the complex live drills](../controlplane/environments/docs/vm_sandboxes.md#fresh-vm-trial-readiness)
for the fresh VM trial. Keep the remaining qualification work separate from that trial.

## Open gates

- **SQLite and the owner lock on virtiofs.** The runner journal commits with `journal_mode=DELETE`
  and `synchronous=EXTRA` and fences with a nonblocking lifetime lock on the state directory
  ([Harness Host retained-state contract](../env/runtime/docs/retained_state.md#sqlite-storage)). Both assume storage that honours sync and
  locks. Prove them on the `/state` virtiofs mount through KubeVirt's `virtiofsd` cache mode:
  crash-recover a journal commit by killing the guest mid-write, and show a second runner on the same
  state exits on the lock.
- **Node loss.** The [staging template](../../cluster/cdk8s/agentplane/staging.py) selects
  node-local SSD for state, Runtime and workspace. Check retained claims individually. Decide whether to support
  failover. Fence an unreachable node before a second VMI opens the volumes. Require proof
  that the old instance has stopped. No automatic failover pending that decision.
- **Migration and eviction.** Nothing in the template stops KubeVirt from live-migrating a VM or
  evicting it with a migration. Reject both for these VMs and prevent unauthorized migration
  creation.
- **Admission outage.** The launcher policy's failure scope is designed to block only VM launches.
  In the k3s VM stack, which runs Kyverno's admission controller and the launcher relay policy
  ([fixture](../system_tests/deployment/README.md)), scale the admission controller to zero and show that a VM launch
  fails while unrelated Pods still schedule and running VMs keep running.
- **Relay restart.** The relay is now a native launcher sidecar, selected to outlive compute during
  guest shutdown ([#14087](https://github.com/agentydragon/ducktape/pull/14087)). Check restart
  recovery against KubeVirt's launcher monitoring. Never patch a live launcher.
- **Resource budgets.** Check quotas and capacity for guest RAM plus QEMU overhead, disk helpers and
  the relay, and that a guest is not scheduled on a node without KVM.

Future memory-preserving suspend is a different operation from today's cold-stop lifecycle.
[`ENVIRONMENT_SUSPEND_MODES_DESIGN`](task_dag.md#environment_suspend_modes_design--distinguish-environment-suspend-operations)
tracks API, state-survival, sealing, authorization and recovery decisions before `VM_RAM_SUSPEND`.

## Independent tools and harness updates

[Decide the layout](task_dag.md#runner_image_layering_design--what-carries-the-runner-the-harnesses-and-the-tools)
before resuming the KubeVirt split. The [runner disk](../env/images/README.md#release-and-image-inputs)
already moves independently. Let users supply tools without bundling the runner or harnesses.
Keep new runtimes additive. Decide whether Pod trials need the same RAM headroom as a reserved
guest under a large Bazel build. Check host pressure including helpers and guest overhead.

- **KubeVirt first.** Compare separate read-only `containerDisk` images with a lean first stage
  that runs control outside a child root and starts Claude or Codex inside it. Decide whether
  to ship harnesses separately from the runner. Cost image trust, mount isolation and halted
  replacement. Consider an additive [OCI guest target](../system_tests/vm/guest).
- **Pod equivalent.** Compare image volumes with copying into `emptyDir` at each start.
  [#10744](https://github.com/agentydragon/ducktape/pull/10744) hit `failed to mkdir ""` on
  containerd 2.0.5 with k3s 1.33.4. Check the target nodes before relying on harness mounts.
- **Firecracker.** Compare [guest mounts](../env/images/README.md#vm-guest-mount-contracts)
  with the [Claude Web disks](../../devinfra/claude/web_env/docs/container_spec.md).
  Keep cross-Pod recovery, native execution parking with durable terminal release,
  [checkpoint and network acceptance](../controlplane/environments/docs/firecracker_sandboxes.md#validation-boundaries)
  and [KVM on wyrm2](https://github.com/agentydragon/ducktape/issues/14034) separate.

Keep tools read-only, workspace and homes writable, and `/tmp` on tmpfs in the proposed child
root. Recheck tool calls and resume with child procfs, `/dev/null` and a working directory
visible in the child ([Codex spike](https://github.com/agentydragon/ducktape/pull/10789)).
Resolve Claude 2.1.252's `--version` SIGABRT in the uid-107 child mount namespace before
relying on the [SquashFS spike](https://github.com/agentydragon/ducktape/pull/10741).
Preserve [Sandbox isolation, 107:107 state ownership and guest budgets](../controlplane/environments/docs/vm_sandboxes.md#guest-resource-controls).
Keep OS reserves and service caps in stage one. Preserve separate native and executor budgets.
