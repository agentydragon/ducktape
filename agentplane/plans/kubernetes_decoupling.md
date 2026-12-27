# Decoupling Agentplane from Kubernetes

[Choose the first cluster-free workflow](task_dag.md#kubernetes_decoupling_design--how-far-to-decouple-from-kubernetes).
Compare external MCP Actions with standalone egress for an external workload.
Trace startup, caller authentication, grant enforcement and recovery end to end.
The [PolicyService catalog fixture](service_and_storage_boundaries.md#where-a-test-can-already-omit-the-api-server)
already exercises an external MCP Action without an API server.
[Product requirements](service_and_storage_boundaries.md#what-agentplane-must-support)

## Kubernetes coupling that remains

For each dependency, supply an alternative or keep the feature outside the workflow.

- [Sessions](../controlplane/README.md) shares PostgreSQL with Environments.
  [Sandbox ownership](../controlplane/environments/README.md#reconciliation-and-handoff)
  and [Dispatcher leases](../controlplane/session_dispatcher/internal/store/session_lease.go)
  use PostgreSQL. Reconciliation still needs Kubernetes clients for Pod and
  KubeVirt lifecycle, launcher admission, ConfigMaps, credentials and PVCs.
- [Runtime addressing](../controlplane/environments/runtimeproxy/peer.go)
  requires the current Pod IP, readiness and credential binding.
  Preserve [incarnation fencing](../docs/runner_control.md#state-observation-and-fencing).
- [Credential issuance](../identity/credentials/issuer/certificate.go) uses
  cert-manager and mounted Secrets. Staging depends on Services, Cilium and
  egress relays. Keep [Kubernetes account access](../policy/SPEC.md#kubernetes-access)
  and native RBAC with their Kubernetes owner.

## Options

### Lighter tests with a bare API server

Classify remaining API-server dependencies before moving suites.
The [gateway stack](../sampler/test_gateway_integration.py) and
[Runner driver](../env/e2e/README.md#test-infrastructure) can use a
[loopback Pod record](../controlplane/environments/testing/environmentcluster/kubernetes.py)
and real processes without a kubelet. Consider this for more central-sampler,
Runtime and delegation flows. Process replacement exercises drain and recovery.
Keep Pod/VM lifecycle, Cilium, sidecars, kubelet readiness and endpoint switching
on [K3s](../system_tests/README.md). [Stack timing evidence](../system_tests/k3s/debug/stack_timings.md)

### Environments without Kubernetes

For a standalone Runtime on a test host, developer machine or external VM, resolve these dependencies.

- **Registration and address.** Consider opaque IDs across Dispatcher,
  EnvironmentService and CLI. Register a Runtime address outside Sandbox
  reconciliation. Keep the proxy dialing Runtime. Do not restore reverse dialing.
- **Identity and fencing.** Attest the host without a Pod, e.g. exchange a
  join token for a certificate. Consider the [Workload API](../firecracker/workloadidentity/server.go)
  for delivery.
  Fence each incarnation by Runtime boot ID.
- **Lifecycle and storage.** Keep `state_dir` on the host. Delegate wake-on-send
  and idle suspend to the host or mark them unsupported.
- **Egress.** Decide whether and how to enforce proxy routing and credential
  substitution without Cilium or a sidecar. Host opt-in alone permits bypass.

A central Session with no executor is a [separate decision](task_dag.md#decisions-and-tracks).
The [central test](../system_tests/scenarios/central_sampler.py) still binds
`central_sampler_v1` to an executor Environment.
