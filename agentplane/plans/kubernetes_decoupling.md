# Decoupling Agentplane from Kubernetes

**No direction chosen.** On Nov 22 the operator named the Kubernetes-backed Identity as a candidate
if the decoupling track is selected. The operator asked for this plan (UTC): Agentplane "might
be more decoupleable from kubernetes that way which could mean e.g. lighter integration tests. flux
could still configure with reconciliation via eg crossplane or such. with uncertainty of course, not
sure if that's a good idea" (01:10); "i'm pretty sure we could even make it possible to execute
commands in environments without k8s" (01:21). Decision node:
[`KUBERNETES_DECOUPLING_DESIGN`](task_dag.md#kubernetes_decoupling_design--how-far-to-decouple-from-kubernetes).

The [architecture overview](architecture_overview.md) prices where records live (D1–D4) and assumes
Sandbox workloads run on Kubernetes in every direction, as does the
[principles](../docs/principles.md) baseline ("Kubernetes is a shared baseline"). This plan adds two
motives that overview does not weigh, test weight and environments off Kubernetes, and the second one
would reopen that baseline. A third motive is giving Agentplane ownership of Identity lifetimes. It does not repeat the overview's record-machinery analysis.

## What ties Agentplane to Kubernetes today

Checked on `devel` `a2c0b74e3`.

| Coupling                           | Where                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| ---------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Caller authentication              | First-party services use role service SVIDs over mTLS; workload SVID checks read the live `WorkloadCredential` and `Identity` ([how a verifier resolves a peer](../docs/workload_authentication.md#how-a-verifier-resolves-a-peer)). cert-manager issues SVIDs from the `agentplane-workload` ClusterIssuer; the Policy Controller writes `WorkloadCredential` status.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| Agentplane records as CRDs         | CRDs in [`crds/manifests`](../crds/manifests): `Identity`, `PolicySet`, `PolicyBinding`, `WorkloadCredential`, `EgressCredential`, `SandboxTemplate`, `Sandbox`. The Action Service, egress and the MCP edge read them with their own informers ([`policy/reader`](../policy/reader)); only the app and browser use `PolicyService`'s watch RPCs. orchestration_v1 writes `Identity`, `PolicySet` and `PolicyBinding` through a kube client. CEL admission: `crds/test_*_admission.py`.                                                                                                                                                                                                                                                                                                                                                                                                                  |
| Records whose output is Kubernetes | `KubernetesRoleSet`, `ServiceAccountGrant`, `ManagedServiceAccount` and `PolicySet` `kubernetes_*` rules become RoleBindings for agents that run `kubectl`. Product behavior; stays on Kubernetes under every option.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| Environments                       | The Sandbox Controller creates the Pod or KubeVirt VM (Firecracker runs inside a Pod), state and workspace PVCs, launch ConfigMap and ServiceAccount. Its leader directly observes each accepted Runtime with `WatchState(observe_only=true)`; lifecycle facts stay in memory, fenced by Sandbox UID, accepted workload Pod UID and boot ID. Environments replicas dial the Runtime directly at its Pod IP ([runner control](../docs/runner_control.md)); proxy callers use the `environments:8082` Service. Runtime calls carry Sandbox UID, workload Pod UID and boot ID. The code creates no per-Sandbox control Service or EndpointSlice and publishes no connection Lease; retained objects require manual deletion unless Sandbox-owner garbage collection applies. `WorkloadCredential` `spec.pod` and Pod-bound tokens tie identity to the Pod. Egress is a sidecar or relay plus Cilium policy. |
| Placement and ownership            | The Dispatcher's ownership Lease ([`session_lease.go`](../session_dispatcher/internal/store/session_lease.go)); History, Notifications and the sampler already use [`postgres/lease`](../postgres/lease).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| API addresses                      | `EnvironmentTarget` is namespace, name and UID; `SubmitInput` and `InterruptTurn` address a Session and accept an optional `expected_sandbox_uid`; `Dispatch` names a Sandbox; Runtime proxy callers use the `environments:8082` Service and send the `x-agentplane-sandbox*` identity headers.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |

## What tests need today

- **k3s system suites** ([system tests](../system_tests/README.md)) each start a stack. A Pod stack
  became ready 50–150 s after k3s started and a VM stack about 200 s, mostly image import
  ([stack timings](../system_tests/k3s/debug/stack_timings.md)).
- **Central-sampler suites** (`test_sampler_roll`, `test_gateway_crash`, `test_history_outage`, the
  central half of `test_services`) sample in the central sampler, not in a Sandbox. They use a Pod
  only for the executor, because `central_sampler_v1` binds every central Session to a
  Sandbox-backed executor, and for the services' own Deployments. The
  central creation contract in review ([#15436](https://github.com/agentydragon/ducktape/pull/15436))
  proposes zero-environment central Sessions, which need no executor at all.
- **Commands already run in an environment that is not a Pod in tests.**
  [`sampler/test_gateway_integration.py`](../sampler/test_gateway_integration.py) and
  [`env/e2e`](../env/e2e/README.md) run the Runtime as a process or container and the Gateway as a
  process, with a bare kube-apiserver and no kubelet; [`sandboxes/testing/kubernetes.py`](../sandboxes/testing/kubernetes.py)
  writes the Pod record with a loopback IP. Kubernetes there is bookkeeping only.
- **About 47 Go test files** start a real API server (`testing/envtest`, `testing/kubeapiserver`)
  across the Action Service, egress, History, Notifications, the Dispatcher, LLM ingress, the
  Policy Controller, identity and the Sandbox Controller. They are not classified by reason; many
  use it for live workload/Identity resolution and policy reads.

## Options

The options compose; none excludes another.

### O1. API-server-only test tier

Run the services as processes against a bare kube-apiserver, with a Runtime process in place of the
Pod, as the two tests above do. No production change. It could carry the central-sampler suites and
Runtime-only Session flows. It cannot cover Pod or VM lifecycle, Cilium, egress sidecars or
Deployment rolls driven by the kubelet: a sampler or Gateway roll becomes process replacement, which
tests the services' drain and recovery but not readiness or endpoint switching.

### O2. Seam first

The Identity and policy service seam is implemented: PolicyService owns those records in
PostgreSQL, and the Crossplane provider writes declarations through its API. The remaining direct
Kubernetes integrations concern `WorkloadCredential` authority and Kubernetes-backed Sandbox
records. Staging's admission receivers and Sandbox writer already use PolicyService; the issuer,
Action writer, standing Git declarations, launcher admission and resource cleanup retain separate
Kubernetes dependencies. A pilot for those paths should measure revocation, stale-view and
unavailable-service behavior. It need not reopen the Identity store decision.

Opaque Environment IDs on Dispatcher, EnvironmentService and CLI calls are a separate proposal
for O3. Role SVID authentication and independent per-replica Runtime calls already exist
([authentication](../docs/workload_authentication.md#service-authorization-and-attribution),
[replica ownership](../session_dispatcher/README.md#replica-ownership-decision)).

### O3. Environments without Kubernetes

An environment kind whose Runtime is a plain process or container outside the cluster: a test
process, a developer machine, a VM elsewhere. What it needs:

- **Registration.** An environment record the Sandbox Controller does not create, so it needs O2's
  opaque IDs.
- **Address.** The Gateway dials the Runtime at an address it derives from the Pod record's IP and
  the runner port. Without a Pod, the environment record carries the Runtime's address and the
  Gateway keeps dialing it. A Runtime-dials-Gateway mode used to be the default and was removed
  deliberately (operator, 2026-11-14); it does not come back for this.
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

[D4](architecture_overview.md#four-directions) is partly implemented. PolicyService stores
Identity, policy, Kubernetes account/grant intent and egress credential definitions in PostgreSQL;
the Crossplane provider reconciles their declarations through the API. `WorkloadCredential`
registrations and `Sandbox` records remain native Kubernetes records. Moving those requires service
validation, replacement of native owner cleanup and a fenced handoff; credential issuance, Secret
delivery and Sandbox runtime effects still use Kubernetes. The catalog can run without an API server
when a workflow does not need those native effects. The [registration cutover plan](../docs/workload_registration_cutover.md)
tracks its remaining authority move.

**Operator direction, not a release (2026-11-17 13:34 UTC):** "it might be a good idea to move a
bunch of other things from "kubernetes -> agentplane reads kubernetes and acts based on it" to
"kubernetes object -> reconciler -> agentplane's api -> agentplane's database" - as part of the
kubernetes decoupling. i'm thinking objects like identity for example." He said it right after
choosing, for persistent agents, a Flux-applied CR that a new reconciler turns into Dispatcher and
Notifications API calls
([`SCHEDULED_AGENT_WAKE_DESIGN`](task_dag.md#scheduled_agent_wake_design--choose-the-durable-scheduled-wake-contract)).
That makes the git glue a reconciler per kind, applying CRs through the owning service's API, rather
than tofu-controller or an importer.

- **Already database-backed:** `Identity`, `PolicySet`, `PolicyBinding`, Kubernetes account and grant
  intent, and egress credential definitions. Crossplane declarations write them through PolicyService.
- **Kubernetes outputs:** `KubernetesRoleSet`, `ServiceAccountGrant` and `ManagedServiceAccount` intent
  is in PostgreSQL, while the Policy Controller realizes native ServiceAccounts and bindings.
- **Still Kubernetes records:** `WorkloadCredential` registration and issuance state, plus
  `Sandbox` and `SandboxTemplate`. A Sandbox WorkloadCredential may bind an accepted Pod or VMI;
  standing registrations can remain unbound. The WorkloadCredential authority cutover is pending;
  an Agentplane database record for Sandbox is agreed, with its shape under review.
- **Where it starts:** PolicyService serves Identity and policy records from PostgreSQL, and the
  Crossplane provider uses that API for declarations. Staging admission receivers use PolicyService
  for WorkloadCredential resolution, but its native registration authority remains. Remaining
  issuer, writer and cleanup paths must preserve their own authorization requirements.

## Recommendation (proposal, not a decision)

If the operator selects Identity ownership, start with the O2 reader/writer trace. Then compare
the CR-backed API with an Agentplane-owned record and a reconciler for Flux-authored Identities.
Specify one writable authority, UID continuity for existing Sessions and grants, deletion and
recreation, and who cleans up credentials and grants after failures. The service API can be useful
with either store. A database migration needs its own benefit and rollout decision.

For lighter tests, measure O1 with the existing process fixtures. For environments outside
Kubernetes, price O3 against a concrete host and workload. Neither the zero-Environment Session
design nor the staging Firecracker canary requires moving Identity storage.
