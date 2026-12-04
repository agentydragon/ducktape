# Agentplane service and storage boundary review

Agentplane's current services and databases are one way to deliver the behaviors below. Use these
requirements to judge a proposed split or consolidation. Extend them as further workflows come up.

## Review status

### Areas still to review

The [21-entry checklist](#service-and-database-review-checklist) marks the coverage of each boundary
in this document. The following parts still need a data or process decision.

- **Notifications, History and the central sampler.** Notifications and History have switched their authentication readers in staging. The retention and transaction boundaries for subscriptions, mailboxes, raw History, projections and sampler continuation still need a review together. [Delete one Session by ID](#delete-one-session-by-id)
- **Runtime, executors and relays.** Review which workspace and harness state survives losing its Environment, where Pod and VM process isolation belongs, and which relay duties must stay beside a workload. [Environment execution, networking and provisioning](#environment-execution-networking-and-provisioning)
- **Integration app, frontend, CLI and Electric.** Review ownership of app-only records, frontend hosting, CLI operation with the app absent and the lifetime of Electric's shape cache. The launch form already has a narrower [Identity grant UI question](../app/frontend/TODO.md#identity-grants-in-the-sandbox-launch-form).
- **Deferred topics.** The Git index is parked. Authored conversations are a proposal. Revisit their ownership if either becomes an active feature. [UI, replication and optional components](#ui-replication-and-optional-components)

### Agreed work still pending

| Area                      | Already in place                                                                                                                                             | Next work                                                                                                                                                                                                                                                                                      |
| ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Workload registrations    | All seven staging receivers use PolicyService. The Sandbox controller now writes through its API. Kubernetes still holds the authoritative registrations.    | Verify a fresh Sandbox binding and revocation in staging. Move Action-box and standing writers, verify issuer rollback and the PostgreSQL handoff, then remove obsolete clients, settings, CRs and the CRD. [Migration sequence](#where-does-workload-registration-end-and-provisioning-begin) |
| Durable Environments      | Sessions address an Environment by UID. The Sandbox CR holds the durable record today.                                                                       | Agree on the records and their owner before migrating the durable record to an Agentplane database. [Environment model](#what-is-an-environment-across-backends)                                                                                                                               |
| Inference                 | The egress binary can serve the inference listener.                                                                                                          | Route staging clients to it, verify an existing Session through cutover and rollback, then retire the standalone deployment. [Inference cutover](#should-llm-ingress-run-in-the-central-egress-proxy)                                                                                          |
| Command execution         | Dispatcher checks the execution Identity UID at admission and again before delivering queued Session commands. Standalone shell Actions run in Action boxes. | Choose the API for running a standalone command in an Environment. Enforce its Identity binding when accepting the command and again before executing queued work. [Command authorization](#who-can-run-commands-in-an-environment)                                                            |
| Kubernetes-free operation | An external MCP client completes a remote Action without an API server in the integration test.                                                              | Choose which other workflows a cluster-free installation must support and exercise their full paths. [Deployment examples and evidence](#which-capabilities-can-run-on-their-own)                                                                                                              |
| Database migrations       | Services run versioned Goose migrations at startup.                                                                                                          | Squash the migrations after the cutovers settle. Verify fresh and already-deployed schemas. [Later database cleanup](#what-the-review-can-change)                                                                                                                                              |

For completed work, see the [Identity and policy migrations](#boundaries-discussed-so-far), [Kubernetes account and grant migration](#who-owns-requests-for-kubernetes-accounts-and-access) and [egress credential migration](#where-does-an-egress-credential-get-its-value). Git-provisioned Identities already follow Crossplane → PolicyService → PostgreSQL. Identity deletion still checks native workload registrations until their handoff.

### Open design questions

- Which live references should block Identity deletion? Which records can keep the old UID for attribution after revocation? [Identity claims](#when-is-a-distributed-identity-claim-worth-keeping)
- Which Environment, attachment and provisioning facts need independent records and an owning service? Should Action boxes share this inventory, and which API admits commands? [Environment model](#what-is-an-environment-across-backends) · [Command authorization](#who-can-run-commands-in-an-environment)
- What survives Session deletion or loss of its Environment? Which central Sessions can run with zero Environments? [Session deletion](#delete-one-session-by-id) · [Simplifications to review](#simplifications-to-review-next)
- Where should the MCP listener, Action admission and Kubernetes grant workers run? Which components may act for an Identity, including the sampler? [MCP and Actions](#who-owns-an-action-submitted-through-an-mcp-connection) · [Grant reconciliation](#who-owns-requests-for-kubernetes-accounts-and-access) · [Delegation](#who-can-act-for-an-agentplane-identity-today)
- Should Agentplane provision grants into an egress-owned store? How long may a disconnected enforcer rely on its last policy, and who terminates existing streams? [External access provisioning](#should-agentplane-provision-egress-access-the-way-it-provisions-access-to-kubernetes) · [Revocation policy](#how-should-capability-revocation-work-across-services)
- Where should first-party routes terminate? Who may spend through the inference gateway? [Sidecar routing](#how-should-a-sandbox-sidecar-reach-agentplane-services) · [Inference grants](#should-llm-ingress-run-in-the-central-egress-proxy)
- For the registration handoff, is a pinned rollback image sufficient or should Pod admission enforce compatible issuer images? [Issuer rollback](#where-does-workload-registration-end-and-provisioning-begin)

## What Agentplane must support

- **Agents in three settings.** Agentplane must serve agents whose turns run in its central sampler,
  external agents whose only connection to Agentplane is MCP, and agents running native harnesses
  such as Codex or Claude Code on compute we manage. [Deployment examples](#which-capabilities-can-run-on-their-own)
- **Ordinary rolling updates.** Replacing any one service replica during a turn must let the agent
  continue and accept its next input without operator recovery. For example, roll the Dispatcher
  after it accepts an input and before it delivers it. The replacement must pick up the accepted
  work. If delivery may already have taken effect, preserve that uncertainty and avoid duplicating
  the effect. This applies when the central sampler itself rolls, too. The possible exception is
  replacing the agent's own Environment while a native harness is running there. What can resume
  in that case remains open. A backend roll must still be survivable for that same hosted agent.
  [Resilience principles](../docs/principles.md#components-roll-and-fail-independently)
- **Permissions can change while an agent is running.** The operator can grant and revoke an
  Identity's allowed network destinations, use of an external service's API key, and access to a
  Kubernetes cluster when granted. The agent can use a new grant without being relaunched.
  One policy should govern when a capability is effective, expires or is revoked, wherever
  Agentplane enforces it. This includes egress matching, Action decisions and any controller
  that acts on the grant. For egress, revocation includes affected open streams.
  [Shared revocation policy](#how-should-capability-revocation-work-across-services)
- **An Identity can run any command in its own Environments.** When an Environment is bound
  to Identity X, a caller acting as X can execute there without per-command operator approval.
  [Command authorization](#who-can-run-commands-in-an-environment)
- **A useful installation can run with no Kubernetes cluster at all.** This is a design requirement.
  Staging runs on Kubernetes today. A candidate workflow must work with the API server absent
  from the Agentplane side as well as the agent side. Which workflow to support first and how
  much functionality to offer in that installation are open. Kubernetes-backed compute, GitOps
  declarations and grants into a target cluster each have their own reason to use Kubernetes.

## What the review can change

Service count, which listeners and workers share a binary or deployment, and which records share
a schema or database are design choices. So is the way operators declare configuration. Kubernetes
custom resources were once assumed to be the authoritative store for Agentplane objects. Today
PolicyService owns Identities, policy sets and bindings in PostgreSQL, and Crossplane reconciles
Git-authored declarations through its API. PolicyService will also own workload credential
registrations in its existing database. The durable Sandbox record will move to an Agentplane
database. Its successor objects and their database allocation remain open.
[Credential migration](#where-does-workload-registration-end-and-provisioning-begin) · [Environment model](#what-is-an-environment-across-backends)

**When a record leaves Kubernetes.** Run the replacement in `agentplane-staging` and verify
that the owning API serves reads, writes and cleanup there. For workload credentials, exercise
an existing Session on a fresh connection and verify it can complete its next turn. After that
cutover, delete the native readers, writers, reconcilers, watches and generated clients. Remove
the migration switches from deployed configuration, then remove the options from the binaries.
Transfer any owner references on objects that must survive. Remove the native CRs and CRD
from Git, retire their RBAC, and confirm both the instances and the API kind are gone from
the cluster.

When a service loses its last Kubernetes operation, remove its client, kubeconfig bootstrap,
API server network access and token mount. Verify its normal startup and an authenticated
request with no API server or kubeconfig. A Kubernetes backend that still provisions a Pod or
a Certificate needs a client for that work.

**Later database cleanup.** Once the cutovers have settled, squash the accumulated Goose
migrations in a separate change. Verify both a fresh database and startup against the schema
and Goose version already deployed in staging. [Goose migration contract](../postgres/migrate/README.md)

**Git-provisioned Identities.** Keep the Crossplane `Identity` managed resource. Crossplane
watches the declaration and calls PolicyService's ordinary Identity API. PolicyService writes
the authoritative Identity and its UID to PostgreSQL. Crossplane copies that UID into status.
Kubernetes belongs on the Crossplane side of this path. Agentplane must be able to create, read
and delete an Identity through the same API with Crossplane and Kubernetes absent.
[Crossplane Identity reconciler](../../cluster/providers/agentplane/internal/identity/identity.go) ·
[API-only catalog](../policy_controller/README.md#running-the-catalog-without-kubernetes)

One staging dependency remains on deletion. While Kubernetes owns workload registrations,
PolicyService checks them for references before deleting an Identity. Once PostgreSQL owns them,
the database must enforce that check in the deletion transaction and the native lookup can go.
[Identity deletion](https://github.com/agentydragon/ducktape/blob/d8e7d14345aebb9d713878cfbc852fc77c65ee91/agentplane/policy_controller/internal/rpc/identities.go#L42) · [Registration handoff](https://github.com/agentydragon/ducktape/blob/d8e7d14345aebb9d713878cfbc852fc77c65ee91/agentplane/docs/workload_registration_cutover.md)

Each extra deployment has startup, configuration, migration or service-identity costs. A shared
process also shares its privileges and failures. An Identity and its grants can share a transaction
while the proxy enforcing those grants runs under a separate identity.

## How to choose a boundary

Moving Agentplane-owned configuration out of Kubernetes does not require choosing a final
service count. For a proposed change, name the operation it improves and compare it with
leaving the current boundary in place.

- **Privileges:** assume the workload-facing process is compromised and name an operation
  its credentials must still forbid. The proxy can present an upstream credential but should
  not be able to grant its use on a new host. Check the same distinction for the MCP listener:
  submitting as an Identity should not confer approval or executor authority.
- **Identity delegation.** Other things being equal, prefer fewer components that can speak for
  an Identity. Trace an operation from the caller to the service that performs it. At each hop,
  ask who can choose the effective Identity and what evidence the receiver can verify.
- **Consistent policy enforcement.** When several components need the same grant decision,
  that weighs in favor of sharing code and can also favor running them together. Ask what
  disagreement each choice would prevent. [Revocation across services](#how-should-capability-revocation-work-across-services)
- **Integrity:** identify two operations that must not both succeed. If binding a Connection
  and deleting its Identity must exclude each other, putting the authoritative records in one
  transaction can replace a claim and its repair protocol. Separate processes can use that
  database with different roles.
- **Availability:** name an operation that must keep working through a specific failure. Replicas
  can cover a normal rolling restart if versions interoperate, schema changes are compatible
  and in-flight work can drain or resume. They do not isolate a bad release on every replica
  or a shared dependency that is down. A separate deployment helps only if the surviving
  operation can actually proceed without the failed component.
- **Optional features:** try running with the feature disabled, without its credentials,
  listeners or startup dependencies. If that works in the same binary, optionality alone
  calls for no additional deployment.

## Simplifications to review next

1. **Let retiring an Identity revoke its authority while preserving attribution.** For example, an
   operator retiring a compromised builder should be able to revoke its access while its MCP client is
   offline. Keep the original UID on its Connections, Sessions and receipts. Refuse further use of
   that UID, including after the name is reused. That would remove claim registration, release and
   repair for references whose only purpose is to block deletion. It also means a live agent can
   lose access mid-turn. This needs an operator decision and an inventory of name-following grants
   and workload credentials before removing claims. It changes which records need a common transaction.
   [Identity claims](#when-is-a-distributed-identity-claim-worth-keeping) · [Revocation bound](#proxy-revocation-requirement)
2. **Give a central Session an Environment only when its work needs one.** A central agent using
   inference and remote Actions should be able to accept its next input after a sampler roll with
   zero compute Environments. Today executor acquisition is lazy, yet Session creation requires a
   target. Start the design with that zero-Environment case. It forces precise answers for Identity,
   inbox delivery and tool availability without first designing a catalog of executor or harness
   objects. A native Session can still require the Environment hosting its harness.
   [Session model and prerequisites](session_environment_model.md#central-session-environment-independence)
3. **Retire duplicate Session tools one operation at a time.** Both `sessions/submit_input` and
   `orchestration_v1/submit_input` reach Dispatcher's command admission. The former delegates the
   caller's Identity. The latter uses the broker's authority after an Action decision. Start by
   mapping which callers still need the broker for this operation. Where the grants match, the
   MCP tool and CLI can use one contract with the same command ID and retry result. Keep the
   approval path for capabilities such as creating compute. This comparison can start without
   choosing a Session database.
   [Tool convergence in the DAG](task_dag.md#session_tool_surface_convergence_design--review-a-common-agentplane-tool-surface) · [Broker authority](../action_service/orchestration_v1/README.md)

## Which capabilities can run on their own?

| Use case                                                                                                                           | What the operator needs                                                                       | What they should be able to omit                                                          |
| ---------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| **Actions over MCP.** An external client submits an Action over an authenticated Connection.                                       | Identity, bound approval policy, Action execution and a record of the decision and outcome.   | Egress proxy and its CA, hosted Sandbox or Session, central sampler and Session History.  |
| **Central sampler.** Roll a sampler replica during a Session, then send another input.                                             | Durable Session and sampler state, a model provider, and an executor when the work needs one. | A native Codex or Claude Code harness.                                                    |
| **Managed compute.** Run Codex or Claude Code in a hosted Environment while a backend rolls.                                       | The native harness, its Environment and the services it actually calls.                       | The central sampler and an external MCP Connection.                                       |
| **Egress for OpenClaw.** An independently hosted workload uses Agentplane for network access and upstream credential substitution. | Workload authentication, Identity, bound egress rules and the proxy.                          | Kubernetes, MCP, Actions, hosted Sandbox or Session, central sampler and Session History. |

These are design checks. For instance, would an Actions-only installation start with the proxy
disabled and no proxy configuration? A hosted harness using host-provided networking, or running
offline when its model permits, is a further case to explore.
[MCP edge](../mcp_edge/README.md) · [Egress proxy](../egress/README.md)

### Where a test can already omit the API server

PolicyService can serve its PostgreSQL catalog with Kubernetes reconciliation disabled. An
external MCP client can submit and complete an auto-approved remote Action in this mode.
This workflow has an integration test with no Kubernetes API server. Operations that depend
on cluster evidence, such as checking a Sandbox UID, still need a cluster.
[Catalog mode](https://github.com/agentydragon/ducktape/pull/21809) · [External MCP integration test](https://github.com/agentydragon/ducktape/pull/21828)

The policy reader tests on `devel` run the production PolicyService RPC implementation with
PostgreSQL. They exercise policy watches without starting a Kubernetes API server. The same
approach passed the Actions admission informer tests in PR #21770. The informer receives
Identities, policy sets and bindings through PolicyService. Its namespace isolation, watch
failure and binding status assertions run without creating Kubernetes Namespaces. The nearby
egress informer suite exercises Kubernetes Secret watches and REST failures.
[Policy reader fixture](https://github.com/agentydragon/ducktape/blob/de91e2016baec8e1448f2e1ca991f7d827cf2df3/agentplane/policy/reader/fixture_test.go) · [Actions fixture change](https://github.com/agentydragon/ducktape/pull/21770) · [Passing test](https://app.buildbuddy.io/invocation/efa9e727-1a32-441d-b165-e1a642e95fc6)

For each `k3s` or `envtest` scenario, identify the operation that needs Kubernetes. A watch between
two Agentplane services can be exercised with local processes or containers. Checking that a grant
produces a real RoleBinding, a Pod mounts its credential, or routing survives a Kubernetes rollout
needs the corresponding Kubernetes components. A lighter component test proves the behavior of
that path. Running a whole installation without a cluster is a separate acceptance check.

## Service and database review checklist

For each entry, record two decisions as the review progresses.

1. **Data.** Which records does it own, where should they live, and what must commit or be deleted together? Identify any copies that can be rebuilt.
2. **Process.** Which responsibilities belong in the same binary? Which need their own running service, permissions or failure boundary? What can the operator omit?

“Inventoried” means this review names the boundary and a question. “Discussed” means it compares
options. “Decision recorded” means the text settles at least one part of the boundary. “Deferred”
marks a parked or proposed feature. Implementation progress is tracked [separately](#agreed-work-still-pending). Check an
entry when both decisions and their reasons are recorded. An open box can contain a settled
storage decision and an open deployment question, as with policy.
[Service map](../docs/system_overview.md#system-overview)

### Services with a PostgreSQL database

Staging configures nine logical databases on one CloudNativePG cluster. The names below are
database names. Sharing the cluster alone does not give two databases a common transaction.
[Database catalog](../../cluster/cdk8s/agentplane/service_database.py) · [Cluster and role configuration](../../cluster/cdk8s/agentplane/database.py)

- [ ] **Policy Controller / PolicyService — `policy`.** _Decision recorded._ The implementation on `devel` stores Identities, claims, policy sets and bindings in one database. Creating a grant can check the live Identity atomically, and deleting an Identity can remove its owned grants. The same process serves the policy API and, on the elected leader, reconciles Kubernetes access. [Worker placement remains open](#who-owns-requests-for-kubernetes-accounts-and-access).
- [ ] **Actions — `actions`.** _Decision recorded._ Actions owns the accepted request and its outcome even after the submitting MCP Connection closes. Which writes belong in the approval transaction? Which executors need their own process or credentials? [Action boxes and Environments](#could-an-action-box-be-an-execution-only-environment)
- [ ] **MCP edge — `mcp_edge`.** _Discussed._ External Connections, enrollment and OAuth client, authorization and token records. Should the public listener and Connection authority share a process or database with Actions?
- [ ] **Egress proxy — `egress`.** _Decision recorded._ Admission decision logs live here. Rules and grants come from policy, and upstream credential references resolve to secret material. Agentplane owns the [credential definitions](#where-does-an-egress-credential-get-its-value). The proxy writes and [serves its decision history](#what-happens-if-the-proxy-cannot-record-a-decision). [Proxy placement](#where-should-the-proxy-run)
- [ ] **Sessions / Session Dispatcher — `session_dispatcher`.** _Discussed._ Session identity and placement, commands, delivery leases, mailbox and acknowledgements. Which of these must share the Session's creation and deletion transaction?
- [ ] **Notifications — `notifications`.** _Inventoried._ Subscriptions, source receipts, progress and delivery work. Where should subscription lifetime meet the Dispatcher-owned mailbox? Should source ingestion run independently of message delivery?
- [ ] **History Service — `sandbox_service`.** _Discussed._ Retained events, settlements and derived Thread views. Which data needs durable retention, which can be rebuilt, and when should a deployment need History at all?
- [ ] **Central sampler — `central_sampler`.** _Discussed._ Provider continuation, commands, leases and journal outbox. Which state must survive to resume sampling, and what belongs to the Session as a whole? Preserve the option to run native harnesses without the sampler.
- [ ] **Integration app — `app`.** _Inventoried._ Thread titles and archive flags, operator browser sessions and UI acknowledgements. Launch presets come from app configuration. Which data is specific to the UI? If a backend needs a record, who should own it when the app is absent?
      The Sandbox launch form also has an open design question about how to show and edit the selected Identity’s grants. [Frontend TODO](../app/frontend/TODO.md#identity-grants-in-the-sandbox-launch-form)

### Environment execution, networking and provisioning

- [ ] **Environments and Sandbox Controller.** _Decision recorded._ One binary serves EnvironmentService, Runtime proxy, HarnessHost and Executor routes and reconciles Sandboxes. Consider [how to represent an Environment across backends](#what-is-an-environment-across-backends). Review templates, placement, observed Pod/VM state and replica-local routing separately. Which need Kubernetes, and which belong in an environment-independent API?
- [ ] **Environment Runtime and native harnesses.** _Inventoried._ The environment holds Runtime state, per-Session SQLite journals, harness continuation and workspace files on its state and workspace volumes. Which must stay near the process, survive suspension or be removable independently?
- [ ] **Execution service and VM backends.** _Inventoried._ Runtime exposes process and filesystem operations. Pod executor companions, guest services and Firecracker host/guest helpers have different access to processes and disks. Where should the isolation boundary be for each backend?
- [ ] **Egress sidecar and relay.** _Discussed._ Pod sidecars, VM launcher relays and the standing `haku-ci-egress` relay present workload credentials and route traffic to central egress. Which pieces need to live beside a workload or outside a guest?
- [ ] **Kubernetes credentials and grants.** _Decision recorded._ Account requests, grants, role sets and [egress credential definitions](#where-does-an-egress-credential-get-its-value) live in the policy database. Workload credential registrations will move there under PolicyService. Which reconciliation workers should share its process and privileges? [Credential migration](#where-does-workload-registration-end-and-provisioning-begin)
- [ ] **Agentplane Crossplane provider.** _Decision recorded._ Keep the Git-authored Identity declaration. The provider reconciles through the Identity API and reports status in Kubernetes. Which objects benefit from this optional writer, and which state does Agentplane need when it is absent?
- [ ] **LLM ingress.** _Decision recorded._ Move inference handling into the central proxy. Which Identities may spend through the gateway is still open. [Decision and cutover](#should-llm-ingress-run-in-the-central-egress-proxy)

### UI, replication and optional components

- [ ] **Frontend.** _Inventoried._ The static web frontend ships separately from the integration API. Which browser state is disposable, and should the frontend be served by the app binary or deployed separately?
- [ ] **Agent CLI.** _Inventoried._ The CLI calls backend services directly. Which local configuration does it need, and which operations must work with the integration app absent?
- [ ] **Electric.** _Inventoried._ The replication service reads History's PostgreSQL projections and keeps a local shape cache for browser sync. Should browser delivery be independently deployable, and which state can be regenerated after a restart?
- [ ] **Git index (parked).** _Deferred._ This standalone service keeps a bare clone and a PostgreSQL/pgvector index per repository. If revived, what would justify coupling its rebuildable search data or worker to the control plane? [Git index](../x/indexing/README.md)
- [ ] **Authored conversations (proposed).** _Deferred._ If built, who owns a thread another Session can take over, and does it need a separate service or store? [Session deletion](#delete-one-session-by-id)

For each entry, also account for external systems it needs. Git and Flux supply desired
configuration, cert-manager and trust-manager supply certificates and trust bundles, and LiteLLM
or model providers serve inference. Database backups, volumes and telemetry have their own
retention and operating costs. Record which deployments need each dependency when deciding placement.

## Boundaries discussed so far

[PolicySets and PolicyBindings moved to PostgreSQL in #21170](https://github.com/agentydragon/ducktape/pull/21170).
Crossplane recreates Git-authored declarations through ordinary PolicyService CRUD; Kubernetes
holds the managed resources and their reconciliation status. Existing PostgreSQL Identity records
retained their UIDs. [#21211](https://github.com/agentydragon/ducktape/pull/21211) removed the native
Identity CRD from GitOps, and [#21213](https://github.com/agentydragon/ducktape/pull/21213) retired
native policy backends from the tests.

### Who owns requests for Kubernetes accounts and access?

[The account and grant migration](https://github.com/agentydragon/ducktape/pull/21212) moved
`ManagedServiceAccount`, `ServiceAccountGrant` and `KubernetesRoleSet` intent to PostgreSQL.
Crossplane writes the Git declarations through PolicyService; staging retired the three native
CRDs after verifying the replacement grants. The records describe an account Agentplane should manage, the
roles to grant it and where those roles apply. For example, granting an agent log access in one
namespace asks Agentplane to maintain a ServiceAccount and a RoleBinding in the target cluster.
Kubernetes owns those native objects and enforces the resulting access.

The same distinction would apply if Agentplane provisioned an account and group membership in
a directory service: Agentplane would store the request and call the directory's API to fulfill
it. This does not require choosing a common schema for different systems. Crossplane managed resources
will create the Git-authored accounts, role sets and grants through the same Agentplane API as
other callers. Start with fresh PostgreSQL records: the cutover can discard legacy CRs and
their UIDs. Grants that existed only as ad hoc CRs disappear; remove any derived access that
no surviving grant authorizes.

Cut over all three kinds together: stop legacy writes before switching readers and writers to
PostgreSQL, including during a rolling deployment. Once switched, Agentplane has no Kubernetes
fallback for those records. The rollout is complete when the Crossplane declarations have
reconciled, the target accounts still have the intended access, and live discovery no longer
serves the three legacy CRDs. Removing the old definitions from Git alone cannot establish
that last condition because the CRD Kustomization disables pruning.

Recording or revoking a grant and changing a target cluster take separate commits. If the
cluster is unreachable at expiry, Agentplane can record that the grant expired while the
RoleBinding still allows access. The worker needs to retry removing it and distinguish pending
cleanup from confirmed removal. Keeping the worker with PolicyService saves a deployment;
separating it would let the API run without Kubernetes RBAC or during a worker rollout. The
storage direction leaves that process decision open.

### What is an Environment across backends?

An **Environment** is the durable target a Session selects. Its registration holds its UID,
name and acting Identity binding. A Session can select it before a runtime connects and keep
targeting the same UID after the runtime disconnects or restarts.
The runtime reports readiness when it attaches. A request to start or stop compute is optional.
A locally started process should be able to attach without a Kubernetes object.

**Storage direction agreed, December 2.** Today the Kubernetes `Sandbox` CR is authoritative.
The durable record that replaces it will live in an Agentplane database, including for Environments
whose compute runs on Kubernetes. Kubernetes will still own the concrete Pods or VMs and report
their state. A Crossplane declaration could let GitOps operators manage an Environment through
the Agentplane API.

**Open design question.** Which parts need their own records? For example, an optional field on
the Environment could express the desire to run managed compute. Giving a provisioning request
its own ID would let a caller refer to an earlier request after a new one supersedes it. Do we
need that operation? Similarly, readiness can be learned from a reconnecting runtime. Which
attachment facts must a replacement replica remember to avoid routing commands to a stale runtime?
The answers inform the API, table layout and owning service.

**Before migrating the Sandbox record.** Preserve the existing Environment UID. Dispatcher uses it
for Session placement and queued work, and History stores it with the Session. Inventory the
controller owner references on managed Pods, VMs and PVCs before retiring the CR. The controller
currently seals Sessions and handles workload teardown before releasing its finalizer. A database
import should first verify that each existing UID and acting Identity binding can be represented
while the native writer is still authoritative.
[Dispatcher inventory](https://github.com/agentydragon/ducktape/blob/360b627535a581f8182bde1c9f9a0d362c7825bf/agentplane/session_dispatcher/internal/sandboxinventory/sandbox_kubernetes.go) · [Controller teardown](https://github.com/agentydragon/ducktape/blob/360b627535a581f8182bde1c9f9a0d362c7825bf/agentplane/environments/internal/controller/controller.go) · [PVC ownership](https://github.com/agentydragon/ducktape/blob/360b627535a581f8182bde1c9f9a0d362c7825bf/agentplane/environments/internal/controller/claim.go)

The Identity deletion rule affects database placement. If an existing Environment must block
deletion, an Environments-owned table in the policy database could enforce that reference in one
transaction. Separate databases would need a claim and repair protocol to enforce the same rule.
If deletion may revoke the binding while the Environment keeps its UID for attribution, the
reference has a different lifetime. Settle that behavior before choosing the constraint.
[Identity deletion choices](#what-does-an-identity-reference-mean-after-deletion-and-recreation)

Consider two ways the same Environment could become available. In one, Agentplane is asked
to keep it running; a provisioner creates the Pod or container. In the other, an operator
registers the Environment, obtains a workload credential and starts the runtime locally.
The runtime authenticates and reports ready for commands in either case. Docker could be
used either way: the important distinction is who is responsible for starting it.

Distinguish the durable Environment registration (which Environment Sessions address), the
credential binding (which peer may attach to that UID), the current runtime attachment
(which instance is reachable and ready), and optional provisioning intent (what to create
or stop and which backend object fulfills it). These have different lifetimes: a certificate
can rotate without changing the Environment, and a runtime can disconnect without its process
having exited. For an externally started runtime, report that it is unreachable and await
reconnection. Only a provisioner that owns a running-state request should consider creating
a replacement, after checking the substrate. This distinction need not imply separate services.

If we add a Crossplane declaration, start with existence and configuration. Leave suspend and
resume to lifecycle operations; a later Git reconciliation should leave an operator-suspended
Environment suspended. A successful resume request and an Environment ready for a Session are
distinct observations regardless of backend.

#### Sketch: two ways to start an Environment

The rows illustrate responsibilities in two example workflows. They can share API objects,
tables and services. The operator registers an Environment once. Sessions target its UID even
when there is no runtime connected. [Environment design task](task_dag.md#sandbox_record_db--design-the-database-records-that-replace-the-durable-sandbox-record)

| Concept                         | Example fields                                                                                            | Source of truth                                                                |
| ------------------------------- | --------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------ |
| Environment                     | UID, display name, acting Identity UID; derived availability and current attachment                       | Operator chooses the binding; availability follows the attachment.             |
| Runtime credential registration | Environment UID, authorized SPIFFE subject, trust domain, revoked state                                   | Agentplane authorizes attachment; an issuer issues and renews the certificate. |
| Runtime attachment              | Environment UID, runtime instance ID, attachment generation, last seen, command readiness, capabilities   | Runtime reports readiness; Agentplane observes connection loss.                |
| Provisioning request (optional) | Environment UID, backend, template or image, desired running state; observed backend object UID and phase | Operator requests lifecycle changes; provisioner reports what it observes.     |
| Backend object (when managed)   | Pod UID and phase, or container ID and state                                                              | Kubernetes or Docker owns the concrete instance.                               |
| Session                         | Session UID, target Environment UID                                                                       | Dispatch resolves the current attachment when it needs to deliver a command.   |

For workload calls to Agentplane services, including the egress proxy, verify the peer's
SVID and resolve its SPIFFE subject through the active credential registration. That
registration identifies the Environment and the acting Identity UID it was issued for.
Authorize the request using that Identity's current policy. For example, the runtime for
`local-dev` can use a GitHub credential only where its acting Identity has a matching grant.
On rebind, refuse credentials from the previous binding; an old runtime must not acquire the
new Identity's grants merely because the Environment UID stayed the same.

A replacement process qualifies as a successor when it proves possession of the private key
for a valid SVID authorized by the Environment's current credential registration. Certificate
renewal need not preserve the old certificate serial number. Two processes can both satisfy
this check; authentication alone does not choose a command destination. One option is to
make the most recently accepted attachment current and fence its predecessor by generation.
A command already delivered to the old attachment can still have an unknown outcome.

- **Managed Pod:** register `build-box` (UID `env-17`) and authorize its runtime credential.
  A provisioning request for `env-17` asks Kubernetes to run the build image. The provisioner
  reports Pod `pod-81` running. Availability is still `AwaitingRuntime` until authenticated
  instance `rt-9` attaches and reports ready. A replacement Pod gets a new Pod UID and
  runtime instance; the Environment UID remains `env-17`.
- **Local process:** register `local-dev` (UID `env-24`) and authorize its runtime credential.
  Availability is `AwaitingRuntime`; there is no provisioning request. The operator starts
  the process, which attaches as `rt-3` and reports ready. If it disconnects, availability
  becomes `Unreachable`. Agentplane can keep the Session targeted at `env-24` without
  promising to start a new process or replay a command with an unknown outcome.

#### Which target does a caller need for a command or a turn?

A hosted harness runs the agent loop for a **Session**. For example, one Codex app-server can
host several Sessions, while Claude Code runs a process per Session. An execution backend runs
commands and handles files in an **Environment**. Agentplane's native executor and upstream
`codex exec-server` are implementations. A hosted Codex Session can use a separate executor.
An external MCP agent can want a shell even though its conversation runs entirely elsewhere.
[Session runtime model](session_runtime_model.md#role-boundaries-and-routing) · [Execution backends](../env/runtime/execution/README.md#backend-configuration)

Runtime already distinguishes these. Dispatcher delivers Session commands through `HarnessHost`.
Runtime reports harness process IDs and their hosted Sessions in operator diagnostics. The typed
`Executor` returns an execution-session ID and scopes process handles to an executor incarnation.
A backend restart can invalidate a process handle while the Session still targets the same
Environment UID. Retrying a command with an unknown outcome can run it twice.
[HarnessHost status](../harness_host/README.md#session-status) · [Executor contract](../env/runtime/execution/executor.proto)

**Decision for the initial API.** A caller addresses a shell command to an Environment UID.
Runtime selects the execution backend. For example, an MCP agent running a build supplies the
same Environment UID whether Runtime uses the native executor or `codex exec-server`.
There is currently no use case for choosing an executor within that Environment. Revisit a
public executor resource if a caller needs to select or authorize one independently. An
Environment can advertise the operations it supports so callers can discover where to run a build.

A turn is addressed to a Session UID. Two Sessions sharing a Codex app-server can already
receive input independently. Harness placement and process diagnostics remain open for review.
[Harness placement decision](task_dag.md#runner_harness_objects_design--decide-process-diagnostics-and-placement-policy)

#### Could an Action box be an execution-only Environment?

Today `sandbox/create` starts a plain Pod from an offered template for the requesting Identity.
`sandbox/exec` runs a bounded script through Kubernetes `pods/exec`. Actions checks its box labels
and the caller's Identity UID. A hosted Environment has a separate inventory and creation path.
Its Executor proxy admits configured service peers. The runtime-model plan already proposes shared
provisioning where the contracts match, and the freezer records eventual convergence.
[Action box contract](../action_service/sandbox/README.md) · [Executor proxy authorization](../environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization) · [Convergence proposal](task_freezer.md#sandbox_box_convergence--sandboxes-and-action-boxes-as-one-object-type)

Consider an MCP agent asking for a disposable build Environment. The user approves a create
Action showing the template, resources, acting Identity and any grants being requested. Actions
owns the decision and outcome. Environments could fulfill the approved request once, return the
Environment UID, and report when it can execute. The agent could then run a bounded build there
without creating a hosted Session, a harness state volume or a second compute inventory. The
existing `orchestration_v1/launch_sandbox` already calls EnvironmentService after a launch
decision. An incremental option is to offer the existing Pod exec backend behind a common
Environment interface. It could keep boxes lightweight while preserving bounded command results,
output limits, disposal and uncertain outcomes.
[Launch Action](../action_service/orchestration_v1/README.md#the-contract) · [Box tool surface](../action_service/sandbox/README.md#tool-surface)

#### Who can run commands in an Environment?

**Decision.** Command approval follows the Environment's current acting Identity. If an MCP
client acts as X and requests a shell command in a build Environment bound to X, the command
is automatically approved, whatever the script contains. A hosted or centrally sampled agent
acting as X gets the same authority. The command runs with the Environment's existing OS
permissions and X's current grants for egress, external credentials and Kubernetes access.

Match the effective caller's Identity UID to the Environment's current binding when admitting
execution, including when dispatching a queued Action. If the operator rebinds that same
Environment to Y, X loses same-Identity exec access and Y gains it. Refuse a queued command
from X in that case. Recreating an Identity under the same name also gives it a new UID.
Creating an Environment can still require operator approval. Resume, deletion, rebind and Session placement each have
their own authorization.

Dispatcher already rechecks the Session's recorded execution Identity UID before delivering a
queued Session command. A changed binding fails the command with `execution_identity_changed`.
For a standalone shell call, the current `sandbox/exec` Action targets an Action box. A future
Environment exec API can take the Environment UID and use its binding to select the backend.
[Dispatcher delivery](https://github.com/agentydragon/ducktape/blob/360b627535a581f8182bde1c9f9a0d362c7825bf/agentplane/session_dispatcher/dispatcher/delivery.go#L420) · [Action box tools](../action_service/sandbox/README.md#tool-surface)

Today command-box Actions use Action auto-approval policy. The shared design could expose exec
through Actions or directly through Environments. Either route must implement the same binding
check without a per-script prompt.
[Environment authority](../docs/adr_environment_rules.md#decisions) · [Launch and delegation policy](task_dag.md#agent_launch_policy_design--sandbox-launch-and-delegation-policy)

### Who owns an Action submitted through an MCP Connection?

**Decision:** once Actions accepts a request from the MCP edge under an authenticated Identity,
that Identity is the submitter. Disconnecting or revoking the Connection prevents further use
of that connection but leaves the accepted request eligible for approval and execution under
the same rules as other requests from that Identity. Retain the Identity UID on the request;
the Connection can be recorded as its origin without looking it up again to approve the Action.

**Process boundary under review.** Today Actions trusts the MCP edge to name the submitting
Identity. When an approved Action calls Dispatcher for that Identity, Dispatcher in turn trusts
Actions. Bringing MCP authentication and Action admission together would remove the first
delegation grant. The preference for fewer delegators weighs in favor of that design. A reason
to keep the public listener separate is that it can submit requests without the database
privileges to write approval decisions or the credentials to execute Actions. Could a process
that owns both MCP authentication and Action admission keep that same limit?

Database placement is a separate question. If the edge disconnects before it receives a
receipt, Actions can resolve a retry using the submission key in its own database. No
Connection update has to commit alongside acceptance today. A one-use Connection grant that
had to be consumed when accepting an Action would change that analysis.

### What does an Identity reference mean after deletion and recreation?

Today [PolicyService](../policy/v1/policy_service.proto) looks up an Identity by name but asks
for its UID on delete and grant. [ConnectionService](../mcp_edge/api/connection/connection_service.proto)
gets a Connection by UUID; rebinding checks both the Connection version and the target Identity.
These checks protect different things: a UID distinguishes successive holders of a name, and
a version distinguishes edits to the same object.

Proposed convention: use a name for discovery, pin an immutable UID when recording consent,
granting authority or attributing past work, and make any reference intended to follow a
reusable name explicit. For example, if an operator deletes and recreates an Identity named
`builder`, an old Connection should never start acting as the new Identity without a rebind.
A stale delete issued for the old UID must leave the new record alone.

Name reuse and deletion policy are separate decisions. For each reference in the
[ownership inventory](identity_ownership.md), distinguish live authority, owned state and
historical attribution. Compare two consistent rules for live authority: refuse deletion
until references are released, or allow deletion and refuse further use of the deleted UID.
Owned grants can be removed with their owner; history can retain the old UID under either
rule. Settle this contract across components before deciding which need shared storage.

### When is a distributed Identity claim worth keeping?

If deletion blocks, put the authoritative facts that block it within reach of one transaction
where practical. For a Session that might be its Identity UID and whether the Session is open.
Its transcript can retain the UID as attribution without participating in the delete check.
One service can own bind, close and delete operations while other processes call it.

Consider an external claim only for a consumer whose state needs a separate owner and whose
live reference must prevent deletion. If release fails after an unbind commits, deletion stays
blocked until repair; if registration fails, the consumer must decline the new binding. Compare
that cost with moving the authoritative relationship or letting deletion revoke further use
of the old UID. The review has not selected a deletion rule yet.

One option for an external consumer is a Kubernetes-style finalizer per service and Identity
UID. The edge would hold its marker before committing a bind. A delete request would mark
the Identity as deleting, refuse new binds and wait for the marker to clear. If the last
Connection unbinds while PolicyService is down, the edge can later reconcile from its own
records and remove its marker. The current per-Connection claim sync also repairs lost releases.

Removing a shared marker requires coordinating the check for zero bindings with in-flight
binds across edge replicas. Otherwise a reconciler can see zero, then clear the marker just
as another replica commits a bind. A durable pending bind counts until it commits or is
abandoned. A finalizer delays physical removal; whether existing Connections keep authority
during deletion and whether the edge should unbind them are separate product choices.

### Could Connection bindings replace their Identity claims?

A Connection's bound Identity UID and its claim in PolicyService describe the same relationship
in two databases. Binding registers the claim before committing the Connection; unbinding
releases it after commit. A periodic sync repairs discrepancies if the edge stops between
writes. The Connection needs this protocol only while a binding must prevent Identity deletion.

Consider keeping the authoritative Connection-to-Identity binding alongside the Identity.
Binding and deletion could lock the same Identity row: a bind requires a live UID, and deletion
checks for bindings before marking the Identity deleted. One operation then wins even when they
race. The binding itself supplies the deletion check. This could retire claim registration,
release and sync for the MCP edge. Before moving only that record, check how enrollment and
rebind commit today so the move does not recreate a two-database protocol on the edge side.
The public listener can remain a separate process with narrow API permissions.

If Connections and Identities share a database, give the edge its own database role. A narrow
view of live Identity names and UIDs could serve both its picker and exact UID checks. During
enrollment the edge could commit consent and the binding together, using a database operation
that serializes with Identity deletion. A plain read followed by a separate write is not
sufficient: the Identity might be deleted between them. Keep Identity creation and deletion
with their owner; the edge needs neither privilege. This would replace its Identity lookup,
watch and Connection claim RPCs while leaving its ActionService calls intact. The tradeoff is
that changes to the database interface must support the edge versions running during rollout.

### Which Identity dependencies justify sharing a database?

Identity consumers already depend on PolicyService. A proxy checking whether an Identity is
live can look it up or watch for changes. Reading the same PostgreSQL database directly could
avoid an RPC or maintaining a local view, at the cost of coupling the reader to the database
schema and availability. The revocation bound sets how fresh the answer must be.

Session creation shows a stronger reason to share storage. With Identity claims enabled,
Dispatcher registers a claim before committing a Session and must account for a failed commit.
If an open Session should block Identity deletion, storing its open state and Identity
reference in the Identity database could enforce that rule in one transaction. If a Session
may outlive its Identity and lose access, that rule falls away. Neither choice requires its
transcript to share the database. Running components in one process is a further decision about
deployment cost and privileges.
[Dispatcher Identity claims](../session_dispatcher/dispatcher/SPEC.md#identity-claims)

### Delete one Session by ID

Today this operation would reach across several owners, including a native harness's storage in
its Sandbox or the central sampler's PostgreSQL database. If one owner is offline halfway through
deletion, what can the operator rely on, and who finishes cleanup? Use that operation to judge
whether grouping Session records would simplify their lifetime.
[Dispatcher](../session_dispatcher/README.md) · [Notifications](../notification_service/README.md) · [Central sampler](../sampler/README.md)

A future Session might pick up an authored conversation after the Session that worked on it is
deleted. That thread would likely be much smaller than a full transcript because it could omit
routine tool calls and output. Its lifetime and whether raw History can be optional are open
questions. Deletion of today's scattered Session records can be designed independently.
[Authored conversations](../x/authored_conversation/README.md)

### Where does an egress credential get its value?

[#21275](https://github.com/agentydragon/ducktape/pull/21275) moved credential definitions to
PostgreSQL. Crossplane writes static definitions through PolicyService; the managed-account
controller creates and revokes each account's definition and PolicySet together. Kubernetes
still holds the referenced Secrets. Staging serves requests through the upgraded proxy: an
existing Sandbox used GitHub, BuildBuddy and its scoped Kubernetes access after rollout.
[#21474](https://github.com/agentydragon/ducktape/pull/21474) retired the native CRD from Git.
Staging had all 26 declared Crossplane definitions Ready and Synced. After Flux reconciled,
the native kind had no instances cluster-wide and its CRD was deleted. Kubernetes discovery
then served only the Crossplane credential kind, and the same Sandbox retained credentialed access.

Use the OpenClaw workload without a Kubernetes cluster as a design check: adding another
source later should require no changes to workload grants or to how the workload uses the
proxy. Kubernetes Secrets can be the only static secret source we implement for now. A future
source might resolve an ID to a secret held by Agentplane in PostgreSQL; the review neither
requires that store nor selects it over an external secret store.

## What happens if the proxy cannot record a decision?

[#21216](https://github.com/agentydragon/ducktape/pull/21216) made the proxy wait for a
confirmed PostgreSQL admission record before forwarding. A failed or ambiguous commit refuses
the request, and a proxy that cannot write history reports itself unready.

The record describes admission. A proxy can crash after the commit and before forwarding,
so the record alone cannot establish that the upstream received the request. Preserve the
option of an explicitly configured history-off mode for a future installation. There is no
requirement to build that mode now or to enter it automatically during an outage.

Keep `ListDecisions` and `WatchDecisions` on the proxy. It owns the records, their retention
and the API that explains them. If every proxy replica is down, history queries can wait
until one recovers. Revisit that tradeoff if a concrete use case requires independent reads.

## Where should the proxy run?

**Open.** An optional listener in the Identity and policy process would save a deployment and
service identity. A separate proxy process could read grants and write decision logs while only
the control plane can change grants. Both could ship in the same binary. Either layout must
support Actions over MCP with the proxy disabled.

With credential definitions in the policy database, a grant naming a credential could be checked against its definition in the
same transaction. That argument concerns how grants are written. Forwarding a request only
needs the effective grant and a way to resolve its credential. If the proxy runs separately,
its identity can be allowed to resolve credentials without being able to change their
definitions or grant access to a new destination. If both run in one process, code handling
workload traffic shares the process privileges of the policy writer. Prefer a proxy process with its own restricted identity: it handles traffic from workloads,
and a fault in request handling should not give it the authority to rewrite the rules it
enforces. The proxy and policy writer can still share a binary if each runs with only the
credentials for its role.

### Should LLM ingress run in the central egress proxy?

**Decision.** Move the LLM ingress handler into the central egress proxy process. The proxy may
hold the LiteLLM virtual key and present it to the configured LiteLLM upstream on a caller's behalf.
Run one gateway deployment where both features are enabled. An egress-only installation should start
without a model key or catalog. A central sampler that needs only inference should be able to
start the gateway without an interception CA or an egress history database. Keep LiteLLM in
charge of provider routing and budgets. Keep ModelConfig and the Codex catalog beside the
inference handler for now. Both can answer from local configuration during a LiteLLM outage.
[LLM ingress](../llm_ingress/README.md) · [ModelConfig](../llm_ingress/v1/model_config.proto)

**Landed on `devel`.** The egress binary can now serve egress alone, inference alone, or both
listeners in one process. The first PR changed the binary and its tests. Routing existing
Sessions to that process is a later rollout step. In combined mode, startup still runs the
egress history migrations before opening either listener. The database outage check below
therefore starts with an already-serving replica.
[Serving capability PR](https://github.com/agentydragon/ducktape/pull/21793) · [Opt-in endpoint PR](https://github.com/agentydragon/ducktape/pull/21805)

**Proposed grant.** Today any live workload Identity may use the ingress's LiteLLM key. Give
Identities the right to use funded inference through the existing PolicySet and PolicyBinding
mechanism. For example, an external agent can bring its own model and submit an Action over
MCP. An Identity with that permission alone should have no right to spend the operator's model
budget. The operator could later grant funded inference to the same Identity, then withdraw it
while the agent runs. Include this grant in the usual PolicySets bound to Identities that run
hosted or centrally sampled agents, so the first model call needs no separate approval. Check
the effective Identity on each model request. When the gateway observes revocation of the last
applicable grant or reaches its expiry, refuse new calls and
cancel active streams. The provider may already have billed for work when cancellation reaches it.
Staging's `litellm-cheap-experiments` credential already illustrates a grant to a budgeted,
model-limited key. Reuse policy storage and leave the rule's wire shape open.
[Staging grant](../../cluster/cdk8s/agentplane/egress.py) · [Revocation bound](#proxy-revocation-requirement)

**What the inference route does.** A hosted harness currently reaches ingress through an opaque
CONNECT. The inference endpoint authenticates the workload at the far end of TLS. The central
sampler calls the endpoint directly with its service SVID and typed delegation naming the
effective Identity and Session. Preserve both authentication paths. Ordinary credential
substitution cannot establish which Session made the call. The route must discard caller-supplied attribution,
stamp verified claims, present the key only to its configured LiteLLM upstream, and stream
provider-native responses to the caller. A sampler's delegation applies only on that route.
[Caller and attribution contract](../llm_ingress/README.md#trusted-central-session-attribution) · [Proxy routing](../egress/SPEC.md#decision)

**Cutover for running Sessions.** First bring up the combined gateway while the standalone
ingress still serves its clients. Keep the staging inference Service at
`llm-ingress.agentplane-staging.svc.cluster.local:8080` throughout cutover and rollback.
Hosted Codex uses the HTTP base URL with `/v1` through its sidecar. The sidecar opens a CONNECT
tunnel through the central forward proxy on `egress:8888`. The central sampler uses HTTPS
directly on the inference Service. The combined process serves the two ports on separate
listeners. Change the backend for the inference Service after validating the new listener.
[Service addresses](../../cluster/cdk8s/agentplane/llm_ingress.py) · [Forward proxy](../../cluster/cdk8s/agentplane/egress.py)

In an isolated deployment, start a hosted Session before
the switch and send it another turn afterward using its original address and TLS settings.
Exercise the direct sampler path as well. During a normal central egress roll, the retiring
replica may close existing CONNECT tunnels, including one carrying an inference stream.
Verify that a pre-existing hosted Session can reconnect through a healthy replica on its
original address and credentials and accept its next turn, both after cutover and after
routing back. Drain the standalone ingress before retiring it.

**Failure test for the merge.** Take down only the egress admission database with both features
enabled. An external request must be refused before forwarding. A direct sampler call with
healthy inference authorization should still stream a response. A hosted harness opening a
fresh CONNECT takes the egress admission path today and would still be refused there. Exercise
these through the deployed service addresses because two ports on a Pod still share its readiness.
During a normal gateway roll, verify that an interrupted model stream leaves the Session able
to accept its next input without duplicating a model call whose outcome is unknown.
[Egress admission](#what-happens-if-the-proxy-cannot-record-a-decision) · [Session resilience](../docs/principles.md#components-roll-and-fail-independently)

**Process boundary.** Today the inference process has narrow network access. Moving its handler
into the proxy also gives that code access to the proxy's interception CA key and other upstream
credentials. A separate process preserves that isolation. Either deployment can use the existing
policy store for inference grants. [Ingress network policy](../../cluster/cdk8s/agentplane/llm_ingress.py)

### How should a sandbox sidecar reach Agentplane services?

Today a hosted harness calls the configured model URL. Its sidecar knows the inference
host and port and the exact SPIFFE identity to expect there. It asks central egress to
open a CONNECT tunnel to that address, then presents the sandbox certificate to the inference
listener through the tunnel. Central also lists the address as a permitted tunnel target
and records admission before dialing. Inference authorizes the model request. Actions and
Sessions have similar HTTP routes. For gRPC, the sidecar maps a local service prefix to
the destination. The chart already derives addresses from service references. The sidecar
reads its routes at startup.
[HTTP routes](../../cluster/cdk8s/agentplane/workload_routes.py) · [gRPC routes](../../cluster/cdk8s/agentplane/platform_routes.py) · [Tunnel targets](../../cluster/cdk8s/agentplane/chart.py) · [Tunnel admission](https://github.com/agentydragon/ducktape/blob/e4e6fb9440ab0d439b7795129041d2d605482cbb/agentplane/egress/internal/proxy/passthrough.go)

**Open question.** Should first-party HTTP routes live on each sandbox sidecar or on the
central egress proxy? The trust decision is whether central should be able to act as a
sandbox Identity when it calls another Agentplane service. Other things being equal, we
prefer to keep that authority out of central. It handles traffic from many sandboxes.
If Dispatcher trusted central's own credential to submit input as Identity X, a compromised
proxy could submit input to X's Session even if X had made no request.

We would also like central to be the only outbound hop a sandbox needs to reach. Central
could map stable service names to backend addresses and carry end-to-end mTLS. That would
let a backend move without a sidecar update while the destination still authenticates the
sandbox. Terminating the request at central changes who must vouch for the caller.

- **End-to-end mTLS through central.** Central looks up the logical name and opens a tunnel.
  The sidecar can verify the destination with one naming rule if service certificates carry
  the corresponding identity. Today the short name `sessions` maps to
  `spiffe://agentplane/session-dispatcher`. A common convention would require choosing
  canonical names or adding the logical DNS names to server certificates. The Dispatcher still
  sees the sandbox certificate. If a route points to the wrong service, the handshake fails.
- **Gateway terminates the workload request.** The sidecar authenticates central. Central
  authenticates the sandbox, looks up the logical name, verifies the backend certificate and
  originates the backend request. This is a reverse proxy for first-party calls. A successful
  CONNECT from today's opaque tunnel only confirms tunnel admission. On a new gateway-to-Sessions
  connection, the Dispatcher sees the gateway certificate. To authorize `SubmitInput` as the
  sandbox, it would need to accept the gateway as an actor for that method and verify the
  effective Identity and its current authority. The current Dispatcher delegation
  profile requires Action provenance. A gateway forwarding ordinary sandbox traffic has no
  Action receipt.
  [Dispatcher caller proof](../session_dispatcher/dispatcher/SPEC.md#caller-proof) · [Delegated authorization](../docs/delegated_authorization.md)

A mixed design is also open. For inference the combined process owns the handler and could pass
it the Identity authenticated on the sidecar connection. Sessions has a separate receiver that
can verify the sandbox itself. Would preserving that proof justify operating two kinds of route?
Compare each with using one rule throughout, including how an operator audits the caller and
how revocation reaches an open stream. Direct mTLS from a managed sandbox remains an alternative
if reachability during a central outage matters more than a single entry point. The local gRPC
listener also routes by method prefix. Moving HTTP routes alone leaves that table in the sidecar.
The current staged rollout preserves the hosted CONNECT path.

### Who can act for an Agentplane Identity today?

The staging configuration on `devel` grants three service identities explicit caller delegation.
Each presents its own service certificate. The receiver checks the actor, permitted method,
effective Identity UID and applicable resource permissions. The actor supplies the provenance.
These are configured trust relationships, not a live cluster audit.
[Delegated authorization](../docs/delegated_authorization.md) · [Staging configuration](https://github.com/agentydragon/ducktape/blob/221d2ea5c20ccfa881b7a6b9ed9126abd926a2a1/cluster/k8s/agentplane-staging/agentplane-staging.k8s.yaml)

- **MCP edge → Actions.** The edge resolves the external bearer to a live Connection grant and
  the Identity UID bound to that Connection. It sends the Connection and grant IDs on the
  permitted Action submission, receipt, cancellation, catalog and policy methods. Actions
  trusts the edge to check the Connection grant and applies its own caller and approval rules.
  [MCP caller proof](../mcp_edge/README.md#authority) · [Granted Action methods](https://github.com/agentydragon/ducktape/blob/221d2ea5c20ccfa881b7a6b9ed9126abd926a2a1/agentplane/action_service/cmd/main.go#L363-L412)
- **Central sampler → inference, History and Actions.** Dispatcher supplies the execution
  Identity at Session creation. The sampler retains it and supplies the Session ID. It can make attributed inference calls,
  push that Session's journal to History, and list Action groups, submit an Action and read or
  watch receipts. History checks the announced Session, Identity and journal kind. The sampler
  uses its own component authority for executor traffic.
  [Sampler caller proof](../sampler/SPEC.md#identity-and-admission) · [Inference attribution](../llm_ingress/README.md#trusted-central-session-attribution)
- **Actions → Dispatcher, Environments and History.** Caller-delegating executors use the
  Identity UID retained when Actions accepted the request, with its request and execution IDs.
  Grants cover specific Session command and receipt methods, Environment list/get/watch/resume
  and History reads. For `SubmitInput`, Dispatcher independently checks the Identity's right
  to the Session. An Action decision supplies no additional Session rights on this path.
  [Dispatcher methods](../../cluster/cdk8s/agentplane/runner_gateway_workload.py) · [Environment methods](../../cluster/cdk8s/agentplane/sandbox_controller.py) · [History methods](../../cluster/cdk8s/agentplane/history_service.py)

For example, an MCP caller can submit a Session Action. The edge vouches for the Connection
to Actions. Later, Actions vouches for the accepted request to Dispatcher, even if the MCP
client has disconnected. Each hop needs its own grant. A compromised delegator can assert
another live UID on its allowed methods, subject to the receiver's checks. A provenance ID
identifies a record. By itself it does not prove to the receiver that the named caller
authorized this request.

**Open question for the central sampler.** Should the sampler obtain a client certificate
for each execution Identity it acts for? Today it presents its own service certificate and
asserts the Session's recorded Identity. With a certificate for Identity X, what would entitle
the sampler to obtain or renew it, and which operations could it perform while holding the
key? How would a receiver distinguish the sampler from another caller acting as X and attribute
the call to the correct Session when two Sessions share X?

Related powers matter when reviewing this list. Runtime and the sidecar can use the workload
certificate for their bound Identity. The Sandbox Controller and Actions request workload
credentials for Sandboxes and Action boxes respectively, and the Policy Controller's issuer
and cert-manager provision them. Privileged orchestration and automatic wake use explicit
service authority. Central egress can use a granted upstream secret or impersonate an allowed
Kubernetes ServiceAccount at the target API server. Its current first-party CONNECT path
carries the sandbox's proof to Agentplane. It has no configured grant to assert that Identity
to Dispatcher. Review new grants against the concrete operation they enable, the source of
the UID, and what the receiver can verify if the actor is wrong.
[Credential issuance](../docs/workload_authentication.md#workloadcredentials) · [Orchestration broker](../action_service/orchestration_v1/README.md#the-contract) · [Wake authority](../environments/lifecycle/SPEC.md) · [Egress decisions](../egress/SPEC.md#decision)

### How should the proxy read policy?

The proxy watches Identities, PolicySets, PolicyBindings and credential definitions through
PolicyService. It resolves values from their sources, including Kubernetes Secrets, without
access to the policy database. The credential watch is restricted to the proxy service identity.
[PolicyService RPCs](../policy/v1/policy_service.proto) · [Proxy informer](../egress/internal/informer/informer.go)

### Should Agentplane provision egress access the way it provisions access to Kubernetes?

**Open question.** Today the egress proxy enforces Agentplane policy in the request path. It
watches grants, matches the caller to the destination and credential, and rechecks open traffic
when a grant changes or expires. Kubernetes access combines two mechanisms. A controller
reconciles desired accounts and grants into ServiceAccounts and RoleBindings in the target
cluster. On the proxied path, egress also checks whether the caller may use that account;
the Kubernetes API server authorizes the requested operation as the impersonated account.
[Kubernetes account provisioning](#who-owns-requests-for-kubernetes-accounts-and-access) ·
[Account impersonation and live revocation](../egress/SPEC.md)

One alternative is to treat egress as another system into which Agentplane provisions access.
Agentplane would record the desired grant. A controller would reconcile it into an egress-owned
Identity reference and rules describing which APIs that Identity can reach and which credentials
it may use. The proxy could store those records in its own database and enforce them locally.
This could let an independently deployed proxy operate without watching the Agentplane catalog
and give Agentplane one provisioning pattern for several targets. It would also introduce two
states that can disagree. The target's write contract, including whether the controller calls a
proxy API or writes tables directly, is part of the question.

For example, revoke an Identity's access to a credential while an authorized connection is open
and the controller cannot reach the proxy. What can the operator see before the proxy applies
the change? How long may the connection stay open? Can the proxy enforce a known expiry
locally and reject a delayed grant for a replaced Identity UID? Compare those answers, and the
cost of another store and reconciliation loop, with the current watch. The implementation and
database allocation remain open. [Shared revocation policy](#how-should-capability-revocation-work-across-services)

### What does binding readiness tell an operator?

[#21217](https://github.com/agentydragon/ducktape/pull/21217) removed the stored
`EgressReady` condition and the proxy's permission to report it. PolicyService computes
missing sets, invalid sets and surviving rules on request from one catalog snapshot and
streams them to the UI. A Crossplane declaration still reports its own reconciliation status.
Neither view proves that every replica has applied the catalog or that a referenced credential
works; the propagation tests exercise the proxy itself.

### How should capability revocation work across services?

An operator should be able to revoke a binding once. Each consumer should evaluate the
remaining grants for the same Identity UID and apply the same policy for known expiry,
propagation lag and loss of contact with PolicyService. Put the timing policy in configuration
so the operator can set it once. How consumers receive and enforce it is open.

Egress, Actions and the relevant controller operations could use the same code to decide
whether a grant is still effective. Shipping that code in one binary lets the roles use the
same implementation while running with separate credentials. Running the checks in one
process could also give them one policy watch and one view of its freshness per replica.
On that replica, a single binding update would reach both the egress and Action matchers.
Other replicas still have to receive the change. Weigh that benefit against the credentials
available to code handling sandbox traffic if it shares a process with a policy writer.

For example, suppose a binding permits egress to a host and auto-approves an Action. Revoke
it while a stream is open. Once the change takes effect, the proxy closes the stream if no
other grant permits it. A new Action request loses that binding's automatic approval and
follows the remaining approval rules. For an Action already approved and queued, distinguish
the recorded approval from any capability its executor still needs when it runs. Which
permissions must remain live through execution is a question for each Action's contract.

Where the Policy Controller reconciles access in a target cluster, it can record revocation
before it can remove a RoleBinding. If the cluster is unreachable, report cleanup as pending
and retry until removal is confirmed. A shared policy should make clear what Agentplane can
enforce locally and what still depends on the target. [Kubernetes grants](#who-owns-requests-for-kubernetes-accounts-and-access)

### Proxy revocation requirement

Egress replicas now re-evaluate open traffic when they observe an Identity or grant change and
when a binding reaches its known expiry. An idle Kubernetes watch can close without another
request from the client. An equivalent surviving grant keeps authorized traffic open. The proxy
tests exercise two replicas with configurable bounds of five seconds after a policy change and
two seconds after a known expiry. Worst-case propagation time in a deployment remains unmeasured.
[Live revocation](../egress/SPEC.md#live-revocation)

A 30-second cutoff is one candidate for the shared freshness policy if we need to guarantee
revocation within 30 seconds of commit. The bound during a partition remains open across
consumers. A proxy that loses its watch might miss a revocation committed through a healthy
replica. If another authoritative read can confirm its grants are current, traffic can continue.
If it cannot verify freshness, keeping traffic open trades away the bound. Time since the last
policy _change_ says nothing about freshness: unchanged grants can remain valid for days.
[Policy freshness decision](task_dag.md#policy_watch_freshness--decide-how-long-services-may-use-policy-after-losing-their-watch)

## Where does workload registration end and provisioning begin?

**Decision.** PolicyService will own `WorkloadCredential` registrations in its existing
PostgreSQL database. Egress, Actions, History and Notifications already depend on
PolicyService for Identities. Each receiver will continue to verify the caller's certificate over mTLS.
PolicyService will answer whether the credential in that certificate is currently accepted,
which Identity it represents and which Sandbox or runtime binding it proves. A verifier needs
read access. Binding a credential to an Identity grants authority to act as that Identity and
needs a separately authorized writer. The Kubernetes issuer can continue to request certificates
from cert-manager and deliver keys through Secrets.
[Workload authentication](../docs/workload_authentication.md#how-a-verifier-resolves-a-peer)

Egress, inference, Actions, History, Notifications, Session Dispatcher and EnvironmentService
use `ResolveWorkloadCredential` in staging. Notifications, the Session Dispatcher, Actions and
EnvironmentService have removed their direct Kubernetes authentication readers.
[Dispatcher cleanup](https://github.com/agentydragon/ducktape/pull/21906) ·
[Actions cleanup](https://github.com/agentydragon/ducktape/pull/21912) ·
[EnvironmentService cleanup](https://github.com/agentydragon/ducktape/pull/21910)

All three staging Egress replicas now run with the direct reader removed. An existing Sandbox
read its Rules as the original Identity, made a credentialed GitHub request and authenticated
to Kubernetes as its granted ServiceAccount. The Dispatcher admitted one new command to an
existing hosted Session. After all three replicas rolled to settings without the reader selector,
a fresh Rules call returned the same Identity and an existing Session completed a turn with its
earlier History intact. All three serving replicas now run the decoder that rejects the old
key. Flux removed the direct registration grants. Kubernetes now denies the Egress
ServiceAccount `get workloadcredentials` in `agentplane-staging`, `haku-ci` and
`haku-sandbox`. A fresh Rules call returned the original Identity, and the same Session
completed a turn started after pruning. Its earlier History was still readable. Egress
can still look up ServiceAccounts and watch credential Secrets.
[Egress reader removal](https://github.com/agentydragon/ducktape/pull/21929) ·
[Settings rollout](https://github.com/agentydragon/ducktape/pull/21949) ·
[Decoder cleanup](https://github.com/agentydragon/ducktape/pull/21958) ·
[Registration RBAC cleanup](https://github.com/agentydragon/ducktape/pull/21959)

After both inference replicas switched to PolicyService, the same Sandbox fetched the
model catalog at the existing hostname and an existing hosted Session completed its next turn. After both History
replicas switched, an existing hosted Session accepted a fresh input. History returned its reply
and the matching completed turn. After both Notifications replicas switched, the same Sandbox
opened a fresh connection and retrieved an existing subscription by ID. A stream on a departing
inference pod can still be cut off at its shutdown deadline. PolicyService still reads registrations
from Kubernetes.
[Staging egress switch](https://github.com/agentydragon/ducktape/pull/21844) · [Staging inference switch](https://github.com/agentydragon/ducktape/pull/21850) ·
[Staging History switch](https://github.com/agentydragon/ducktape/pull/21857) ·
[Staging Notifications switch](https://github.com/agentydragon/ducktape/pull/21872) ·
[Egress and inference readers](https://github.com/agentydragon/ducktape/pull/21827) · [Platform readers](https://github.com/agentydragon/ducktape/pull/21831)

**Reader authorization.** Preserve each receiver's existing read scope. PolicyService now supports
checking the namespace in a workload URI against a grant for the authenticated service SVID
before reading the registration. Staging egress can read `agentplane-staging`, `haku-sandbox`
and `haku-ci`. Actions can read the first two. Standalone inference, History, Notifications,
Sessions and Environments can read only `agentplane-staging`.
[Scoped lookup implementation](https://github.com/agentydragon/ducktape/pull/21846)

Both staging PolicyService replicas grant scoped lookups to all seven receivers. Session
Dispatcher presents `spiffe://agentplane/sessions` and EnvironmentService presents
`spiffe://agentplane/sandbox-controller`. Both grants cover only `agentplane-staging`.
The Dispatcher reader migration is complete in staging. Both serving replicas run a binary
that has removed the direct reader and its configuration field. The rendered settings omit
the selector. A Sandbox submitted one marked input to its existing Session through that deployment.
History recorded one admission, the expected reply and the completed turn. Earlier History
events retained their contents. Kubernetes denies direct registration reads to the Dispatcher
ServiceAccount and still allows Sandbox patch and ServiceAccount get. Returning to a direct
reader would require restoring registration GET and deploying a binary that supports it.
[Dispatcher and Environments grants](https://github.com/agentydragon/ducktape/pull/21896) ·
[Staging Dispatcher switch](https://github.com/agentydragon/ducktape/pull/21899) ·
[Dispatcher Role cleanup and rollback test](https://github.com/agentydragon/ducktape/pull/21901) ·
[Dispatcher configuration removal](https://github.com/agentydragon/ducktape/pull/21921)

After both EnvironmentService replicas switched, an existing workload opened fresh List and Get
calls. They returned the same Sandbox and Identity, and Get returned the same running Pod UID.
The Dispatcher admitted one new input for its hosted Session. History recorded the expected
reply and the matching completed turn, with the same first event and Session incarnation.
After the direct reader was removed, both serving replicas ran the new image and one of them
held the controller lease. An existing Sandbox again listed its Environment and retrieved it
by its original UID. The response reported the same Identity and a connected, Ready Environment.
An existing hosted Session then started and completed a turn. History retained its earlier
events, Sandbox UID and execution Identity UID.
Both staging replicas now serve with the reader selector absent and the decoder that rejects
the old key. One holds the Sandbox controller lease. Authenticated List and Get returned the
original Environment and Pod, and a hosted Session completed a turn with its earlier History
intact. The independent Sandbox writer setting controls registration writes. EnvironmentService
still uses Kubernetes to provision Sandboxes.
[Staging EnvironmentService switch and rollback test](https://github.com/agentydragon/ducktape/pull/21903) ·
[Reader setting removal](https://github.com/agentydragon/ducktape/pull/21946) ·
[Decoder cleanup](https://github.com/agentydragon/ducktape/pull/21955)

History presents `spiffe://agentplane/history-ingress` and Notifications
presents `spiffe://agentplane/notifications`. Each can resolve registrations only in
`agentplane-staging`. [History reader grant](https://github.com/agentydragon/ducktape/pull/21858) ·
[Notifications reader grant](https://github.com/agentydragon/ducktape/pull/21868)

The Actions grant covers `agentplane-staging` and `haku-sandbox`. Both staging Actions
replicas now serve with the reader selector omitted from their settings. An existing Sandbox
submitted a read-only `sessions/get` request. Actions approved it under the Sandbox Identity's
policy and returned the existing Session and its History. Looking up the original request by
idempotency key returned the same successful result. The Session then completed one new turn
under the same Identity and Session incarnation. History retained its first event and recorded
one admission for the new command.
Kubernetes now denies the Actions account direct registration GET in `haku-sandbox`.
Box lifecycle operations retain get, create, update and delete in `agentplane-staging`.
The obsolete decoder field and chart branch have been removed from source.
A rollback to a direct reader needs its earlier binary and the remote GET grant.
[Actions reader grant](https://github.com/agentydragon/ducktape/pull/21884) ·
[Staging Actions switch](https://github.com/agentydragon/ducktape/pull/21891) ·
[Actions RBAC cleanup](https://github.com/agentydragon/ducktape/pull/21895) ·
[Actions settings rollout](https://github.com/agentydragon/ducktape/pull/21919) ·
[Decoder and chart cleanup](https://github.com/agentydragon/ducktape/pull/21938)

Both standalone inference replicas now serve the image that removed the Kubernetes client.
An existing hosted Session completed a turn through the same authenticated inference endpoint
and retained its earlier History. Removing the reader selector from standalone inference
settings and then from its decoder remains pending.
[Standalone inference cleanup](https://github.com/agentydragon/ducktape/pull/21936)

The staging Roles for standalone inference and History now grant only Sandbox and ServiceAccount
reads. To roll either service back to direct registration lookup, first restore its Kubernetes
`get` permission on `WorkloadCredential` and verify the grant. The isolated rollout test
completed fresh turns under the same credential after removing each grant. It also restored
History's grant, switched History back to direct reads and retrieved another completed turn.
In staging, the same hosted Session completed a fresh turn after Flux removed History's grant.
History returned the reply and completion without a pod restart.
Staging Notifications has also retired its direct Role and RoleBinding. Kubernetes denied
both `get workloadcredentials` and `get serviceaccounts` for the Notifications account after
Flux pruned them. The live network policy dropped its API server egress rule. Both serving
Notifications Pods now run the binary with the Kubernetes reader removed and have no
Kubernetes API token mounted. After both became Ready, an existing Sandbox read a retained
subscription and an existing Session received a fresh GitHub event through its subscription.
Staging has since dropped the reader selector from the settings manifest. Both new replicas
were Ready and serving when a Sandbox retrieved its pre-existing subscription for the same
Session. The chart option is gone, the rendered settings omit the selector and both staging
replicas now serve the image that removed the decoder field. An authenticated Sandbox retrieved its
original subscription, with the same Session, source and idempotency key, while those replicas
were the only serving endpoints.
Restoring a direct reader would require its earlier binary, token mount, RBAC and API server egress.
[Staging reader grants](https://github.com/agentydragon/ducktape/pull/21849) ·
[Inference Role and rollout test](https://github.com/agentydragon/ducktape/pull/21851) ·
[History Role and rollback test](https://github.com/agentydragon/ducktape/pull/21864) ·
[Notifications RBAC, egress and rollback test](https://github.com/agentydragon/ducktape/pull/21876) ·
[Notifications reader and token removal](https://github.com/agentydragon/ducktape/pull/21886) ·
[Notifications settings manifest cleanup](https://github.com/agentydragon/ducktape/pull/21900) ·
[Notifications decoder and chart cleanup](https://github.com/agentydragon/ducktape/pull/21904) ·
[Flat reader grant retirement](https://github.com/agentydragon/ducktape/pull/21854)

Here, namespace means the location of a Kubernetes `WorkloadCredential`. It is part of the
SPIFFE URI on issued certificates and of the live registration name in the prepared PostgreSQL
schema. Existing certificates must keep resolving across the handoff. Whether Agentplane needs
a grouping for future registrations remains open. This migration requires no namespace object
for Identities, Sessions or Environments.

Serving cached registrations through an outage would need an explicit freshness bound shared
by the verifiers. An installation serving external agents only through MCP should be able to
omit workload registrations and issuance. The MCP edge still authenticates Connections, and
backend services still use their service credentials.

**Sandbox writer in staging.** Both serving Environments replicas loaded the PolicyService
writer setting. One of the new replicas held the Sandbox reconciliation lease. An existing
Session completed another turn on its original Pod. Isolated k3s verified creation, Pod binding,
revocation while the owner still existed, and rollback. The equivalent lifecycle on a **fresh
managed Sandbox in staging** still needs verification before removing the controller's direct
write permissions. Action boxes and standing workloads have separate writers.
[Sandbox writer grant](https://github.com/agentydragon/ducktape/pull/21913) · [Writer switch and lifecycle test](https://github.com/agentydragon/ducktape/pull/21922)

**Action-box writer.** In disposable k3s, Actions bound a box Pod to its PostgreSQL
registration, the box authenticated to Egress, and disposal revoked the same registration.
The Pod carries the registration UID in an annotation because Kubernetes garbage-collects
Pods whose owner reference names a missing registration CR. Both staging Actions replicas now
serve that image and still use the native writer. Both serving PolicyService replicas
have loaded the Actions writer grant for `agentplane-staging`. The PostgreSQL-backed
test kept the box running during revocation and verified that Egress rejected its
credential. One rollback case still needs a test with Kubernetes-backed registrations.
If a box created through PolicyService has only the
UID annotation, the native writer skips that annotation during disposal. Check that the
rolled-back writer revokes the original registration when it deletes the box.
[Action-box registration and lifecycle test](https://github.com/agentydragon/ducktape/pull/21966) ·
[Live-box revocation test](https://github.com/agentydragon/ducktape/pull/21989) ·
[Staging writer grant](https://github.com/agentydragon/ducktape/pull/21983)

**Migration sequence**

1. Release the compatible binaries and grant the receiver's service identity lookup access on every
   PolicyService replica. Enable one receiver at a time while Kubernetes remains authoritative.
   Check a running Sandbox's next call and verify that old and new readers refuse a revoked or
   replaced credential. Remove direct credential-read RBAC only after every replica uses the RPC
   and provisioning or reconciliation no longer needs that permission.
2. Move registration writes behind the API, including Sandbox, Action-box and standing workload
   registrations. Cut over to PostgreSQL with one authoritative writer path and preserve live
   credential IDs, accepted bindings, owner provenance and each subject's UID-pinning behavior.
   An existing Session should be able to make its next call with its original certificate.
   Retire the native CRD after checking issuance, rotation and revocation against the new store.

In isolated k3s, the same Pod and Session completed a turn after import with their original
credential. A follow-up test transferred the Certificate to the PostgreSQL-backed provisioner,
deleted the native registration, and renewed the leaf in place with stable Certificate and
Secret UIDs. The Pod opened a fresh authenticated CONNECT, the Session completed its next turn,
and History retained its earlier events.
[Handoff test](https://github.com/agentydragon/ducktape/pull/21840) · [Certificate transfer and renewal run](https://app.buildbuddy.io/invocation/68f101e3-1853-431a-ac6d-4eb09bb941b4)

The fixture now runs the PostgreSQL provisioner on the elected Policy Controller leader.
After issuance, the test rolled the controller and observed a different Ready Pod acquire the
same Lease. The new leader issued a credential for a fresh Sandbox. The original Session
authenticated with its existing credential, completed another turn and retained its History.
The fixture also replaced the leader after cert-manager signed a request and before it
published the TLS Secret. Issuance completed for the original registration and credential ID.
The handoff test now starts with the normal Policy Controller image and its Kubernetes issuer.
Import waits until its Pods have exited and a Ready replacement holds the same leader Lease.
The existing Session completed another turn with its original certificate on both sides of
import. Before the staging cutover, the Kubernetes API must also refuse Certificate and Secret
writes from an old issuer that returns after a partition or rollback. Production ownership
transfer and cleanup still need verification.
[Old issuer drain before import](https://github.com/agentydragon/ducktape/pull/21905) ·
[Interrupted issuance test](https://github.com/agentydragon/ducktape/pull/21897) ·
[Leader failover PR](https://github.com/agentydragon/ducktape/pull/21878) · [Handoff and Pod test suites](https://app.buildbuddy.io/invocation/c64c1165-2309-470f-b802-9b3fd5ee2e6e)

**Issuer rollback.** The staging Policy Controller Pods use projected ServiceAccount tokens.
Kubernetes checks the token's bound Pod UID. Once all API servers observe the old Pods' deletion
and their authentication caches converge, those tokens can no longer authorize new writes.
Before import, account for Certificate and Secret operations the API already accepted. A fresh
Pod running an old image gets a new token. One option for a GitOps-managed cutover is to pin
the compatible controller image by digest and use that digest for ordinary rollback. Whether
to enforce compatible images at Pod admission as well is an open decision.
[Kubernetes bound-token validation](https://github.com/kubernetes/kubernetes/blob/v1.35.1/pkg/serviceaccount/claims.go#L212-L230) ·
[Staging image pins](../../cluster/k8s/agentplane-staging/image-pins/kustomization.yaml)

Before deleting a native registration, switch every receiver used by the Session, including
History ingress. In the isolated test, Actions and Sessions admitted the calls and egress
accepted the renewed leaf while the test still timed out waiting for a completed turn in
History. Configuring History to resolve the registration through PolicyService let the same
scenario complete.
[Run before switching History](https://app.buildbuddy.io/invocation/c8253c86-78e9-4198-90e4-c1e2e31f8a15)

Reserve a disruption warning in the PR title, opening paragraph and chat for a concrete risk
that a running Session will lose work or need someone to get it going again. Examples include
a turn that must be resubmitted, a Sandbox that must restart, or credentials that require
operator repair. Explain what triggers the failure and how to recover before the change takes
effect. Ordinary retries, CONNECT reconnections and delayed deliveries that catch up on their
own belong in rollout notes when relevant.

Two independent possibilities are desirable for later. Docker or a local client program could
run an Agentplane environment and deliver its credential. An installation could also accept
certificates from an operator-configured issuer that handles renewal without cert-manager.
Neither is a prerequisite for the Kubernetes path.
