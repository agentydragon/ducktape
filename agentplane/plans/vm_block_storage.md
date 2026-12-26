# Remaining VM storage work

The [legacy hold](#retained-legacy-vm) applies separately from
[fresh VM trials](../controlplane/environments/docs/vm_sandboxes.md#fresh-vm-trial-readiness). Neither
[Piraeus qualification](../../cluster/docs/plans/piraeus_production.md) nor a
state layout change gates those trials.

## Pod placement

For [the local HDD and SSD templates](../../cluster/cdk8s/agentplane/test_sandbox_templates.py)
compare strict-local placement with replicated auto-diskful storage within the OVH zone.
Check placement for all [three claims](../../cluster/cdk8s/agentplane/environment_sandbox.py).
A local Runtime claim can still pin the Pod if only state and workspace replicate.
Measure placement flexibility under memory pressure against replica capacity and I/O.
Check [journal sync and locking](../env/runtime/docs/retained_state.md#sqlite-storage).
A template edit cannot move [retained volumes](../controlplane/environments/docs/sandbox_storage.md#retained-volume-identity).
Propose any migration and activation separately for
[operator review](task_dag.md#sandbox_autodiskful--consider-auto-diskful-storage-for-sandboxes).

## Retained legacy VM

Operator decision, 2026-10-25 PDT: preserve the existing legacy VM Sandbox selected for
retention and its state/workspace claims and PVs. Keep `spec.running: false` and
`spec.wakeOnSend: false`; never resume it against the changed template. Exclude it from both
Sandbox deletion and later retained-PV cleanup. Its identity is in the private cutover inventory.
A fresh replacement uses a different name and new claims. Retention does not convert its storage
or relax the controller's layout-compatibility checks. Do not edit its creation records or clear
its recorded volume identities.

## Deferred endpoint

Eventually both Pod and VM Sandboxes should use Piraeus-backed block storage for state and
workspace, removing the VM state virtiofs attachment. Define the Pod mount/format ownership
and supported PVC modes before selecting an implementation. Virtio remains the VM's block
device transport. Keep the separate Runtime virtiofs mount. Preserve
journal and native-harness persistence, ordinary suspend/resume, UID/permission behavior,
resource accounting and explicit compatibility checks for kind changes. This broader
change is deferred and does not gate fresh VM trials.
