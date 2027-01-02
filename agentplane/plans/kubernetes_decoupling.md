# Decoupling Agentplane from Kubernetes

Records live in PostgreSQL, and the
[PolicyService catalog fixture](service_and_storage_boundaries.md#where-a-test-can-already-omit-the-api-server)
completes an external MCP Action without an API server. Operator, 2027-01-02 19:53 UTC: "we have already
decoupled a bunch of stuff from kubernetes". What still needs Kubernetes is listed below. Running a Runtime
without Kubernetes is unscheduled. The leftover policy namespace fields are
[`POLICY_NAMESPACE_FIELDS`](task_dag.md#policy_namespace_fields--drop-the-policy-namespace-from-policyservice-messages).
[Product requirements](service_and_storage_boundaries.md#what-agentplane-must-support)

## Kubernetes coupling that remains

For each dependency, supply an alternative or keep the feature outside the workflow.

- [Sessions](../controlplane/README.md) shares PostgreSQL with Environments.
  [Environment ownership](../controlplane/environments/README.md#reconciliation-and-handoff)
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
  EnvironmentService and CLI. Register a Runtime address outside Environment
  reconciliation. Keep the proxy dialing Runtime. Do not restore reverse dialing.
- **Identity and fencing.** Attest the host without a Pod, e.g. exchange a
  join token for a certificate. Consider the [Workload API](../net/peertls/workload_source.go)
  for delivery.
  Fence each incarnation by Runtime boot ID.
- **Lifecycle and storage.** Keep `state_dir` on the host. Delegate wake-on-send
  and idle suspend to the host or mark them unsupported.
- **Egress.** Decide whether and how to enforce proxy routing and credential
  substitution without Cilium or a sidecar. Host opt-in alone permits bypass.

A [central Session without an Environment](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation)
is a separate workflow from running an Environment Runtime outside Kubernetes.
