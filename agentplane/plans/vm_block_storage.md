# Remaining VM storage work

The [legacy hold](#retained-legacy-vm) applies separately from
[fresh VM trials](../controlplane/environments/docs/vm_environments.md#fresh-vm-trial-readiness). Neither
[Piraeus qualification](../../cluster/docs/plans/piraeus_production.md) nor a
state layout change gates those trials.

## Pod placement

For the `hdd-local` and `ssd-local` [storage pools](../controlplane/environments/internal/service/SPEC.md#storage-pools)
compare strict-local placement with replicated auto-diskful storage within the OVH zone.
Check placement for both [state and workspace claims](../../cluster/cdk8s/agentplane/environment_pod.py).
Measure placement flexibility under memory pressure against replica capacity and I/O.
Check [journal sync and locking](../env/runtime/docs/retained_state.md#sqlite-storage).
A setup edit cannot move [retained volumes](../controlplane/environments/docs/environment_storage.md#retained-volume-identity).
Propose any migration and activation separately for
[operator review](task_dag.md#environment_autodiskful--consider-auto-diskful-storage-for-environments).

## Retained legacy VM

Operator decision, 2026-10-25 PDT: preserve the existing legacy VM Environment selected for
retention and its state/workspace claims and PVs. Keep `spec.running: false` and
`spec.wakeOnSend: false`; never resume it against the current setup. Exclude it from both
Environment deletion and later retained-PV cleanup. Its identity is in the private cutover inventory.
A fresh replacement uses a different name and new claims. Retention does not convert its storage
or relax the controller's layout-compatibility checks. Do not edit its creation records or clear
its recorded volume identities.

## Deferred endpoint

Eventually both Pod and VM Environments should use Piraeus-backed block storage for state and
workspace, removing the VM state virtiofs attachment. Define the Pod mount/format ownership
and supported PVC modes before selecting an implementation. Virtio remains the VM's block
device transport. Preserve
journal and native-harness persistence, ordinary suspend/resume, UID/permission behavior,
resource accounting and explicit compatibility checks for kind changes. This broader
change is deferred and does not gate fresh VM trials.
