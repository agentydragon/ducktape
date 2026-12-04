# Workload authentication and service routes

Sandbox-to-service traffic uses the Runtime SVID issued for the current Sandbox incarnation through
its [`WorkloadCredential`](#workloadcredentials).
Command/build boxes and standing workloads present `WorkloadCredential` SVIDs too. Backend services
call each other with service SVIDs over mutual TLS, verifying the receiver's service URI and
workload trust chain on every hop. A service URI is separate from a workload `WorkloadCredential`
and never resolves to an agent `Identity`. Callers read certificate and trust-bundle files;
authenticating a service peer requires no Kubernetes API call.

**Why (operator, 2026-11-10):** to keep Agentplane identity from being hard-baked to the Kubernetes
API server. An identity that only a ServiceAccount and TokenReview can carry ties every caller to a
cluster-hosted Pod; one the Agentplane issuer owns can also act for a central Session with no
Sandbox, or later an enrolled external machine. The central-Session decoupling did not strictly
require the cutover, but building it on ServiceAccounts would add a contract the cutover has to undo.

A Kubernetes ServiceAccount TokenReview is not a second identity source for agents.

## Sandbox SVID route

Each Sandbox's Runtime certificate is its `WorkloadCredential`'s, with URI SAN
`spiffe://agentplane/<namespace>/<sandbox-name>/<credential-id>`. It has server and client
authentication usages. The Environment Runtime and egress sidecar receive that
incarnation's certificate and the trust-manager CA bundle. The sidecar matches a configured
destination by exact origin, opens a CONNECT through the egress proxy, then presents the certificate
on the destination TLS connection. It strips caller `Authorization`, `Proxy-Authorization`, and
projected-token headers before sending the request.

The proxy verifies client TLS against the [workload CA](#the-workload-ca) and
[resolves the peer](#how-a-verifier-resolves-a-peer) through its record before evaluating egress
policy for the record's subject, the Sandbox's bound Identity. No caller header supplies or
overrides the subject. The proxy reads no Sandbox or Pod for it.

The destination service independently verifies the client certificate against the workload CA and
resolves the same record before it authorizes a request or stamps attribution metadata. Each service keeps
its own resource authorization. The SVID route does not depend on bearer substitution or a
per-service projected token audience. Finalization does not revoke a still-accepted credential:
the record is owned by the Sandbox, so Runtime may finish its History seal until the binding is
cleared or the Sandbox, and with it the record, is removed. See the [egress contract](../egress/SPEC.md) and
[LLM ingress](../llm_ingress/README.md) for their route-specific behavior.

## Sandbox rollout and recovery

The [2026-11-12 Sandbox Identity cutover record](sandbox_identity_cutover_2026_11_12/README.md)
contains the accepted live checks, exact serving revisions and owned-resource cleanup. Sandboxes use
bound Identities, default Kubernetes ServiceAccounts with token automount disabled, and separately
selected grants. Direct and caller-delegated Identity Session creation and Identity lifecycle control
remain denied until explicit lifecycle grants exist; an operator-approved broker acts under its own
platform authority.

For a later roll, observe the `ducktape-flux` Kustomizations `agentplane-crds`, `agentplane-staging`
and `agentplane-staging-delivery`, their ExternalArtifact revisions, Deployment generations and actual
image IDs. Image pins are owned by the shared `flux-system/all-images` automation. A source merge,
image publication and applied runtime are separate observations.

Before a rollback, stop new work and inventory active Sandboxes, exact Identity/credential UIDs,
retained History and workspace PVCs. Restore compatible schema, configuration, controller RBAC/watch
behavior and images together; an old controller image with the restricted new Role cannot synchronize
its old caches. Use the recorded pre-cutover snapshot as evidence, never as a blind restore over new
Identity-bound work. Preserve new Sessions and workspaces and choose a forward repair or a reviewed
rollback. The one-time migration was already completed and its script removed; do not rerun it.

## WorkloadCredentials

A workload's SVID is requested by its owner as a `WorkloadCredential`
(`agentplane/identity/credentials`), named after the owner and controlled by it; an Identity's Action
box's record has no owner and lives until the box is disposed of. The owner writes
`spec`; only the issuer, hosted in the Policy Controller, writes `status` and creates the
Certificate. The Sandbox Controller requests one per Sandbox, and the Action Service one per command
or build box ([sandbox Actions](../action_service/sandbox/README.md)). A Sandbox's record:

```yaml
apiVersion: agentplane.allegedly.works/v1alpha1
kind: WorkloadCredential
metadata:
  name: agent-123 # the Sandbox's name
  namespace: agentplane-staging
  ownerReferences: [{ kind: Sandbox, name: agent-123, uid: <sandbox-uid>, controller: true }]
spec: # the Sandbox Controller's
  subject: { identity: { name: agent-123, uid: <identity-uid> } }
  binding: { podUID: <pod-uid> } # or { vmiUID: <vmi-uid> }
  pod: { name: agent-123, uid: <pod-uid> } # the caller's Pod: the bound Pod, or a VMI's virt-launcher
status: # the Policy Controller's
  observedGeneration: 2
  credentialID: 9f2c...
  uri: spiffe://agentplane/agentplane-staging/agent-123/9f2c...
  secretName: svid-agent-123-9f2c...
  acceptedBinding: { podUID: <pod-uid> } # the first binding seen for credentialID
  conditions: [{ type: Ready, status: "True" }]
```

The issuer reads the owner reference as data and never reads the owner. Its contract is in the
[Policy Controller SPEC](../policy_controller/SPEC.md#workload-credentials).

- **The URI** is `spiffe://agentplane/<namespace>/<name>/<credential-id>`. The credential ID is the
  revocation; namespace and name pick the record with one uncached GET. There is no kind segment.
- **Credential IDs** live exactly as long as the binding they were accepted for. The first binding
  after a fresh ID accepts it, since the incarnation was started with it; when `spec.binding` later
  leaves the accepted binding, cleared or replaced, the issuer mints a fresh ID, and nothing else
  rotates one. A new Pod or a VMI replacement is a new binding. Deleting a record revokes it at
  once.
- **Subjects** change only together with a new binding, and `spec.pod` only with a new binding
  (CRD transition rules), so a running incarnation is never re-pointed.
- **Who writes:** the Sandbox Controller and the Action Service may create, update and delete records
  in their namespace, and Flux applies standing ones; only the Policy Controller may write
  `workloadcredentials/status`. Each writer has its own upstream gate: who may set
  `Sandbox.spec.identity`, the Identity caller the Action Service authenticates for a box, and git
  for a standing record. Flux's kustomize-controller already holds `*`, so a narrower grant to it
  would record intent without enforcing it; Haku cannot author a record, since the `haku-state`
  Kustomization impersonates `haku-state-reconciler`, which holds no right on them. A narrower
  requester could later be admitted by a `ValidatingAdmissionPolicy` calling the CEL `authorizer`
  for a custom `use` verb on the named Identity.

### Standing workloads

A record with no owner and no binding is standing: a workload with replicas, not a controller-owned
incarnation. cdk8s renders Haku UI's (`haku-ui`, a StatefulSet), Anki's (`haku-anki`, a
Deployment) and Jupyter's (`haku-jupyter`, a Deployment) into `haku-sandbox`
(`cluster/cdk8s/haku/ui_egress.py`), all acting as the Flux-owned `haku-ui` `Identity` of the
policy namespace; Haku's deployer Role cannot write a record. The issuer keeps its one credential ID
and names its Secret `svid-<name>`, which `haku-state`'s `k8s/` mounts into that workload's egress
sidecar alone. Any Pod Haku creates in `haku-sandbox` could mount it. haku-ci's egress relay
(`haku-ci-egress`, a Deployment in `haku-ci`; `cluster/cdk8s/haku_ci/egress_gateway.py`) is one
too, acting as the `haku-ci-egress` `Identity`; only the relay mounts `svid-haku-ci-egress`, so
builds in the privileged runner Pods never hold it. The Pods keep running as their ServiceAccounts,
which the proxy's network policies select; those accounts are no policy subject. A standing record
names its Identity by name alone, since git cannot know the UID Kubernetes will give it; it acts as
whatever Identity of that name the same Kustomization applies, so a same-name replacement of the
Identity keeps the credential valid (the standing credential is already the weaker one:
`plans/task_freezer.md` § `STANDING_WORKLOAD_INCARNATIONS`). Changing a standing record's subject
replaces the record (the CRD never re-points one), which Flux does for the records'
`kustomize.toolkit.fluxcd.io/force` annotation; the new record has a new credential ID.

Every replica presents the same SVID and proves no Pod: the proxy drops any Pod token such a caller
forwards, and decisions record no source Pod ([egress SPEC](../egress/SPEC.md)). This is weaker
than a per-incarnation credential. Revocation is deleting the record, which Flux recreates with a
fresh ID, or a Flux prune.

**Gotcha:** a running sidecar refuses a reloaded SVID whose URI differs from the first it loaded
(`peertls` pins it), so after a record is recreated the workload regains
egress only on a rollout restart. Routine renewals keep the URI.

### How a verifier resolves a peer

`agentplane/identity/credentials/resolver` makes the same checks for every verifier, on every request,
including one inherited through a tunnel:

1. The TLS listener verifies the chain against the workload CA bundle and the client-auth usage.
2. The leaf's URI SAN must parse as `spiffe://agentplane/<namespace>/<name>/<credential-id>`, and
   the namespace must be one the verifier serves.
3. One uncached GET of that record; a missing or deleting record is refused.
4. `status.credentialID` must equal the URI's last segment and `status.uri` the whole URI. A record
   with a controller owner or a binding also needs `spec.binding` to equal `status.acceptedBinding`,
   so clearing or replacing the binding revokes before the ID rotates. A stale certificate is
   refused after a name is reused, because the new record has a new ID.
5. `spec.subject.identity` names an Identity. The verifier looks up the live Identity of that name in
   its PolicyService Identity view (`policy/identitycache`, fed by `WatchIdentities`), never in the
   Kubernetes API. When the record names a UID, the live UID must match, so deleting an Identity
   revokes every pinned credential and a same-named successor inherits none. Naming the UID is the
   requester's choice (the Sandbox Controller and the Action Service name it); a record naming none
   follows the live Identity of its name, as a standing record from git does, since git cannot know a
   UID. A legacy record without an Identity is retained but refused; it is not resolved through a
   ServiceAccount of the same name.

Identity revocation follows watch propagation, not a read per request: a deleted or replaced Identity
stops resolving once its removal reaches the verifier's view. A view with no complete snapshot, or
whose stream has been broken longer than the grace, vouches for no Identity and refuses every
request until it resyncs. A name the current view lacks is read through `PolicyService.GetIdentity`,
so an Identity created moments ago resolves before its watch event arrives. Step 3's
WorkloadCredential read stays uncached.

An API server error on that read, or a stale Identity view, fails closed for every verifier; the Sandbox
Controller gates only starts on a stale view. Headers, metadata and
request bodies never select the subject.
Services see every workload SVID as an `IdentityPrincipal` naming the Identity and its UID, with
`spec.pod` as provenance when the record binds one. It also carries the record (`auth.Workload`:
namespace, name and its controller owner, or `NoController` for an ownerless record), so a service
can pin state to a proven owner where the operation requires one. `AnySubject` with an
`SVIDResolver` admits an Identity as an `IdentityAdmission`; handlers read `auth.Admitted`.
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
`workload_reader_namespaces` setting maps each verified service SPIFFE ID to its allowed workload
namespaces. Each scope contains at least one namespace from `workload_namespaces`. PolicyService
parses the workload URI and checks the calling service's grant before reading the registration.
Every reader must have an explicit namespace scope; there is no service-wide fallback.
This controls receiver access to the namespace in existing Kubernetes registration addresses.
The scope of a future non-Kubernetes registration authority is a separate design decision.
The verifier still verifies the presenting TLS peer and checks its own
served namespace. It sends the canonical URI from that peer's leaf over service mTLS and uses the
returned live Identity UID, accepted Pod or VMI binding, and controller and Pod provenance as
required by its endpoint. PolicyService reads the Kubernetes registration directly and reads the
Identity from PostgreSQL. It compares the exact URI and credential ID, and does not treat a
controller reference as an independent liveness check of the owner. Neither a lookup grant nor a
lookup result allows writes.

A non-current credential or subject returns `NOT_FOUND`. An unavailable backend or no
configured Kubernetes workload lookup returns `UNAVAILABLE`. The caller refuses the workload on
either error. A service with no grant or a grant that does not cover a served namespace receives
`PERMISSION_DENIED`. An unserved namespace receives `NOT_FOUND` and incurs no lookup. Both reader
settings default to empty.

Receivers that still support the migration selector choose their reader at startup. Without
`resolve_workloads_via_policy_service`, those receivers use the direct Kubernetes reader. With the
setting enabled, a failed lookup denies the request even when the receiver still has Kubernetes read
permissions. Actions, History, Notifications, Session Dispatcher, EnvironmentService and Egress always
resolve caller workload credentials through PolicyService. Egress still renders the legacy selector.
EnvironmentService, Actions, Notifications and Session Dispatcher omit the selector from generated
settings and reject it in older settings files. Notifications' selector and decoder, direct-reader Role, and Kubernetes API-server egress
path have been removed. Actions no longer has a direct WorkloadCredential read grant. Its
`ACTIONS_URI` entry in `workload_reader_namespaces` remains required for PolicyService lookup.
History's native Kubernetes resolver has been removed. Its selector and kubeconfig fields remain
accepted during rollout, and staging keeps the selector enabled for the prior image. After the new
image is running, remove the selector, decoder fields, token mount and any remaining direct-reader
RBAC/egress in a follow-up. The staging workload-reader roll scenario checks History availability and
recovery while a Session is active.
Remove obsolete caller registration permissions only if no other operation needs them. Embedded
inference uses the egress process's PolicyService client when both listeners run together. Standalone
inference uses the inference service client. Authorize the actual calling service in
`workload_reader_namespaces`.

Egress always resolves workload credentials through PolicyService and rejects the retired
`resolve_workloads_via_policy_service` key. To roll back the decoder, keep the selector-free settings
and roll to the previous PolicyService-only image. To roll back further to an image that selects its
reader, first roll every Egress replica to an image that accepts both forms. Then restore the key to
`true` in `egress-go-settings` and verify the updated file is available to all Pods before rolling to
the older image. Keep the scoped Egress grant throughout.

The staging callers use the following SPIFFE IDs under `spiffe://agentplane/`.

| Receiver                 | PolicyService client                                                       |
| ------------------------ | -------------------------------------------------------------------------- |
| Egress forward and Rules | `egress-proxy`                                                             |
| Inference                | `llm-ingress` when standalone or `egress-proxy` with the embedded listener |
| Actions                  | `actions`                                                                  |
| History                  | `history-ingress`                                                          |
| Notifications            | `notifications`                                                            |
| Session Dispatcher       | `sessions`                                                                 |
| EnvironmentService       | `sandbox-controller`                                                       |

First release a PolicyService that understands the RPC and receiver images that accept the new
setting. Keep the setting absent until all replicas of each receiver understand it and every
PolicyService replica serves the route for that receiver. Enable receivers one at a time and
verify requests from an already-running Sandbox using its existing credential. An egress replica
roll closes its idle CONNECT tunnels. Clients can open a new tunnel at the existing service
address. Check the running Session's next turn as well as egress authorization before proceeding.
For receivers that still support both readers, remove the receiver setting while it still runs an
image that understands the setting. Restore any direct registration permissions before the receiver
starts on the direct reader. Remove the PolicyService grant after all replicas have switched back.
An Actions rollback to a pre-cutover image must use that image's matching legacy settings with
`resolve_workloads_via_policy_service: true` and keep the `ACTIONS_URI` PolicyService namespace grant.
The current Actions image rejects the retired key, and the current Role has no direct
WorkloadCredential read grant.

Before rolling EnvironmentService back to an older image that selects its reader, restore
`environment_service.resolve_workloads_via_policy_service: true` and keep its PolicyService
namespace grant.

### Receiver proof and WorkloadCredential access

Every workload receiver must identify the credential from its own verified TLS peer, enforce its
served namespaces and resolve the current Identity name and UID. The receiver still authorizes its
own methods and resources. A registration lookup grants no permission to use a service.

| Receiver                                                            | Proof used after lookup                                                                                                                                             | Authorization and other reads                                                                                                                                                                            |
| ------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Egress forward listener and Rules RPC](../egress/SPEC.md#identity) | Identity UID, registration identity and optional Pod name and UID. Bound registrations need accepted Pod proof. Standing credentials prove no Pod.                  | Uses effective egress policy for the exact Identity. Preserves separate policy, Secret and upstream address checks. Includes authorized standing-workload namespaces.                                    |
| [Actions](../action_service/SPEC.md)                                | Identity name and UID for direct workload admission and attribution.                                                                                                | Requires live Action policy for the Identity. Box provisioning reads and writes its own credentials independently of admission.                                                                          |
| [History](../history_service/SPEC.md)                               | Identity name and UID to read retained Sessions. Workload journal writes additionally require the controlling Sandbox's API version, kind, namespace, name and UID. | Read scope is the exact recorded execution Identity. Journal ingress fences writes to the proven Sandbox. Service and Sampler writers retain separate admission rules.                                   |
| [Notifications](../notification_service/README.md)                  | Identity name and UID.                                                                                                                                              | Subscription ownership and Session authority are checked through the existing Notifications and Dispatcher paths.                                                                                        |
| [Session Dispatcher](../session_dispatcher/README.md)               | Identity name and UID, optional Pod name and UID for attribution, and the controlling Sandbox API version, kind and name for direct mailbox sends.                  | Enforces Session ownership and cross-Identity inbox policy. Sandbox inventory and wake authorization have their own readers.                                                                             |
| [EnvironmentService](../environments/SPEC.md)                       | Identity name and UID for direct workload reads and operations.                                                                                                     | Authorizes against the target Sandbox and environment policy. `GetEnvironmentIdentityRecord` separately reads the target's registration by Sandbox identity. The controller also reconciles credentials. |
| [Inference HTTP and ModelConfig gRPC](../llm_ingress/README.md)     | Identity name and UID and optional Pod name and UID for verified attribution.                                                                                       | The same workload resolver is used by standalone ingress and the optional listener embedded in egress. Both retain their existing service caller and model routing policies.                             |

The workload admission cutover switches receivers to PolicyService while Kubernetes registrations
remain authoritative. The old and new receivers must accept the same live leaf and refuse it after
replacement or revocation. Keep direct `get` permissions only while a receiver that uses the direct
reader still runs. The Policy Controller's issuer and reference checks, Actions box provisioning,
Sandbox reconciliation, `GetEnvironmentIdentityRecord` and VM launcher admission CEL still need
their own Kubernetes permissions. Roll the PolicyService endpoint and its receiver allowlist before
enabling a client. On rollback, restore any direct read permissions before selecting the direct
reader again.

### Why one issuer

Owners only request; one component issues and every verifier links one resolver. The boundary is
the `WorkloadCredential` kind, the URI form, and the rule that only the issuer creates workload
Certificates and writes their status. Where the issuer runs is not: requesters see only the
object, so moving it out of the Policy Controller later changes no requester or verifier. It is
hosted there because that process already holds identity-scoped authority (binding expiry, grants,
RoleBindings with `bind` in the subject namespaces), so Certificate create adds no new class of
trust, and issuance is a reconcile with no serving path of its own.

The constraints that rejected the alternatives:

- **Each owner issuing for itself** gives every owner Certificate create against a CA that signs any
  URI, restates the per-owner URI admission for each new owner, and makes every verifier read each
  owner's objects.
- **An RPC issuing service** cannot be called by Flux, so a standing workload would enroll with a
  bearer or a pre-declared object, and it adds a serving dependency to every Sandbox start.
- **SPIRE** attests only Pods; KubeVirt and Firecracker guests get their SVID through a launcher,
  it has no per-incarnation acceptance, and it adds a second CA and a node agent.
- **Bearers for non-Sandbox callers** need a ServiceAccount per identity once Sandboxes stop
  creating them: a second subject model.
- **`csi-driver-spiffe`** makes the ServiceAccount the identity again, and needs cert-manager's
  default approver disabled cluster-wide; so does approver-policy in place of the Certificate
  admission policy.
- **An opaque `spiffe://agentplane/<credential-id>`** needs a per-request label list, a cache, or an
  object per credential to find its record.
- **A namespaced Issuer with External Secrets copying Secrets** adds a poll to every start, makes
  the operator hold every workload key, and adds a controller to renewal. Revisit if push-based
  cross-namespace delivery appears.

The URI never names where the subject lives: under every architecture direction the record,
Certificate, Secret and workload stay in the workload cluster, and only the subject reference
crosses to wherever `Identity` lives.

## The workload CA

Every Agentplane SVID, the Runtime certificates and the services' own, comes from the
`agentplane-workload` ClusterIssuer (`cluster/cdk8s/cert_manager/cluster_ca.py`). Its CA is an
intermediate under the cluster root whose key lives in cert-manager's namespace. Every verifier of an
Agentplane SVID trusts the `agentplane-workload-ca-bundle` Bundle, which carries that intermediate
alone, so a `cluster-internal-ca` leaf naming an Agentplane URI authenticates in neither direction:

- Listeners verifying client SVIDs: a leaf naming a live Sandbox's URI does not authenticate, so the
  live record lookup is not the only check. A runner's control listener refuses one naming the
  Runtime proxy ([runner control](runner_control.md#authentication-and-incarnation-binding)).
- Clients verifying server SVIDs: the Environments proxy dialing runners (`runner_security`), the egress sidecar
  and launcher relay dialing the proxy and services, and backend clients and probes through
  `cluster/cdk8s/agentplane/workload_tls.py`. A leaf at a runner's or service's address naming its URI
  is refused.

The Sandbox Controller projects the Bundle into runners as `workload-ca.crt`, beside the cluster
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

Sandbox Runtime templates project no Kubernetes ServiceAccount tokens and expose no token-forwarding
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
Notification's signed external webhook endpoint remains a separate HTTP protocol.

## Service authorization and attribution

The operator selected one first-party service authentication mode on 2026-11-14. Per-target
bearer/TLS modes would preserve the TokenReview dependency and allow different credential contracts
on otherwise identical service hops. Role service SVIDs remove that dependency without moving
operator OIDC, external MCP OAuth or Kubernetes API authority into the service certificate.

Workload SVID authentication yields the record's Identity and, when proven, Pod provenance.
Service SVID authentication yields a service principal with no Identity or Pod proof. Kubernetes
bearers grant no Agentplane receiver admission. Each destination retains its own authorization
checks, policy and resource ownership.
Neither a Sandbox certificate nor a successful authentication grants Action, Thread, operator, or
cross-service permissions by itself. The egress proxy's allow decision and the destination's
authorization answer separate questions.

The LLM ingress strips caller identity-like headers and body claims, forwards provider-native
requests and responses, and stamps verified Sandbox and Pod metadata into LiteLLM's supported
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
