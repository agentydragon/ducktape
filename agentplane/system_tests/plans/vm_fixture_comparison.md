# VM system-test fixture comparison

The [fixture architecture](../deployment/vm_fixture_architecture.md) is authoritative for the
required `test_vm` route and measured cold, warm-image and retained-K3s trials.
The image-seed experiment and a shared persistent cluster are separate choices; a shared cluster
changes the topology and trust boundary.

## Prior direction and alternatives

The November 19 direction was to keep the persistent-cluster prototype under `x/` while the
end-to-end architecture remained open, move suitable behavior checks off Kubernetes, and consider
shared persistent infrastructure for checks that still need Kubernetes. This was not approval to
deploy it.

The survey considered main-cluster KubeVirt, a dedicated K3s worker VM, agentless K3s or k0smotron,
and vCluster object sync. A direct shared route moves authority, storage, policy and workload
isolation into shared infrastructure. Virtual APIs also need translation and host ownership,
status, cleanup and interactive-console contracts; generic CRD mirroring does not establish them.
The survey described K3s agentless mode as experimental and vCluster's KubeVirt integration as
Enterprise-only at that time; refresh product constraints before reconsidering. References:
[K3s agentless mode](https://docs.k3s.io/advanced#running-agentless-servers-experimental),
[k0smotron](https://github.com/k0sproject/k0smotron), vCluster
[architecture](https://www.vcluster.com/docs/vcluster/overview/architecture),
[KubeVirt integration](https://www.vcluster.com/docs/vcluster/integrations/kubevirt),
[license tiers](https://www.vcluster.com/docs/vcluster/overview/oss-vs-free),
[custom-resource sync](https://www.vcluster.com/docs/vcluster/manage/custom-resources) and
[KubeVirt console authorization](https://kubevirt.io/user-guide/user_workloads/accessing_virtual_machines/).
Keep the [prototype specification](../x/shared_cluster/SPEC.md) and source tests as reference.

## Next seed comparison

Compare a fast-compression `virt-launcher`-only seed with ordinary cold imports on at least two
workers. Match revision, test cases, worker shape and image inputs; use the same snapshot and CRI
validation as the December probe. Retain OCI input layouts and measure archive misses and hits.
Use worker start to first test case as the primary result. Report seed build and publish, input
fetch, extraction, per-image imports, fixture setup, test process and output upload; separate queue
wait from executor time. Record worker identity, cache state, cleanup and receipts in
`k3s/debug/cold_image_import/`. Do not adopt if measured hit rates cannot repay misses and build
cost. A same-worker repeat proves only local residency. The
[December probe](../k3s/debug/cold_image_import/unpacked_vm_seed_2026_12_25.md#reproduction) has
reproduction commands and exact seed-arm setup.

## Shared-fixture boundary

Keep private K3s for tests that change or validate Kubernetes APIs, CRDs, operators, RBAC, admission,
issuer configuration or cluster policy. Consider a shared lane only for ordinary per-tenant workload
cases, after the authority, tenant-isolation, admission, network, storage, cleanup and rollout gates
in the [parked prototype specification](../x/shared_cluster/SPEC.md) pass in a disposable environment.
Also require:

- Trusted allocation of namespaces, quotas, policy, capacity and cleanup. The driver gets a fixture
  application credential and separate short-lived observer, never inner-admin or production
  credentials. Shared issuers and trust bundles stay infrastructure-owned, no production issuer is
  referenced, and cluster-wide RBAC stays trusted. Verify the Policy Controller's namespaced grants
  against the tenant boundary.
- Admission constrains Pods, VMs, VMIs, images, mounts, devices, service accounts and Secrets.
  Network policy blocks other runs, production and node services; permit only required fixture
  model, trace, DNS and Kubernetes routes.
- Prove per-run provider-managed filesystem and raw-block deletion and reclaim. A stuck namespace,
  volume, finalizer, operator or abandoned driver keeps capacity leased until cleanup is verified.
- Immutable image digests from the tested revision. Pin or record external operator, CRD, storage,
  network and fixture versions in cache validity, or use fresh execution.
- Existing guest, History, identity, trace, launcher-ownership, public-certificate and
  graceful-shutdown assertions through the shared adapter. Admission and evidence verify the
  Pod-to-VMI-to-VM-to-Sandbox-to-WorkloadCredential ownership chain and follow the exact launcher
  Pod UID.
- Safe cleanup after driver interruption, isolated overlapping leases, and shared operator, capacity
  or storage failures that fail the test instead of passing silently.

Do not activate the prototype as part of this comparison.
