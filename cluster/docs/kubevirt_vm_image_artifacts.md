# KubeVirt VM Image Artifacts

Current KubeVirt VM images are published as OCI `containerDisk` images in the
GitLab registry. KubeVirt pulls the image and uses its qcow2 disk as the VM's ephemeral
root. The [shared Nix recipe](../../nix/lib/kubevirt-container-disk.nix)
packages the disk for the CPAP gateway, Agentplane and the BuildBuddy KVM worker.

- Guest selection and publication labels live with the [CPAP gateway](../../cpap/gateway/container-disk.nix),
  [Agentplane VM](../../agentplane/env/images/container-disk.nix) and
  [BuildBuddy worker](../../devinfra/buildbuddy/kvm/x/nixos_worker/container-disk.nix).
- Publishing workflow: <../../.github/workflows/nix-images.yml>, from the roster in
  <../../devinfra/ci/nix_images.json>.
- The [CPAP VM](../cdk8s/cpap_sync.py), [Agentplane VM template](../cdk8s/agentplane/environment_vm.py)
  and [BuildBuddy worker pool](https://github.com/agentydragon/ducktape/blob/rendered/cluster/k8s/buildbuddy-kvm-worker/buildbuddy-kvm-worker.k8s.yaml) select the images.
  The [worker pool](../k8s/buildbuddy-kvm-worker/README.md) pins a qualified digest manually.

The Agentplane VM attaches two: the guest root and a small read-only erofs disk with the
Environment Runtime, Runtime, Execution service and `agentplane` command
(`//agentplane/env/images:disk_image`, built by Bazel and published
by the `push-images` workflow from <../../devinfra/ci/image_targets.json>), so a runner release does
not republish the guest.

Use `containerDisk` for disposable roots. Put state that must survive VM restarts
on a PVC or another durable store. Updating an OCI tag does not replace the disk
of an already running VMI by itself; use the VM's rollout/restart path and verify
the new image after it starts.

The legacy `vm-images` SeaweedFS bucket, its S3 identities, and the suspended
qcow2 publisher CronJob have been retired. The parked `gecko` and `agent-box`
manifests still describe CDI imports from that bucket; they are archival and
cannot be unparked as written. Port them to OCI `containerDisk` images first.
