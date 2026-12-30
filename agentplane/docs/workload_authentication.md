# Workload authentication and service routes

Environment-to-service traffic uses the Runtime SVID issued for the current Environment incarnation through
its [workload registration](#workload-registrations).
Command/build boxes and standing workloads present registered SVIDs too. Backend services
call each other with service SVIDs over mutual TLS, verifying the receiver's service URI and
workload trust chain on every hop. A service URI is separate from a workload registration
and never resolves to an agent `Identity`. Callers read certificate and trust-bundle files;
authenticating a service peer requires no Kubernetes API call.

**Why (operator, 2026-11-10):** to keep Agentplane identity from being hard-baked to the Kubernetes
API server. An identity that only a ServiceAccount and TokenReview can carry ties every caller to a
cluster-hosted Pod; one the Agentplane issuer owns can also act for a central Session with no
Environment, or later an enrolled external machine. The central-Session decoupling did not strictly
require the cutover, but building it on ServiceAccounts would add a contract the cutover has to undo.

A Kubernetes ServiceAccount TokenReview is not a second identity source for agents.

## Environment SVID route

Each Environment's Runtime certificate is its registration's, with URI SAN
`spiffe://agentplane/<namespace>/<environment-name>/<credential-id>`. It has server and client
authentication usages. The Environment Runtime and egress sidecar receive that
incarnation's certificate and the trust-manager CA bundle. The sidecar matches a configured
destination by exact origin, opens a CONNECT through the egress proxy, then presents the certificate
on the destination TLS connection. It strips caller `Authorization`, `Proxy-Authorization`, and
projected-token headers before sending the request.

The proxy verifies client TLS against the [workload CA](#the-workload-ca) and
[resolves the peer](#how-a-verifier-resolves-a-peer) through its record before evaluating egress
policy for the record's subject, the Environment's bound Identity. No caller header supplies or
overrides the subject. The proxy reads no Environment or Pod for it.

The destination service independently verifies the client certificate against the workload CA and
resolves the same record before it authorizes a request or stamps attribution metadata. Each service keeps
its own resource authorization. The SVID route does not depend on bearer substitution or a
per-service projected token audience. Finalization does not revoke a still-accepted credential:
the record is owned by the Environment, so Runtime may finish its History seal until the binding is
cleared or the Environment, and with it the record, is removed. See the [egress contract](../egress/SPEC.md) and
[LLM ingress](../llm_ingress/README.md) for their route-specific behavior.

## Environment rollout and recovery

The [2026-11-12 Sandbox Identity cutover record](sandbox_identity_cutover_2026_11_12/README.md)
contains the accepted live checks, exact serving revisions and owned-resource cleanup. Environments use
bound Identities, default Kubernetes ServiceAccounts with token automount disabled, and separately
selected grants. Direct and delegated Identity callers need both
[`create` on the execution Identity and `bind_session` on the Environment](../controlplane/session_dispatcher/dispatcher/api.go).
An approved broker uses its own platform authority.

For a later roll, observe the `ducktape-flux` Kustomizations `agentplane-staging` and
`agentplane-staging-delivery`, their ExternalArtifact revisions, Deployment generations and actual
image IDs. Image pins are owned by the shared `flux-system/all-images` automation. A source merge,
image publication and applied runtime are separate observations.

Before a rollback, stop new work and inventory active Environments, exact Identity/credential UIDs,
retained History and workspace PVCs. Restore compatible schema, configuration, controller RBAC/watch
behavior and images together; an old controller image with the restricted new Role cannot synchronize
its old caches. Use the recorded pre-cutover snapshot as evidence, never as a blind restore over new
Identity-bound work. Preserve new Sessions and workspaces and choose a forward repair or a reviewed
rollback. The one-time migration was already completed and its script removed; do not rerun it.

## Workload registrations

A workload's SVID is requested by its holder as a workload registration in PolicyService. The Policy
Controller stores each as a typed row of its PostgreSQL database
([`registration.Registration`](../identity/credentials/registration/registration.go)). The holder
writes the request through `EnsureWorkloadRegistration`; only the issuer, hosted in the Policy
Controller, writes the status and creates the Certificate. The Environment Controller requests one per
Environment, and the Action Service one per command or build box
([sandbox Actions](../action_service/sandbox/README.md)). A registration must pin the exact Identity
UID as well as its name; a missing or stale UID never resolves to the current Identity. An Environment's
record:

| Part    | Fields                                                                                                  | Written by                 |
| ------- | ------------------------------------------------------------------------------------------------------- | -------------------------- |
| Key     | namespace, name (the Environment's), UID, revision, generation                                          | the store                  |
| Holder  | Environment: the Environment's name and UID                                                             | the Environment Controller |
| Subject | Identity name and UID                                                                                   | the Environment Controller |
| Binding | Pod name and UID, or VMI UID with its virt-launcher Pod once named                                      | the Environment Controller |
| Status  | observed generation, credential ID, Secret name, accepted Pod or VMI UID, Ready with reason and message | the issuer                 |

The other holders are an Action box (named by its delegated caller Identity) and a standing workload
(named by its declaration UID). A holder never changes, and no requester adopts another holder's
registration. An Action box's record lives until the box is disposed of. The issuer reads the holder
as data and never reads the Environment. Its contract is in the
[Policy Controller SPEC](../policy/SPEC.md#workload-credentials).

- **The URI** is `spiffe://agentplane/<namespace>/<name>/<credential-id>`. PolicyService follows the
  full URI through `workload_registration_issued_uri` to the registration UID. The namespace
  still scopes access. The name in the URI never selects a live registration.
- **Credential IDs** live exactly as long as the binding they were accepted for. The first binding
  after a fresh ID accepts it, since the incarnation was started with it; when the binding later
  leaves the accepted incarnation, cleared or replaced, the issuer mints a fresh ID, and nothing else
  rotates one. A new Pod or a VMI replacement is a new binding. Revoking a record takes effect at
  once; its row stays, marked revoked, so its URI is never issued again.
- **Subjects** and caller Pods change only together with a new binding; the one exception is naming
  a VMI's virt-launcher Pod once KubeVirt has created it. The store refuses other updates, so a
  running incarnation is never re-pointed.
- **Who writes:** the Environment Controller and the Action Service ensure and revoke records with their
  service SVIDs, each only in its `workload_writer_namespaces` scope; only the issuer writes
  the status. Each writer has its own upstream gate: who may set `Environment.spec.identity`, and the
  Identity caller the Action Service authenticates for a box.

### Standing workloads

The provider resolves the declared Identity name to its live UID and sends both to PolicyService.
PolicyService requires that exact UID and checks it against the live Identity while creating or
updating the registration. A missing UID is rejected; an existing unpinned registration must be
revoked and recreated. A different Identity requires revoking the registration and issuing a new
credential, even if the name is unchanged.

A registration with no owner and no binding is standing: a workload with replicas, not a
controller-owned incarnation. Git declares each as a Crossplane `StandingWorkloadRegistration`
(`agentplane.m.allegedly.works`) in the workload's namespace, and `crossplane-provider-agentplane`
ensures it through PolicyService, which takes standing writes from the provider only in its
`workload_writer_namespaces.standing`. cdk8s renders Haku UI's (`haku-ui`, a StatefulSet), Anki's
(`haku-anki`, a Deployment) and Jupyter's (`haku-jupyter`, a Deployment) into `haku-sandbox`
(`cluster/cdk8s/haku/ui_egress.py`), all acting as the Flux-owned `haku-ui` `Identity` of the policy
namespace; Haku cannot author one, since the `haku-state` Kustomization impersonates
`haku-state-reconciler`, which holds no right on them. The issuer keeps its one credential ID and
names its Secret `svid-<name>`, which `haku-state`'s `k8s/` mounts into that workload's egress
sidecar alone. Any Pod Haku creates in `haku-sandbox` could mount it. haku-gitlab-ci's egress relay
(`haku-gitlab-ci-egress`, a Deployment in `haku-gitlab-ci`;
`cluster/cdk8s/haku_gitlab_ci/egress_gateway.py`) is one too, acting as the `haku-gitlab-ci-egress`
`Identity`; only the relay mounts `svid-haku-gitlab-ci-egress`, so the CI job Pods never hold it. The Pods keep running as their ServiceAccounts,
which the proxy's network policies select; those accounts are no policy subject.
All replicas present the same SVID. The proxy drops forwarded Pod tokens
and records no source Pod ([egress SPEC](../egress/SPEC.md#identity)).
Changing the immutable subject requires replacing the declaration. Deletion
revokes the registration. Recreation issues a fresh credential ID.

**Gotcha:** a running sidecar refuses a reloaded SVID whose URI differs from the first it loaded
(`peertls` pins it), so after a registration is recreated the workload regains
egress only on a rollout restart. Routine renewals keep the URI.

### How a verifier resolves a peer

`agentplane/identity/credentials/resolver` makes the same checks for every verifier, on every request,
including one inherited through a tunnel:

1. The TLS listener verifies the chain against the workload CA bundle and the client-auth usage.
2. The leaf's URI SAN must parse as `spiffe://agentplane/<namespace>/<name>/<credential-id>`, and
   the namespace must be one the verifier serves.
3. PolicyService reads the live registration by the UID recorded at issuance, uncached. An unknown
   URI or a missing or revoked registration is refused. Reusing a name cannot transfer an old URI.
4. The record's credential ID must equal the URI's last segment. A record held by an Environment or
   with a binding also needs its bound incarnation to equal the accepted one, so clearing or
   replacing the binding revokes before the ID rotates. A stale certificate is refused after a name
   is reused, because the new record has a new ID.
5. PolicyService looks up the subject by its pinned Identity UID. Revocation or deletion
   prevents resolution; reusing the name grants nothing. Egress additionally requires a bound
   registration to have a known Pod. The verifier requests just the Identity UID and, for
   Environment runners, the Environment UID. It can recover labels for attribution or explicit
   policy selectors from the live Identity directory by UID.

Identity revocation follows watch propagation, not a read per request: a deleted or replaced Identity
stops resolving once its removal reaches the verifier's view. A view with no complete snapshot, or
whose stream has been broken longer than the grace, vouches for no Identity and refuses every
request until it resyncs. A name the current view lacks is read through `PolicyService.GetIdentity`,
so an Identity created moments ago resolves before its watch event arrives. Step 3's
registration read stays uncached.

A PolicyService error on that read, or a stale Identity view, fails closed for every verifier; the Environment
Controller gates only starts on a stale view. Headers, metadata and
request bodies never select the subject.
Services see every workload SVID as an `IdentityPrincipal` naming the Identity and its UID, with
the caller Pod as provenance when the record binds one. `auth.Workload` retains the canonical
credential URI for revalidation and the exact Environment name and UID for an Environment-owned
registration. Action boxes and standing workloads carry no Environment proof.
`AnySubject` with an `SVIDResolver` admits an Identity as an `IdentityAdmission`; handlers read `auth.Admitted`.
`auth.Caller` and `EffectiveCaller` do not convert that admission into a
ServiceAccount proof. The Action Service's Gate calls `SVIDResolver.ResolveSubject` itself. A
standing workload's Identity subject, like a bound one whose owner has not named its Pod yet, has
no Pod: an operation that needs Pod proof refuses it. The egress proxy refuses a bound record with
no Pod outright. This does not impose an environment or Pod requirement on every Session or
retained History record.

TLS proves possession of the key. The Secret mounts only into Runtime and the sidecar (for a VM,
the launcher relay); replacing an incarnation revokes its key through a fresh credential ID, and
verifiers resolve the live record and Identity. No forwarded Kubernetes token supplements that
proof. The cluster has no CRL or OCSP.

### PolicyService lookup

PolicyService exposes native gRPC `ResolveWorkloadCredential`. The
`workload_reader_scopes` setting maps each verified service SPIFFE ID to its allowed workload
namespaces, as `caller: {namespaces: [...]}`. Each scope contains at least one namespace from `kubernetes.workload_issuance.namespaces`. PolicyService
parses the workload URI and checks the calling service's grant before reading the registration.
Every reader must have an explicit namespace scope; there is no service-wide fallback.
The verifier still verifies the presenting TLS peer and checks its own
served namespace. It sends the canonical URI from that peer's leaf over service mTLS and uses the
returned live Identity UID, accepted Pod or VMI binding, and Environment and Pod provenance as
required by its endpoint. PolicyService reads the registration and the Identity from its PostgreSQL
database. It compares the exact URI and credential ID, and does not treat an
Environment binding as an independent liveness check of the owner. Neither a lookup grant nor a
lookup result allows writes.

New callers request `exact_proof` to receive the Identity and optional Environment as name/UID
pairs. Old servers ignore the request flag and send the historical Identity and owner fields.
New servers keep that response for old clients. The verifier accepts one encoding at a time
and checks the legacy owner's API version, kind and controller flag. An Environment proof
requires an accepted incarnation in either encoding. Retire the legacy response only after
all verifiers have upgraded.

A non-current credential or subject returns `NOT_FOUND`. An unavailable backend or no
configured registration lookup returns `UNAVAILABLE`. The caller refuses the workload on
either error. A service with no grant or a grant that does not cover a served namespace receives
`PERMISSION_DENIED`. An unserved namespace receives `NOT_FOUND` and incurs no lookup. Both reader
settings default to empty.

All six staging receivers resolve caller workload credentials through PolicyService. A failed
lookup denies the request. Egress, EnvironmentService, Actions and Session Dispatcher
have removed their authentication reader selector. Standalone inference also uses only PolicyService
and rejects the retired `resolve_workloads_via_policy_service` and `kubeconfig` settings. Actions uses its `ACTIONS_URI` namespace grant
for authentication.

History authenticates workload callers through PolicyService. Its deployment omits the Kubernetes
API token, direct-reader RBAC and API-server egress. History rejects the retired `kubeconfig` and
`resolve_workloads_via_policy_service` keys.

Embedded inference uses the egress process's PolicyService client when both listeners run together. Standalone
inference uses the inference service client. Authorize the actual calling service in
`workload_reader_scopes`.

Egress always resolves workload credentials through PolicyService and rejects the retired
`resolve_workloads_via_policy_service` key. Standalone inference rejects the retired
`resolve_workloads_via_policy_service` and `kubeconfig` keys.

Registrations exist only in PolicyService, so no image that reads them from Kubernetes can work.
Roll a receiver back only to an image that resolves through PolicyService, and keep its reader
grant.

The staging callers use the following SPIFFE IDs under `spiffe://agentplane/`.

| Receiver                 | PolicyService client                                                       |
| ------------------------ | -------------------------------------------------------------------------- |
| Egress forward and Rules | `egress-proxy`                                                             |
| Inference                | `llm-ingress` when standalone or `egress-proxy` with the embedded listener |
| Actions                  | `actions`                                                                  |
| History                  | `history-ingress`                                                          |
| Session Dispatcher       | `sessions`                                                                 |
| EnvironmentService       | `sandbox-controller`                                                       |

### Receiver proof and registration access

Every workload receiver must identify the credential from its own verified TLS peer, enforce its
served namespaces and resolve the current Identity name and UID. The receiver still authorizes its
own methods and resources. A registration lookup grants no permission to use a service.

| Receiver                                                            | Proof used after lookup                                                                                                                            | Authorization and other reads                                                                                                                                                                                    |
| ------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Egress forward listener and Rules RPC](../egress/SPEC.md#identity) | Identity UID, registration identity and optional Pod name and UID. Bound registrations need accepted Pod proof. Standing credentials prove no Pod. | Uses effective egress policy for the exact Identity. Preserves separate policy, Secret and upstream address checks. Includes authorized standing-workload namespaces.                                            |
| [Actions](../action_service/SPEC.md)                                | Identity name and UID for direct workload admission and attribution.                                                                               | Requires live Action policy for the Identity. Box provisioning ensures and revokes its boxes' registrations through PolicyService, independently of admission.                                                   |
| [History](../history_service/README.md)                             | Identity UID to read retained Sessions. Workload journal writes also require the proven Environment UID.                                           | Read scope is the exact recorded execution Identity. Journal ingress fences writes to the proven Environment. Service and Sampler writers retain separate admission rules.                                       |
| [Session Dispatcher](../controlplane/session_dispatcher/README.md)  | Identity name and UID, optional Pod name and UID for attribution, and the proven Environment name and UID for direct mailbox sends.                | Enforces Session ownership and cross-Identity inbox policy. Environment inventory and wake authorization have their own readers.                                                                                 |
| [EnvironmentService](../controlplane/environments/SPEC.md)          | Identity name and UID for direct workload reads and operations.                                                                                    | Authorizes against the target Environment and environment policy. `GetEnvironmentIdentityRecord` separately reads the target's registration by Environment identity. The controller also reconciles credentials. |
| [Inference HTTP and ModelConfig gRPC](../llm_ingress/README.md)     | Identity name and UID and optional Pod name and UID for verified attribution.                                                                      | The same workload resolver is used by standalone ingress and the optional listener embedded in egress. Both retain their existing service caller and model routing policies.                                     |

No receiver or writer reads registrations from Kubernetes. The issuer still creates Certificates
and reads their Secrets there, and Actions and the Environment Controller still manage their Pods and
VMs there.

### Why one issuer

Owners only request; one component issues and every verifier links one resolver. The boundary is
the registration API, the URI form, and the rule that only the issuer creates workload
Certificates and writes their status. Where the issuer runs is not: requesters see only the
registration, so moving it out of the Policy Controller later changes no requester or verifier. It is
hosted there because that process already holds identity-scoped authority (binding expiry, grants,
RoleBindings with `bind` in the subject namespaces), so Certificate create adds no new class of
trust, and issuance is a reconcile with no serving path of its own.

The constraints that rejected the alternatives:

- **Each owner issuing for itself** gives every owner Certificate create against a CA that signs any
  URI, restates the per-owner URI admission for each new owner, and makes every verifier read each
  owner's objects.
- **An RPC issuing service** cannot be called by Flux, so a standing workload would enroll with a
  bearer or a pre-declared object, and it adds a serving dependency to every Environment start.
- **SPIRE** attests only Pods; KubeVirt guests get their SVID through a launcher,
  it has no per-incarnation acceptance, and it adds a second CA and a node agent.
- **Bearers for non-Environment callers** need a ServiceAccount per identity once Environments stop
  creating them: a second subject model.
- **`csi-driver-spiffe`** makes the ServiceAccount the identity again, and needs cert-manager's
  default approver disabled cluster-wide; so does approver-policy in place of the Certificate
  admission policy.
- **An opaque `spiffe://agentplane/<credential-id>`** needs a per-request label list, a cache, or an
  object per credential to find its record.
- **A namespaced Issuer with External Secrets copying Secrets** adds a poll to every start, makes
  the operator hold every workload key, and adds a controller to renewal. Revisit if push-based
  cross-namespace delivery appears.

The URI never names where the subject lives: under every architecture direction the Certificate,
Secret and workload stay in the workload cluster, and the registration and its `Identity` live in
PolicyService.

## The workload CA

Every Agentplane SVID, the Runtime certificates and the services' own, comes from the
`agentplane-workload` ClusterIssuer (`cluster/cdk8s/cert_manager/cluster_ca.py`). Its CA is an
intermediate under the cluster root whose key lives in cert-manager's namespace. Every verifier of an
Agentplane SVID trusts the `agentplane-workload-ca-bundle` Bundle, which carries that intermediate
alone, so a `cluster-internal-ca` leaf naming an Agentplane URI authenticates in neither direction:

- Listeners verifying client SVIDs: a leaf naming a live Environment's URI does not authenticate, so the
  live record lookup is not the only check. A runner's control listener refuses one naming the
  Runtime proxy ([runner control](runner_control.md#authentication-and-incarnation-binding)).
- Clients verifying server SVIDs: the Environments proxy dialing runners (`runner_security`), the egress sidecar
  and launcher relay dialing the proxy and services, and backend clients and probes through
  `cluster/cdk8s/agentplane/workload_tls.py`. A leaf at a runner's or service's address naming its URI
  is refused.

The Environment Controller projects the Bundle into runners as `workload-ca.crt`, beside the cluster
bundle, which verifies only the Environment Runtime's own chain. Clients of non-Agentplane servers
(LiteLLM, the API server, Postgres, external hosts) keep their own roots. A record's Certificate and
Secret carry the record's UID in the `agentplane.allegedly.works/workload-credential-uid` label, by
which the issuer deletes superseded generations' Secrets: cert-manager sets no owner on a Secret.

A `ValidatingAdmissionPolicy` (`cluster/cdk8s/agentplane/workload_certificate_admission.py`) on cert-manager `Certificate`s and `CertificateRequest`s that name the
issuer keeps it from being a cluster-wide minting service. The Policy Controller may request only
record URIs, `spiffe://agentplane/<the Certificate's namespace>/<name>/<32 hex digits>`, and Flux's
applier only one-segment service URIs such as `spiffe://agentplane/actions`.
No requester gets a CA certificate, only cert-manager creates the `CertificateRequest`s, and every
other Certificate against the issuer is refused. Certificates against other issuers are unaffected.

## Service transport and Kubernetes credentials

The central egress proxy's `forward` listener requires mTLS and authenticates SVIDs alone; a
bearer does not authenticate the hop.

Environment Runtime templates project no Kubernetes ServiceAccount tokens and expose no token-forwarding
credential source. The sidecar and proxy discard the retired `X-Agentplane-Workload-Token` header.
Kubernetes API credentials remain destination credentials under explicit egress and Kubernetes grants;
they do not authenticate calls to Agentplane receivers.

The proxy's `forward` and services' `rpc` settings use the shared
[authentication allowlist](../identity/auth/README.md); `forward` names `spiffe` alone. Each
first-party service configures its own TLS admission for workload and exact service SVIDs.
Kubernetes bearers grant no receiver access. Shared listeners accept only SPIFFE authentication,
and receiver TokenReview RBAC is absent. Protected SVID calls reject Authorization metadata;
operator OIDC and MCP OAuth remain their separate edge authority. Authentication supplies no
backend-only, operator or delegation grant; those remain explicit per-method decisions.

Backend clients verify the receiver's SPIFFE URI and server-auth usage against the workload CA
and present their role's service SVID. Exact method grants admit component callers; the Sessions,
Environments and Runtime-proxy roles have distinct identities even while they share a binary.
A service URI is not a `WorkloadCredential`, a ServiceAccount, or an Identity. Delegated calls
prove the actor with its certificate and carry the effective Identity and provenance in the typed
envelope. The actor's grant never becomes the effective Identity's authority.
LLM inference and native ModelConfig share one TLS HTTP/2 listener; the sampler uses its service
SVID and typed Identity delegation, while the ingress holds the separate LiteLLM credential.
GitHub Observer's signed external webhook endpoint remains a separate HTTP protocol.

## Service authorization and attribution

The operator selected one first-party service authentication mode on 2026-11-14. Per-target
bearer/TLS modes would preserve the TokenReview dependency and allow different credential contracts
on otherwise identical service hops. Role service SVIDs remove that dependency without moving
operator OIDC, external MCP OAuth or Kubernetes API authority into the service certificate.

Workload SVID authentication yields the record's Identity and, when proven, Pod provenance.
Service SVID authentication yields a service principal with no Identity or Pod proof. Kubernetes
bearers grant no Agentplane receiver admission. Each destination retains its own authorization
checks, policy and resource ownership.
Neither an Environment certificate nor a successful authentication grants Action, Thread, operator, or
cross-service permissions by itself. The egress proxy's allow decision and the destination's
authorization answer separate questions.

The LLM ingress strips caller identity-like headers and body claims, forwards provider-native
requests and responses, and stamps verified Environment and Pod metadata into LiteLLM's supported
metadata header. Its server-held LiteLLM key is never exposed to the runner. See
[`../llm_ingress/README.md`](../llm_ingress/README.md).

## Future callers

Do not infer that arbitrary callers are admitted, or treat an egress placeholder, source IP, or
caller-supplied identity header as authentication.

No off-cluster workload holds an SVID: a Secret mount does not reach one, and external MCP clients
use the MCP edge's OAuth grants bound to an Identity. Delivery to such a workload is designed when
one needs it; the record and resolver need no change for in-cluster workloads.

For service-mediated caller authorization, use the approved
[delegated authorization design](delegated_authorization.md). Resource-specific permissions and
selectors, service boundaries, trusted identity propagation, revocation consistency, and immutable
caller/client provenance remain part of that design.
