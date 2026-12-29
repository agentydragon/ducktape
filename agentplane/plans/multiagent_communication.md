# Cross-agent communication and authorization: design space

Decide how independent Sessions share access, discover peers and launch workers with
different privileges. [Task gates](task_dag.md#3-multiagent-decisions-before-implementations) ·
[Held read proposal](scoped_session_reads.md) · [Caller-privilege delegation](session_delegation_workflows.md)

Use the service contracts for current behavior.

- [Dispatcher](../controlplane/session_dispatcher/dispatcher/mailbox.go) checks the sender against
  the Session's recorded execution Identity. For another Identity, it checks
  [Environment targets](../policy/client/inboxaccess/policy.go) under its `send_message` grant.
  [Mailbox admission](../controlplane/session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes)
  is separate from command submission.
- [Session access](../policy/client/sessionaccess/README.md) scopes read, control and creation to the
  execution Identity. Control includes read. [History](../history_service/README.md) can authorize
  reads after Environment deletion.

## Requirements and preferences

Test the design with a private coordinator assigning public-data work, project peers and standing
manager and contributor roles. Keep messaging optional. Harness execution, Actions and History must
remain [independently usable](../docs/service_boundaries.md), including without the app.

## Topology-neutral authorization

Authorize operations. Leave topology to configuration (operator, 2026-10-16).
For each proposed relationship, name the subject, target, permitted operations, who may edit
membership and which configurations it rules out. Support direct grants, overlapping groups
and multiple managers. Self-editable labels cannot establish trust. Creator, manager and parent
are separate facts. None grants authority by itself.

### Target collections and launch enrollment

Review [access grouping](task_dag.md#session_access_grouping_design--access-groups-across-independent-sessions-and-environments)
before extending Environment scope. Inbox and proposed History tags are revisable (operator, 2026-10-30).
Test attachment changes, independent Sessions and deletion with real workflows. Retain enforcement
until a reviewed replacement works.

The Environment proposal uses direct targets, tags and namespace-wide `allEnvironments`, including
later untagged Environments. Keep direct targets in the same namespace. Session IDs address
operations. Tags select targets, never recipients or callers. See [tag lifecycle](environment_tags.md)
for preset defaults, changes and retained reads.

## Live permission bundles

Keep [live definitions](../docs/adr_policy_sets.md#decisions) and additive grants.
Removing one assignment, rule or tag leaves independent grants intact. Separate GitOps ownership
from runtime changes so reconciliation cannot restore expired or revoked grants.

**Open.** How could every current recipient of `github` gain one extra egress rule for an hour?
Expiring a whole binding has different scope. Define how the temporary edit ends before choosing
rule-level expiry.

## Identity, role, address and isolation

- Retain the verified actor through intermediaries. Human and workload grants could share a
  vocabulary while authentication and delegation stay explicit. Environment-level attribution was
  sufficient for the initial design. An optional Session label cannot prove authorship.
- A coordinator may be a launch profile, policy role or standing recipient. Changing instructions
  or a model must leave grants intact. Decide whether a standing address resolves to an agent, role,
  mailbox or Session, and when to pin it.
- Decide which tasks can share files, credentials, lifecycle and budgets under the Environment
  [isolation](../docs/session_layering.md#environment-isolation-boundary) and
  [persistence](../controlplane/environments/docs/environment_storage.md) constraints.

## Independent permissions and static rules

Review each capability separately. Any bundling needs an explicit rule.

- **Discovery and History.** Separate listing, retained transcript reads and access to evidence.
- **Correspondence.** Sending in one direction grants neither a reply nor transcript access
  in either direction. A correlation ID grants nothing. Separate mailbox reads, acknowledgement
  and administration.
- **Control.** Review interrupt, stop, model and effort changes. Consider argument limits.
  Switching providers can disclose the existing private context.
- **Provisioning.** Bound Session creation, Environment management, configuration choices and any
  grant administration or further delegation.

## Multiagent authorization options

### Tentative implementation direction

Prefer typed [PolicySet rules](../policy/api/policy_types.proto) assigned through
[Identity bindings](../policy/SPEC.md#grants). Share evaluation code. Each owning service must check
its own API, including calls bypassing Dispatcher. Keep assignment separate from evaluation.
Review administrative permissions for definitions, enrollment, tags and relationship changes.

Retain separate rules for sending and broader transcript reads (operator, 2026-10-21).
If [read design](scoped_session_reads.md) reopens, review listing, transcript and follow scopes,
filtered enumeration and retained evidence. No Session CR or native Role projection is required.
Keep the app's separate authentication path for now. Consider a
[broader change](task_freezer.md#access--delegated-versus-brokered-external-access) only for a
concrete limitation. Compare benefits and migration cost against an incremental fix.

### Policy propagation and freshness

Evaluate on each replica's watched view. Replicas may briefly disagree. Require initial sync
and a [freshness bound](task_dag.md#policy_watch_freshness--decide-how-long-services-may-use-policy-after-losing-their-watch)
for protected operations. Recheck streams and reconnects. Stop emitting Events on observed
revocation of the last grant or stale required data. No global acknowledgement barrier is needed.
Define the policy revision and revocation point for queued operations.

### Alternatives if the tentative direction needs revision

- **Native RBAC with tag projection.** Cost Roles per tag and operation versus configured bundles.
  Specify constrained writers, `bind` authority, ownership and pruning. Empty tags grant nothing.
- **Backend scope resolution.** Resolve targets and tags before asking for access reviews.
  Derive the caller and target from verified state. Check which authorizers answer
  [SubjectAccessReview](https://kubernetes.io/docs/reference/access-authn-authz/authorization/#checking-api-access).
- **RBAC-gated named policies.** Compare an extra policy interpreter and Roles granting `use`
  against direct enrollment. See [OpenShift SCCs](https://docs.redhat.com/en/documentation/openshift_container_platform/4.12/html/authentication_and_authorization/managing-pod-security-policies),
  [Knative EventPolicy](https://knative.dev/v1.21-docs/eventing/features/authorization/) and
  [Argo CD](https://argo-cd.readthedocs.io/en/stable/operator-manual/rbac/).

Check namespace layout, fan-out, relationship expressiveness and
[list/watch restrictions](https://kubernetes.io/docs/reference/access-authn-authz/rbac/#referring-to-resources).
Broad list permission alone cannot filter Session discovery. Decide which objects the API server
needs while keeping canonical Session data in its owning services.

### Option: authorize the archive apart from live objects

**Unscheduled operator proposal, 2026-10-18.** Separate all History reads (including running
Sessions, evidence, folds and summaries) from live inbox and control grants. This concerns
retained history. [Environment archival](task_dag.md#environment_archive--a-suspended-environment-archived-to-object-storage)
concerns suspended storage.

- **Separate rule type** fits the tentative direction. Reuse PolicyService assignment, GitOps,
  live edits, shared evaluation and watches.
- **Independent authority** lets History administer and audit archive grants without depending on
  PolicyService for them. Specify how to retain declarative authoring and live bundle behavior.

Match broader grants against retained facts without consulting live Environments. Keep the global
Session ID as the key. If using the recorded Environment UID, distinguish a single incarnation from
name-based grants spanning replacements. Decide the scope of rows without a UID separately.
[History tags](environment_tags.md#historys-record-of-an-environment) may diverge from inbox tags.
A caller needing both send and archive access needs both grants. Deleting an Environment or removing
an inbox tag leaves archive access in place. Revoke that access separately from deleting history.

## Message storage, delivery and agent tools

- Validate that agents receive, read and acknowledge correspondence. Keep
  [delegated inbox access](task_freezer.md#delegated_inbox_access--delegated-inbox-reading-and-acknowledgement)
  separate. Distinguish the stored peer message from its platform notice.
- Aim for transparent resume on messages. Respect
  [lifecycle controls](../controlplane/environments/lifecycle/SPEC.md#authority) and defer
  [per-source switches](task_freezer.md#environment_event_wake_policy--event-specific-automatic-wake).
- Define audience, scope, lifetime and revocation for forwarded proofs. Keep one Dispatcher queue.
  A protocol role or room membership grants no control, read or reverse send. File exchange can
  wait for independent decisions on object references, retention and read rights.

## Discovery, session creation and Environment launch

### OAuth callers

Exercise the [external MCP workflow](../action_service/session_delegation/README.md#acceptance)
using the Connection's exact live Identity. Distinguish caller delegation from service execution.
Check client replacement and revoked access. [External inboxes](task_freezer.md#external_agent_inboxes--inboxes-for-externally-running-agents)
are deferred.

### Environment Session discovery and provisioning

For the proposed listing-only grant, expose Session ID, writing Environment where known, harness,
feed, idle and last-turn state, and first and last event times. Exclude instructions, `cwd`,
evidence and the full `SessionSummary`. Keep discovery separate from Kubernetes inventory,
runner state and standing addresses. Sending to a known address requires no listing grant.

For broader creation, bound models, setup, budgets, creator visibility, images, mounts, secrets,
credentials, PolicySets, resources, fanout, lifetime and later edits. Compare a constrained
launch service with admission checks and reviewed
templates or grants. For native RBAC, account for [workload privileges](https://kubernetes.io/docs/concepts/security/rbac-good-practices/#workload-creation)
and [create restrictions](https://kubernetes.io/docs/reference/access-authn-authz/rbac/#referring-to-resources).
A manager might provision a role it cannot exercise. Define further delegation, expiry, revocation
and what survives parent termination.

## Prior art and protocol scope

- **A2A remains open for agent-to-agent communication.** The existing
  [A2A evaluation](../docs/a2a.md) rejects it for the harness/thread protocol's exact native evidence,
  admission, fencing and recovery needs. It did not evaluate or reject this communication boundary.
  Evaluate its discovery cards, messages, tasks, artifacts, streaming and multi-turn model here,
  including whether an optional facade fits without forcing every correspondence into a task.
  Its [authorization responsibilities](https://a2a-protocol.org/latest/specification/#75-server-authorization-responsibilities)
  remain implementation-specific; protocol adoption would not settle Agentplane permissions.
- **Matrix** provides rooms, membership, history visibility, event permissions and a messaging
  ecosystem ([specification](https://spec.matrix.org/latest/client-server-api/)). Human chat
  interoperability or federation would strengthen its case. Compare identity mapping, room versus
  Session semantics, permission duplication, retention and control integration before adopting it.
- **Temporal** distinguishes asynchronous signals, queries and tracked updates
  ([message passing](https://docs.temporal.io/encyclopedia/workflow-message-passing)). This is useful
  prior art for correspondence versus controls and receipts, without selecting a workflow platform.
- **Native harness delegation** can remain useful inside an Environment. It does not by itself supply
  Agentplane's cross-Environment identity and authority; exposing native children as independent
  Agentplane Sessions remains a separate [discovery design](task_freezer.md#native_subagent_threads--as-linked-agentplane-threads). V1
  excludes native children from the messaging and access model.

## Information transfer and v1 scope

An agent allowed both to read private information and send arbitrary text to another recipient has
an information-transfer path. Recipient permissions control the allowed channel, not whether the
content contains sensitive data. Likewise, incoming peer content is not trusted instruction or an
authority grant; a more privileged recipient can act as a confused deputy if it treats it that way.

A classifier/judge on communication is an optional future safeguard, not v1 work, acceptance or an
authorization dependency. Its placement, outbound disclosure versus inbound injection checks,
allow/redact/block behavior, latency and false decisions remain open. It must not substitute for
access control or silently discard accepted messages. The deferred item is
[`AGENT_MESSAGE_CLASSIFICATION`](task_freezer.md#agent_message_classification--optional-outbound-content-safeguards).

## Cases to resolve before implementation

| Case                                                  | Questions it distinguishes                                                                                                                          |
| ----------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| Asymmetric collaboration across separate Environments | Can configuration grant launch, send and reads independently? Which model/provider changes are permitted? V1 has no classifier.                     |
| Different configured topologies                       | Can policies express project-wide rules, explicit relationships and direct resource grants without a mandatory hierarchy? Who may change the facts? |
| Live bundles                                          | Can one bundle serve standing OAuth and new workload Identities, propagate edits and end a temporary grant without changing each assignment?        |
| Independent overlapping grants                        | Does removing one assignment or rule preserve what another still grants, and does removing the last grant revoke access?                            |
| Configured peers                                      | Can peers discover/send without reading each other's history or controlling turns? Is reverse send separately granted?                              |
| Extra Session in an existing Environment              | Who may Open with which settings/budget? What sharing of files and credentials is acceptable?                                                       |
| Sender attribution                                    | Does each request retain verified Identity and workload provenance without treating an optional Session label as authenticated authorship?          |
| Workload replacement within a retained Environment    | How do authentication and grants follow the new workload while delivery remains bound to the retained Environment and Session?                      |
| Environment deletion                                  | Are further delivery and continuation refused, outstanding commands ended and retained history still separately authorized?                         |
| Revocation during a stream or queued operation        | Which policy revision applies, what stops, and what remains durably accepted? How does an outage affect enforcement?                                |
| Human and agent using the same operation              | V1 may retain the app's auth path. Any later convergence must preserve caller attribution and distinct request, approval and execution authority.   |

Compare allowed and denied operations, discovery, evidence, migration and operating cost for
the same cases. Trace authoring, storage, enforcement, bypasses, filtering before paging or totals,
and behavior during outages. Keep request, approval and execution authority distinct.
