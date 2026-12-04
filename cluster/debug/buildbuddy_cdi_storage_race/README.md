# BuildBuddy KubeVirt storage handoff investigation

## Observed behavior

During BuildBuddy worker-pool scale-up on 2026-11-29, CDI importer events
included:

- `FailedMount` for temporary `prime-*` PVCs while `cdi-data-vol` was still
  unbound.
- `ClaimMisbound` on those temporary `prime-*` PVCs, reporting that two claims
  were bound to the same volume.
- Successful import and binding of the final `work-*` PVCs afterward.
- Intermittent launcher readiness failures while the new KubeVirt workers were
  starting or being removed.

At the time of review, six BuildBuddy workers were `3/3 Ready`. Their final
`work-*` PVCs were all `Bound` to distinct PVs. No importer Pod or final worker
PVC remained stuck.

The worker template intentionally uses a blank 80 GiB DataVolume with
`piraeus-ssd-local-delete`, a single-replica local SSD StorageClass with
`WaitForFirstConsumer`. The relevant manifest is
`cluster/k8s/buildbuddy-kvm-worker/buildbuddy-kvm-worker.k8s.yaml`.

## Source review

The exact CDI release deployed by the cluster is `v1.65.0`. The source was
downloaded to the investigation scratch directory from the `v1.65.0` tag. The
tag resolves to commit `d97a33c2f063258d14c6df27d297e84e3f48b779` in the shallow
checkout.

CDI's import populator deliberately creates a temporary PVC named from the
target claim. In `pkg/controller/populators/populator-base.go`,
`createPVCPrime`:

1. Copies the target PVC's storage class, access modes, size, and volume mode.
2. Adds CDI's immediate-binding annotation to the temporary PVC.
3. Copies the selected-node annotation when the target uses
   `WaitForFirstConsumer`.

When import completes, `pkg/controller/populators/import-populator.go` calls
`cc.Rebind` if the target is still unbound. `pkg/controller/common/util.go`
implements `Rebind` by directly changing the PV's `spec.claimRef` from the
temporary PVC UID to the target PVC UID.

This handoff explains the alarming `ClaimMisbound` event. The temporary PVC
still has a `spec.volumeName` and appears Bound while CDI changes the PV claim
reference to the final PVC. Kubernetes' PV controller then sees that the
temporary claim's UID does not match the PV claim reference and marks that
temporary claim Lost with the standard `ClaimMisbound` event. The final PVC is
then bound and the temporary claim is cleaned up.

The Kubernetes `v1.35.1` source confirms this behavior in
`pkg/controller/volume/persistentvolume/pv_controller.go`. In `syncClaim`, a
bound claim whose PV has a different claim-reference UID is marked `ClaimLost`
with the message `Two claims are bound to the same volume, this one is bound
incorrectly`.

The `FailedMount` event is a separate ordering effect. CDI creates the importer
before the temporary PVC has finished binding. With a local
`WaitForFirstConsumer` StorageClass, the importer can briefly wait for the CSI
provisioner and scheduler before it can mount `cdi-data-vol`. The later import
success shows that this was transient.

The LINSTOR CSI source was also downloaded for comparison. No code path was
found that would intentionally bind two claims to one PV. The evidence points
to CDI's temporary-PVC/rebind protocol interacting with the normal Kubernetes PV
controller and local-CSI binding, rather than an invalid BuildBuddy volume
specification.

## Assessment

The BuildBuddy configuration is valid and the final storage state is correct.
The `ClaimMisbound` warning is an expected side effect of CDI's temporary PVC
handoff, although its wording is misleading. The initial mount failures are
normal transient provisioning races exposed by local `WaitForFirstConsumer`
storage and worker churn.

This investigation did not find evidence of a persistent misbinding or data
loss. A future incident would be materially different if a final `work-*` PVC
received `ClaimLost`, remained Pending, or ended up sharing a PV after the prime
PVC was deleted.

The current configuration should remain unchanged. If the warnings become
operationally significant, the next useful evidence would be synchronized CDI,
CSI-provisioner, and PV-controller logs for one worker creation, followed by an
upstream CDI issue if the final claim is actually affected.
