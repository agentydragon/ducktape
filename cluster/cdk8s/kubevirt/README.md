# KubeVirt

`operators.py` installs virt-operator and cdi-operator from their upstream release
manifests. Each generated `kustomization.yaml` names the pinned release URL and patches
it. Flux fetches the URL without checksum verification. Renovate only reads remote
resource versions from a `?ref=` or `?version=` query and misses these release URLs.

## Upgrade an operator

Update the release URL in [operators.py](operators.py) and the matching URL and SHA-256
in [artifacts.MODULE.bazel](../../../devinfra/bazel/artifacts.MODULE.bazel).
The CRD bindings and cluster integration test use the same verified file.

| Release constant        | Bazel pin                  |
| ----------------------- | -------------------------- |
| `VIRT_OPERATOR_RELEASE` | `kubevirt_operator_bundle` |
| `CDI_OPERATOR_RELEASE`  | `cdi_operator_bundle`      |

The separate `kubevirt_k3s_operator_bundle` belongs to the K3s test fixture and can stay
on its own version. Run `bb run //cluster/cdk8s:generate_manifests`, review the generated
changes, then run `bbr test //cluster/cdk8s:test_generate_manifests //cluster/validation:test_cluster_integration`.

## Placement

The KubeVirt API and controller may run on any control-plane node in region `hil`.
VM workloads have no regional or control-plane exclusion; their own scheduling constraints
and available KVM resources determine placement. The workload placement tolerates the
control-plane taint (`app.py`'s `workloads.nodePlacement`). `wyrm2` (region `proxmox`) is a Proxmox guest with
nested KVM: `kvm_amd` `nested=1` on both `atlas` (L0) and `wyrm2` (L1).
