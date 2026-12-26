# Sessions & environments

[Dispatcher](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation) ·
[Runtime](../env/runtime/SPEC.md) · [Sampler](../sampler/SPEC.md) ·
[Review gates](task_dag.md#session_runtime_model_design--sessions-harness-placement-and-execution-attachments)

<a id="decisions"></a>
<a id="discussion"></a>
<a id="discussion-log"></a>

## Decision status

Review three changes independently.

1. [Central Sessions without an executor](#central-session-environment-independence).
   Who can create and use one, and where does setup run?
2. [Optional execution attachments](#explicit-optional-attachments).
   What can change, which calls can wake a target and what survives disconnection?
3. [Moving a shared HarnessStore](#moving-a-shared-harnessstore).
   How does an operator move every conversation without replay or competing writers?

Keep the [Session UUID](#session-address-inventory) stable. Dispatcher PostgreSQL
owns logical existence and placement. History retains evidence separately.
The [operator discussion and reversals](https://github.com/agentydragon/ducktape/blob/7b131f62983b2b72b6d8b189f6479bceecd247d2/agentplane/plans/session_environment_model.md#discussion-log)
cover November–December 2026. Record subsequent decisions with the affected
proposal and its task.

## Session relationships

- A Session carries model context, turns and compactions. Its
  [Identity](#principals) can serve many Sessions and Environments.
  An Environment has one acting Identity at a time. Co-resident Sessions
  share its workspace, credentials and process access.
- Native continuation needs the HarnessStore Volume UID, harness kind and,
  once allocated, native conversation ID. A compatible host can change.
  Keep [workspace and harness storage](service_and_storage_boundaries.md#what-is-an-environment-across-backends)
  independent. A workspace alone cannot restore a conversation.
- The central sampler owns its continuation. V1 requires one fixed executor.
  The proposal permits zero or more named targets, each shared by many Sessions.
- Each Session has its own inbox. Preserve [subscription destinations](service_and_storage_boundaries.md#which-records-have-independent-utility)
  across placement changes. Participants publish [Thread messages](../thread_service/README.md)
  as their [Identity](../action_service/threads/executor.go), independently of
  model context and History. Review [many-to-many navigation](../x/feedback/thread_feedback.md).

<a id="central-session-environment-independence"></a>

## Central Session without a required executor environment

Support chat-only and Actions-only Sessions without provisioning a
Sandbox. An [Action can require compute](service_and_storage_boundaries.md#when-does-an-environment-need-running-compute)
independently. Preserve Session-ID addressing (operator, 2026-11-04).
Resolve placement internally. Lifecycle and execution calls still target
exact Environments.

[Review before implementation](task_dag.md#central_session_without_environment--central-session-without-an-environment)

- Decide creation, setup, Identity, read and send authority without an
  executor. Define Dispatcher and sampler admission.
- Choose whether to ship optional attachments at the same time. Specify
  names, attach/detach history, per-operation permission and UID fences.
- Set lifetimes for Sessions, inboxes, subscriptions and pending messages.
  Specify unattended notification delivery and authorized wake of an
  exact later target. Keep History readable without a live Environment
  or directory lookup.

Coordinate the wire and data migration across Dispatcher, sampler,
app/CLI, History and Environment callers. Use running staging readers as the
compatibility floor and preserve retained Session data independently of image age. Keep subsequent
authorization changes separate.

Automate acceptance. Preserve readable Session IDs, provider conversation,
commands, cursors, effect evidence, inbox data, History and legacy
provenance. Never invent missing placement or infer success from absent
History. Admit only authorized work with no attachment. Reject replacement
UIDs. Preserve queued work without duplicating it or replaying uncertain effects.

<a id="proposal"></a>

## Two relationships, one Session

Require one authorized host per native store. Central tools target
a specific Environment even when it also hosts native Sessions. Exercise both
relationships on E1, with HarnessStore H and workspace W.

- **Suspend E1.** Keep its reservation on H and central references to E1.
  Require running compute for execution. Check wake authority separately.
- **Delete E1.** After teardown, mounting W on E2 must neither redirect central
  calls nor restore native conversations. Moving H requires an exclusive host,
  the same execution Identity and a verified continuation for each Session.
- **Restart a Runtime.** Refresh the route and invalidate old execution handles.
  Preserve Session UUID and placement generation.

### Session placement rollout

Dispatcher implements [single-Session recovery](../controlplane/session_dispatcher/README.md#reattaching-a-native-session).
It retains commands after host deletion and fences delivery by placement generation.
The remaining acceptance check is a rehearsal with disposable staging resources. Converse and create files on A. Delete
A while retaining the store and workspace. Submit input to the eligible detached Session by
ID. Explicitly attach it to B. Verify history, files, delivery of the queued
message and rejection of stale delivery from A.
[Deletion scenario](../system_tests/scenarios/session_deletion.py) ·
[CLI](../cli/internal/session_dispatcher/session_dispatcher.go) ·
[Action](../action_service/session_dispatcher/executor.go).

### Moving a shared HarnessStore

[AttachSession](../controlplane/session_dispatcher/dispatcher/attach.go)
recovers one Session. For a group move, review authorizing the transfer
when assigning H to E2. Defer automatic scheduling and live migration.

1. Show **all** affected Sessions before releasing H. Hold new deliveries
   and automatic wakes. Continue queueing [eligible detached input](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states).
   Closing a Session forecloses restore.
2. Quiesce E1. Interrupt turns, distinguish failed interrupts, fence writers
   and prove local journal closure and exclusive storage release. Preserve
   [legacy History acknowledgement and transfer](service_and_storage_boundaries.md#must-history-participate-when-a-native-session-changes-hosts).
   For new scoped stores verify successor export with History offline during
   handoff, including the previous host’s backlog.
3. On E2 verify the assignment, Identity UID, exclusive access and each
   continuation. Resume delivery only after that Session’s successful restore
   and placement commit. Keep the others pending with a reason.
4. Test concurrent wakes, unavailable storage, missing native IDs, partial
   restoration and destination loss. Never split the store across hosts.

### Derive store assignment from the Volume reservation

Use the [existing index](../controlplane/session_dispatcher/migrations/migrations.go)
on `session.harness_store_uid` to enumerate every Session that needs H.
Show [volume dependencies](../app/frontend/sandboxes/volumes.tsx) alongside
each recovery result. Keep input eligibility separate.

- [Environments reserves H](../controlplane/environments/internal/recordstore/volumes.go)
  at creation. Suspension retains it. [Removing E1’s record](../controlplane/environments/internal/recordstore/migrations/00017_baseline.sql)
  clears the reservation. Moving H between two existing Environments would
  require a new operation.
- Dispatcher chooses the usable route. A reservation identifies a candidate.
  It cannot establish writer shutdown, restore or journal transfer. Preserve
  the [per-Session generation check](../controlplane/session_dispatcher/dispatcher/attach.go).

If E2 restores A but B lacks proof of closure, route only A. Show B’s blocker
and last host E1. Find B by store UID on retry. If E2 disappears during a
[pending handoff](../controlplane/session_dispatcher/README.md#reattaching-a-native-session),
reconcile the pinned destination and any History transfer before another
move, even if the reservation is free.

<a id="objects"></a>

## Proposed relationships

```mermaid
flowchart LR
    N[Native Session] --> H[HarnessStore Volume]
    H -. reserved by .-> E[Environment]
    S[Central Session] --> C[Central sampler]
    S --> A[Optional execution attachments]
    A --> E
    E -. when running .-> I[Replaceable compute]
```

Separate desired placement from observed reachability. Process death proves
neither Session deletion nor an operation’s outcome. Scope [handles](../env/runtime/execution/SPEC.md#sessions-and-effects)
and output cursors to the executor lifetime and Environment incarnation.

<a id="cases"></a>

## One model, different constraints

Prefer central sampling for equivalent capabilities. Check actual tool
routes and shared storage before claiming isolation. Preserve local
placement when the harness needs it.

### Claude runs where it acts

Keep the lazy Claude process local to its native Session. Suspension
can interrupt access. After deletion require the retained store, native ID
and verified handoff. A History transcript cannot resume Claude.

### Codex shares a host

Test two Sessions on one app-server and home. Keep UUIDs, continuation
mappings and interrupts separate. A restart can affect both. Never replay
uncertain work. Separate instructions and working directories provide no
isolation within the Environment.

### A central Session can use zero, one, or many environments

**Target.** Start with no attachment. Add `dev → E1` and `test → E2`.
Target each explicitly. Suspend or delete `E1`. Its tools must fail
without redirecting the call or losing `test`, the Session or provider
continuation. Verify post-deletion dispatch.

**V1 boundary.** [Placement](../sampler/SPEC.md#identity-and-admission)
requires one fixed Environment and its execution Identity. [Opening and
input delivery](../controlplane/session_dispatcher/dispatcher/wake_integration_test.go)
can proceed while that Environment is suspended, without waking it.
The [execution stream](../sampler/SPEC.md#runtime-and-effects) opens
on demand. Retaining a [deleted placement](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states)
does not enable replacement or Environment-free admission.

### Partial remote support is not a placement contract

Review shell, files, patch and image tools, instructions, skills, MCP,
hooks, cwd, persistence and recovery separately. Keep supported local
CLI use when remote adapters leave gaps.

- [OpenClaw node mode](../../cluster/docs/operations/2026_02_24_openclaw_execution_model.md)
  forwarded shell commands but kept built-in file tools on the gateway.
  Sharing the workspace restored consistency at an isolation cost. Docker
  mode used different routing.
- [Codex environment APIs](../debug/codex_execution_placement.md#codex-supports-the-split-upstream)
  expose per-thread targets and turn overrides. Verify detach, rebind and
  target-free operation independently.

<a id="address"></a>

## Session address and placement

Every Session command, including a privileged one, requires a live Dispatcher
record. Resolve the UUID to the current native host or central sampler.
[Generation](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation)
starts at one and advances on native handoff. Keep the creation request
immutable for retries.

- Specify how legacy non-UUID native records map to public IDs. Decide
  whether authorized callers can see store and native references. Require
  authorization and conflict checks on import.
- Fence stale routes through reassignment, including cached routes and
  requests in flight. Require an effective [lease](../docs/adr_session_delivery_lease.md),
  authoritative check or backend fence. Stale local generation checks alone
  cannot establish ownership. If lookup fails, queue explicitly or refuse.
- Resolve native delivery against the exact Environment UID, placement
  generation and Runtime incarnation. Never infer a host from a mutable name.
  For central work resolve an executor only when the operation needs one.

<a id="attachments"></a>

## Placement and attachment APIs

### Native continuation

Reserve the store and harness kind. Durably map the public UUID to the
native conversation ID before reporting successful creation. The
[Claude and Codex adapters](../docs/runner_delivery_and_harness_design.md#harness-process-store-and-session-identity)
differ. Codex returns its ID from [`thread/start`](../env/runtime/internal/harnesses/codex/adapter.go)
([request schema](https://github.com/openai/codex/blob/main/codex-rs/app-server-protocol/schema/json/v2/ThreadStartParams.json)).
Resolve a lost response from evidence or leave the opening unconfirmed.

Show native placement alongside attachments if useful, read-only. Validate
the placement variant, exact Volume UID, Identity and harness kind on every
write path. Generic edits must never replace a store or choose another
conversation. A protobuf `oneof` cannot enforce those rules.

### Explicit optional attachments

Review the [central attachment contract](task_dag.md#session_attachment_contract--session-to-environment-relationships).

- Prefer durable desired attachments in Dispatcher, reconciled with the
  sampler. Decide whether one-call access needs its own capability.
  Keep reachability and connections ephemeral.
- Give each attachment a Session-local ID, name, revision and exact target
  UID. Reusing a name after detach creates a new ID. Require explicit
  selection unless the caller configured a Session default. Never pick an
  available replacement.
- Bind operations to the attachment ID and revision, target UID and execution
  incarnation. Reject new calls after detach. Surface the outcome of prior
  calls independently of cancellation.
- Start with one target if needed. Add multiple targets only when each
  tool can address them. Explain purpose, cwd, paths, limits, available skills
  and credentials. Notify the agent of changes without rewriting frozen prompts.
  Distinguish instructions usable offline from files and executables.
  [Code Mode and recovery](sampling_outside_sandboxes.md#tool-access-and-recovery).

<a id="lifecycle"></a>

## Admission and execution

Preserve [independent outcomes](../controlplane/session_dispatcher/dispatcher/SPEC.md#opening-outcomes-and-dependent-commands)
for each boundary. Expose progress through get/watch where useful.

| Operation                                    | Evidence of success                                      | Still independent                                  |
| -------------------------------------------- | -------------------------------------------------------- | -------------------------------------------------- |
| Create                                       | Dispatcher committed the immutable request and placement | Owner admission, setup, harness readiness, History |
| Submit                                       | Durable command receipt at the named boundary            | Forwarding, model consumption, effects             |
| Attach or detach a central target (proposed) | Desired revision committed under current authority       | Live access, future permission, in-flight work     |
| Resume                                       | Desired state accepted for the exact Environment         | Readiness, Runtime incarnation                     |
| Execute                                      | Observed result for a fenced operation                   | Effects beyond that evidence                       |

<a id="authority"></a>
<a id="principals"></a>

## Sessions, identities and environments

[Identity ADR](../docs/adr_identities.md#one-identity-three-credential-forms) ·
[Admission decision](task_dag.md#session_identity_contract--session-identity-and-shared-environment-admission) ·
[Dispatcher checks](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation)

`CreateSession` already verifies the requested Agentplane Identity UID against
the placement’s live binding. Keep [create and bind permissions](../controlplane/session_dispatcher/dispatcher/api.go)
separate from receipt recovery. Retain the initiating actor, broker and effective execution Identity
separately. The [sampler](../sampler/SPEC.md#action-tools) delegates for that
Identity using its service SVID. Executor tools need the matching workload
Identity. A Kubernetes account grants access toward the Kubernetes API only.

### Why the restriction fits today's isolation boundary

Require one verified Identity for all Sessions using the same Environment
(operator, 2026-11-04). Check simultaneous admission and rebinding. Local
harnesses can bypass message channels through shared processes, files and
ambient access. Narrower privileges require actual isolation. Separate
Session IDs, cwd, or tool labels cannot supply it.

- Policy grants to one Identity apply across its Sessions. Scope
  [temporary permission requests](task_dag.md#agent_permission_requests--an-action-type-and-approval-view-for-permission-requests)
  accordingly. Account for additive grants, propagation delay, open streams
  and data already obtained. Include [egress](../egress/SPEC.md#decision)
  and shared external accounts in the review.
- Decide who can create or recreate an Identity, issue its workload
  credentials, name it for a Session and change its grants. Preserve UID
  checks on old credentials, observations and accepted work even if a
  name-based policy follows a replacement.
- Review harness-specific sandboxing, approvals and monitoring separately.
  The owner cannot observe every side effect of a local command.

### Session-scoped identities and native creation order

An [existing Identity](../docs/adr_identities.md#lifetime) has an independent
lifetime. No Session or Environment implicitly grants to it or deletes it.
For a [fresh Identity per Session](task_dag.md#session_identity_provisioning_design--session-scoped-identities)
(operator, 2026-11-10), decide who provisions it, when to clean up and
whether it needs a Kubernetes account. This need not block initial use
of an authorized existing Identity without an executor.

For [native creation](task_dag.md#environment_identity_binding_design--environment-identity-binding-and-session-creation-order),
compare selecting an already bound Environment with binding a new stopped
one before start. Specify binder authority, fresh workload credentials,
abandoned reservations and concurrent claims. Never switch Identity in a
running incarnation.

### Changing an environment's or a Session's identity

[Sandbox-only rebinding](identity_ownership.md#hosted-sessions-today) keeps retained
Session UIDs pinned. Dispatch fails on mismatch. Review
[coordinated changes](identity_ownership.md#changing-identity-together)
before offering to change the Sessions too.

- Show which Sessions depend on a stopped Sandbox and which other
  Environments they use. Decide when they block a rebind. Recheck all
  attachments on resume. Include retained workspace contents in the review.
- Compare successor Sessions with explicit principal migration. Fence
  commands, credentials and in-flight delegation. Preserve continuation
  access and historical attribution. Stopping one Sandbox cannot quiesce
  a central Session or authorize changes to other targets.
- Reconcile [Stop and claim release](session_lifecycle.md#what-must-stop-settle)
  before allowing restart. Distinguish intentional revocation, Identity
  loss and authorized replacement.

### Session access grouping and tags

Review [access groups](task_dag.md#session_access_grouping_design--access-groups-across-independent-sessions-and-environments)
and [send authority](task_dag.md#delivery_destination_authority_design--assign-session-send-authority-and-internal-fences)
without a required Environment. Keep the existing Sandbox inbox policy
until a reviewed replacement covers shared, absent, changing and deleted
targets. Separate Session control, interrupt, History read, inbox send,
read and acknowledgement, attach, wake and execution authority. Recheck
live policy before effects. Never lend broker privileges to a caller.

<a id="failures"></a>

## Recovery cases

Test each failure independently. A cancellation request, lost connection,
cursor or COSI observation alone cannot rule out effects. Never replay an
uncertain mutation.

| Event                                    | Required outcome                                                                                                            |
| ---------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| Tool target unavailable before dispatch  | Typed pre-dispatch failure. Wake only with separate authority.                                                              |
| Connection lost after dispatch           | Return available partial output and cursor. Treat unobserved results as unknown. Reconcile from evidence.                   |
| Detach during a call                     | Refuse new calls on that revision. Report observed results and best-effort cancellation separately.                         |
| Same Environment, new incarnation        | Verify the exact UID and allowed successor. Invalidate old handles and notify the Session.                                  |
| Executor restarts within one incarnation | Check executor lifetime separately. Reconcile or abandon handles.                                                           |
| Owner or JS host fails                   | Recover only durable continuation and proven effects. Report lost cells, handles and blocked work across affected Sessions. |
| Native create response lost              | Resolve from durable owner evidence or proven idempotency. Keep unresolved if neither is available.                         |

<a id="ownership"></a>

## Service ownership

Keep [routing responsibilities](service_and_storage_boundaries.md#which-deployment-routes-a-session)
distinct within the [shared control plane](../controlplane/README.md).
Dispatcher owns the Session directory, placement generation, admission,
queue and receipts. Environments owns Volume reservations and lifecycle.
Give each desired attachment one writer. Specify how the sampler learns
its revision and reports availability without competing for ownership.

### Role boundaries and routing

Callers address Session commands by UUID. Dispatcher resolves the owner. An execution call
targets an Environment, which can supply tools without hosting any harness. The arrows describe
responsibilities; the Runtime need not relay every call.

```mermaid
flowchart LR
    caller[Session command] --> dispatcher[Session dispatcher]
    dispatcher -->|central owner| central[Central sampler]
    dispatcher -->|owner inside an environment| gateway[Environment gateway]
    gateway --> local[Environment Runtime native harness management]
    tool[Execution call] --> gateway
    gateway --> execution[Execution service]
```

The gateway authenticates and fences routes. The harness backend owns launch, native framing,
Session mapping and recovery. The execution backend adapts Codex exec-server. A native app-server
and its executor can run in separate containers. See the [environment layout](../env/README.md),
[Runtime](../env/runtime/SPEC.md) and [Execution](../env/runtime/execution/SPEC.md) contracts.

For resource planning, expose requests, limits and observed usage, including shared budgets.
Measure before resizing. Moving direct-executing Claude into a workload container could protect
the Codex app-server, but Claude would still share the fate of its children. Whether to share
the Codex executor container remains open.

An execution-only target could be a managed Pod or VM, or eventually an enrolled laptop.
The [Action box proposal](service_and_storage_boundaries.md#could-an-action-box-be-an-execution-only-environment)
explores sharing provisioning and execution while preserving the
[Action box authority contract](../action_service/sandbox/README.md#the-contract).

<a id="storage"></a>

## Live control state and retained history

### Where should live control live?

Keep Dispatcher PostgreSQL and queue-backed command admission (operator,
2026-11-02). Decide whether to offer [immediate-or-fail sends](task_dag.md#dispatcher_persistence_model_design--decide-on-an-immediate-or-fail-send)
within that contract. Direct lifecycle and execution calls keep their own
contracts. A future [declarative interface](task_dag.md#scheduled_agent_wake_design--choose-the-durable-scheduled-wake-contract)
must avoid two writable authorities.

### Session-keyed data and storage boundaries

For the [later ownership review](task_dag.md#session_data_ownership_design--review-session-data-services-and-databases),
compare current stores with moving selected Runtime records into Dispatcher
or linking Session-keyed tables in one database. Map writers, transactions,
ingress, command flow, scaling, availability, authorization, retention,
migration and failure recovery. Sharing a key or deployment alone gives
no cross-service transaction.

- Keep native continuation and journals recoverable. Preserve journal
  transactions and cursors. Local COSI watches can trigger reconciliation
  but cannot prove external process state or effects.
- Keep History separate for now. Account for a live reservation with no
  exported snapshot and delayed or missing projections. Managed deletion
  must preserve the applicable seal and export barriers. Surface unexported
  data after forced teardown.
- Plan [attachment History](task_dag.md#session_attachment_history--record-attachment-transitions-in-history)
  with time-qualified target UIDs, names, configuration, actors and read
  authority. Capture transition evidence at mutation time if later reconstruction
  would lose changes. A projected `Attached` spec can reflect later model and
  effort updates. One Sandbox reference cannot describe multiple attachments.
  The first attachment UI may precede this work. Disclose coverage gaps.

### Decision: Session and inbox lifetimes after environment deletion

Keep the Session addressable. Central Sessions have no planned automatic
expiry. Preserve [authorized mailbox collection](../controlplane/session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes)
for open Sessions while delivery is unavailable. Closing freezes writes
and acknowledgements. Under [the lifetime review](task_dag.md#session_and_inbox_lifetime--decide-session-and-inbox-lifetimes):

- Reconcile Dispatcher subscriptions, pending notices and GitHub source
  progress across separate commits. Distinguish suspension, unreachable
  compute and permanent loss. Retain unread messages and exact UID fences.
- Specify [notifications without attachments](task_dag.md#central_session_notifications--inboxes-for-sessions-without-environments).
  Preserve authorized wake without selecting an arbitrary target.
- For a missing Identity, restrict inspection and administration to human
  operators through an authenticated, explicitly privileged service. Scope
  maintenance separately. Preserve current UID pins until a coordinated
  change. A replacement must never inherit old credentials or work.
- Preserve [archive behavior](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state).
  Archive closes admission. Unarchive alone cannot reopen, restore a store
  or prove History delivery.

<a id="opening"></a>

## One CreateSession contract

Define [central creation without an Environment](task_dag.md#central_session_creation_contract--opening-a-central-session-without-an-environment).
Keep logical reservation independent of owner availability, wake and
History. Bind retries to the same immutable request and UUID. Reconcile
pending owner writes from durable evidence. Avoid a separate mandatory
start API. Evaluate explicit warmup only for an identified caller.

### Owner unavailability

- Keep [unconfirmed openings](../controlplane/session_dispatcher/dispatcher/SPEC.md#opening-outcomes-and-dependent-commands)
  visible. Decide who can resolve `session_unconfirmed` from durable owner
  evidence. Preserve order and cancellation while held. Never infer rejection
  from an unavailable owner or missing History.
- Report setup failures with the Session ID, status and relevant output.
  Support inspection, close and archive without a ready harness. Use a new
  UUID for corrected configuration. Do not retry failed scripts in place.
- Decide [where setup belongs](task_dag.md#session_environment_setup_design--choose-where-setup-belongs)
  (operator, 2026-12-14). Compare instructions alone with a one-time workspace
  script. A private clone may need to wait for the first authorized mount.
  Cover shared workspaces, delegation, cwd and prompt freezing. Avoid
  implicit setup on resume or each new attachment. A Session without a
  target cannot run an Environment script.

### Environment deletion and explicit Session deletion

- Resolve the [backend deletion race](session_lifecycle.md#deleting-a-sandbox-with-open-sessions)
  separately from the app’s check for open Sessions. Account for reattachment,
  reopening, detached input and out-of-band loss. Preserve readable History.
  Do not close every detached Session. [Restart restrictions](session_lifecycle.md#when-can-a-session-continue).
- Defer [explicit Session deletion](service_and_storage_boundaries.md#delete-one-session-by-id).
  When implemented, Dispatcher should forget the row. Callers must never
  deliberately reuse UUIDs. With no permanent marker, Dispatcher cannot
  recognize an old retry after forgetting. History can independently reject
  conflicting attribution. Decide how to settle work, subscriptions and
  notices, retain receipts and dispose of continuation and History.
  No receipt period or cross-database uniqueness check is selected.

<a id="wake"></a>

## Should sending wake an environment?

Keep [current delivery policy](../controlplane/session_dispatcher/dispatcher/SPEC.md#method-scope)
until reviewed. Native work may wake under `wakeOnSend` and live authorization.
A denied wake alone leaves work queued. Central opening and input bypass executor
readiness. Queueing, explicit resume and automatic wake are separate decisions.

### Required unattended wake

Keep authorized inbox notices capable of waking an eligible recipient
without the app or a person. Decide whether Dispatcher keeps orchestration
or another service takes it. Preserve stable notice command IDs, caller and
service attribution, target UID, requested stops, rate limits and bounded
retries. Coalesce notices where appropriate. Retain the message on denied,
failed or ambiguous wake. Reconcile from evidence.

A sender may learn that the inbox stored the message and optionally which
notice covered it. Neither proves receipt by the agent. Ask for a reply
when acknowledgement matters.

### Human sends and central tools

Compare automatic wake with explicit resume for ordinary human sends.
Decide separately what happens during startup or disconnection and whether
a central tool may wake an attachment. Test the explicit variant end to end.

1. Permit logical creation against an eligible suspended Environment.
   Defer dependent setup. A pre-admission refusal for suspended execution
   must prove the command was neither queued nor dispatched. Show the exact
   target to authorized callers. Keep provider-only work independent.
2. Offer resume-and-send under separate resume authority. Observe readiness
   after the request. Reconcile ambiguous replies. Never retarget.
3. Preserve command ID, payload and order across retries. If suspension
   races acceptance, settle from the [forwarding evidence](../controlplane/session_dispatcher/dispatcher/SPEC.md#possible-command-forwarding-and-deletion-outcomes).
   Decide which proven unattempted work waits or terminates. Report
   uncertain effects explicitly.
4. Choose browser-only orchestration unless sends must survive disconnect.
   For durable app acceptance protect and persist the message, caller,
   authorization context, Session, exact target and command ID before
   acknowledging. Define worker ownership, cancellation, reauthorization,
   retention and receipt recovery after a restart. Distinguish app queued,
   resuming, Dispatcher accepted and final outcome. Dispatcher owns delivery.

Before changing defaults, audit Actions, unattended notices, queued work,
suspended targets, grants, settings and rolling clients. Preserve independent
limits. Do not extend an app broker’s wake privilege to every sender.

<a id="api"></a>

## What a caller would do

Proposed API sketch. Bind each caller-generated request ID to one mutation
and reuse it on retry.

```text
// Central: the Session is useful without an environment.
S = createSession(placement = centralScope, sessionId = uuid1, identity = P, harness = sampler)
submitInput(S, commandId, "Reason about this plan")

attachEnvironment(S, name = "dev", target = envUID1,
                  expectedSessionRevision = r, requestId = attachId)
attachEnvironment(S, name = "test", target = envUID2, ...)
exec(S, binding = "dev", bindingRevision = r1,
     expectedEnvironmentIncarnation = i1, operationId = op1, command = "...")

// Native: the harness placement requires the selected environment.
N = createSession(placement = nativeEnvironment(envUID1), sessionId = uuid2, identity = P,
                  harness = claude, cwd = "/workspace/project")
submitInput(N, otherCommandId, "Inspect the project")
// Recover N on another host only through the fenced native handoff.
```

<a id="migration"></a>
<a id="session-address-inventory"></a>

## Session address inventory and follow-up work

Coordinate the [data-preserving cutover](task_dag.md#central_session_without_environment--central-session-without-an-environment).
Keep [delivery authority](../docs/runner_delivery_and_harness_design.md#destination-checks-and-authority)
separate from address lookup. Broader provisioning, service regrouping and
multi-target UI need not block initial zero-Environment support.

- [Dispatcher](../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher.proto)
  and [HarnessHost](../harness_host/harness_host.proto) — route to the sampler
  independently of an executor. Preserve privileged and delegated checks,
  exact retry identity and the original fences of accepted work.
- [Sampler](../sampler/internal/sessionstore/sessions.go) — separate desired
  attachments from [execution incarnations](../sampler/internal/sessionstore/execution.go).
  Test no-target errors, ordered provider-only continuation, owner outage and
  restart after an unknown effect.
- [App delivery](../app/frontend/sessions/command_delivery.ts), [agent CLI](../docs/agent_cli.md)
  and [Actions](../action_service/session_dispatcher/contract/inputs.go) —
  preserve Session-ID addressing and saved browser requests with original
  Sandbox targets. Check exact destination and generation on native restore.
- [Mailbox](../controlplane/session_dispatcher/dispatcher/mailbox.go) —
  preserve message IDs, unread data, cursors and notice delivery. Account for
  [cross-Identity checks](../policy/inboxaccess/policy.go) when a recipient
  lacks a current Environment. Keep same-Identity messaging.
- [History ingress](../history_service/internal/ingress/ingress.go) —
  coordinate writer authorization, optional and multiple target provenance,
  legacy records and [filters](../history_service/internal/reads/summaries.go).
  Keep [reads](../history_service/api/history/history_service.proto) available
  by Session ID without live placement. Preserve [Action authority](../action_service/history/contract/inputs.go).
- [App listings](../app/TODO.md#session-and-environment-listings) —
  adapt [Thread views](../app/frontend/sessions/client.ts),
  [grouping](../app/frontend/sessions/thread_groups.ts), pagination and
  [History presentation](task_dag.md#session_history_presentation--represent-sessions-without-a-required-sandbox).
- [Gateway](../controlplane/environments/runtimeproxy/sandboxes.go),
  [Runtime](../env/runtime/control/environment_runtime.proto) and
  [system tests](../system_tests/driver/agent.py) — retain exact Environment
  and workload fences on lifecycle, quiesce and execution. Reject unauthorized
  attach, wake or execute and same-name replacements. Test the
  [backend cases](#one-model-different-constraints) through the new APIs.
