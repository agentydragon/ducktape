# VM fixture comparison

## Status

This is a manual comparison of VM system-test fixture lifetimes and image-store reuse. The required
PR lane can restart a certified API on the same private Docker runner. Each action still
creates fresh application workloads, credentials and guest storage. Shared infrastructure
would change the authority, cleanup and reproducibility boundaries.

The [fixture comparison](../deployment/vm_fixture_architecture.md) summarizes the current route and
links to measured evidence. Keep the dated reports as the source for exact measurements and
BuildBuddy receipts.

## Keep the comparison arms distinct

Use the same revision, test cases, worker shape and image inputs when comparing these states:

1. **Cold store, fresh K3s.** The worker's private image store starts empty. This measures the
   uncached required path.
2. **Warm worker store, fresh K3s.** Retain a compatible runner image store, but restart K3s and
   recreate the API and controllers. This isolates import reuse from control-plane reuse.
3. **Retained K3s fixture.** Keep compatible infrastructure running while recreating workloads,
   credentials and guest resources. Measure setup and process time separately; record cold rebuilds
   and incompatible or dirty runner behavior.
4. **Unpacked image seed.** Compare an ordinary cold import with seed miss and resident seed hit.
   Keep the OCI layouts available so the importer can validate or restore missing images. The
   December probe's single-worker hit and miss are not a CI comparison.
5. **Shared persistent cluster.** The existing prototype is parked under
   [`x/shared_cluster/`](../x/shared_cluster/README.md). Treat revival as a separate topology and
   security review, not as another image-cache arm.

Report worker start to first test case as the primary feedback measure. Also report seed build and
publish time, worker input fetch, archive extraction, image imports, fixture setup, test process,
output upload, queue wait and worker identity. Keep queue time separate from executor time. Measure
seed miss and hit on at least two workers before making a fleet claim. A same-worker repeat proves
only short-term residency there. Include the observed cache hit rate when available; account for
miss and build costs before adopting a seed.

The [November 21 matched disk trial](../../../devinfra/buildbuddy/debug/kvm_pool_rollout/2026_11_21_kvm_worker_placement.md#matched-ssd-and-hdd-work-disks-on-wyrm2),
[retained-fixture trial](../../../devinfra/buildbuddy/debug/kvm_pool_rollout/2026_11_21_kvm_worker_placement.md#required-vm-suite-with-the-retained-fixture-on-ssd),
and [December 25 unpacked-image seed probe](../k3s/debug/cold_image_import/unpacked_vm_seed_2026_12_25.md)
are not interchangeable controls. Preserve their conclusions separately.

## Prior direction and alternatives

The owner's November 19 direction was to keep the persistent-cluster prototype under `x/` while the
end-to-end architecture remained open, explore moving suitable behavior checks off Kubernetes, and
consider shared persistent infrastructure for checks that still need Kubernetes. Preserve that as
the prototype's origin, not as approval to deploy it.

The earlier survey considered a direct main-cluster KubeVirt fixture, a dedicated K3s worker VM, an
agentless K3s or k0smotron control plane, and vCluster object sync. The direct shared route moves
authority, storage, policy and workload isolation into shared infrastructure. Virtual API designs
add translation and owner/status/cleanup contracts around host KubeVirt; generic CRD mirroring alone
does not establish the guest's host ownership chain or interactive console path. The historical
survey linked K3s as experimental and the vCluster KubeVirt integration as Enterprise-only at the
time; refresh those product constraints before reconsidering them. See the upstream
[K3s agentless mode](https://docs.k3s.io/advanced#running-agentless-servers-experimental),
[k0smotron](https://github.com/k0sproject/k0smotron), and vCluster's
[architecture](https://www.vcluster.com/docs/vcluster/overview/architecture),
[KubeVirt integration](https://www.vcluster.com/docs/vcluster/integrations/kubevirt),
[license tiers](https://www.vcluster.com/docs/vcluster/overview/oss-vs-free),
[custom-resource sync](https://www.vcluster.com/docs/vcluster/manage/custom-resources) and
[KubeVirt console authorization](https://kubevirt.io/user-guide/user_workloads/accessing_virtual_machines/)
references from that survey. Retain the [parked prototype specification](../x/shared_cluster/SPEC.md)
and its source tests as reference.

## Next seed comparison

Compare a fast-compression seed for `virt-launcher` alone against ordinary cold imports on at
least two workers. Use the same image, snapshot and CRI validation as the December probe; retain the
OCI input layouts and measure both archive misses and hits. Charge the archive build and publish
cost. Use worker start to first test case as the primary result. Do not adopt the seed if measured
hit rates cannot repay misses and build cost on that measure. Record worker identity, cache state,
per-image import spans, cases, cleanup and receipts in a dated report under
`k3s/debug/cold_image_import/`.

The [probe report](../k3s/debug/cold_image_import/unpacked_vm_seed_2026_12_25.md#reproduction)
contains the reproduction commands and the exact seed-arm setup.

## Gates for shared-fixture revival

Keep the current private K3s lane for tests that change or validate Kubernetes APIs, CRDs, operators,
RBAC, admission, issuer configuration or cluster policy. A shared environment may run ordinary
per-tenant workload cases only after it demonstrates all of the following in a disposable test
environment:

- A trusted allocator owns namespace allocation, quotas, policy, capacity leases and cleanup. The
  test driver receives a fixture application credential and a separate short-lived observer
  identity, never inner-cluster administrator access or production credentials. Shared issuers and
  trust bundles remain infrastructure-owned; a test run must not reference the production issuer.
  Verify the [Policy Controller's namespaced grants](../../../cluster/cdk8s/agentplane/policy_controller_rbac.py)
  against the tenant boundary. Keep cluster-wide RBAC writes with trusted infrastructure.
- Admission constrains Pods, VMs, VMIs, images, mounts, devices, service accounts and Secrets.
  Network policy blocks other runs, production and node services while permitting only the fixture's
  required model, trace, DNS and Kubernetes routes.
- Per-run provider-managed filesystem and raw-block storage has proven delete and reclaim behavior.
  A stuck namespace, volume, finalizer, operator outage or abandoned driver keeps capacity leased
  until cleanup is verified.
- Image delivery uses immutable digests from the tested revision. External operator, CRD, storage,
  network and fixture versions are pinned or recorded and included in cache validity or bypassed by
  fresh execution.
- Existing guest, History, identity, trace, launcher ownership, public certificate and
  graceful-shutdown assertions run through the shared adapter. Admission and evidence verify the
  launcher ownership chain from Pod through VMI, VM, Sandbox and WorkloadCredential. Evidence
  collection follows the exact launcher Pod UID and preserves the current tests' isolation
  boundaries.
- An interrupted driver is reaped safely, overlapping leases remain isolated, and shared operator,
  capacity and storage failures do not silently pass a test.

The [parked prototype specification](../x/shared_cluster/SPEC.md) holds its detailed authority,
admission, storage and rollout requirements. Do not activate that prototype as part of this
comparison.
