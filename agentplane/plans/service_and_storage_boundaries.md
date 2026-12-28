# Agentplane service and storage boundary review

Choose code, deployment and database boundaries independently. Which operations must
commit together? Which must survive each other's failure? With comparable APIs, security,
reliability and performance, strongly prefer fewer deployments (e.g. 3–5 over 15).

## Decisions to make

- [Placement](#how-to-choose-a-boundary) — compare merging PolicyService or Actions into
  another binary (operator, 2026-12-22). Test the [workflows](#what-agentplane-must-support)
  against each candidate. [Review checklist](#service-and-database-review-checklist)
- [Linked deletion](#how-should-deleting-a-record-treat-the-records-linked-to-it) —
  decide cascade, revocation, refusal or retention per link. Can retiring a compromised
  Identity revoke access even with an offline client? Keep attribution by UID, account
  for mid-turn loss and inventory name-following grants before dropping [claims](#when-is-a-distributed-identity-claim-worth-keeping).
- [Environments](#what-is-an-environment-across-backends) — choose record granularity,
  [compute lifetime](#when-does-an-environment-need-running-compute) and a
  [command API](#who-can-run-commands-in-an-environment). Apply the operator's
  [Action box direction](#could-an-action-box-be-an-execution-only-environment).
- [Delegation](#who-may-delegate-work-to-another-agent) — trace launch, assignment,
  reply and revocation. Decide [Action authority](#how-should-an-action-choose-its-authority),
  linked credentials and the [MCP boundary](#who-owns-an-action-submitted-through-an-mcp-connection).
- [Identity references](#where-does-agentplane-use-names-and-where-uids) — settle
  trusted sender UIDs, dangling references and [attachment key rollout](#where-does-workload-registration-end-and-provisioning-begin).
- [Session data](#must-history-participate-when-a-native-session-changes-hosts) —
  test native moves with History offline. Choose [journal owners](#who-retains-raw-events-for-each-harness)
  and a coordinator for [purge by Session ID](#delete-one-session-by-id).
- [Gateway](../egress/plans/gateway.md) — rehearse inference cutover and rollback.
  Decide who may spend, where routes terminate and how [revocation](#proxy-revocation-requirement)
  works during a partition.

[Task DAG](task_dag.md) · [Service map](../docs/system_overview.md#system-overview) · [Architecture options](architecture_overview.md)

## What Agentplane must support

Test each installation with unused listeners, credentials, databases and startup
dependencies absent. Choose a [cluster-free workflow](kubernetes_decoupling.md)
with no API server on either side.

- **External MCP.** Authenticate a Connection, apply the Identity's approval policy,
  complete a remote Action and retrieve its decision and outcome without the proxy,
  interception CA, hosted compute, Sessions, sampler or History.
- **Central sampler.** Resume from durable state with a provider and no native harness.
  Start with [zero Environments](session_environment_model.md#a-central-session-can-use-zero-one-or-many-environments)
  for inference and remote Actions. Creation still requires a target despite lazy
  executor acquisition. Verify Identity, inbox and available tools after a replica roll.
- **Managed compute.** Run native Codex or Claude Code without the sampler or external
  MCP. Explore host networking or offline operation when the model permits. An
  [Identity may run any command in its own Environment](#who-can-run-commands-in-an-environment)
  without per-command approval.
- **Standalone egress.** Connect an independently hosted OpenClaw workload using
  workload authentication, Identity, bound rules and proxy credential substitution.
  Omit Kubernetes, Actions, MCP, Sessions, History and the sampler.

Grant and withdraw destinations, credential use and Kubernetes access mid-turn without a
relaunch. Include [active streams and queued work](#how-should-capability-revocation-work-across-services).

### Where a test can already omit the API server

The [external MCP test](../mcp_edge/cmd/external_actions_integration_test.go) completes
an auto-approved remote Action. [Policy readers](../policy/client/reader/fixture_test.go)
and [admission informers](../action_service/internal/admission/informer/informer_test.go)
exercise PostgreSQL-backed watches, namespace isolation, binding status and failure.
Keep Kubernetes for real Secret watches, Pod mounts, RBAC and rollout routing.
[Full installation and remaining dependencies](kubernetes_decoupling.md#kubernetes-coupling-that-remains)

### What should keep running during a service outage?

Apply [replica continuity](../docs/principles.md#components-roll-and-fail-independently)
to ordinary rolls. Also fail a whole deployment or shared dependency. Replicas cannot
cover a bad release everywhere.

- Roll Dispatcher between input acceptance and delivery. Recover accepted work and
  preserve uncertain outcomes without repeating effects. Replace a sampler replica
  several minutes into compaction. Another replica must resume the Session and accept
  the next input without operator recovery or resubmission.
- Disconnect Dispatcher or Environments during a hosted turn. New input may wait,
  but the harness should continue with available tools. Replacing the harness's
  own Environment raises [separate recovery questions](#must-history-participate-when-a-native-session-changes-hosts).
- Stop Actions. Preserve chat, direct shell and proxy egress (operator, 2026-12-14).
  Actions-backed Thread writes or future sampler commands can fail. Show failed posts
  and edits to their authors.
- Disable diagnostics. Preserve continuation and recovery state. Can retained
  conversations stay readable through a Sessions outage? No standalone History
  installation is required. If requested recording fails mid-turn, choose between
  stopping, showing a transcript gap or letting the operator decide. Weigh lost
  model inputs, Action evidence, cache diagnostics and cost data.
- Stop the integration app. Unrelated work must continue. Prefer independent UI rolls.
  A shared rollout needs multiple replicas and uninterrupted work.

## How to choose a boundary

Compare each change with keeping the current owner. Trace a workflow such as Session
start, marking cycles, blocking calls, deferred work and independent recovery.

1. Name recurring configuration, credentials, migrations, backup, storage, telemetry
   and diagnosis costs added or removed. Include Git/Flux, certificate and trust
   management, LiteLLM and provider dependencies.
2. Assume the workload-facing process is compromised. A proxy may present an
   upstream key without granting its use on a new host. An MCP listener may submit
   without approving or executing. Minimize [who may assert an Identity](../docs/delegated_authorization.md)
   and check what each receiver can verify. Compare a shared policy implementation
   with a shared watch and process privileges.
3. Identify operations that must exclude each other (e.g. bind a Connection vs
   delete its Identity). Shared storage can give separate roles a transaction.
   Favor consistent recovery over independent restores. Restoring an open Session
   must preserve its deletion guard while that rule applies.
4. Measure whether History, Dispatcher and sampler load diverge before splitting for
   scale. More native Sessions may grow only the first two. Assume Kubernetes RAM
   and disk reports suffice for now. Leave token, cost and bandwidth quotas out.

### Who manages Agentplane resources?

Default to Agentplane-owned storage behind the owning API. Justify exceptions such
as Kubernetes owning the Pod a Sandbox requests. Keep the Git-authored Identity
declaration. The optional [Crossplane provider](../../cluster/providers/agentplane/README.md)
uses the same validation, authorization and lifecycle rules as any caller.
Use [versioned migrations](../postgres/migrate/README.md#postgresql-baselines).
A new baseline needs a separate decision and fresh and deployed schema tests.

For any further Kubernetes retirement, warn before a disruptive roll and give recovery
steps. Verify API reads, writes and cleanup in staging. For credentials, reconnect an
existing Session and run its next turn. Transfer surviving owner references before
removing native writers, readers, reconcilers, watches and clients. Remove switches
from configuration before binaries. Retire CRs, CRDs and RBAC and verify absence.
After the last Kubernetes operation, remove the client, kubeconfig bootstrap, network
access and token mount. Test startup and authenticated use without an API server.

## Service and database review checklist

For each area, record ownership, rebuildable copies, atomic writes and cleanup, then
justify process placement, privileges and optional dependencies. Consult the
[database catalog](../../cluster/cdk8s/agentplane/service_database.py) and
[roles](../../cluster/cdk8s/agentplane/database.py). Separate databases on one
CloudNativePG cluster still lack a shared transaction.

- **Policy and credentials.** Can another binary host PolicyService while protecting
  grant writes and [workload issuance](#where-does-workload-registration-end-and-provisioning-begin)?
  Which objects merit GitOps declarations? [Kubernetes access](#who-owns-requests-for-kubernetes-accounts-and-access)
- **Actions and MCP.** Which approval writes commit together? Should the public listener,
  OAuth and Connection records share the service or store? Which executors need separate
  credentials or isolation? Preserve compute approval and preset discovery through
  [broker replacement](../action_service/orchestration_v1/README.md).
- **Sessions and providers.** Which commands, leases, mail, acknowledgements and
  [subscriptions](#who-matches-observations-and-who-delivers-them) share admission and
  deletion? Compare retained events and settlements, rebuildable views, provider
  continuation and the [sampler outbox](#minimal-sampler-retention).
- **Runtime and executors.** Separate [placement and routing](#which-deployment-routes-a-session)
  from observed backend state. Check which Runtime, journal, harness and workspace data
  must stay local or survive suspension. Compare Pod companions and guest services
  by process and disk access.
- **Proxy and relays.** Decide which duties stay beside a workload or outside the guest
  for Pod sidecars, VM launchers and `haku-gitlab-ci-egress`. [Gateway options](../egress/plans/gateway.md)
- **App, frontend and CLI.** Keep the [app a client](../docs/service_boundaries.md#the-integration-app-is-a-client).
  Find backend owners for any Thread titles, draft revisions,
  replay data, acknowledgements or presets needed without the app. Which browser state
  is disposable? Compare serving static files from the app with independent hosting.
  Check direct CLI configuration and [launch grant editing](../frontend/TODO.md#identity-grants-in-the-sandbox-launch-form).
- **Experimental and parked.** After the [Thread trial](thread_spike.md), decide if
  takeover requires its own service and store. Revisit the [Git index](../x/indexing/README.md)
  only on revival. What would justify coupling its clone, rebuildable index or worker to the control plane?

### Who matches observations and who delivers them?

Keep [Dispatcher lifecycle](../controlplane/session_dispatcher/README.md#subscription-management)
and [provider matching](../controlplane/session_dispatcher/README.md#provider-subscriptions)
separate. Actions and Threads publish their own events. [GitHub Observer](../github_observer/README.md)
owns scan progress and checkpoints. Keep separate databases even in staging.
Advance the provider checkpoint after Dispatcher commits delivery. Retry the same key
and bytes across a crash between commits. [Replay coverage](../controlplane/session_dispatcher/dispatcher/provider_integration_test.go)

Decide how much GitHub state authorized watches can share. A and B watch PR comments,
C watches mergeability. Close B before delivery. Only A should receive the comment,
once, even on retry. Miss a webhook and recover a still-visible comment by polling.
Report observed changes, health and last successful reconciliation on the subscription.
A poll cannot recover every edit or a comment deleted between scans. No separate
outage notice is required.

## How should deleting a record treat the records linked to it?

Choose one rule per [kind of link](#four-kinds-of-link) across resources
(operator, December 5). Test [candidate rules](#candidate-rules) against the
[ownership mechanisms](#existing-ownership-mechanisms-to-review) and recovery cases.

### What should stop, and what should disappear?

Start with the operator's goal for each resource. What harm would keeping the record cause
once it can no longer authorize work or cause a controller to create anything? Conversely,
what would we lose by erasing it? Use these cases to decide which operations to offer:

- **Retire an Identity.** A closed Session may still need to show who ran it. Could we keep
  the Identity readable by UID while refusing new binds and revoking existing access? Review
  [which claims should still block retirement](#when-is-a-distributed-identity-claim-worth-keeping).
- **Withdraw Kubernetes access.** Record who lost access and when. Remove or expire
  the [account-use binding](#who-owns-requests-for-kubernetes-accounts-and-access)
  without disturbing other holders. Prevent a standing declaration from regranting
  access. If retiring the account itself, track native RBAC removal separately.
- **Retire a Sandbox.** Prevent wake and reprovisioning, stop compute and preserve undelivered
  journals. Decide separately whether to keep the workspace for recovery or reclaim its storage.
- **Close a Session.** Preserve unread mail, underlying Actions and
  [subscription cancellation](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state).
  [Concurrency coverage remains](task_dag.md#session_close_subscriptions--cancel-subscriptions-on-close).
- **Purge Session data.** If the goal is to erase sensitive content or reclaim space, specify
  which [stored copies](#which-records-can-stay-as-stubs-and-which-data-needs-a-real-delete)
  must go, when, and what evidence of the Session can remain.

For each case, state who can read the retained record, whether it can be reactivated and
what proves the operation finished. If “archive” only hides an item from a list, it cannot
promise that access or reconciliation has stopped.

### When does deletion favor keeping records together?

Name the partial state a caller must never observe. Waiting for two successful
deletes still exposes the interval between them. If a launcher grant must disappear
atomically with its Sandbox, favor one transactional owner. If checking the target's
live UID prevents use after retirement, a sweep may suffice. Test the actual
authorization window before relying on deferred cleanup.

### Four kinds of link

Compare these [candidate rules](#candidate-rules) with current behavior.
A record may have several links. A launcher's binding can depend on both a
Sandbox and an Identity.

1. **Ownership.** A dependent exists only for its owner. Distinguish Sandbox-owned
   storage from [independent Volumes](../controlplane/environments/internal/service/SPEC.md#independent-volumes).
2. **Live use.** A workload, Session or Connection still needs its target.
   A [claim](#when-is-a-distributed-identity-claim-worth-keeping) can block deletion.
3. **Configuration.** A template, policy or credential may be needed on the next
   use. Recreating the name cannot repair a [stale UID](#where-a-name-is-the-durable-reference).
4. **Attribution.** History, receipts, decisions and mailbox entries must identify
   who acted, even after retirement. Preserve unknown provenance explicitly.

### Which records have independent utility?

**Operator direction, 2026-12-14**

- Keep each inbox with one Session. Consider using the Session ID throughout.
  Defer shared or standalone inboxes until joint delivery has a concrete use.
- Require [a destination](../subscriptions/docs/api.md) for each subscription.
  A stopped Session can still have an inbox.
- Require a current PolicyBinding subject. Never transfer authority to another
  Identity that reuses the name.

Choose whether to delete dependents first or with their owner. Evidence of earlier
deliveries or grants has its own lifetime. History of Agentplane work can outlive
execution. Importing outside execution histories has no identified use case.

### Candidate rules

- **Cascade ownership.** Finish in the owner's transaction or wait in a finalizer.
  Would the latter replace the launcher grant sweep? Avoid requiring operators
  to remove records they never created.
- **Refuse or revoke live use.** Name blocking users or let them lose access to
  the deleted UID. Compare an explicit cascade stopping them first with
  [detachment](task_dag.md#sandbox_delete_open_sessions--what-deleting-a-sandbox-does-to-its-open-sessions).
  Closing a detached Session forecloses native recovery. [Identity choice](task_dag.md#record_colocation_design--which-records-share-a-database-or-service)
- **Configuration.** Compare refusal while referenced, cascade and allowing a
  dangling UID. PolicyService can check local references in one transaction.
  Refusal requires Crossplane retries when Git removes both ends. A cascade can
  conflict with a surviving declaration. Compare native RBAC, where a RoleBinding
  can name a missing Role. Review templates under the same rule.
- **Preserve attribution.** Keep the UID and show deletion. Exclude attribution
  from both deletion blockers and cascades. Apply independent retention rules.
- **Preview.** Extend `validate_only` to report blockers and affected records
  from the owning service. Replace [divergent UI checks](identity_ownership.md#three-delete-checks-that-disagree).
  The UI decides when to confirm. Recheck links at commit.

### Should Agentplane support Kubernetes-style owner references?

Compare per-kind cascades with caller-declared owner UIDs. Can a coordinator
Session own a temporary worker Sandbox? What if a second Session starts using
it? Specify who may change links, whether multiple owners are allowed and
whether deletion waits or hands off cleanup durably. Cover [quiescence and
storage release](#what-must-stop-before-an-environment-can-go-away) in either case.

### Who controls the lifetime of a PolicyBinding?

**Tentative operator preference, 2026-12-13.** Let each Identity own every binding
naming it as subject while the relation stays 1:N. [Bindings](../policy/SPEC.md#grants)
have one Identity subject even when several share a PolicySet. This preference
excludes ServiceAccount subjects. Compare refusal with transactional cascade or
a finalizer. A Sandbox may still revoke a launcher grant earlier.

For [binding Actions](identity_ownership.md#proposed-policybinding-actions), test
deleting the launcher Identity, worker Identity and Environment individually.
Which delete blocks, removes the binding or leaves it? Who may revoke the grant
while all three exist? Decide before choosing the representation.

### Existing ownership mechanisms to review

Choose one authoritative representation and migrate the others. Local transactions
and cross-service sweeps must interpret the same links consistently.

- [Identity ownership](../policy/internal/rpc/sandbox_bindings.go) derives
  `identity_owned` from the label matching the pinned subject UID.
  [Identity deletion](../policy/SPEC.md#deleting-an-identity) removes owned
  bindings atomically. Claims, unrevoked registrations and unowned bindings
  block deletion. The [Crossplane finalizer](identity_ownership.md#what-names-an-identity)
  waits on refusal.
- [Launcher grants](../policy/internal/rpc/launcher.go) put a Sandbox owner reference
  on the PolicySet and binding, plus the Identity label on the binding. Losing
  the Identity can leave the set behind. The [owner sweep](../policy/internal/controller/database.go)
  ignores that label, retains records while any recognized owner lives and defers
  cleanup on lookup failure. A deleting Sandbox counts until its UID disappears.

Test both orders. Does losing either party end the grant or must the last owner
disappear? Moving the Identity label into the owner list could silently change
that answer. Account for the remaining PolicySet, [explicit revocation](../policy/internal/rpc/identities.go)
and same-name replacement.

### Stuck Sessions and Sandboxes

The [staging cleanup](../debug/2026_12_12_staging_wedges.md#one-off-cleanup)
found two failed Sessions still open on a deleted Sandbox and no pending Sandbox
delete. Compare [reachable states](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states)
with the [App's deletion guard](session_lifecycle.md#deleting-a-sandbox-with-open-sessions).
For each stuck transition, identify the blocker, retry owner and safe recovery
if that owner never returns.

Use these cases to test the rules.

- [Sandbox teardown](../controlplane/environments/SPEC.md#deletion) requires suspension.
  Retain the Identity. Preserve open admission after host loss, test eligible native
  handoff and account for [waiting notices](task_dag.md#mailbox_notice_deleted_environment--resolve-notices-without-a-live-placement).
- Delete a referenced template. The next start fails with `TemplateNotFound`
  until explicitly repointed. Compare [policy records](#where-a-name-is-the-durable-reference).
- [Unbind](../mcp_edge/api/connection_service.proto) a Connection.
  Retain accepted Actions for decision and dispatch.
- [Close](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state)
  a Session. Hold the queue, retain the mailbox and cancel subscriptions.

### Should a deleted Identity stay readable as a deactivated record?

**Operator question, December 5.** Can History and the UI identify a one-off
Sandbox's former Identity? [PostgreSQL](../policy/migrations/00031_baseline.sql)
retains UID, name, description, creation and deletion times for Identities retired
under this store. Only live names are unique. [Lookups](../policy/internal/sqlcdb/identities.sql)
exclude tombstones.

- Decide who can read deactivated records by UID and list prior UIDs by name.
  Keep them out of `identitycache`, authorization and grants.
- Recreating a name gives a new UID. Reactivating the old UID risks restoring
  authority to every pinned Connection and Session. Decide whether to permit it.
- Both refusal and revocation allow attribution after deactivation. Consider
  similar Environment records. Add retention limits only if size warrants them.

### Which operations assume the caller runs in a Sandbox?

**Direction, December 11.** Identify a message sender by the authenticated Identity UID.
A Sandbox can tell the recipient where the sender ran. It should be optional provenance.
Two Sandboxes can share one Identity, and an Identity can act without either. Never infer
an old sender UID from a current name or let a caller supply its own verified provenance.

**Direct messages.** [Dispatcher admission](../controlplane/session_dispatcher/dispatcher/mailbox.go)
rejects caller-supplied attribution from an Identity workload. It takes the sender Identity
from authentication and requires a named Sandbox controller owner even when the recipient
Session runs as that same Identity. The trusted service path supplies the sender and Sandbox
name itself. Both the [store](../controlplane/session_dispatcher/internal/store/mailbox.go) and the
[mailbox schema](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/session_dispatcher/migrations/dispatcher/00042_baseline.sql) require the
name. Only the Sandbox UID is optional today.

- **Sender and receipts.** Within a Session mailbox, the sender Identity name and UID scope
  the pending-message quota and idempotency key. An authorized retry from another Sandbox
  with that Identity, key, body and `from_session` label returns the original entry and its
  original provenance. Changing the body or label conflicts. An Identity caller retrieves
  a receipt by message ID and sender Identity pair, independent of the sending Sandbox.
- **Recipient.** The Session's execution Identity can send to itself without a grant.
  Other senders need `send_message` under `session_inbox_access`. Dispatcher checks the live
  Environment against the Session's Sandbox UID and evaluates the target and inbox tags.
  Removing the sender owner check would expand admission even for self-mail. Decide who may
  send to an unattached Session before changing these rules.
- **Optional provenance rollout.** After the sender policy decision, relax the storage check
  and both append paths together. Make the [CLI](../cli/internal/notifications/mailbox.go)
  and [App](../frontend/notifications/notification_status.tsx) omit the Sandbox label
  when absent. Keep caller-supplied attribution forbidden for Identity workloads.

**History writers.** [Runtime ingress](../history_service/internal/ingress/ingress.go)
takes the writer Identity from authentication and the execution Sandbox UID from the
WorkloadCredential's controller owner. [History](../history_service/README.md#session-writer-and-execution-sandbox)
pins both on first push. Central Sessions use the sampler service writer and announced
Sandbox. Reassignment needs an authorized change of execution host that fences the old
writer; sharing an Identity does not authorize a second host to append.

**Launcher grants.** [PolicyService](../policy/internal/rpc/launcher.go)
checks the launcher Identity UID as the grantee. The launched Sandbox owns the grant's
lifetime and is the exact target for mail. Session read, control and create grants target
the child execution Identity, so their scope can include other Sessions of that Identity.
Create also grants Environment read and bind for the exact Sandbox and bound Identity.
Preserve those placement and cleanup checks when decoupling Session lifetime from its host.

[Follow-up inventory](task_dag.md#identity_subject_audit--find-operations-that-assume-a-sandbox-caller)

### What has to survive a mailbox append retry?

[Actions](../action_service/internal/subscriptions/provider.go) and
[GitHub Observer](../github_observer/internal/sources/github/publication/fanout/deliveries.go)
can lose Dispatcher's reply before advancing their checkpoints. Preserve
[append idempotency](../controlplane/session_dispatcher/internal/store/mailbox.go)
on `(session_id, provider, source_event_key)`. Equal bytes return the original cursor
and add new matching subscriptions. Different bytes conflict.

Acknowledgement advances a cursor. Forgetting the key could wake the Session
again on replay. Before reclamation, choose a permanent stop to appends,
a bounded source replay window or enough retained evidence to detect retries
and conflicts. Webhook expiry and History projection cleanup cannot decide
mailbox retention. Preserve [payloads shared across recipients](../controlplane/session_dispatcher/README.md#mailbox-storage).

### Which records can stay as stubs, and which data needs a real delete?

**Operator preference, December 13.** Reclaim gigabytes of History and sampler
data first. Soft deletion of small Identity and Sandbox records is acceptable
where simpler. Housekeeping purges can wait.

1. Compare a missing Session with a “content purged” stub. For small records,
   consider retaining UID, name, owner and creation and deactivation times.
   Keep names unique among live records in scope.
2. Trace model context, requests, responses, tool outputs and diagnostic copies
   through journals, packed blocks and projections. Lossless block packing ([History](../history_service/internal/storage/pack.go),
   [Sampler](../sampler/internal/sessionstore/journal_packing.go)) cannot prove deletion. Verify the payloads are gone and measure space
   reclaimed per store. A hidden transcript may still have a full replay copy.
3. Compare explicit purge with expiry after stop. Preserve unread mail and
   History until [explicit deletion](task_dag.md#session_and_inbox_lifetime--decide-session-and-inbox-lifetimes).
   Account for commands, receipts, mailbox retention and one owner retrying after
   outages. Identity deletion alone must leave History intact.
4. Distinguish host-owned state from [managed HarnessStore Volumes](session_environment_model.md#derive-store-assignment-from-the-volume-reservation)
   that survive host deletion. Both can leave exported events. Respect the
   [Session purge scope](#delete-one-session-by-id) and deferred harness cleanup.

[Task](task_dag.md#linked_delete_rules--one-deletion-rule-per-kind-of-link)

## Environment placement and execution

### Which deployment routes a Session?

[Sessions](../controlplane/README.md) serves Dispatcher and EnvironmentService on `sessions:8080`. A delivery worker holds a Session lease. The Sandbox owner reconciles workloads, binds incarnations and publishes assignments. [Schema ownership](../controlplane/session_dispatcher/README.md#schema-changes).

For hosted Sessions, Dispatcher calls HarnessHost through [Runtime Gateway](../runtime_gateway/SPEC.md) on `runtime-gateway:8082`. For central Sessions, Dispatcher calls Sampler directly. Sampler uses the gateway for Executor operations. The gateway also relays controller lifecycle calls and observations. A restart loses local connections without moving Sessions or authorizing replay.

### Control plane, Kubernetes backend and Runtime gateway

Use the [component diagram](control_plane_components.md) to review proposed interfaces against [current routing](#which-deployment-routes-a-session).

- **Control plane.** Keep distinct
  Session and Environment APIs. Only this component accesses the shared PostgreSQL database for
  Sessions, Environments and Volumes. It owns desired state, backend assignment, reservations,
  admission, wake policy and placement.
  Crossplane can submit declarations through the management API.
- **Kubernetes backend inside the control plane.** Keep the reconciler as Go code with
  direct Kubernetes clients. Management supplies pinned inputs from Environment records. It renders templates,
  manages Pods, VMs and claims, and interprets native watches. Preserve workload UIDs,
  attachments and resource readings for diagnosis. Expose guarantees to placement: a cold
  restart with retained disks cannot satisfy a requirement to preserve processes.
- **Runtime gateway.** Authenticate callers and Runtimes, maintain connections, observe boot
  identity and readiness, and fence calls to the intended incarnation. Forward native
  `HarnessHost` calls from Dispatcher, `Executor` calls from the sampler and lifecycle calls
  such as Quiesce. Report Runtime observations separately from infrastructure status. Handling
  workload traffic requires neither Kubernetes management authority nor database credentials.

The whole control plane can exercise its Kubernetes ServiceAccount permissions. Limit
those grants to the necessary operations and namespaces. Have cluster administrators
enforce workload restrictions independently through admission policy, including which
ServiceAccounts and Secrets a Pod may use. A separate provisioner would make sense if
a cluster owner needed independent authorization or the API server were unreachable
from the control plane. Neither requires defining a universal provisioning protocol now.

#### Where the transaction ends

[Wake debit and generation](../controlplane/session_dispatcher/README.md) commit together. For a native Session's [store reference](session_environment_model.md#derive-store-assignment-from-the-volume-reservation), consider checking the reservation against concurrent teardown in the same transaction. Keep Session identity and provenance
after the Environment is gone. A commit cannot prove that a process stopped or a disk detached.
Before reuse, reconcile Runtime shutdown evidence and the backend's storage release evidence.

After a commit, reconcile the latest desired generation against live resources.
Recheck ownership and UID pins before mutations and resynchronize after watch gaps.
A failed read never proves removal. Volume creation already uses [durable allocation recovery](control_plane_components.md#storage-and-recovery) across provider calls.

Use authenticated gRPC for the Runtime gateway. The control plane authorizes registration
and incarnation changes. Gateway replicas [watch assignments](../controlplane/environments/internal/service/SPEC.md#runtime-assignments) independently. The Sandbox owner binds the workload. Operators can inspect expected endpoints even when all replicas are down. Losing a connection proves neither shutdown nor safe takeover. Define
replacement and revocation before supporting Runtime-initiated connections.

#### Provisioning and connection direction are independent

Today Environments and the Runtime Gateway dial managed Runtimes. A future Docker backend could use the Docker
API whether the gateway or Runtime dials. A user could instead enroll a
laptop and start a process that authenticates to the gateway and announces its capabilities,
with no provisioner at all. A name alone cannot claim an existing registration. Disconnecting
leaves the registration intact; revoking it grants no right to erase the laptop's files.
Expose start, wake, storage and transfer operations only where supported.

Test the boundary without Kubernetes: run the control plane with PostgreSQL, an in-process
fake backend and a local Runtime through the gateway. Exercise shutdown,
reconnect and stale reports during store transfer. Separately test an enrolled Runtime without
a provisioner and, once supported, a central chat Session without any Environment.

### What is an Environment across backends?

An **Environment** is the durable target a Session selects. Its registration holds its UID,
name and acting Identity binding. A Session can select it before a runtime connects and keep
targeting the same UID after the runtime disconnects or restarts.
The runtime reports readiness when it attaches. A request to start or stop compute is optional.
A locally started process should be able to attach without a Kubernetes object.

**Records.** Sandbox records and templates are rows in the Environment schema
([Environments](../controlplane/environments/README.md)); Kubernetes owns the concrete Pods or VMs and reports
their state. Git-authored `EnvironmentTemplate` declarations write through EnvironmentService; an
Environment kind is [`ENVIRONMENT_DECLARATIONS`](task_dag.md#environment_declarations--declare-environments-through-crossplane).
The operator chose (December 4) to start with today's monolithic record and revisit granularity
after the move. Splitting registration, credential binding, attachment and provisioning intent
remains open.

**Open design question.** Which parts need their own records? For example, an optional field on
the Environment could express the desire to run managed compute. Giving a provisioning request
its own ID would let a caller refer to an earlier request after a new one supersedes it. Do we
need that operation? Similarly, readiness can be learned from a reconnecting runtime. Which
attachment facts must a replacement replica remember to avoid routing commands to a stale runtime?
The answers inform the API, table layout and owning service.

Prefer **Environment** in the design and phase out “Sandbox” as terminology permits.

**Decided, 2026-12-14.** Persistent storage has its own lifetime. Operators can provision,
keep and delete storage without attaching compute. Releasing a Pod or VM
leaves the workspace and any persistent harness state intact.

**Selected direction: Environment as a composition.** Keep the named Environment.
It brings together an Identity, compute configuration and references to independently
managed storage. Start with one **Volume** resource with a purpose, `Workspace` or
`HarnessStore`. Purpose describes what the data is for; layout describes how a backend
can mount it. Replacing the workspace changes one Volume reference. Hosted Sessions
still need the original harness data to resume.

**TODO (`LINKED_DELETE_RULES`):** Should the App's Environment deletion dialog offer an
unchecked "Also delete Volumes" checkbox? Show which workspace and harness store would
be deleted and let the operator keep either one. Consider whether the App can request
each selected Volume's deletion after the Environment releases it, and how to report
any Volume that remains because another Environment attached it.

**[Independent Volumes](../controlplane/environments/internal/service/SPEC.md#independent-volumes).** Environments Postgres records the Volume ID, purpose,
desired configuration and exact backing reference. Kubernetes answers whether the
referenced PVC still exists. Extend the [current claim UID and layout checks](../controlplane/environments/SPEC.md#state-pvc)
to independently managed Volumes. Show the last observation and its age separately
from the operator's intent to keep or delete the Volume.

- Before the first binding, report provisioning. Once bound, check the claim in the service's
  configured cluster by namespace, name and UID. Even a matching PVC can be pending, terminating or lost.
  A bound claim alone cannot establish that a harness can read its database.
- If Kubernetes confirms the pinned claim is missing or a different UID occupies the
  name, report that the original backing is unavailable. Preserve the reference for
  diagnosis. Never silently provision an empty replacement, adopt the new claim or
  delete it during cleanup. The underlying data may still be recoverable.
- If the API is unreachable or access is denied, report unknown with the reason.
  Recheck before a new attachment and use a UID precondition for deletion.

For example, delete a harness PVC while compute is stopped, then create an empty PVC
under its old name. A wake must explain why the Session cannot resume and leave the new
claim untouched. The Session and its retained History remain addressable.

How should the operator distinguish an intentionally idle Environment from one waiting
for a requested compute instance to start?

**Proposal for replacing shared compute (2026-12-14).** Can [hosted Sessions](session_environment_model.md#session-relationships)
resume on replacement compute using the Environment's Volume references and shared
acting Identity? A provisioner could select a compatible template,
recheck the Identity UID and authorization, and issue a fresh workload credential for
the replacement compute. Decide when a default template suffices and when the operator
needs to pin one.

Test this with two Sessions that share a harness store and wake simultaneously. Both
should reach one replacement host. Could the store ID coordinate those requests even
after a workspace change? A stale request naming the old workspace must not start a
second host against the same store.

**Decided, 2026-12-14.** Manage workspace and harness storage independently. An operator
can delete a workspace and attach a fresh one while retaining the native Session stores.

**Preferred grouping:** one harness storage object per Environment that hosts Sessions.
One Codex app-server already serves multiple Sessions there. A single PVC could hold both
its database and the Claude Code data for all hosted Sessions. Each harness keeps its own
files, but the operator manages their storage together, separately from the workspace.
Keeping either store alone should not [block Identity deletion](identity_ownership.md#3-deleting-an-identity).

**Replace the workspace while keeping harness storage.** An operator wants to reclaim
disk space by deleting a large shared workspace, then resume the same hosted Sessions
with a fresh workspace. This gives the Codex and Claude Code stores a reason to outlive
both compute and workspace files.
How would each resumed Session learn that files it remembers may no longer exist?
Attaching a different existing workspace would be a useful option later, but has no
immediate use case. A fresh workspace requires neither moving nor forking an existing one.

Defer tracking which Identity previously used a workspace. If operators need help avoiding
accidental exposure of sensitive files, the app could show that information when attaching
a workspace. Prior use would neither grant nor block attachment.

Use [quiescence](#what-must-stop-before-an-environment-can-go-away) to test proposed object
boundaries. For each part we could replace or delete independently, ask which work must stop
and which obligations survive. Could a separate Session host record track responsibility for
local journals until History acknowledges them, even after the Pod is gone? Compare that with
tracking the same obligations on the Environment record.

The Sandbox UID still fences Dispatcher placement and is retained in History. The controller seals
Sessions and deletes workload resources by UID label before removing the Sandbox row; it does not
rely on Kubernetes garbage collection. [Environments](../controlplane/environments/README.md#design-notes)

With Identity claims enabled, Environments registers its Sandbox claims with PolicyService.
PolicyService refuses Identity deletion while a claim exists, and the owner periodically syncs
its claims across the database boundary. [Identity claims](../policy/SPEC.md#identity-claims)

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

**Automatic idle suspension is optional in the design.** The operator rarely uses it.
If it complicates a proposed lifecycle, compare what we could simplify by dropping it
with what manual suspend, resume and safe shutdown would still require. No removal is planned.

#### When does an Environment need running compute?

Today an operator creates an Environment first and manages its lifecycle separately from
the Sessions that use it. Explicit controls made the transitions easier to reason about.
Keeping compute running with no active Sessions may be convenient, but the operator does
not require it. Whether an Environment needs to exist before its first use is also open.

**A workspace is useful without allocated compute.** An operator pauses work for a few
days and releases the Environment's CPU and RAM. On return, they should be able to resume
the same hosted Session with both their workspace edits and the Codex or Claude Code
harness state intact. Both must survive compute removal, even if stored separately.

Compare explicit control with creating an Environment on the first request to host a
Session and releasing compute when the last Session closes or all Sessions go idle.
How would an operator tell why compute stayed up, stopped or restarted, especially if new
work arrived during shutdown?

An [Action box](#could-an-action-box-be-an-execution-only-environment) could use the same
provisioning path without ever hosting a Session. A build running there still needs compute
even with zero Sessions. Conversely, a caller might finish with the box long before its
Session closes. What signals that the caller is done, and who cleans up if it disappears?

#### What must stop before an Environment can go away?

**Open design question.** Why should deleting an Environment require one operation that
coordinates compute shutdown, Session admission, journal sealing and delivery to History?
For each dependency, name the guarantee that would fail without it. Compare the current
[deletion protocol](../controlplane/environments/SPEC.md#deletion) with a design where each owner can
finish its own work after another owner goes offline.

Consider whether hosting Sessions has a lifetime of its own alongside registration,
credentials, runtime attachment and provisioning. Test the split against three cases.

- **Unused Environment.** What durable evidence rules out local work and Session journals once
  concurrent starts are fenced? Could deletion finish without starting a Runtime to seal them?
- **Execution only.** Compare an [Action box](#could-an-action-box-be-an-execution-only-environment)
  with an Environment where a central Session runs commands while its harness lives elsewhere.
  Who stops new execution, accounts for outstanding commands and reports uncertain outcomes?
  What evidence lets us skip Session quiescence even if an earlier Runtime hosted a harness?
  What happens to the central Session when it loses this executor?
- **Hosted a harness.** Which local state must survive compute shutdown? Could the host hand
  off a sealed journal for independent delivery to History? What evidence would allow storage
  reclamation if delivery stalls or a previous incarnation cannot return?

An empty list of open Sessions cannot rule out a prior journal or an in-flight start.
Distinguish stopping compute, detaching a host, deleting a registration and reclaiming
storage. For each, identify what must complete synchronously, what can finish later and
who can recover after a crash. This review leaves the object boundaries and protocol open.

#### Sketch: two ways to start an Environment

The rows illustrate responsibilities in two example workflows. They can share API objects,
tables and services. The operator registers an Environment once. Sessions target its UID even
when there is no runtime connected. [Environment record task](task_dag.md#environment_record_granularity--reconsider-the-environment-records-granularity)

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

Use [changing Identity together](identity_ownership.md#changing-identity-together) to test
the boundary between Sessions and Environments. Which binding changes must commit together,
and what must happen outside that transaction before work can use the new Identity?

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

**Proposed test fixture:** give operators and tests the same way to start the Environment
Runtime on a machine outside Kubernetes. A test starts the real process with a temporary
workspace and a test workload credential. With no cluster or Kubernetes API available,
have a Session execute a command through Agentplane and read back a file it wrote. Stop
the process and verify that the target becomes unreachable. Restart it and verify that
the Session can use the same workspace through the new authenticated attachment.

**Decided for trusted tests (2026-12-14).** The Runtime and local proxy can run as
ordinary processes without Docker or Kubernetes. Use test credentials only. A request
sent through the proxy can exercise authentication and egress policy. This fixture
provides no isolation from host files or processes and cannot enforce proxy use or
protect the proxy's credential from the workload. Use an isolated fixture to test
those guarantees. Support for this mode outside tests remains open.

Build on the [standalone Runtime tests](../env/e2e/README.md). Move command, file and
reconnect tests that need only this path off the cluster. Keep cluster tests for Pod
provisioning, credential mounts and volume lifecycle.

#### Which target does a caller need for a command or a turn?

A hosted harness runs the agent loop for a **Session**. For example, one Codex app-server can
host several Sessions, while Claude Code runs a process per Session. An execution backend runs
commands and handles files in an **Environment**. Agentplane's native executor and upstream
`codex exec-server` are implementations. A hosted Codex Session can use a separate executor.

An Environment can serve as an executor without ever hosting a harness. For example,
the [central sampler](../sampler/SPEC.md) runs the Session loop and uses `exec_command`
to run a command in the Environment's shell, such as Bash. An external MCP agent can
also use a shell while its conversation runs elsewhere.
[Session role boundaries](session_environment_model.md#role-boundaries-and-routing) · [Execution backends](../env/runtime/execution/README.md#backend-configuration)

Runtime already distinguishes these. Dispatcher delivers Session commands through `HarnessHost`.
Runtime reports harness process IDs and their hosted Sessions in operator diagnostics. The typed
`Executor` returns an execution-session ID and scopes process handles to an executor incarnation.
A backend restart can invalidate a process handle while the Session still targets the same
Environment UID. Retrying a command with an unknown outcome can run it twice.
[HarnessHost status](../harness_host/README.md#session-status) · [Executor contract](../env/api/executor.proto)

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

Yes. An external MCP agent can use the Agentplane CLI, egress proxy and gRPC services
inside an Environment without starting a Session there. Use the same acting Identity
binding, inventory and Runtime [Executor](../env/api/executor.proto) as a Session's
execution target. An execution-only Environment needs no harness, Session journal,
History delivery or Session quiescence. It still has to
[account for outstanding commands](#what-must-stop-before-an-environment-can-go-away).

##### Unified Environment API for callers

**Design direction, 2026-12-28.** The integration app and agents compose the same
RPCs. An agent can call gRPC directly or use one thin Action per RPC. Actions
owns approval, delegation and the Action result. Give `CreateEnvironment` a
typed compute spec, usable without a template. The app can prefill it from a
preset; an agent can copy a working combination from a guide. Show the resolved
settings, acting Identity and requested grants for approval when needed.
Validate backend support at execution and return the accepted spec in
`GetEnvironment`. Start with documented recipes and actionable errors (e.g.
the VM requires a `BlockFilesystem` workspace but the supplied Volume is a
`DirectoryTree`). No requirements discovery RPC is needed initially.

The backend chooses implementation details such as the storage driver. A writable root
can come with compute. It grants neither root privileges nor a retained workspace:

- A [Pod](../../cluster/cdk8s/agentplane/environment_sandbox.py) loses its container
  layer on container replacement. The isolated executor's home and `/tmp` use
  `emptyDir` mounts that last for the Pod.
- The [VM](../env/images/vm.nix) discards root writes at stop. The
  [workspace and harness home](../controlplane/environments/docs/vm_sandboxes.md#guest-and-storage)
  live on separate retained mounts.

**Service RBAC.** Environments authorizes the effective caller on every RPC.
For a direct agent call, use the authenticated Identity. For an Action, verify the
[delegation](../docs/delegated_authorization.md) for that method and check
the same Identity grants at dispatch. Action approval can permit forwarding
a request. It supplies no Environment permissions. Never fall back to the
Action Service's direct launcher role when a delegated request fails.

The following exchanges sketch the proposed service contract. Single letters
stand for IDs, and `IMAGE` and `HOSTED_IMAGE` for images pinned by digest.
Responses show selected fields. The new create and Volume rules extend today's
[Environment rules](../docs/adr_environment_rules.md); see
[current restrictions](#implementation-and-open-questions).

###### Presets, grants and templates

An **app preset** fills editable fields. A **service grant** limits what the
caller can submit successfully. For example, the Build preset might fill in
2 CPUs and a 20 GiB workspace. The operator can select it and change the CPU
limit to 4. A builder with the exact grant below can launch at 2 CPUs without
selecting any preset, but gets a refusal at 4 even if it sends `preset: Build`.
Treat the preset name as optional provenance. The Volume grant separately
checks the pool, purpose, layout and size when the workspace is created.

Today's [EnvironmentTemplate](../controlplane/environments/templatespec/types.go)
also supplies the actual Pod or VM definition. Keep that construction in the
backend. For example, callers need not specify how to mount credentials or
connect a proxy sidecar. Start with one service implementation per supported
case. If operators need several implementations for the same caller options,
decide whether their differences warrant another typed option. Avoid requiring
callers to name a mutable template to get the requested behavior.

###### Which agents can launch a build Pod?

An operator gives builders A and B the same role. Each can launch only as
itself, with one workspace it created in pool P. The operator configures P
to use cluster `build-east` and a disposable StorageClass. Here is the proposed
Crossplane PolicySet:

```yaml
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicySet
metadata: { name: build-pods }
spec:
  forProvider:
    rules:
      - type: environment
        operations: [create]
        launches:
          - boundIdentity: { self: true }
            workspace: required
            harnessStore: absent
            wakeOnSend: false
            compute:
              kubernetesPod:
                cluster: build-east
                image: IMAGE
                root: writableContainerLayer
                tmp: { lifetime: pod, medium: disk, limit: 20Gi }
                requests: { cpu: 500m, memory: 1Gi }
                limits: { cpu: "2", memory: 4Gi }
      - type: volume
        operations: [create]
        volumes:
          - pool: { uid: P }
            purpose: Workspace
            layout: DirectoryTree
            maxCapacityBytes: "21474836480"
      - type: volume
        operations: [read, attach, delete]
        volumes:
          - pool: { uid: P }
            purpose: Workspace
            createdBy: { self: true }
```

A policy writer binds the role once per Identity with
[PolicyService](../policy/api/policy_service.proto). The resulting bindings
pin both the subject and the set by UID. The agents cannot issue these grants.

```text
GrantIdentityPolicyBinding {identityName: builder-a, identityUid: A, policySets: [build-pods], idempotencyKey: builds-a}
→ {binding: {spec: {subject: {identity: {uid: A}}, policySetRefs: [{name: build-pods, uid: R}]}}}
GrantIdentityPolicyBinding {identityName: builder-b, identityUid: B, policySets: [build-pods], idempotencyKey: builds-b}
→ {binding: {spec: {subject: {identity: {uid: B}}, policySetRefs: [{name: build-pods, uid: R}]}}}
```

Environments reads the effective PolicySets through its policy watch. A
missing grant denies the launch. If the reader is unhealthy or hasn't synced,
fail closed. Require **one complete launch entry** to match. Compare typed values after
normalizing quantities (2 CPU equals 2000m). Never combine the image from one
entry with the limits from another. Missing required options fail validation.
Unlisted optional settings must stay at their defined defaults (no extra inbox
tags, for example). The service constructs the Pod, including its security
context, credentials and mounts. This API accepts no raw Pod patches.
Persist the checked spec so changing an app preset cannot change a retry or wake.

**Allocate retained storage explicitly.** Only `CreateVolume` allocates it.
`CreateEnvironment` accepts existing Volume UIDs. An omitted optional slot stays empty;
a missing required UID fails validation. Neither omission nor a template allocates
storage. Defer a portable scratch Volume with automatic deletion. `DeleteEnvironment`
releases attachments after teardown; it never deletes Volumes. An agent can
[separately delete a disposable workspace](#which-volumes-can-an-agent-delete)
with the appropriate grant.

###### Agent building a checkout

Builder A chooses a fresh Volume UUID W. With 20 GiB left in P, the first
call consumes the remaining budget. An exact retry after a lost response
returns W. A new 20 GiB allocation by B now gets `RESOURCE_EXHAUSTED`.

```text
CreateVolume {uid: W, poolUid: P, purpose: Workspace, layout: DirectoryTree, capacityBytes: "21474836480"}
→ {volume: {request: {uid: W}, poolUid: P, createdByIdentityUid: A}}
```

A submits this proposed `CreateEnvironment` request, either directly or
through a thin Action. The caller supplies the desired binding. Authentication
supplies the caller UID used to evaluate `self`.

```yaml
name: build-42
actingIdentityUid: A
workspaceVolumeUid: W
wakeOnSend: false
compute:
  kubernetesPod:
    cluster: build-east
    image: IMAGE
    root: writableContainerLayer
    tmp: { lifetime: pod, medium: disk, limit: 20Gi }
    requests: { cpu: 500m, memory: 1Gi }
    limits: { cpu: "2", memory: 4Gi }
```

Consider three attempts before the successful launch:

| Change to the request                                        | Environments decision                                                                        |
| ------------------------------------------------------------ | -------------------------------------------------------------------------------------------- |
| A asks for `tmp.medium: memory`, even via an approved Action | `PERMISSION_DENIED`: the grant allows disk only.                                             |
| A sets `actingIdentityUid: B`                                | `PERMISSION_DENIED`: the proposed binding fails `self`.                                      |
| B asks to run as B with W                                    | B passes the launch rule but lacks `attach` on W. Hide W as `NOT_FOUND` if B cannot read it. |

None reserves W or starts a Pod. Environments also rechecks grants when
admitting a queued launch: if A's binding expired before dispatch, deny it.
For the original request, check that W is compatible and available, reserve
it with the Environment and return the new UID. The caller waits for the
Runtime before opening an [Executor](../env/api/executor.proto) stream:

```text
CreateEnvironment (above)
→ {name: build-42, uid: E}
GetEnvironment {environmentUid: E}
→ {environment: {uid: E, identityUid: A, observedState: {readiness: {state: READINESS_STATE_NOT_READY}}}}
GetEnvironment {environmentUid: E}
→ {environment: {uid: E, identityUid: A, observedState: {readiness: {state: READINESS_STATE_READY}}}}
OpenSession {scope: {destination: {target: {name: build-42, uid: E}}}, requestId: open-1}
→ {executionSessionId: X, incarnationUid: K}
```

Keep that stream open. Below, `scope` repeats the same destination with
`expectedIncarnationUid: K`. Environments checks the current binding to A.
X is an execution handle, not a hosted conversation. After preparing the
checkout in W, run a build:

```text
StartProcess {scope, executionSessionId: X, requestId: start-1, processId: J,
  cwd: "file:///state/workspaces/project", argv: ["./build.sh"],
  environmentPolicy: {inherit: all, ignoreDefaultExcludes: true}}
→ {processId: J, status: {outcome: OUTCOME_COMPLETED}}
ReadProcess {scope, executionSessionId: X, requestId: read-1, processId: J, maxBytes: 65536, waitMs: 1000}
→ {chunks: [{seq: "1", stream: stdout, data: "b2sK"}], nextSeq: "2", exited: false}
ReadProcess {scope, executionSessionId: X, requestId: read-2, processId: J, afterSeq: "1", maxBytes: 65536}
→ {exited: true, exitCode: 0}
```

A successful start acknowledges dispatch. Read the exit code separately.
Never replay a command with an unknown outcome. Keep time and output bounds on
[one-shot commands](../action_service/sandbox/README.md#tool-surface).

For this example a policy writer grants A deletion on E after launch.
Whether to issue that grant automatically is [open](#decisions-still-needed).

```yaml
rules:
  - type: environment
    operations: [delete]
    environments:
      - sandbox: { uid: E }
        boundIdentity: { self: true }
```

Close the execution stream and tear down compute. W stays charged until retirement.

```text
DeleteEnvironment {environmentUid: E} → {}
DeleteVolume {uid: W} → FAILED_PRECONDITION (still attached during teardown)
ListVolumes {} → {volumes: [{request: {uid: W}, poolUid: P}]}  # after detach
DeleteVolume {uid: W} → {}
```

To reuse W instead, skip the delete calls for W and pass its UID to the next
launch, even from another Session of A. A shell that needs only the CLI could
omit both Volumes if the Runtime and its grant allow it;
[volume-free startup remains open](#decisions-still-needed).

###### App launching a native agent

Default each required storage slot to **Create new** using the preset's pool,
layout and size. Offer **Use existing** independently for each one. One click
on **Launch** runs this exchange for Identity I. Here the app uses its direct
manager role, with a hosted Runtime image, durable pool D and two fresh UIDs.
The operator has chosen a read-only root and memory-backed temporary files.

```text
CreateVolume {uid: V, poolUid: D, purpose: Workspace, layout: DirectoryTree, capacityBytes: "21474836480"}
→ {volume: {request: {uid: V}, poolUid: D}}
CreateVolume {uid: H, poolUid: D, purpose: HarnessStore, layout: DirectoryTree, capacityBytes: "8589934592"}
→ DEADLINE_EXCEEDED
CreateVolume {uid: H, poolUid: D, purpose: HarnessStore, layout: DirectoryTree, capacityBytes: "8589934592"}
→ {volume: {request: {uid: H}, poolUid: D}}
CreateEnvironment {name: review-17, actingIdentityUid: I, workspaceVolumeUid: V, harnessStoreUid: H,
  compute: {kubernetesPod: {cluster: build-east, image: HOSTED_IMAGE, root: readOnly,
    tmp: {lifetime: pod, medium: memory, limit: 1Gi},
    requests: {cpu: 500m, memory: 2Gi}, limits: {cpu: "2", memory: 8Gi}}}}
→ {name: review-17, uid: F}
```

Show any partial allocation if launch fails. **Retry** keeps both UIDs and
the original launch intent. Choosing an existing workspace skips its create
call. The app then calls [Dispatcher](../controlplane/session_dispatcher/api/session_dispatcher.proto)
with its separate Session authority:

```text
CreateSession {sessionId: S, identity: {uid: I}, spec: {cwd: /state/workspaces/project,
  placement: {environmentHosted: {environmentUid: F, harness: HARNESS_CODEX}}}}
→ {session: {sessionId: S, identity: {uid: I}}}
SubmitInput {sessionId: S, commandId: C, text: "Review the checkout."}
→ {dispatch: {sessionId: S, commandId: C, environmentUid: F}}
```

For an Identity caller, [Session creation](../docs/adr_environment_rules.md#decisions)
requires both `bind_session` on F and `session_access.create` on I. The
build role grants neither. Suspend and resume F between uses. Moving the
conversation requires [reattaching with H](session_environment_model.md#two-relationships-one-session);
mounting V alone restores only files. A central Session using F solely for
commands needs no local harness store.

##### Which fields belong to a backend?

Keep the rules for who can allocate, attach, run and delete in Environments.
Use typed variants for what only a particular backend can configure or observe.
In the build example, the pool UID is the only part of `CreateVolume` that
selects where to allocate the workspace. Here is the proposed split, using
Docker as a possible second backend.

- **StoragePool.** The UID, capacity budget and deletion policy apply across
  backends. Operator configuration selects one target: for example,
  `kubernetes { clusterRef, storageClass }` or `docker { daemonRef, driver }`.
  Keep that target stable for the pool's lifetime. Editing the budget must never
  redirect a retry or cleanup to another cluster or daemon.
- **Volume.** Record the UID, creator, pool UID, purpose, layout, requested bytes
  and lifecycle independently of the backing object. Keep the exact backing
  reference separate from the latest observation. For Kubernetes, pin the PVC
  namespace, name and UID. A Docker backend must also distinguish the original
  volume from a replacement under the same name. If it cannot safely identify
  the original, refuse to attach or delete by name alone.
- **Environment.** Keep the acting Identity, Volume UIDs, desired running state
  and runtime readiness common. For managed compute, select a target and a
  typed launch spec. Kubernetes Pod requests and limits belong in the Pod spec;
  a Docker container could specify its own CPU and memory limits. Validate the
  combination of compute and storage before launch. A Kubernetes Pod cannot
  mount a Docker daemon's local volume just because both support `DirectoryTree`.
  Commands still target the Environment UID. A running container alone does
  not establish that its authenticated Runtime is ready to execute commands.

**Pool budgets cover requested capacity.** Agentplane checks the sum of
reservations when admitting an allocation. The storage backend decides whether
and how to limit writes. Agentplane neither measures filesystem usage for this
check nor requires proof of a driver limit, even for unattended allocations.
For example, five active 20 GiB Volumes exhaust a 100 GiB pool whether they
are empty or the driver lets them store more than 100 GiB in total.

**Migration.** Today's [Volume API](../controlplane/environments/api/environment_service.proto)
exposes the StorageClass and PVC fields directly. For pool allocations, derive
the class from the Kubernetes pool and keep those fields readable for old
clients. Remove the database requirement for a StorageClass before accepting
another backend. Test the common allocation, retry and retirement rules with
a backend fixture that has no PVCs or StorageClasses.

##### Implementation and open questions

| Need                 | Today                                                                                                                 | Would become                                                                                                                                                                                                  |
| -------------------- | --------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Run commands         | `sandbox/exec`: one bounded Bash script over `pods/exec`                                                              | Actions over [`Executor`](../env/api/executor.proto): `OpenSession`, `StartProcess`, `ReadProcess`, `WriteProcess`, `SignalProcess`, `TerminateProcess`, `GetFileMetadata`, `OpenFile`/`ReadFile`/`CloseFile` |
| Create               | `sandbox/create`; `orchestration_v1/launch_sandbox` approves, then calls `CreateEnvironment` with Identity and grants | a creation workflow over [EnvironmentService](../controlplane/environments/api/environment_service.proto) `CreateEnvironment`                                                                                 |
| Inspect              | `sandbox/{list,get,get_template}`; `environments/{list,get}`                                                          | `ListEnvironments`, `GetEnvironment`, `ListEnvironmentTemplates`, `GetEnvironmentTemplate`                                                                                                                    |
| Dispose and the rest | `sandbox/dispose`; `environments/resume`                                                                              | `DeleteEnvironment`, plus `Suspend`/`Resume`/`WakeEnvironment` and `SetEnvironmentIdentity` where they apply                                                                                                  |

**Today.** EnvironmentService admits the app as manager by service SVID.
Actions is a [launcher](../action_service/orchestration_v1/README.md#the-contract).
Identity grants cover `read`, `resume` and `bind_session`.
[Volume RPCs](../controlplane/environments/internal/service/SPEC.md#independent-volumes)
are manager-only. `CreateEnvironment` requires a template. Staging allocates a
retained Volume for each omitted template slot. Migrating callers must replace that
implicit allocation with explicit requests.

The operator decided the split on 2026-12-26: "let's split it. we can do it incompatibly ... cause
we wanted the harness stuff to be movable between environments". Each staging template has two
retained volumes ([template schema](../controlplane/environments/templatespec/types.go),
[durable state](../env/runtime/SPEC.md#durable-state-and-recovery)):

- **State volume:** `session-resources.db` (Session admission records, History ingress
  acknowledgements and the Environment seal, under `environments/<environment>/` when scoped);
  `sessions/<session>/journal.sqlite` and `sessions/<session>/claude/` (`CLAUDE_CONFIG_DIR`);
  `codex/` (`CODEX_HOME`); in a VM, the harness `HOME` at `/state/home`. A HarnessStore Volume
  fills this slot and can move to another Environment.
- **Workspace volume:** working files under `/state/workspaces`. The isolated Pod executor
  mounts only this claim ([Pod template](../../cluster/cdk8s/agentplane/environment_sandbox.py)).

Runtime hashes the paths `execution/` and `commands/` under the state directory into systemd
scope names. Neither path holds stored data.

##### Implementation sequence

**First milestone:** one builder allocates a workspace, launches an allowed
Pod as itself, runs a build, deletes the Environment and reuses the checkout
on a second Pod. No hosted Session or HarnessStore is needed. Verify that a
second builder with the same role cannot access the first builder's workspace.

**Independent work that can start now:**

- **Runtime without a HarnessStore.** Separate Executor startup from opening
  the native Session database. Start a workspace-only Pod, run a command,
  replace the Pod and read the result from the workspace. Assert that no
  harness PVC was allocated. Refuse native Session placement on this target
  and test that the hosted path still recovers its Session after replacement.
- **Executor authorization.** Start on an existing Environment. Extend the
  [Runtime proxy](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization)
  to admit direct and delegated Identity calls to Executor methods only.
  Check the [live binding](#who-can-run-commands-in-an-environment) and
  incarnation. Test an allowed command, a queued command after a rebind
  and a stale handle after Runtime replacement.
- **Storage pools.** [Manager and provider implementation](https://github.com/agentydragon/ducktape/pull/28577).
  Roll out readers first. Configure pools, inventory legacy Volumes, confirm
  assignments with the operator and reconcile totals. Keep legacy creates
  working while callers migrate.

**After the pool API is available, two changes can proceed independently:**

- **App.** Keep one-click Launch. The [form](../frontend/sandboxes/list.tsx)
  already passes selected UIDs and keeps a manual create UID for retries.
  Today “Template default” sends empty UIDs. Give presets pool, layout and
  size defaults. For each fresh slot, retain the original request and call
  `CreateVolume` before launching. A pool response can include a resolved
  StorageClass for compatibility; retry the original pool-only request.
  Simulate a lost Volume reply followed by a failed launch. Retry must yield
  exactly one workspace and one HarnessStore. Also test one reused slot.
- **Agent Volume grants.** Record the effective creator UID. Authorize create
  against the pool, filter inventory and check attach and delete separately.
  Exercise the same grants over gRPC and delegation. Verify that a second
  Session of A can reuse W, while B cannot read, attach or delete it.

**Combine the paths:**

1. Settle the caller-controlled Pod fields and matching rules below. Implement
   the typed launch request and Environments evaluator together. Require
   explicit Volume UIDs for required slots on this path. Run the
   [build exchange](#agent-building-a-checkout) directly, including the
   three refusals. Use an explicit per-Environment delete grant for this test.
2. Add thin Actions over the authorized RPCs. Resolve execution stream
   lifetime and output bounds before replacing `sandbox/exec`. Repeat the
   build through Actions, including a grant expiring before dispatch.
3. Migrate [the old launcher](../action_service/orchestration_v1/launch.go)
   and remaining template callers. Verify no caller relies on omission
   before removing implicit allocation. Require a pool on every new managed
   Volume once callers supply it. Defer compute pools and a Docker backend.

**Stop and delete authority.** For now, if A launches an Environment for B,
only the operator or an approved Action using an Action Service execution
profile may stop or delete it. Require direct service authority for that
operation and the exact Environment UID. Neither A's launch nor B's binding
confers this right. Test both callers directly and through delegated Actions.
An approval for a delegated call never switches it to service authority.
Stopping preserves attachments; deletion releases them after teardown.
Neither deletes the Volumes.

###### Decisions still needed

- **Pod options.** Which fields should the service fix? Start with
  [one exact combination](#which-agents-can-launch-a-build-pod) per rule
  or support ranges for CPU, memory and temporary storage?
- **Self-service lifecycle.** For a launch by A as A, should creation issue
  [a delete grant on the exact UID](environment_rules.md#remaining-operations),
  or should a standing rule match both creator and current binding? Decide
  which stop and resume operations to expose on execution-only Environments.
- **Execution through Actions.** An [execution session](../env/runtime/execution/SPEC.md#sessions-and-effects)
  lives on a held `OpenSession` stream. Who keeps it open between unary
  calls and cleans up after the caller disappears? Where should the timeout
  and output bounds of today's `sandbox/exec` live?
- **Zero retained Volumes.** Can a CLI-only Environment also omit its workspace?
  The first milestone requires only that execution can omit the HarnessStore.
- **Sharing.** How should operators grant another Identity access to a Volume?
  What must happen to attachments when the Environment changes Identity?

##### How much can agents allocate without approval?

If each allocation needs operator approval, quotas could wait. Before allowing
unattended creation, consider the aggregate: a 20 GiB per-request limit still lets
one agent reserve 200 GiB across ten requests. A per-Identity quota bounds one
agent. A shared pool can bound a group even as workers acquire new Identities.

**Storage pool proposal.** Configure pools through Crossplane. Bind each pool to
one backend instance. For Kubernetes, start with one cluster and one StorageClass
per storage pool. For Docker, a pool could select a daemon and volume driver.
The caller chooses the pool; the pool determines placement and reclaim behavior.
Pools can share physical storage. Environments tracks reservations.

For example, give agents permission to allocate from a `builds` pool with a 100 GiB
ceiling. An operator can choose `builds` or `general` even when creating a workspace
for the same agent.

- `CreateVolume(poolUid, …)` names the pool to charge. Environments checks the
  caller's grant on that pool and reserves the requested capacity atomically with
  accepting the create. Concurrent requests compete for the remaining capacity;
  an exact retry consumes it only once. Apply this to direct RPCs and Actions alike.
- Keep the pool UID on the Volume. Count the requested capacity of all active
  claims, including detached Volumes and pending deletions. Release the charge when
  Environments [retires the Volume](../controlplane/environments/internal/service/SPEC.md#independent-volumes)
  after confirming the claim is gone. Permission to allocate grants no access to
  other Volumes in the pool.
- At Environment creation, check that the compute backend can attach the requested
  Volumes. Even within one cluster, [node affinity](../controlplane/environments/docs/sandbox_storage.md)
  can pin a workspace to a node the compute pool excludes.

**Independent storage rollout.** Start with manager calls on one cluster. Test
two concurrent 20 GiB allocations with only 20 GiB left: exactly one succeeds,
retrying the winner after a lost reply costs nothing extra, and retiring its
claim restores 20 GiB. This needs neither compute pools nor agent permissions.

Aim for one pool per active managed Volume. Require a pool UID for agent creates
from the start. Migrate the app and launchers before requiring it on all creates.
For legacy claims without a known assignment, use operator-only pools matching
the existing cluster and StorageClass. Preserve the backing data and permissions.
Multiple pools can share a class, so the class alone cannot identify an agent's
pool. An operator pool may have no capacity ceiling.

**Possible later extension: compute pools.** Give each pool one CPU and memory
budget. An idle machine still counts, and a single machine can run multiple builds.
The backend computes each Environment's charge from its resource limits.

For Kubernetes, validate requests and limits in the Pod spec at creation. The
scheduler uses requests. The pool charges limits, including those of sidecars.
For example, four [build containers](../../cluster/cdk8s/agentplane/command_sandbox.py)
with the [build role](#which-agents-can-launch-a-build-pod) request 2 CPU cores and 4 GiB together but charge 8 cores
and 16 GiB before sidecars. Show the caller the full charge.

Suspended Environments count against storage pools only. Keep the compute pool
UID and release the CPU and RAM reservation once compute stops. Both explicit
resume and automatic wake must reserve capacity again. If another Identity
wakes the Environment, does wake authority suffice or must that Identity also
have permission to allocate from the pool?

##### Which Volumes can an agent reuse?

Start with a standing `attach` grant for Volumes the caller created. On
`CreateEnvironment`, check each supplied Volume against the effective caller's
Identity UID and the proposed Environment binding. All three UIDs (creator,
caller and acting Identity) must match for self-service. This lets another Session
of the same Identity reuse the checkout. An operator-created checkout or one with
unknown provenance does not match. Check compatibility and exclusive reservation
as usual. Attachment and deletion require separate grants.

##### Which Volumes can an agent delete?

Give agents a standing [PolicySet](../docs/adr_environment_rules.md) rule for
disposable build workspaces. Keep durable workspaces and HarnessStores under
operator control. Example proposed syntax:

```yaml
rules:
  - type: volume
    operations: [delete]
    volumes:
      - pool: { uid: <builds-pool-uid> }
        purpose: Workspace
        createdBy: { self: true }
```

Environments records the effective caller's Identity UID at creation, including
through Actions. On `DeleteVolume(W)`, check the current grant against the stored
pool UID, purpose and creator together. Two Sessions acting as the same Identity
can clean up each other's builds. This rule excludes a workspace an operator
created for them. Require an explicit `createdBy: { any: true }` for pool-wide
cleanup. Reject an omitted creator selector. Block deletion while the Volume is
reserved (including during suspension) or held for inspection.

Pool usage measures active claims. Environments does not track physical
reclamation after PVC deletion. With Kubernetes `Retain`, the data can still
occupy disk after the charge ends. For disposable builds, prefer a class with
the `Delete` reclaim policy (e.g. [`piraeus-ssd-local-delete`](../../cluster/cdk8s/piraeus_storage.py)).
Keep execution and deletion records outside the writable workspace.

##### Environment lifetime and current Action boxes

**Working preference.** When the last compute and storage resources are gone, avoid
keeping an empty Environment just to hold a name and configuration. Revisit this if
something needs to address the same target across replacement of all those resources.

Today `sandbox/create` starts a plain Pod from an offered template for the requesting Identity.
`sandbox/exec` runs a bounded script through Kubernetes `pods/exec`. Actions checks its box labels
and the caller's Identity UID. A hosted Environment has a separate inventory and creation path.
Its Executor proxy admits configured service peers. The runtime-model plan already proposes shared
provisioning where the contracts match, and the freezer records eventual convergence.
[Action box contract](../action_service/sandbox/README.md) · [Executor proxy authorization](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization) · [Convergence proposal](task_freezer.md#sandbox_box_convergence--sandboxes-and-action-boxes-as-one-object-type)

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

## Delegation and Action authority

### Who may delegate work to another agent?

Walk through this case: a coordinator launches a worker to review a patch. The worker needs to
read the repository and send its finding back. A second worker shares the coordinator's project
but was given a different task. Which operations should succeed for each Identity, and who can
explain a refusal? Repeat the walkthrough using an existing Session instead of a new Sandbox.

- **Launch and assignment.** Who may spend the resources to start a Sandbox, choose its template
  and select the worker's Identity and policy? Which permissions can a coordinator pass on, which
  require an operator, and can the worker delegate again? Distinguish what the worker may do from
  what the coordinator may do to that worker. Policy grants have an Identity as their subject;
  a Sandbox UID can identify the target without deciding the lifetime of either Identity.
- **Message and control.** Can the coordinator send an assignment and the worker reply without
  either gaining access to the other's history, interrupting a turn or submitting commands to a
  sibling? Decide how each recipient is addressed, whose Identity the recipient sees, and whether
  delivery to a suspended worker also authorizes waking it. A service forwarding a request for a
  caller is a separate trust decision from that caller granting authority to another agent.
- **Revocation and recovery.** Revoke the grant after a message is accepted but before it is
  delivered. What does the recipient get, what outcome can the sender see, and whose authority is
  checked on retry? Repeat after the worker Sandbox is replaced under the same name. Account for
  queued work and historical attribution without transferring permissions to the replacement.

The review should produce an allow/deny table for these cases: acting Identity, operation, exact
target, who can grant it, where it is checked, and when it ends. Use it to compare explicit grants
for each direction with defaults attached to a delegation relationship. Include one unrelated
Session and one worker with a different privilege level; a same-Identity example alone cannot
distinguish the designs.

[Delegation workflows](session_delegation_workflows.md) · [Launch policy decision](task_dag.md#agent_launch_policy_design--sandbox-launch-and-delegation-policy) · [Session send authority](session_send_authority.md) · [Launcher grant proposal](https://github.com/agentydragon/ducktape/pull/22902)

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

### How should Actions expose Agentplane services?

**Direction:** For first-party services, prefer one Action group per owning gRPC service and one
Action per published RPC. Preserve the backend request, response and semantics: the same target
and preconditions, visibility, pagination, and distinction between command acceptance and completion.
Action admission, execution profile, approval and receipt remain the outer contract. Choose which
RPCs to publish explicitly. Handwritten facades can converge before the generator design is settled.

Reads under `sessions` call only the Session Dispatcher and `history` wraps the History Service, so a client
that wants the live record and the retained view asks each service for its own fact:
`sessions/get_session` for the Dispatcher record, `history/get_session_summary` for the retained
summary, and `history/wait_for_turn` for the next turn completion. `orchestration_v1` still composes
reads and owns launch.

Retire `orchestration_v1` operation by operation once ordinary service Actions and backend-enforced
RBAC can express its workflows. For launch, specify who can create the child Identity, bind which
PolicySets, create the Environment and grant the launcher access to that exact incarnation. Preserve
retry/recovery and cleanup across those steps. An approved call under service authority alone does
not supply that delegation model. [Migration candidates and retirement criteria](task_dag.md#session_tool_surface_consolidation--consolidate-orchestration-and-session-delegation)

### How should an Action choose its authority?

For future linked accounts and credentials, decide who owns each profile,
which callers can discover and use it, and how to revoke and audit it. If two
accounts can run the same Action, can the operator tell which one a pending
request will use? Revoke access before dispatch and define which checks repeat.

Preserve the [execution profile contract](../action_service/README.md#execution-profiles)
for both caller and Action Service authority. Keep requester, execution principal
and authorization basis distinct. Global discovery grants no right to select a
profile. Pin selection at admission, match the exact profile, Action and arguments,
expose no credentials and never fall back after refusal. Keep unprofiled Actions
working. Compare [direct MCP tools](../action_service/README.md#direct-tools)
with generic `request_action` when no bound policy decides.
[Backend checks](../action_service/SPEC.md#session-delegation-actions) · [Orchestration](../action_service/orchestration_v1/README.md)

## Identity references and ownership

### What does an Identity reference mean after deletion and recreation?

Recreate `builder` with a different UID. Verify an old Connection cannot act as
the replacement without rebinding and a stale delete cannot touch it. Race a
rebind with another edit. [Connection version](../mcp_edge/api/connection_service.proto)
fences edits to one object. [Identity UID](../policy/internal/rpc/identities.go)
distinguishes incarnations.

Settle [linked deletion](#how-should-deleting-a-record-treat-the-records-linked-to-it)
before storage placement. Whether live use blocks deletion or loses authority,
retain historical attribution by UID.

### Where does Agentplane use names, and where UIDs?

**Operator direction, December 5.** Use UIDs for stored references and service
requests. Keep lookup names unique among live records of a kind in scope. Connection
labels and Thread titles stay free text. Service SPIFFE IDs, inbox tags, Action
groups and launch presets are configuration names.

Migrate each remaining reference independently. The [rollout gates](task_dag.md#uid_canonical_references--use-uids-as-canonical-references-and-names-for-lookup)
require compatible clients and rollback images before retiring fields or switching
to direct-only writes. Staging evidence for Environment and policy pins on
2026-12-12 covers stored data only.

#### Where a name is the durable reference

Use the [Identity inventory](identity_ownership.md#what-names-an-identity) and
[matching rules](../policy/SPEC.md#where-names-still-matter) to test these edges.

- **Sandbox.** The [acting Identity](../controlplane/environments/internal/controller/identity.go)
  needs both name and UID. [Template resolution](../controlplane/environments/internal/controller/controller.go)
  uses UID. Keep display and watch routing separate from identity. A template UID
  does not freeze content. Test a stopped Sandbox across template replacement and
  [rename](https://github.com/agentydragon/ducktape/pull/20747).
- **Policy catalog.** [Bindings](../policy/SPEC.md#reference-resolution) store UID-only
  subject and ordered PolicySet references. Egress rules look up credentials by
  name and check the UID. A credential's Secret may rotate under one name.
  [PolicySet deletion](../policy/internal/rpc/policy_crud.go) can leave stale pins.
  [EgressCredential deletion](../policy/internal/rpc/egress_credentials.go) also
  checks ownership and refuses managed credentials. Neither checks all referrers.
  Decide [refusal, cascade or dangling references](task_dag.md#policy_delete_referenced--what-deleting-a-policy-record-that-others-name-does).
  Preserve the documented `8eb639d` direct-reference rollback floor and check
  later reader compatibility separately.
- **Git declarations.** Choose per reference (operator, December 11). Default
  `IfNotPresent` pins once. Prefer `Always` where Git owns both ends and intends
  to follow replacement. A reconcile writing a new UID can reactivate access.
  Changing the Identity of a [standing registration](../identity/credentials/registration/registration.go)
  requires replacement. Use the Agentplane API when the target has no Crossplane
  resource. [Crossplane support](https://github.com/agentydragon/ducktape/pull/23583) ·
  [Ducktape declarations](https://github.com/agentydragon/ducktape/pull/23584) ·
  [Reference policy](https://github.com/crossplane/crossplane-runtime/blob/v1.20.0/apis/common/v1/resource.go)
- **Attribution.** [Egress](../egress/api/egress_admin.proto) name filters
  can span incarnations. Exact UID filters must exclude unknown UIDs. Keep
  legacy unknowns visible in [cleanup previews](identity_ownership.md#three-delete-checks-that-disagree).
  [Mail](https://github.com/agentydragon/ducktape/pull/23558) pins sender Identity.
  See [current sender checks](#which-operations-assume-the-caller-runs-in-a-sandbox).
  Decide whether trusted services must also supply the Sandbox UID. Never derive
  historical UIDs from live names.
- **API and CLI.** Resolve names at the edges, display both and fence mutations
  by UID. Exercise [CLI creation](../cli/internal/session_dispatcher/session_dispatcher.go)
  with discovered and explicit `--sandbox-uid` and `--identity-uid` values.
  Check `/sandboxes/:name` and `/identities/:name` across replacement.
- **Kubernetes.** Remove namespace dependencies from `EnvironmentTarget`,
  `DeleteIdentityRequest`, `PolicyResourceIdentity`, `WorkloadRegistrationOwner`
  and the [workload SVID](#where-does-workload-registration-end-and-provisioning-begin)
  for [cluster-free workflows](#what-agentplane-must-support). Backend resources
  may keep Kubernetes names. Test same-name ServiceAccount and Role reuse.
  Consider editable names only after checking policy keys, Crossplane external names,
  generated Pod and credential names and [existing PVCs](../docs/staging_data_preservation.md).

### When is a distributed Identity claim worth keeping?

A [claim](../policy/SPEC.md#identity-claims) blocks deletion of an exact UID.
Several consumers can hold one each. It grants no permissions or ownership.
Compare the cost of this protocol across [three databases](../../cluster/cdk8s/agentplane/service_database.py).

- **`policy`.** Serialize a bind against deactivation. A foreign key alone
  cannot prevent setting `deleted_at`. Combining deployments cannot make
  writes to separate databases atomic.
- **`session_dispatcher`.** [Environments](../controlplane/environments/internal/service/management/access.go)
  needs a Sandbox UID before registering. Failure triggers cleanup.
  [Workload start](../controlplane/environments/internal/controller/identity_claim.go)
  waits for the claim. [Dispatcher](../controlplane/session_dispatcher/dispatcher/SPEC.md#identity-claims)
  registers before committing a Session and must recover failed commits. Both
  reconcile periodically.
- **`mcp_edge`.** [Connection claims](../mcp_edge/README.md#identity-claims)
  register before bind and release after unbind. A failed registration blocks
  the new binding. A failed release blocks deletion until sync.

When only closed Sessions remain after rebind, compare blocking until purge,
a nonblocking former claim and retaining only the UID. Specify reopening rules.
A [deactivated Identity](#should-a-deleted-identity-stay-readable-as-a-deactivated-record)
could support attribution without authority. Preserve the [current distinction](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states)
between closed Sessions on live placements, detached Sessions retaining input
admission and closed detached Sessions. The first two retain claims when enabled.

### Could Connection bindings replace their Identity claims?

Compare keeping claims with two alternatives if bindings must prevent deletion.

1. **One transactional owner.** Lock the Identity row while binding. Require a live
   UID and check bindings before tombstoning. Test enrollment, consent and rebind
   together. Moving just the binding could recreate the distributed commit.
   Keep the public listener separate with narrow API permissions, or use a
   restricted database role with a live Identity view and a serialized binding
   operation. A read followed by a separate write can race deletion. The edge
   needs no Identity creation or deletion rights. Check overlapping edge versions
   before replacing lookup, watch and claim RPCs. Preserve Action calls.
2. **One finalizer per service and UID.** Hold it before binding. Fence new binds
   when deletion starts, then reconcile unbinds after PolicyService recovers.
   Race two replicas. A zero-binding observation can precede another replica's
   commit. Include durable pending binds until committed or abandoned. Decide
   separately whether existing Connections keep authority or must unbind during
   deletion.

### Which Identity dependencies justify sharing a database?

For a proxy, compare lookup and watch freshness with direct reads that couple
schema and availability. For Sessions, a stronger case is a required atomic
deletion guard. Co-locate only the blocking facts if practical, such as Identity
UID and admission or placement state. Keep transcript ownership independent.
If deletion can revoke further use of the UID, reconsider the need for claims
before moving records. Choose process placement separately.
[Dispatcher Identity claims](../controlplane/session_dispatcher/dispatcher/SPEC.md#identity-claims)

For the [placement decision](task_dag.md#record_colocation_design--which-records-share-a-database-or-service),
compare [existing claims](#when-is-a-distributed-identity-claim-worth-keeping) with two alternatives.

- **Revoke on delete.** Ask owners for an advisory preview. Decide how to stop live
  work mid-turn and revoke registrations that [currently block deletion](../policy/SPEC.md#identity-claims).
  Recreating a name cannot reverse revocation. A stopped Session must rebind before
  resuming under a replacement Identity.
- **Enforce live references in a shared database.** Start with [Connection bindings](#could-connection-bindings-replace-their-identity-claims).
  Try a nullable live Identity key with `ON DELETE RESTRICT` and a separate historical
  UID for finished Sessions. [PolicyService sets `deleted_at`](../policy/internal/sqlcdb/identities.sql).
  Serialize the live check and deactivation even with a foreign key. Keep same-Identity
  checks in constraints or fail-closed RPCs before commit. Plan per-owner migration order,
  independent restore and shared failure impact. Keep a Goose version table per schema.

## Session transfer, recovery and retention

### Must History participate when a native Session changes hosts?

**Design decision, 2026-12-21.** A native Session should be able to move while
History is offline. The current Runtime exports the retained journal, including
earlier hosts' backlog. History checks placement at ingestion. New Sessions on scoped HarnessStores use this path. Older records keep the handshake below.

A headless agent or an agent using [authored Threads](thread_spike.md#history-while-threads-mature)
may need no central transcript. Keep the operator's History view available during
the experiment. Whether an installation needs History and which Sessions record
to it remain separate questions.

#### What the legacy handshake protects

A native move from A to B involves two kinds of writes:

- **HarnessStore writes.** Before B resumes the conversation, A must no longer be able
  to modify its files. B's [Runtime](../env/runtime/internal/coordinator/session_admission.go)
  checks the retained state, including the source database lock and seal. A History
  acknowledgement cannot stop a process or prove a disk detached.
- **History appends.** History checks the [authenticated writer and execution host](../history_service/README.md#session-writer-and-execution-sandbox).
  Two Environments acting as the same Identity cannot freely append to each other's
  Sessions. Central sampler ingress has a different writer; this example concerns
  native Sessions.

For legacy records Runtime quiescence waits for acknowledgement of the sealed journal. Without a
History client, [Dispatcher disables reattachment](../controlplane/session_dispatcher/dispatcher/attach.go).
With one, it pins B and asks History to [transfer the sealed journal](../history_service/internal/storage/store.go).
History checks the Identity, host, seal and final cursor, then changes the authorized
host without reopening the journal or rewriting earlier events. Dispatcher records
success, asks B to restore and commits the next placement generation.

If History commits but its reply is lost, retrying the same transfer while sealed
is safe. If B disappears, a missing reply cannot tell us whether B ever reopened
the journal. Removing the transfer RPC alone would still leave the wait at quiescence.

#### Protocol for new native Sessions

Keep local closure and export progress separate. Suppose A owns placement
generation 7. History goes offline after acknowledging event 480.

1. **Record locally.** Runtime appends events in Session cursor order to the
   HarnessStore and preserves the generation that produced them. A background
   exporter reads from that journal. It retries later if History or the placement
   lookup is unavailable.
2. **Close locally.** The control plane stops dispatching input and asks A to
   quiesce. A drains, saves recovery state, closes its journal at 500 and reports
   completion. The control plane authenticates that report. It records neither
   journal cursors nor seal fingerprints.
3. **Restore on B.** The control plane verifies A can no longer write the store.
   B inspects the retained state and checks the local seal. Once granted generation
   8, B restores and can append 501. Release queued input after successful restore.
   Neither a sealed History acknowledgement nor a `TransferSealed` call is required.
4. **Resume export.** B opens [`SessionJournalIngress.Push`](../history_service/api/session_ingress.proto)
   through the [existing CONNECT tunnel](../env/runtime/stream/tunnel.go). The local
   egress sidecar or VM relay and the central egress proxy carry end-to-end mTLS
   between Runtime and History. B announces the Session, store and current generation.
   History authenticates B and asks the control plane whether this exact host and execution
   Identity may export that Session from that store at generation 8. History returns
   its committed cursor (480 here, zero on first contact).
5. **Catch up in order.** B sends 481–500 from generation 7, then 501 from
   generation 8. History rechecks authorization before each batch commit. Serialize
   generation changes and appends per Session so an old stream cannot commit once
   History admits B. Accept identical retries, reject gaps and conflicts, and
   acknowledge only a contiguous committed prefix.

History trusts the authorized Runtime to relay earlier events faithfully. Keep
the producing generation distinct from the uploader. This trust has a cost: if a
consistent snapshot ends at 490 and B resumes at 491, History could miss the loss
of A's last ten events. Revisit independent evidence of the seal if diagnostic
logs must detect rollback or rewriting by the successor.

For lossless recording, retain the last unacknowledged copy across moves and pause
before the disk fills. Decide how to drain the store when no successor takes over.
Disabling recording skips export but still preserves continuation, command receipts
and uncertain outcomes.

#### Alternatives and trade-offs

- Keeping the legacy handshake simplifies writer checks but delays moves during
  an outage.
- A durable placement feed could avoid a lookup per batch. History would have to
  detect gaps and hold unverifiable writes until caught up. Offline grants would
  need a way to reject superseded uploaders.
- A separate durable queue could release the last store before History catches
  up. The queue would have to accept custody first and handle its own backlog.

#### Where should ingestion run?

A shared control plane database could commit writer authorization with placement.
A separate History worker could consume those decisions without putting log queues,
large event writes and retention jobs on the Session admission path. Combining both
services could simplify startup and remove an RPC, but a log backlog or storage outage
could then delay placement and delivery. Compare process and database choices separately.
Test an installation without recording, the move above with a delayed write from A,
a lost upload acknowledgement and a restore behind an acknowledged cursor. Check the next input,
exclusive host access and the evidence visible to an authorized reader in each case.

### Who retains raw events for each harness?

**Open for review.** Aim for one log policy across Claude Code and Codex in Environments
and the central sampler. For each kind of record, name the owning service and backing store,
who can read it, how long each copy survives and who deletes it. Explain any differences by
what the harness exposes or needs for recovery. Keep the [authored Thread](../docs/adr_journal_and_thread.md)
independent of the Session's execution log.

[Supported harnesses](../proto/session.proto) · [Runtime recovery](../env/runtime/SPEC.md#durable-state-and-recovery) · [Sampler evidence and continuation](../sampler/SPEC.md#evidence-and-continuation)

| Harness         | What resumes it today                                                                                                              | What reaches History                                                                                                                                                   |
| --------------- | ---------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Claude Code     | Claude's native Session files in the Sandbox and Runtime's local SQLite journal                                                    | Claude protocol frames and the observations derived from them                                                                                                          |
| Codex           | Codex's native thread state in the Sandbox and Runtime's local SQLite journal                                                      | App-server requests, replies, notifications and derived observations                                                                                                   |
| Central sampler | `central_sampler` stores provider-native context, frozen requests, command and effect outcomes, pending work and the event journal | The exported journal includes provider and tool evidence, progress and derived observations. Request bodies are reconstructed by the sampler from retained references. |

Today [History](../history_service/README.md) stores received events, settlements and Thread
projections in `sandbox_service`. Native Sessions do not need a sampler database. A projection
can show a tool's output while omitting bytes needed to replay the exchange or continue the model.

**What belongs in the Journal?** Runtime sees the native harness protocol. The sampler also
sees the provider calls it makes internally. Decide which of those details belong in the
sampler's Journal and which are short-lived debugging data. History could expose a common
Session cursor and authorized read API over native records, with a renderer per harness.
Logical buckets by harness and purpose could share a database. Within each store, prefer
one lossless copy of each required body with references from distinct observations.

**What must survive diagnostic expiry?** Each harness must still accept the next input and
recover interrupted work. For the sampler this includes native context, opaque reasoning or
compaction items, request settings, effect outcomes and recovery links. A Session's Journal
can remain readable after the harness can no longer resume it.

**Where can an operator inspect one provider attempt?** Compare keeping a request–response
pair for a limited time at the producer, attaching it to History, or linking to an existing
trace. Keep retries distinguishable. Today History can correlate sampler events by Session
and `correlation_id`. Reconstructing the request also needs the sampler's frozen references.
Preserve [response summaries](../docs/adr_provider_recording.md), parsed events, continuation state and historical wire cursors and digests.

If an incident calls for exact bytes, revisit a
[short-lived recorder](task_freezer.md#llm_http_recorder--short-lived-raw-http-debugging) at the LiteLLM boundary.

The [app's Langfuse searches](../frontend/observability/langfuse_search.ts) filter by
Session ID for central sampling and by Sandbox Identity for hosted harnesses. Neither selects
one attempt. Evaluate linking a Journal entry to the matching [LiteLLM model-call
trace](../../cluster/cdk8s/litellm/docs/langfuse_tracing.md) without copying the prompt or
response again. A trace may show what the model returned while omitting the last bytes the
harness received before a stream broke. Test that case, concurrent Sessions sharing an
Identity, retries, rejections before a model call and routes that bypass LiteLLM. Check access,
expiry and Session deletion in Langfuse independently. Missing or expired diagnostics should leave Journal cursors and source links intact
and never block execution.

**The broader journal ownership question remains open.** Releasing HTTP bodies does not
authorize deleting whole event blocks, parsed observations or native harness frames.
For the rest of the journal, compare which outages each option lets an old read tolerate.

- **Keep both copies.** The producer can serve old cursors and repopulate History independently
  while it retains the journal. Price the extra writes, backups and coordinated deletion.
- **History alone after export.** The sampler keeps unexported entries, a recent tail and anything
  needed for recovery. Consider retiring older blocks only below a completed export checkpoint
  for the intended destination. Decide how to recover from a
  History restore behind that checkpoint and handle a deployment with export disabled. A checkpoint
  alone cannot prove the old bytes are dispensable.
- **Producer owns raw events.** History keeps indexes and projections and fetches evidence from
  the producer. How would an authorized reader inspect a native Session after the Sandbox and
  its volume are gone, or a central Session during a sampler outage?

Before choosing, walk each harness through a History outage during a turn, a crash between
History commit and acknowledgement, independent restores, and [Session deletion](#delete-one-session-by-id).
Check that the next input works, an uncertain effect never runs twice, old cursors return the
promised evidence or an explicit removal, and purge reaches every retained copy. No retention
period or transfer of ownership is agreed.

#### Minimal Sampler retention

**Deployment goal (operator, 2026-12-16).** It should be possible to run Sampler with only
the state needed to continue the Sessions it hosts. Once pending work and required handoffs
settle, local storage should scale with those Sessions' current contexts. Longer transcripts,
debug recordings and a fixed tail of exported journal entries must all be optional.

Keep the native items, instructions, tools, opaque reasoning and controls needed to build
the next request after a restart. For each additional record, identify the operation that
still needs it and the point at which it can be released. For example, a frozen request
may be needed for a retry and an unresolved tool call must survive a crash without running
twice. Compaction alone cannot release content still used by another request or Session.

Compare two Sessions with equivalent current contexts and different amounts of pre-compaction
history. After handoff and cleanup, account for any difference in live Sampler bytes and
verify both can resume with History offline. Closing a Session preserves its context.
[Explicit deletion](#delete-one-session-by-id) releases its references while preserving
content needed by other Sessions.

### Delete one Session by ID

**Target for explicit Session deletion (2026-12-14).** Delete the Session's sampler state,
inbox, subscriptions and execution log. This includes context updates, model requests
and responses, tool calls and results, and HTTP logs recorded for that Session.

Preserve [authored Threads](../thread_service/README.md), even after deleting the last
participating Session. An authorized replacement must still read and answer earlier messages
without the deleted Session, its model calls or tool results.

Defer cleanup of individual Codex or Claude Code records on the Environment's persistent
volume. Those local copies may remain after Session deletion. A later cleanup must preserve
other Sessions' data on the same volume.

Once deletion starts, the Session can become inaccessible immediately. Removing a large
Session's History and sampler state can take time even when both services are healthy.
Allow that cleanup to run asynchronously and resume after an outage. Operators may find
it useful to see when deletion starts and when all required cleanup finishes. That status
would exclude deferred cleanup on the harness volume.

Which service tracks unfinished work and retries it after recovery? Use that question
to judge whether grouping Session records would simplify their lifetime.
[Dispatcher](../controlplane/session_dispatcher/README.md) · [Notifications](../github_observer/README.md) · [Central sampler](../sampler/README.md)

## Access and revocation

### Who owns requests for Kubernetes accounts and access?

[GitOps owns standing accounts and native RBAC](../policy/SPEC.md#kubernetes-access).
Agentplane grants an Identity temporary use of an account's full profile through an
expiring PolicyBinding. Check [revocation and expiry](../system_tests/scenarios/egress_native.py)
for one caller while another keeps using the same account. Verify retirement separately.
A reused account name can restore native access.

### How should capability revocation work across services?

Set one operator-configurable freshness policy for egress, Actions and controller
operations. Compare sharing code across roles with sharing a watch in one process.
A single watch aligns decisions within a replica. Other replicas still need the
update. Weigh the [privilege cost](../egress/plans/gateway.md#where-should-the-proxy-run).

Revoke a binding that permits both a host and an auto-approved Action. Keep
equivalent surviving grants for the same UID effective. Otherwise close affected
streams and apply the remaining rules to new Actions. For approved, queued work,
decide per executor which capabilities must remain live. A recorded approval can
outlast access. If an external target needs separate cleanup, expose pending work
and retry until confirmed.

### Proxy revocation requirement

[Two-replica tests](../egress/SPEC.md#live-revocation) allow five seconds from
the policy update and two seconds after a known expiry by default. They include an idle Kubernetes watch and an equivalent surviving grant.
Measure deployed worst-case latency separately.

Decide whether to require a cutoff such as 30 seconds from commit, including
partitions. A disconnected replica may miss a revocation. Another authoritative
read can establish freshness. Without one, continued access may exceed the bound.
Age of the last policy change says nothing about freshness. Specify behavior for
new and open traffic and [credential revocations](#can-certificates-and-revocation-replace-the-per-request-lookup).
[Decision task](task_dag.md#policy_watch_freshness--decide-how-long-services-may-use-policy-after-losing-their-watch)

## Where does workload registration end and provisioning begin?

**Direction (December 4, clarified December 27).** Authenticate an attachment by the
Environment UID and credential ID so a local Runtime can attach without a cluster.
The receiver must check both values, but the certificate URI need only identify the
credential. The acting Identity UID determines whose grants apply.

- A registration UID identifies a management record. One registration can issue
  successive credentials. A credential ID identifies one revocable binding. Certificate
  renewal and key rotation can keep that ID. Changing the acting Identity or moving to
  another Environment requires a fresh credential. Revoking the old credential must
  never give it the successor's rights.
- [Today](../docs/workload_authentication.md#how-a-verifier-resolves-a-peer), PolicyService
  follows an issued URI to the registration UID, checks the current credential ID and
  resolves the Identity by UID ([#28542](https://github.com/agentydragon/ducktape/pull/28542),
  [#28569](https://github.com/agentydragon/ducktape/pull/28569)). The issuance ledger reserves
  the full URI. It does not guarantee uniqueness of the credential ID alone.

**Operator preference, December 27.** Use a short SPIFFE ID such as
`spiffe://agentplane/workload/<credential-id>`. Put `actingIdentityUID` and, for an
Environment workload, `environmentUID` in a typed X.509 extension. An X.509-SVID's single
URI does not have to encode every signed attribute. These fields describe issuance;
permissions and revocation can change afterwards.

Before switching formats, reserve credential IDs globally against reuse, including
across revocation. Verify that the [issuer](../identity/credentials/issuer/certificate.go)
can request the extension and the CA preserves it. Specify its encoding and require
receivers to reject missing, duplicate or inconsistent fields for the new format.
Preserve the old URI lookup through overlap. Keep the live check initially; the
[verification decision](#can-certificates-and-revocation-replace-the-per-request-lookup)
can proceed independently.

**Launch lifecycle left open (operator, December 27).** When should a launch request
a credential, and when should it become usable? If launch fails, should the credential
be revoked or kept for a retry? Who reconciles the outcome if the issuance reply is lost
before the Pod exists? No issuance, activation or cleanup protocol has been selected.

Today a Pod spec needs a Secret reference before Kubernetes assigns a Pod UID.
PolicyService checks the accepted binding. One option is to keep Pod and VM instance
UIDs with the provisioner. Consider how to preserve the
[accepted Pod check in egress](../egress/internal/identity/svid.go) or replace it,
how to supply Pod provenance where required, and how to prevent delayed cleanup
for A from revoking replacement B.

[Rollout task](task_dag.md#environment_attachment_auth--authenticate-the-environment-attachment-not-a-kubernetes-owner)

- Preserve SPIFFE access to central egress without a Sandbox or Session (operator,
  November 30). [Standing workloads](../docs/workload_authentication.md#standing-workloads)
  include `haku-gitlab-ci-egress`. That in-cluster relay provides no evidence of
  [off-cluster issuance](../docs/workload_authentication.md#future-callers).
  Keep a distinct standing holder without an Environment UID. Decide what replaces
  [reader scopes](../../cluster/cdk8s/agentplane/test_policy_controller_rbac.py).
  Preserve the distinction between egress access to `haku-sandbox` and `haku-gitlab-ci`,
  Actions access to `haku-sandbox` and receivers restricted to `agentplane-staging`.
- Update [Certificate admission](../../cluster/cdk8s/agentplane/workload_certificate_admission.py).
  Every receiver must accept the new URI before any issuer writes it. Decide if a
  pinned rollback image suffices or Pod admission must enforce issuer compatibility.

### Can certificates and revocation replace the per-request lookup?

**Open operator decision.** Prefer standard mechanisms and keep bearer tokens viable.
[Verifiers](../docs/workload_authentication.md#policyservice-lookup) check the peer
and resolve the registration on every request. Replacement invalidates the old
credential ID immediately, but [open streams](../egress/SPEC.md#live-revocation)
only react to observed Identity and grant changes or known binding expiry.
[Certificate lifetime](../identity/credentials/issuer/certificate.go) is 24 hours
with renewal eight hours before expiry.

**Options.**

1. **Keep the per-request lookup.** This is token introspection
   ([RFC 7662](https://www.rfc-editor.org/rfc/rfc7662)) over mTLS: the verifier asks the
   authority about each credential. A revoked registration fails on the next request. Open
   streams stay open.
2. **Verify the signed binding locally and push revocations.** PolicyService streams
   revoked credential IDs to receivers. Retain each revocation until every certificate
   for that ID expires, including renewals. Close affected streams on revocation.
   Keep the Identity and grant watches. Specify how a restarting verifier catches up
   before it accepts a credential. The OpenID Shared Signals Framework and its CAEP
   profile standardize this push pattern between organizations.
3. **Issue with SPIRE.** SPIRE is the reference SPIFFE implementation. It attests workloads and
   issues short-lived SVIDs, one hour by default. It has no per-SVID revocation and relies on
   expiry. The [earlier issuer review](../docs/workload_authentication.md#why-one-issuer) rejected
   it because it attests only Pods and adds a second CA and a node agent. Runtimes started as local
   processes reopen that question, since SPIRE agents also attest hosts outside Kubernetes.
4. **Accept JWT-SVIDs alongside X.509.** A JWT-SVID carries the same SPIFFE ID as a bearer token,
   so a caller without mTLS can authenticate. Anyone holding the token can replay it until it
   expires, so it needs a short lifetime and an audience. Binding a token to the client
   certificate ([RFC 8705](https://www.rfc-editor.org/rfc/rfc8705)) prevents replay but needs
   mTLS again.

CRL and OCSP were considered and are not recommended. The cluster has neither. Adding one means
fetching a list or calling a responder, which is today's lookup in another protocol.

**Trade-offs.**

- **Partition.** Today a receiver that cannot reach PolicyService refuses new requests at once.
  Under option 2 it keeps admitting from its last revocation list. How long it may do so is the
  [policy freshness question](#proxy-revocation-requirement); one answer should cover both.
- **Issuer and token support.** A different issuer must preserve the binding fields.
  A JWT-SVID with the same URI alone would need a lookup or equivalent verified claims.
- **What stays Agentplane's.** Which Identity an Environment acts as, and whether that binding is
  current, is Agentplane state that no standard issuer knows. Option 2 moves that check from every
  request to issuance and the revocation watch.

**Recommendation.** Keep option 1 for the attachment rollout. Before switching to
option 2, decide the freshness bound for new requests and open streams during partitions.
Keep the issuer behind the registration API.
[Decision task](task_dag.md#workload_credential_verification_design--decide-whether-certificates-and-revocation-replace-the-per-request-credential-lookup)
