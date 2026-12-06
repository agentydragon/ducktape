# Decoupling Agentplane from Kubernetes

Agentplane must support a useful configuration with no Kubernetes cluster. The choice of the first
workflow, its dependencies and the scope of that configuration is open. The
[boundary review](service_and_storage_boundaries.md#what-agentplane-must-support) records the
requirements and the external MCP Action test that already runs without an API server.

The agentplane record kinds are no longer Kubernetes CRDs. PolicyService owns Identities, policy
sets, bindings, Kubernetes account and grant intent, egress credential definitions and workload
registrations in PostgreSQL; all seven staging authentication receivers resolve workload
credentials through PolicyService. GitOps declares those kinds through the Crossplane provider
(`agentplane.m.allegedly.works`; provider types in
[`cluster/providers/agentplane/apis/v1alpha1`](../../cluster/providers/agentplane/apis/v1alpha1)),
which writes them through the PolicyService API, in the "CR → reconciler → service API → database"
pattern the operator chose on 2026-11-17. `EnvironmentTemplate` has provider types
(`environment_template_types.go`); GitOps declared staging templates through it in #22273, and
staging reports the four declarations Ready and Synced. Native `WorkloadCredential` objects are gone;
`StandingWorkloadRegistration` declarations remain git-of-record for egress and re-verify their
assumptions against
[the credential-definition cutover](../egress/docs/credential_definition_cutover.md).

## Kubernetes coupling that remains

Checked on `devel` `66655f31ed`, the [staging manifest](../../cluster/k8s/agentplane-staging/agentplane-staging.k8s.yaml) and the live staging API.

| Coupling                      | Where                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| ----------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Sandbox` provisioning        | The durable record is a row in the `environments` database (Environments' `internal/recordstore`); the `sandboxes/api` Go types remain its shape and the Runtime proxy's contract constants. The Sandbox Controller still creates each Sandbox's Pod or KubeVirt `VirtualMachine`/`VirtualMachineInstance` and virt-launcher Pod, state and workspace PVCs, launch ConfigMap and ServiceAccount (`agentplane/environments/internal/controller/`, `vm.go`, etc.). Staging Kyverno policies fence launcher workloads by the `agentplane.allegedly.works/sandbox{,-uid}` labels. The record's move: `SANDBOX_RECORD_DB` in the [task DAG](task_dag.md). |
| Runtime addressing            | `runtimeproxy` dials the accepted Pod at `PodIP:port` and fences calls with `x-agentplane-sandbox*` metadata ([`peer.go`](../environments/runtimeproxy/peer.go), [`constants.go`](../sandboxes/api/constants.go)); the contract lives in [runner control](../docs/runner_control.md).                                                                                                                                                                                                                                                                                                                                                                |
| Credentials                   | The issuer realizes each workload registration as a cert-manager `Certificate` from the `agentplane-workload` ClusterIssuer, delivering a Secret ([`issuer/certificate.go`](../identity/credentials/issuer/certificate.go)).                                                                                                                                                                                                                                                                                                                                                                                                                         |
| Kubernetes-backed products    | `KubernetesRoleSet`, `ServiceAccountGrant` and `ManagedServiceAccount` intents live in PostgreSQL (declared via the provider), and the Policy Controller realizes native ServiceAccounts, Roles and (Cluster)RoleBindings for agents that run `kubectl`. Product behavior; stays on Kubernetes under every option.                                                                                                                                                                                                                                                                                                                                   |
| Staging network and placement | Cilium/NetworkPolicy, Services and Cilium egress sidecars front the staging deployment; the Dispatcher's own ownership lease is already PostgreSQL-backed (`database/sql` in `internal/store/session_lease.go`), so cluster leases are gone.                                                                                                                                                                                                                                                                                                                                                                                                         |

The Kubernetes-backed products above stay regardless of direction; the rest of the coupling is
what an API-server-free configuration must replace or scope out.

## Test dependencies

- **k3s system suites** ([system tests](../system_tests/README.md)) each start a stack. A Pod stack
  became ready 50–150 s after k3s started and a VM stack about 200 s, mostly image import
  ([stack timings](../system_tests/k3s/debug/stack_timings.md)).
- **Central-sampler suites** (`test_sampler_roll`, `test_gateway_crash`, `test_history_outage`, the
  central half of `test_services`) sample in the central sampler, not in a Sandbox. They use a Pod
  only for the executor, because `central_sampler_v1` binds every central Session to a
  Sandbox-backed executor, and for the services' own Deployments. The central creation contract in
  review ([#15436](https://github.com/agentydragon/ducktape/pull/15436), open)
  proposes zero-environment central Sessions, which need no executor at all.
- **Commands already run in an environment that is not a Pod in tests.**
  [`sampler/test_gateway_integration.py`](../sampler/test_gateway_integration.py) and
  [`env/e2e`](../env/e2e/README.md) run the Runtime as a process or container and the Gateway as a
  process, with a bare kube-apiserver and no kubelet; [`sandboxes/testing/kubernetes.py`](../sandboxes/testing/kubernetes.py)
  writes the Pod record with a loopback IP. Kubernetes there is bookkeeping only.
- **Go test files** start a real API server (`testing/envtest`, `testing/kubeapiserver`)
  across the Action Service, egress, environments (the Sandbox Controller), History, Notifications,
  the Dispatcher, LLM ingress, PolicyService, the Policy Controller and identity. They are not
  classified by reason; many use it for live workload/Identity resolution and policy reads.

## Options

The options compose; none excludes another.

### O1. API-server-only test tier

Run the services as processes against a bare kube-apiserver, with a Runtime process in place of the
Pod, as the two tests above do. No production change. It could carry the central-sampler suites and
Runtime-only Session flows. It cannot cover Pod or VM lifecycle, Cilium, egress sidecars or
Deployment rolls driven by the kubelet: a sampler or Gateway roll becomes process replacement, which
tests the services' drain and recovery but not readiness or endpoint switching.

### O2. Seam first

Implemented. The Identity, policy and registration seam is PolicyService over PostgreSQL, including
workload registrations (fresh start, no import; 2026-12-05). The remaining direct Kubernetes
record is `Sandbox` (its move: `SANDBOX_RECORD_DB`) plus credential issuance and Secret delivery
above. A pilot for the Sandbox move should measure revocation, stale-view and unavailable-service
behavior; it need not reopen the Identity store decision.

Opaque Environment IDs on Dispatcher, EnvironmentService and CLI calls are a separate proposal
for O3. Role SVID authentication and independent per-replica Runtime calls already exist
([authentication](../docs/workload_authentication.md#service-authorization-and-attribution),
[replica ownership](../session_dispatcher/README.md#replica-ownership-decision)).

### O3. Environments without Kubernetes

An environment kind whose Runtime is a plain process or container outside the cluster: a test
process, a developer machine, a VM elsewhere. What it needs:

- **Registration.** An environment record the Sandbox Controller does not create, so it needs O2's
  opaque IDs.
- **Address.** `runtimeproxy` derives the dial target from the Pod record's IP and the runner port
  (see "Runtime addressing" above). Without a Pod, the environment record carries the Runtime's
  address and the proxy keeps dialing it. A Runtime-dials-Gateway mode used to be the default and
  was removed deliberately (operator, 2026-11-14); it does not come back for this.
- **Identity.** An SVID without a mounted Secret. The Runtime already accepts a SPIFFE Workload API
  socket (Firecracker uses one); something must attest the host instead of a Pod, such as a join
  token exchanged for a certificate.
- **Fencing.** The incarnation becomes the Runtime's boot ID instead of a Pod UID.
- **Lifecycle.** No Sandbox Controller suspend or resume: wake-on-send and idle suspend are
  unsupported or delegated to the host.
- **Egress.** No sidecar or Cilium. Egress policy and credential substitution do not apply unless
  the host routes through the egress proxy, and nothing enforces that. This is a security decision,
  not an implementation detail.
- **State.** The Runtime's `state_dir` lives on the host instead of PVCs.

Tests it would lighten: the central-sampler suites, Runtime and harness Session flows, parent
delegation through the CLI. Pod, VM and egress suites stay on k3s.

### O4. Move the store

[D4](architecture_overview.md#four-directions) is implemented except for the rows above: the record
store is PolicyService PostgreSQL with Crossplane declarations, and the `Sandbox` record has moved
to the Environments database (2026-12-05); credential issuance, Secret delivery and Sandbox runtime
effects still use Kubernetes. The catalog can run
without an API server when a workflow does not need those native effects.

## Recommendation (proposal, not a decision)

Choose one end-to-end workflow to run with no API server. Trace its runtime dependencies, including
startup and workload authentication. An external MCP client already completes an Action against the cluster-free
[PolicyService catalog](service_and_storage_boundaries.md#where-a-test-can-already-omit-the-api-server). An API-server-only fixture (O1) remains useful for Kubernetes semantics.
