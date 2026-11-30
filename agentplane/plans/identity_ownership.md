# Identity ownership

**Design; store, delete rule and finished Session settled by the operator on 2026-11-30, binding and
teardown owner open** ([decisions](#operator-decisions)). DAG node:
[`IDENTITY_OWNERSHIP_DESIGN`](task_dag.md#identity_ownership_design--who-owns-an-identity-and-what-binds-to-it).
Four linked questions:

1. how Sessions and Sandboxes bind to an Identity, and how a rebind moves it;
2. where the authoritative Identity record lives;
3. when an Identity may be deleted, and who enforces it;
4. the order in which an agent's Sessions, Sandbox and Identity end.

Absorbs the former `IDENTITY_CLEANUP_REFERENCE_DECISION`. Settled inputs stay where they are:
[Identity lifetime](identity_and_kubernetes_accounts.md#identity-lifetime) (the creator decides it;
deleting an environment never deletes its Identity; deleting an Identity is blocked while a Sandbox,
open Session or Connection names it, [section 3](#3-deleting-an-identity)) and
[explicit Session deletion](session_environment_model.md#environment-deletion-and-explicit-session-deletion)
(not implemented). The wider question of which records leave Kubernetes is
[`KUBERNETES_DECOUPLING_DESIGN`](task_dag.md#kubernetes_decoupling_design--how-far-to-decouple-from-kubernetes)
and [architecture overview D4](architecture_overview.md#four-directions); this plan is its Identity
case.

Out of scope: deleting a Sandbox whose Runtime cannot recover
([`WEDGED_SESSION_AND_SANDBOX_RECOVERY`](task_dag.md#wedged_session_and_sandbox_recovery--archive-a-session-and-delete-a-sandbox-when-the-runtime-cannot-recover)).

## End state

**Stated by the operator, 2026-11-30.** Identities are never again authoritatively stored in Kubernetes;
the only authoritative record is in PostgreSQL, behind PolicyService. A Kubernetes `Identity` object
survives only as a **declaration** (a Crossplane-style managed resource in `agentplane.m.allegedly.works`,
reconciled by `crossplane-provider-agentplane`): applying it causes an Agentplane Identity record to be
reconciled to it, and its status reports the record's UID as a copy. Nothing reads the declaration as
truth. Objects that name an Identity (`Sandbox.spec.identity`, `WorkloadCredential` and `PolicyBinding`
subjects, the `identity-uid` label) are references to the PostgreSQL record, not storage of it. Everything
transitional goes with the cutover and [slice 4.10](#phase-4-slices): the `identity_store: kubernetes`
option, the Identity informer, the old `identities.agentplane.allegedly.works` CRD and its RBAC, and the
Kubernetes fixture modes. The cutover is one way ([section 2](#2-where-the-identity-record-lives)).

## Why now

- **2026-11-23, `public-coder-ducktape-3`:** the Sandbox delete dialog listed three archived Sessions
  as blocking Identity cleanup ([`SESSION_ARCHIVE_CONTRACT`](task_dag.md#session_archive_contract--what-archiving-a-session-means)).
- **2026-11-26, `public-coder-1`:** the app offered an Identity delete the Policy Controller refused.
  Not reproduced: at inspection the Sandbox was Suspended, no WorkloadCredential named the Identity
  and the controller would have accepted. Likeliest cause: the WorkloadCredential gap below, hit while
  the Sandbox ran. Its Sandbox dialog blocked cleanup on Sessions `218cd484…` and `5ca0ba48…`, which
  the Threads tab no longer lists (probably archived; not verified).

## Today

### What names an Identity

| Object                                                      | Names the Identity by                                                                                    | Removed by                                           | Removal gate                                                                                                                                |
| ----------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- | ---------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `Identity` CR, policy namespace                             | —                                                                                                        | `DeleteIdentity`                                     | Flux label; unowned binding naming it; WorkloadCredential acting as it ([`identities.go`](../policy_controller/internal/rpc/identities.go)) |
| `PolicyBinding` it owns                                     | name; owner reference by UID                                                                             | Kubernetes GC with the Identity                      | —                                                                                                                                           |
| Unowned `PolicyBinding`                                     | name only: follows a same-name successor                                                                 | its author (git, operator)                           | —                                                                                                                                           |
| `Sandbox`                                                   | `spec.identity.name`                                                                                     | `DeleteEnvironment`                                  | must be Suspended ([`beginTeardown`](../environments/internal/service/management/access.go))                                                |
| Sandbox `WorkloadCredential`                                | name + UID                                                                                               | Sandbox stop; GC with the Sandbox (controller owner) | —                                                                                                                                           |
| Standing `WorkloadCredential` (`haku-ui`, `haku-ci-egress`) | name only                                                                                                | its author                                           | —                                                                                                                                           |
| Dispatcher Session                                          | name + UID ([`Session.identity`](../session_dispatcher/dispatcher/api/session/session_dispatcher.proto)) | nothing: explicit deletion not implemented           | —                                                                                                                                           |
| App archive flag                                            | via the Session                                                                                          | app                                                  | refuses unknown activity                                                                                                                    |
| Inbox (Notification database)                               | owner name + UID, `NOT NULL` (`inbox.owner_identity_*`); subscriptions hang off the inbox                | nothing until Session deletion                       | —                                                                                                                                           |
| History                                                     | name + UID of the writer and of the execution Identity of each entry (`session_history.*_identity_*`)    | retained by design                                   | —                                                                                                                                           |

### Other pinned copies

Traced 2026-11-30 from the code, not from staging data. Every copy pins name and UID, so a same-name
successor inherits none of them. None of them blocks `DeleteIdentity`.

| Copy                                                                                                                                           | Store                 | When the Identity goes                                                                                                                                                                                                                                                                                                                                                  |
| ---------------------------------------------------------------------------------------------------------------------------------------------- | --------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Connection `bound_identity`, grant `original_identity`, enrollment `caller_identity` ([`store.go`](../mcp_edge/internal/connections/store.go)) | MCP edge database     | Tokens refused (`Identity is missing or no longer current`, [`authorizations.go`](../mcp_edge/internal/connections/authorizations.go)). The Connection stays bound to the dead UID until an operator rebinds it. The picker lists live Identities only.                                                                                                                 |
| Dispatcher Session `creator_identity_*` and `execution_identity_*`; mailbox `sender_identity_*`                                                | Dispatcher database   | Dispatch refuses (`sandbox execution identity changed`); retained reads still work.                                                                                                                                                                                                                                                                                     |
| Notification inbox `owner_identity_*`                                                                                                          | Notification database | Inbox stays; nothing retires it (`SESSION_AND_INBOX_LIFETIME`).                                                                                                                                                                                                                                                                                                         |
| History writer and execution Identity                                                                                                          | History database      | Retained by design.                                                                                                                                                                                                                                                                                                                                                     |
| `orchestration_v1` launch origin (`caller_identity`)                                                                                           | request only          | Not stored: [`validateLaunchOrigin`](../environments/internal/service/management.go) reads it once. Its stored effect is the launcher grant `PolicyBinding`, owned by the Sandbox and, for an Identity caller, also by the launcher Identity ([`launch.go`](../action_service/orchestration_v1/launch.go)). Deleting the launcher Identity garbage-collects that grant. |
| App Thread                                                                                                                                     | App database          | Holds no Identity (`id`, `name`, `archived`, `created_at`). The app reads it from the Dispatcher Session.                                                                                                                                                                                                                                                               |

`orchestration_v1` also checks Sandboxes itself before deleting the Identity of a refused launch
(`deleteLaunchIdentity`): a fourth reference check beside the three below.

### Three delete checks that disagree

| Check              | Policy Controller | Identity page, list row | Sandbox dialog "delete identity too"  |
| ------------------ | ----------------- | ----------------------- | ------------------------------------- |
| Flux label         | refuses           | blocks                  | blocks                                |
| Unowned binding    | refuses           | blocks                  | blocks                                |
| WorkloadCredential | refuses           | **cannot see**          | **cannot see**                        |
| Sandbox naming it  | —                 | —                       | blocks (except the one being deleted) |
| Session naming it  | —                 | —                       | blocks, by **name**, any state        |

The browser cannot read WorkloadCredentials, so it offers deletes the controller refuses whenever a
workload runs. The dialog matches Sessions by name although Sessions pin a UID, so Sessions of an
earlier same-name incarnation also block (from [`references.ts`](../app/frontend/identities/references.ts);
not observed). None of the checks is atomic with creating a reference.

### What deleting does

- **Running Sandbox:** its WorkloadCredential makes `DeleteIdentity` refuse. Were the Identity gone,
  the controller never stops a running workload for it ([`identityGate`](../environments/internal/controller/identity.go));
  the credential resolver would refuse the UID-pinned subject.
- **Suspended Sandbox:** no WorkloadCredential, so the delete is accepted. The Sandbox stays, cannot
  start, and can be rebound.
- **Sessions:** pinned to the UID, so dispatch fails (`sandbox execution identity changed`). A
  same-name successor does not revive them. Retained reads use the recorded UID.
- **Terminating Identity** (`deletionTimestamp` set; never happens today, nothing holds a finalizer):
  the WorkloadCredential resolver ([`resolver.go`](../identity/credentials/resolver/resolver.go)), the
  delegation UID lookup ([`delegation.go`](../identity/auth/delegation.go)), Sandbox admission
  (`requireIdentity`) and `GrantIdentityPolicyBinding` treat it as gone. The
  [`policy/reader`](../policy/reader/index.go) index behind egress, the Action Service and the MCP edge
  treats it as live (`PutIdentity` on every update).

## 1. Binding: Sessions and Sandboxes to an Identity

**Settled, operator 2026-11-30** (typed in conversation; the earlier "Session holds the reference"
recommendation is rejected), except where marked OPEN below.

Operator, 2026-11-26, still standing: the Identity is independent of both. It can exist before any
Session names it, many Sessions can name it, and no Session or Sandbox owns its lifetime
([settled](session_environment_model.md#session-scoped-identities-and-native-creation-order)).

### Relations and invariant

| Relation   | Cardinality                 | Lives in                                                                                                                                   |
| ---------- | --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| Hosting    | Sandbox hosts 0..N Sessions | Session spec (Dispatcher PostgreSQL): the native placement names the host Sandbox.                                                         |
| Attachment | Session has 0..N Sandboxes  | Session spec: a central-sampler placement "v2" whose spec lists the attached Sandboxes as an array. Editing the spec attaches or detaches. |

A hosted Session runs its harness inside the Sandbox. A central Session runs in the sampler and acts in
attached Sandboxes through their execution service.

**Invariant:** a Session is bound to, and operates, a Sandbox only if both have the same Identity bound
(exact incarnation: name and UID). A Session never operates a Sandbox whose Identity differs.

Sessions and Sandboxes each have a separate bind and unbind operation. A Sandbox's Identity can change;
a Session's can change eventually (OPEN below).

### Operations

| Operation               | Requires                                                                                                                                               | Refuses                                                                                                               |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------- |
| Bind or unbind Sandbox  | Sandbox stopped; for bind, a live Identity incarnation; for unbind, no running Session hosted on or attached to it.                                    | Running Sandbox; a running hosted or attached Session.                                                                |
| Change Sandbox Identity | Same rules. Only attachments of RUNNING Sessions block it; stopped Sessions' attachments are rechecked at resume (operator clarification, 2026-11-30). | While any running Session has the Sandbox attached or is hosted on it.                                                |
| Bind Session            | Session stopped; live Identity incarnation.                                                                                                            | Running Session; incarnation gone.                                                                                    |
| Unbind Session          | Session stopped. A Session with no Identity exists only while stopped.                                                                                 | Running Session.                                                                                                      |
| Attach (central)        | Spec edit; the Sandbox's running-incarnation Identity equals the Session's.                                                                            | Mismatch; unbound Session or Sandbox.                                                                                 |
| Detach                  | Spec edit.                                                                                                                                             | Nothing.                                                                                                              |
| Start or resume Session | Bound Session, live referenced incarnation, every attached or host Sandbox on the Session's Identity.                                                  | Unbound Session; referenced incarnation gone until an explicit rebind, even with a same-name successor; any mismatch. |
| Stop Session            | Nothing. Drops the claim on its Identity (decision 4); keeps the reference.                                                                            | Nothing.                                                                                                              |

Operator, 2026-11-30: a Sandbox's Identity cannot change and it cannot be unbound while any Session
runs on it.

### Where each check runs

Check at use where possible (operator, 2026-11-30); where use cannot be gated, enforce by state rules.

| Check                                         | Runs in                                                                                                                               | Status                                                               |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------- |
| Central attach                                | Dispatcher, on the spec edit.                                                                                                         | New.                                                                 |
| Central execution (Session acts in a Sandbox) | Execution service, at use: the Session's effective Identity (via the delegation envelope) against the running incarnation's Identity. | **New work**; see findings below.                                    |
| Hosted start or resume                        | Dispatcher, plus the Runtime in the Sandbox, against the running incarnation's Identity.                                              | Dispatcher part exists (`checkIdentityPlacement`); Runtime part new. |
| Sandbox Identity change or unbind             | Environments, which asks Dispatcher whether a running Session has the Sandbox attached or hosted.                                     | New; non-atomic with a new attach, accepted below.                   |
| Session unbind                                | Dispatcher, only while the Session is stopped.                                                                                        | New.                                                                 |

A hosted Session cannot be gated at use: its harness runs in the Sandbox and acts by direct execution.
It is held by the state rules (Sandbox Identity change and unbind refused while it runs) plus the check
at Session admission.

Findings from code:

- Executor and Gateway calls are "the sampler's own: they are environment-bound, not caller-bound"
  ([sampler SPEC](../sampler/SPEC.md), line 74), so the execution service sees the sampler's service
  identity, not the Session's. A use-time check must carry the Session's effective Identity (the
  [delegation envelope](../docs/delegated_authorization.md) is the candidate); no execution README or
  SPEC mentions such a check.
- Dispatcher already supplies "the complete execution Identity named by the executor's Sandbox" at
  central creation ([sampler SPEC](../sampler/SPEC.md), line 47) and refuses dispatch with
  `sandbox execution identity changed` when it differs
  ([`api.go`](../session_dispatcher/dispatcher/api.go), lines 223, 255, 501). That is a dispatch-time
  check, not a use-time one.
- A hosted harness authenticates outward with the Sandbox's own `WorkloadCredential` SVID, so a hosted
  Session's effective Identity is the host incarnation's. The hosted binding is a recorded label that
  must equal it; the checks prevent mistakes, not a hostile process in the Sandbox (equality is an
  admission rule, not isolation:
  [session_environment_model](session_environment_model.md#why-the-restriction-fits-todays-isolation-boundary)).
- An incarnation's Identity is fixed for its life: a fresh `WorkloadCredential` per start, and
  `spec.identity` changes only while stopped ([Environments SPEC](../environments/SPEC.md#identity),
  lines 292-301). Compare against the running incarnation's Identity, not `spec.identity`.

**Settled, operator 2026-11-30 ("environments asking dispatcher sounds okay"):** Environments asks
Dispatcher before allowing a Sandbox Identity change, although that check is not atomic with a new
attach. Justification: the incarnation fence plus the use-time check at the execution service close the
race. An attach that races a rebind names the old incarnation, and the use-time check refuses it.

### Stopped Sessions

A stopped Session keeps its Identity reference (name and UID of the incarnation it ran as). The
reference does not block deleting the Identity ([section 3](#3-deleting-an-identity)), so deleting an
Identity never touches Sessions. Resuming a Session whose referenced incarnation is gone is refused until
an explicit rebind, even if a same-name successor exists: a successor has a new UID and may be a
different principal. This is decision 4's resume path. Past turns keep the Identity they ran as.

### Hosted Sessions today

A hosted Session's Identity is implicit and pinned once at creation. `SessionSpec`
([`session.proto`](../proto/session.proto), line 54) has `placement` (exact Sandbox name and UID) and no
Identity field; `CreateSessionRequest`
([`session_dispatcher.proto`](../session_dispatcher/dispatcher/api/session/session_dispatcher.proto),
line 335) names none. Dispatcher records the host Sandbox's live execution Identity on the Session row
(`execution_identity`, `session.proto` line 140; `Session.identity`, `session_dispatcher.proto` line
412), immutable ([Dispatcher SPEC](../session_dispatcher/dispatcher/SPEC.md), "Native Session creation
still resolves the selected Sandbox's live execution Identity"). After a Sandbox rebind the Session keeps
the old UID and dispatch fails (`sandbox execution identity changed`). The target is `CreateSession`
naming the Identity
([`SESSION_IDENTITY_CONTRACT`](task_dag.md#session_identity_contract--session-identity-and-shared-environment-admission)),
not implemented. Resume after a lost incarnation is unchanged: an explicit rebind re-pins the reference.

### OPEN

- Changing a Session's own Identity. Today it is immutable: Dispatcher, the sampler, the Runtime record
  and History pin it. A change needs fencing of old work and credentials, History provenance, and no
  replay of uncertain effects, and must handle accepted but undelivered commands, native harness state
  (Claude Code, Codex) and sampler continuation state from the old Identity, inbox and subscription
  ownership, and delegation in flight.
- Whether `Sandbox.spec.identity` moves into the Agentplane database (bind-time checks become
  transactional) and which service owns that database. Until then the Sandbox and Dispatcher writes are
  not one transaction (the controller mints the `WorkloadCredential` from the CR field;
  [`crd-sandboxes.yaml`](../crds/manifests/crd-sandboxes.yaml)).
- Whether a hosted native Session may also have extra attachments.
- Whether Sandbox-side bindings need an incarnation or generation field.

### Today

Every Session has exactly one Sandbox; central V1 requires its executor Sandbox. `CreateSession`
records "the exact Identity its Sandbox names now" for both placements, and dispatch refuses when they
later differ. A rebind patches only the Sandbox: `SetEnvironmentIdentity` sets or clears `spec.identity`
on a stopped Sandbox ([`SetIdentity`](../environments/internal/service/management/access.go);
[`identity.tsx`](../app/frontend/sandboxes/identity.tsx)). Sessions keep their pinned UID and fail
dispatch afterwards; #15445 refuses the rebind while a retained Session names another incarnation.
Several attachments per Session are future work
([Sandbox-free central Sessions](task_dag.md#sandbox-free-central-sessions)).

## 2. Where the Identity record lives

**Decided, operator 2026-11-30:** "identity moves into agentplane's own database. the current cr will go
away and we will probably just make an optional crossplane controller that _may_ reconcile a
kubernetes-declared identity with agentplane." The CR stops being authoritative. A Kubernetes
declaration becomes an optional intent that a Crossplane controller or equivalent may reconcile into
Agentplane; nothing requires it. Git-declared Identities stay read-only in the app.

Reason (operator, 2026-11-26): Identity is "a pretty clear case" for an Agentplane-owned record,
because the reference invariants (bindings, delete rule) need one transaction and Kubernetes has none
across objects. Sessions stay in a database (volume; agent traces stay out of etcd). Portability away
from Kubernetes is not the reason.

Costs this accepts: a watch API replacing the `policy/reader` informers; a reconciler for declared
intent; owned `PolicyBinding`s lose Kubernetes GC unless they move too (explicit cascade); no `kubectl`
on the record; tests swap PolicyService fakes for the real service.

**Decided, operator 2026-11-30: the Policy Controller's PolicyService owns the record, in its own
PostgreSQL database.** The Dispatcher's database would co-locate Session claims, but every service's
authentication would then depend on it, and PolicyService is already the only reader and writer for
callers, so the move stays behind its API. The inbox, History and Connection copies stay in their own
databases as UID pins and learn "Identity gone" from the watch; they need no co-location.

**Decided, operator 2026-11-30: a claims table enforces the delete rule.** An owner (Sandbox
Controller, Dispatcher, MCP edge) registers a claim on an Identity incarnation before it commits the
row that names it, and releases it when the row goes. `DeleteIdentity` is one transaction that fails
while claims exist; a reconciler repairs a claim left behind or missing after an owner crashes between
the two steps, so the race between registering and committing stays advisory until it exists. This is
a stopgap for objects that live outside this database: as more of them move into Agentplane's
database (operator, 2026-11-30: "eventually things will likely converge"), their claims become
ordinary references in one transaction and the table shrinks. Rejected: a two-phase delete (mark
`deleting`, ask each owner), because it needs every owner reachable and cannot answer for a deleted
and recreated owner.

**Decided, operator 2026-11-30: `Sandbox.spec.identity` stays part of the Sandbox spec in Kubernetes
for the time being; it may move later.** The Sandbox Controller registers and releases the claim when
a Sandbox binds or unbinds.

**Decided, operator 2026-11-30: the Kubernetes declaration keeps the kind `Identity`, in Agentplane's
API group, as a Crossplane-style managed resource.** The object is the declared intent; Agentplane
owns the record it reconciles into. A `declared` marker on the database record names the declaration
that owns it, so the app shows it read-only. Following Crossplane's convention, the object's name is the
external name by default, and the record's own UID is reported in the object's status: it is not the
object's `metadata.uid`, which a re-applied manifest changes.

**Decided, operator 2026-11-30: the reconciler is a Crossplane provider** for the `Identity` kind. It
must exist before the cutover flip, because it is how the cdk8s-declared Identities reach the database.

**Decided, operator 2026-11-30: the cutover starts anew; it does not import existing Identities.**
The operator promises that no Session is running at the cutover and that no pre-cutover Session will be
revived. This is the operator approval the
[staging data rule](../AGENTS.md#preserve-staging-data-during-service-extractions) asks for, for this
loss: every existing Identity gets a new UID, so the UID pins in pre-cutover Sessions, inboxes, grants
and Connections stop matching. Retained History stays readable. The Identities declared in cdk8s
(on staging 2026-11-30: `claude-ai`, `haku-agent`, `haku-ci-egress`, `haku-ui`,
`public-coder-openclaw`) come back through the declared kind's reconciler, so the reconciler must exist
before the flip. Identities created through the app or `orchestration_v1` (21 of 26 on staging) are not
carried over; recreate the ones still wanted. Before the flip, check: Connections bound to a declared
Identity (the MCP connection for `claude-ai` pins its UID) must be rebound; check that a Sandbox naming an
Identity by name gets a fresh credential for the new incarnation on its next start (not yet verified).

**Decided, operator 2026-11-30: no rollback plan for the cutover.** The flip is one way. Recovery
from a bad flip is to fix forward and recreate Identities, which is cheap here because nothing is
imported and no Session is live.

**Decided, operator 2026-11-30: deleting a declaration deletes the Identity if it is deletable.**
Crossplane's `Delete` management policy is honored. When Crossplane asks for the deletion, PolicyService
deletes the record unless claims exist; while claims exist the object is held by its finalizer, which
Agentplane does not release until nothing uses the Identity. A Flux prune of a declaration therefore
waits for its claims, which is the intended behavior.

**Decided, operator 2026-11-30: the provider's API group is `agentplane.m.allegedly.works`,** following
the BuildBuddy provider's convention. It can be installed and rehearsed on staging before the flip, with no
takeover of the existing `identities.agentplane.allegedly.works` CRD; a second kind named `Identity` exists
until slice 4.10 removes the old one.

**Decided, operator 2026-11-30: minutes of Identity-subject refusals at the flip are acceptable.** The
provider is installed first, so the five declared Identities come back as soon as the new store serves.

Nothing in this section is open.

Readers behind PolicyService (below) keep the move internal to PolicyService: no caller reads the CRs.

### Readers behind PolicyService

Approved by the operator, 2026-11-26, as the step that pays off on either store: only PolicyService
reads or writes Identity CRs, so a later store change is internal to it. Done.

Operator choice, 2026-11-26: a shared client keeps one `WatchIdentities` stream per process and answers
lookups locally (name to UID, deleting counts as gone), refusing when its stream is not current.
Revocation then follows watch propagation instead of the resolver's per-request uncached GET. Rejected:
a PolicyService RPC per authenticated request, which makes the Policy Controller a hard dependency of
all authentication and adds a hop. Consequence: while its view is stale past the grace, a service's
`policy/reader` reports unavailable, as it does today on an API-server watch failure.

Read-your-writes: a watch view misses an Identity created moments ago, so a launcher's `CreateIdentity`
then `CreateEnvironment` was refused (#20273 system tests). Interim fix (#20298, operator-approved
2026-11-26): on a miss in a current view, the cache reads through a reader-only `GetIdentity` that reads
the API server. Hits stay local; a stale view still refuses. A writer waits for its own views with
`Cache.WaitFor`, which needs no store revision (a Kubernetes `resourceVersion` is only comparable for equality).
With the record in Agentplane's database a monotonic revision can ride on write responses and watch frames,
but that does not let a writer wait for another process's view: a create in one service used in another still
needs the read-through or a `min_revision` on downstream requests. Open; lean: keep the read-through, which
needs no new wire field (`TODO` in `policy/identitycache/cache.go`).
Stale view: every verifier stays fail-closed after the grace; the Sandbox Controller
gates only starts (operator, 2026-11-30; #20889).

**State, 2026-11-30.** Every Identity reader, the Sandbox Controller reconciler included, runs on the
cache. Only the Policy Controller (`policy_controller/internal/rpc` reads the CRs for PolicyService) reads them,
and of the roles only it holds `identities` RBAC. Rollout gotcha: services that restart before the Policy Controller's new
allowlist is applied are refused (`PermissionDenied`, stale view) until it is; on staging that lasted
about 30 seconds.

Auth-path and RBAC steps follow [changes that can break staging](../AGENTS.md#changes-that-can-break-staging).
`sandboxreader` reads a Sandbox's Identity from the policy namespace; staging uses one namespace for
both, and the reader documents the assumption.

## 3. Deleting an Identity

**Decided, operator 2026-11-30:** deleting an Identity is blocked if any Sandbox, open (not stopped)
Session, or Connection names it. An unowned binding naming it and a WorkloadCredential acting as it
keep blocking, as today. This amends the settled "deleting an Identity leaves an environment naming it
unable to start" only as far as a Sandbox naming it now blocks the delete; the Sandbox dialog deletes
the Sandbox first.

Does not block: a stopped Session; History; owned bindings; a Session pinned to another incarnation.

Connections live in the MCP edge database (`bound_identity`, grant `original_identity`, enrollment
`caller_identity`). Until the Agentplane database holds these claims transactionally, the Connection
check at delete time is an **advisory lookup and may race** with a Connection created concurrently.

Every enforcement must cover: already referenced, a reference created concurrently with the delete, a
reference removed, same-name replacement, failure and recovery. A UID/resourceVersion precondition on
the Identity alone does not serialize references held in Kubernetes and Dispatcher.

### Dry-run check

The identity page and list dry-run `DeleteIdentity` (`validate_only`, see its RPC comment) when the
confirm dialog opens; the controller's reasons are the only rule the app shows (operator-verified on
staging, 2026-11-26). A refusal describes the operation, so it is not a field on `Identity`. The Sandbox
delete dialog's "delete identity too" should use the dry run too and drop its name-matched Session
check. The concurrent-reference race stays advisory until the database holds the claims, as the
[operator UI plan](identity_and_kubernetes_accounts.md#operator-ui) accepts. The `orchestration_v1`
rollback check moves into the same rule.

## 4. Agent teardown

"Finish with this agent" (the settled operator operation) for an app-created Identity. Each reference
is released one of two ways: **retire** the object, or **release** the Identity from it and keep the
object.

1. **Sessions.** Stop them (a stopped Session drops its claim on the Identity); History and inbox stay
   readable.
2. **Sandbox.** Suspend it (revokes its WorkloadCredential), then delete it, or unbind / rebind it
   while suspended (bind and unbind are section 1's open operations).
3. **Identity.** Delete; owned bindings go with it. Refused while a Sandbox, open Session or Connection
   names it.

Steps are independent operations, each idempotent and resumable from any partial state. A standing
(Flux) Identity skips 3. A Session-managed Identity (`SESSION_IDENTITY_PROVISIONING_DESIGN`) runs 1 and
3 only.

Example: keep a paused Sandbox, its workspace and its Thread history, but retire the agent's grants:
unbind the suspended Sandbox, then delete the Identity. Binding it to another Identity later gives it
that Identity's grants.

## Phase 4 slices

Slice plan for [section 2](#2-where-the-identity-record-lives)'s decisions, traced from the code on
2026-11-30. Claims not read from code are marked **UNVERIFIED**. Slices are small independent PRs; the
order is by prerequisite, and the [parallelism map](#parallelism-map) says what runs together. DAG nodes:
[`IDENTITY_DB_WIRE`](task_dag.md#identity_db_wire--proto-contract-for-claims-declared-records-and-revision)
through
[`IDENTITY_DB_CLEANUP`](task_dag.md#identity_db_cleanup--remove-the-kubernetes-identity-backend).

### What changes, from the code

- **The only Identity CR code is in `agentplane/policy_controller/internal/rpc`** (`identities.go`,
  `identity_uids.go`, `informers.go`, `watches.go`, `sandbox_bindings.go`, `service.go`) plus the
  `policy/api/v1alpha1` types and the CRD. `WatchIdentities` is an informer on the CRs; `serveWatch`/`follow`
  re-read the store on each wake, diff, and send `snapshot*`, `snapshot_complete`, `upsert`, `removed`
  frames, with a 5 s recheck ticker. `GetIdentity` reads the API server directly. The Policy Controller's
  reconciler (`internal/controller`: expiry, RoleBindings, accounts) reads no Identity CR, so it is unaffected;
  it keeps leader election, while PolicyService serves on every replica (`NeedLeaderElection() == false`).
- **There is no wire revision today.** `identitycache.Snapshot.Version` is process-local and "never sent on the
  wire" ([`cache.go`](../policy/identitycache/cache.go)). A wire `revision` is new and additive.
- **Identity-owned `PolicyBinding`s use Kubernetes `ownerReferences` to the Identity's UID**
  (`GrantIdentityPolicyBinding`, `identities.go`; the launcher binding in
  [`launch.go`](../action_service/orchestration_v1/launch.go) `grant`). A database UID is no object's
  `metadata.uid`, so Kubernetes garbage collection would treat that owner as absent and delete the binding
  (standard GC behavior; not exercised here, UNVERIFIED). Readers use the owner UID: `policy/reader`
  [`index.go`](../policy/reader/index.go) `names()`, `DeleteIdentity`'s `ownedBy`, and the app
  ([`references.ts`](../app/frontend/identities/references.ts), [`table.tsx`](../app/frontend/policy/table.tsx))
  through `PolicyBinding.owner_references` on the wire.
- **A Sandbox names its Identity by name only** (`spec.identity.name`,
  [`SetIdentity`](../environments/internal/service/management/access.go)); the UID is looked up at use. The
  Sandbox's `WorkloadCredential` pins name and UID.
- **PostgreSQL pattern to copy** (Notification service, Dispatcher): embedded Goose migrations run by
  [`postgres/migrate`](../postgres/migrate/README.md) at startup; typed settings with the database URL as a
  narrow runtime Secret input; `lib/pq` through [`postgres`](../postgres/postgres.go); NOTIFY wakeups through
  [`postgres/wakeups`](../postgres/wakeups/hub.go) (a NOTIFY wakes readers, "the committed rows stay the
  authority", every reconnect wakes all); [`postgres/lease`](../postgres/lease/lease.go) for single-holder
  background work; tests through `testing/postgres` (`RunIntegrationTests`). cdk8s: add a member to
  `Database` in [`service_database.py`](../../cluster/cdk8s/agentplane/service_database.py), which
  [`database.py`](../../cluster/cdk8s/agentplane/database.py) turns into a role and database of the shared
  CNPG cluster; the service reads `Database.X.url(...)` as in
  [`chart.py`](../../cluster/cdk8s/agentplane/chart.py).
- **Crossplane** is installed (core 2.4.2, [`crossplane.py`](../../cluster/cdk8s/crossplane.py)) with the
  upstream OpenTofu provider (`Workspace`), a LiteLLM Upjet provider (forked, package built by
  [`build_xpkg.sh`](../../cluster/cdk8s/providers/litellm/build_xpkg.sh)) and an in-repo hand-written Go
  provider, [`cluster/providers/buildbuddy`](../../cluster/providers/buildbuddy/README.md): crossplane-runtime
  `v2.4.0`, `managed.Reconciler`, namespaced managed resources with `ForProvider`/`AtProvider`, Bazel
  `controller-gen` + `angryjet` codegen, an OCI image that also carries the package metadata, and a
  `DeploymentRuntimeConfig`. **Realistic technology: the same shape (crossplane-runtime Go provider).** Upjet
  needs a Terraform provider for the target, and there is none for PolicyService. `provider-http` or
  `provider-kubernetes` plus a function would need the record's UID written back into status and a delete that
  a claim can refuse: both are what a managed reconciler's `ExternalClient` already does (not evaluated further;
  neither is pinned in this repo).
- **The five declared Identities** are emitted by cdk8s through one construct
  ([`providers/agentplane/identity.py`](../../cluster/cdk8s/providers/agentplane/identity.py), typed from
  `//agentplane/crds:identity`): `claude-ai`, `haku-agent`, `public-coder-openclaw`
  ([`staging.py`](../../cluster/cdk8s/agentplane/staging.py) `_add_standing_identity_access`, from
  `StandingCaller`), `haku-ui` ([`haku/ui_egress.py`](../../cluster/cdk8s/haku/ui_egress.py)) and `haku-ci-egress`
  ([`haku_ci/egress_gateway.py`](../../cluster/cdk8s/haku_ci/egress_gateway.py)). Standing
  `WorkloadCredential`s (`haku-ui`, `haku-ci-egress`) and unowned `PolicyBinding`s name them by name only, so
  they follow a new UID unchanged.
- **Direct readers/writers of Identity CRs that must change** (git grep, 2026-11-30):
  - Go service code: `policy_controller/internal/rpc/{identities,identity_uids,informers,watches,sandbox_bindings,service}.go`;
    `policy/api/v1alpha1/{types,scheme}.go`; `policy/reader/index.go` (`PutIdentity`, owner UID check);
    `action_service/orchestration_v1/launch.go` (owner reference of the launcher binding);
    `policy_controller/cmd/{main,config}.go`.
  - Go test support (create CRs in a test API server): `policy_controller/testing/policyservice/{fixture,policyservice}.go`
    (49 test files use it), `identity/auth/testing/svid.go`, and the files in the next slice list below.
  - Python/other test support that create CRs through the Kubernetes API: `egress/testing/policy_service.py`,
    `history_service/testing/go_service.py`, `sandboxes/testing/kubernetes.py`, `system_tests/driver/identity.py`,
    `app/test_api.py`, `app/test_live.py`, `egress/test_proxy.py`, `app/browser/test_environment_identity_browser.py`,
    `crds/test_identity_admission.py`, `system_tests/deployment/test_render.py` (renders `mcp-edge-test-caller`).
  - Deployment: `cluster/cdk8s/agentplane/policy_controller_rbac.py` (the `identities` rule),
    `cluster/cdk8s/providers/agentplane/{identity.py,BUILD.bazel}` and the three constructors above,
    `agentplane/crds/manifests/crd-identities.yaml` and its generator/BUILD, `docs/sandbox_identity_cutover_2026_11_12/evidence.json`
    (historical; leave).
  - Docs naming the CR: `agentplane/{AGENTS,README}.md`, `app/frontend/SPEC.md`, `docs/{environment_policy_rollout,workload_authentication}.md`,
    `plans/{environment_rules,persistent_agents,user_stories}.md`, `session_dispatcher/dispatcher/SPEC.md`,
    `policy_controller/{README,SPEC}.md`, `crds/README.md`.

### Design answers

**Change feed.** Both, as the repo already does: NOTIFY wakes, the table decides. A committed change sends
`NOTIFY identity_changes` through the shared `wakeups.Hub`; each `WatchIdentities` stream wakes, re-reads the
(small) Identity set from the primary and diffs it against what it last sent, exactly as `follow` does for
the informer store today (only the `read` and `wake` sources change). The existing 5 s recheck ticker and the
Hub's wake-all on reconnect cover a lost NOTIFY, so no polling loop is added. **Revision:** one counter row
(`identity_revision`) is incremented by every transaction that changes the record set, in that transaction (a
sequence would not follow commit order); each Identity row stores the revision of its last change, and a
deleted Identity stays as a tombstone row (`deleted_at`, revision) so a revision is comparable after a restart
and a resume-from-revision stays possible later. It survives a restart because it is in the database. Wire:
`snapshot_complete`, `upsert` and `removed` gain an optional `revision`; existing clients ignore it, and
`identitycache.Snapshot.Version` stays process-local. Read-your-writes: `CreateIdentity`/`DeleteIdentity`
responses carry the revision; the `GetIdentity` read-through stays (no new downstream field), now a database
read.

**Claims RPCs** (new on `PolicyService`, writer-side; fields exact in slice 4.1):

- `RegisterIdentityClaim{identity_name, identity_uid, claim_key}` → `{revision}`. `identity_uid` fences the
  incarnation: refused `NOT_FOUND` when no live (not deleted) Identity has that name and UID, so an owner never
  commits a row naming a dead incarnation. Idempotent: primary key `(identity_uid, owner_kind, claim_key)`; a
  repeat answers OK. `claim_key` is the owner's own object key (Sandbox `namespace/name/uid`, Session ID,
  Connection ID).
- `ReleaseIdentityClaim{identity_uid, claim_key}` → `{}`. Idempotent; an unknown claim is OK.
- `SyncIdentityClaims`, client-streaming chunks of `{identity_name, identity_uid, claim_key}` then a last
  chunk. Replaces the caller kind's claims older than the sync's start with the set sent (the start fence
  keeps a concurrent `Register` safe); entries naming a dead incarnation are returned, not stored. This is the
  drift reconciler, and it is owner-driven.
- **`owner_kind` is never a request field.** PolicyService derives it from the caller's SPIFFE ID through new
  settings (`claim_owners: {spiffe://agentplane/<service>: sandbox|session|connection}`), so one owner cannot
  release or spoof another's claims. `DeleteIdentity` (and `validate_only`) fails
  `FAILED_PRECONDITION` while any claim exists, with `PreconditionFailure` violations per claim kind and key
  in the format it already uses, in one transaction that also tombstones the row and bumps the revision.
  Existing Kubernetes-side checks (unowned `PolicyBinding` naming it, `WorkloadCredential` acting as it, the
  Flux label becoming the `declared` marker) run first and stay advisory; they are not claims.
- **No startup cycle.** PolicyService starts from its database and the Kubernetes API only and never calls an
  owner. Owners already start without it (the Identity view is stale until its stream connects); they call the
  claims RPCs only to bind or unbind and to sync. A bind with PolicyService unreachable fails closed
  (`Unavailable`); a missed release only delays a delete, the safe direction. Order for an owner: register,
  commit the row, on commit failure release; on removal commit, then release. A crash between the two steps
  leaves a stray claim (the next sync releases it) or a missing one (the next sync registers it, or reports
  the Identity gone and the owner treats the row as naming a missing Identity, which every owner already
  handles).
- **Sandbox claim keying.** A Sandbox names an Identity by name; its claim registers the UID current at
  registration. `SetIdentity`/`CreateEnvironment` register before the patch; the Sandbox Controller's
  reconcile re-registers from what it sees (a Sandbox written by Flux or `kubectl` never went through the
  service) and releases on unbind and on deletion.

**Owned `PolicyBinding`s (Kubernetes GC today).** Replace the Identity `ownerReference` with a label
`agentplane.allegedly.works/identity-uid: <uid>` and an explicit cascade in PolicyService: after
`DeleteIdentity` commits, it deletes bindings labeled with that UID (idempotent); a sweeper under
`postgres/lease` (or an advisory lock) lists labeled bindings whose UID is not a live Identity and deletes
them, which repairs a crash between the commit and the cascade and a grant that raced the delete. Until
removal a stray binding is inert: `policy/reader` honors an Identity binding only while the Identity of that
name has the looked-up UID. `PolicyBinding.owner_references` on the wire stays populated for Identity owners,
synthesized from the label, so the reader index and the app need no change. Sandbox ownership of bindings
(`GrantSandboxPolicyBinding`, the launcher grant) stays a real `ownerReference` to the Sandbox. The launcher
grant's second owner (the launcher Identity, `launch.go`) becomes the same label. The Policy Controller's
other job (expiry, RoleBindings) is unaffected: nothing in `internal/controller` reads an Identity.

**HA.** Two replicas today (staging profile, rolling update, `pdb_min_available=1`); every replica serves reads
and writes, so no leader election is added for them: unique constraints and transactions serialize writers.
Background work (cascade sweeper, claims garbage collection) takes a `postgres/lease` so one replica runs it.
Readiness adds database reachability and applied migrations to the informer sync. New coupling: Identity
availability becomes the CNPG cluster's, not only the API server's; a database outage stales every Identity
view after its grace and verifiers refuse (fail-closed, as for a Policy Controller outage today). CNPG
has two instances on staging (`staging.py` `DbProps`) and one cluster `postgres`; the `policy` database is a
per-service `Database` on it (`Database.POLICY`, retained on delete). Backups are cluster-level (a barman
WAL archive and `ScheduledBackup` of `postgres`, `db_backups.py`), so the database joins the backup set with
no list to extend; a restore test of the `policy` database is not done.

**Does a Sandbox get a fresh `WorkloadCredential` under a new UID?** Yes, read from
[`runtimecredentials`](../environments/internal/runtimecredentials/requests.go) and the
[requester](../identity/credentials/requester/requester.go). At start, `RequestStart` takes the UID from the
Identity view (`identityGate` → `LiveIdentity`); an existing record naming another subject is revoked and
re-requested (`credentialSubject`, default case `recorded != desired`). A suspended Sandbox has no record
(`Revoke`). A **running** incarnation whose recorded UID differs from a current view is replaced
(`incarnation && recorded != desired` → `ReplacePod`), so a Sandbox still running at the flip is restarted.
The resolver ([`resolver.go`](../identity/credentials/resolver/resolver.go)) refuses a record whose pinned UID
is not the live Identity's, and follows the live Identity for a name-only record (standing records). Not run on
a cluster: **UNVERIFIED** live; the cutover check below makes it observed.

### Slices

Each slice lists its outcome, files, prerequisites, staging risk (what its PR must state; every slice that
touches the auth path or a database also states the rollback per [changes that can break staging](../AGENTS.md#changes-that-can-break-staging)),
and acceptance evidence. Acceptance is automated unless it says otherwise.

**4.1 Wire contract** (`IDENTITY_DB_WIRE`). Outcome: the proto for claims, declared records and revision, with
`Unimplemented` handlers, so the other slices build against one text.

- Files: [`policy/v1/policy_service.proto`](../policy/v1/policy_service.proto) (RPCs above; `revision` on the
  three watch frames and on `Identity`; `DeclareIdentity`/`WithdrawDeclaredIdentity` for the provider:
  `{name, description, declaration (owner key)}` → `Identity` with `uid`, `revision`; `declared` on `Identity`);
  `service.go` method tables (`writerServiceMethods`; the provider's SPIFFE ID gets only the declared RPCs, the
  three owners only their claim RPCs); `policy/v1/BUILD.bazel`; `policy_controller/SPEC.md`.
- Prerequisites: none. Parallel with 4.2, 4.3.
- Staging risk: additive wire change; none. State: new methods return `Unimplemented`.
- Acceptance: proto builds, generated clients compile, method-authorization table test covers the new methods.

**4.2 Database foundation** (`IDENTITY_DB_FOUNDATION`). Outcome: the Policy Controller connects to its own
PostgreSQL database and runs its migrations; `identity_store: kubernetes` still serves everything.

- Files: new `policy_controller/internal/identitystore/` (+ `migrations/`: tables `identity`, `identity_revision`,
  `identity_claim`; idempotency columns `idempotency_key` unique, `request_digest`); `policy_controller/cmd/{config,main}.go`
  and [`settings.py`](../policy_controller/settings.py) (`identity_store` as a **required** enum
  `kubernetes|database`, the database URL as a runtime Secret input, `claim_owners`); `service_database.py`
  (`Database.POLICY`), `database.py`/`db_backups.py` (**UNVERIFIED** whether the backup set is derived),
  `policy_controller.py`, `chart.py`, Bazel/Gazelle files.
- Prerequisites: none. Parallel with 4.1, 4.3.
- Staging risk: a failing migration blocks the Policy Controller's rollout, and with it every Identity view
  after the grace; the PR states the rollback (revert the image; the migration is additive and the database is
  unused until 4.9) and that the CNPG `Database`/role objects have no system test, so staging is their first
  cluster.
- Acceptance: migration + connectivity integration tests (`RunIntegrationTests`), settings tests (unknown key
  rejected, missing store rejected), cdk8s render test.

**4.3 Binding ownership by label, cascade and sweeper** (`IDENTITY_BINDING_LABEL_OWNERSHIP`). Outcome:
Identity-owned bindings carry the label instead of an `ownerReference`, in both store modes.

- Files: `identities.go` (`GrantIdentityPolicyBinding`, `DeleteIdentity` cascade, `ownedBy`,
  `retriedIdentityBinding`), `watches.go` (`bindingMessage` synthesizes owner references), new sweeper (lease
  from slice 4.2 when it lands, else a `controller-runtime` leader runnable), `policy/reader/index.go`
  (`names()`), `action_service/orchestration_v1/launch.go`, `policy/v1` docs, `app/frontend` fixtures
  (`testing/identities.ts`); tests in `policy_controller/internal/rpc/service_test.go`.
- Prerequisites: none (works with Kubernetes GC still running for pre-existing bindings). Parallel with 4.1, 4.2.
- Staging risk: new bindings stop being garbage-collected by Kubernetes; the cascade and sweeper replace it.
  PR states: bindings created before the PR keep their `ownerReference` and keep working; rollback is reverting
  the image (labeled bindings then lack an owner and the sweeper's absence leaves them until `DeleteIdentity`
  removes them by hand).
- Acceptance: delete cascades; a crash between commit and cascade is repaired by the sweeper; a grant racing
  a delete is removed; a same-name successor inherits nothing (existing `service_test.go` cases kept).

**4.4 Database-backed Identity records** (`IDENTITY_DB_RECORDS`). Outcome: with `identity_store: database`,
PolicyService creates, reads, deletes (no claims yet), declares and watches Identities from its database.

- Files: `internal/identitystore` (store, revision, tombstones, NOTIFY), `identities.go` /
  `watches.go` / `identity_uids.go` / `sandbox_bindings.go` (`sandboxIdentity`) behind one `identityBackend`
  interface with the existing Kubernetes implementation, `informers.go` (identity informer only in
  `kubernetes` mode), `service.go` (`Ready`, `Readyz`, `WaitCurrent` include the store). The record UID is a
  UUID assigned at insert; `idempotency_key` is a unique key and the digest a column (the comment in
  `identities.go` anticipates it). `DeclareIdentity` upserts with the `declared` marker (name, declaration key)
  and refuses a record of another declaration or one made by `CreateIdentity`; `WithdrawDeclaredIdentity`
  deletes the record (tombstone, revision bump) when the declaration key matches, per the
  [operator's decision](#2-where-the-identity-record-lives) that deleting a declaration deletes the Identity if
  it is deletable (slice 4.5 makes it fail while claims exist). `DeleteIdentity` refuses a declared record.
- Prerequisites: 4.1, 4.2. Parallel with 4.3, 4.6 (provider development), 4.8.
- Staging risk: dark behind the flag; the PR states the flag stays `kubernetes` on staging, and that the
  database mode has no system test beyond the ones added here.
- Acceptance: the `follow` semantics test set run against both backends (new-UID upsert without `removed`,
  `removed` applied only for the held UID, snapshot chunking, stale-recheck); revision monotonic across a
  restart; NOTIFY lost → ticker recovers; idempotent `CreateIdentity` retry; read-your-writes through
  `GetIdentity`; concurrent create of the same name.

**4.5 Claims** (`IDENTITY_CLAIMS`). Outcome: `Register/Release/SyncIdentityClaims`, owner-kind by SPIFFE ID,
and `DeleteIdentity` as one transaction that fails while claims exist.

- Files: `internal/identitystore`, `identities.go`, `service.go` (authorization), `policy/client` if a shared
  client wrapper is wanted, `policy_controller/SPEC.md`, README.
- Prerequisites: 4.4. Parallel with 4.6, 4.8.
- Staging risk: dark behind the flag. PR states the refusal reasons shape (kept as `PreconditionFailure`).
- Acceptance: concurrent register vs delete (one wins, no claim on a deleted incarnation); stale-incarnation
  register refused; sync releases strays and reports dead incarnations; an owner cannot touch another kind's
  claims; `validate_only` returns the same refusal.

**4.6 Crossplane provider** (`IDENTITY_CROSSPLANE_PROVIDER`). Outcome: a provider package for the `Identity`
managed kind that declares a record through PolicyService, with the record UID in `status.atProvider.uid`.

- Files: new `cluster/providers/agentplane/` modeled on `cluster/providers/buildbuddy` (types with
  `spec.forProvider.description`, `ManagedResourceSpec`; `ExternalClient` over the `DeclareIdentity` /
  `WithdrawDeclaredIdentity` gRPC calls with the provider's SVID; codegen via a copy of `codegen.bzl`;
  `package/crossplane.yaml`; OCI image target); `cluster/cdk8s/<identity>_provider.py` (a `Provider` +
  `DeploymentRuntimeConfig` mounting an SVID Certificate from the workload CA, as the Policy Controller's
  chart does; `POLICY_CONTROLLER` client settings); `cluster/cdk8s/providers/crossplane/BUILD.bazel`
  (`cdk8s_import` of the CRD, replacing `//agentplane/crds:identity` for the typed construct);
  `forgejo_registry/image_automation.py` entry; policy-controller allowlist (the provider's SPIFFE ID, declared
  RPCs only).
- Prerequisites: 4.1 to build; 4.4 for its acceptance test. Parallel with 4.3, 4.5, 4.8.
- Staging risk: the provider's group is `agentplane.m.allegedly.works` (decided), so its CRD does not
  collide with the existing `identities.agentplane.allegedly.works`; it can be installed and rehearsed on
  staging before the flip. How Crossplane's package manager treats a package CRD is otherwise **UNVERIFIED**.
- Acceptance: unit tests of `Observe/Create/Update/Delete` against a fake PolicyService; a k3s system test
  (`system_tests`) with the provider, PolicyService in database mode and a claim: applying the object creates
  the record and reports the UID, a re-applied manifest keeps the record UID, deleting the object while a claim
  exists leaves it held and releases when the claim goes.

**4.7 Claim owners** (`IDENTITY_CLAIM_OWNERS`), three PRs, parallel after 4.5:

- **a. Sandbox Controller** (`environments`): `access.go` (`SetIdentity`, create path with `spec.identity`),
  `internal/controller` reconcile (register for observed Sandboxes, release on unbind and delete, periodic
  sync), settings for the claim client, cdk8s allowlist, `environments/SPEC.md`.
  **Landed in a (PR pending):** create claims after the Sandbox is created (its UID is part of the key, so
  "register before" is impossible there), `SetIdentity` registers before the patch; `identity_claims` setting (staging `disabled`).
- **b. Dispatcher** (`session_dispatcher/dispatcher/api.go` `CreateSession`, resume, stop; claims only for open
  Sessions per decision 4, so stop releases; periodic sync from its database; its settings, `SPEC.md`).
  **Landed (4.7b):** `CreateSession` register-before-commit with compensation, release when `EndSandbox` ends a Session,
  startup and periodic sync, `identity_claims` setting (staging `disabled`), `SPEC.md` § Identity claims. The Dispatcher has no
  Session stop, close, delete or rebind operation yet, so "open" is "Sandbox not deleted"; those operations must release or
  re-register claims when they land.
- **c. MCP edge** (`mcp_edge/internal/connections/{store,service}.go`: register before create and rebind,
  release on delete and rebind; sync; settings). **Landed in the 4.7c PR** (`identity-db-4-7c-mcpedge-claims`):
  only `bound_identity` is claimed, keyed by Connection ID (grant `original_identity` and enrollment
  `caller_identity` pin no live incarnation and are not claimed); `Activate` (create and reconnect), rebind and
  unbind; `identity_claims` setting, off in staging. There is no Connection delete, so "release on delete" is
  release on unbind.
- Staging risk: each is dark until the claims RPCs are implemented and the store is `database`; a claim failure
  refuses the bind. Each PR states the rollback (revert; claims are advisory until 4.9).
- Acceptance per owner: register-before-commit and release-after on success and on failure; a crash between
  register and commit is repaired by sync; PolicyService unavailable fails the bind closed and does not block
  unrelated work.

**4.8 Test support and direct writers** (`IDENTITY_DB_TEST_FIXTURES`). Outcome: tests create Identities through
PolicyService (database mode), not through the Kubernetes API, so the flip's default can change.

- Files: `policy_controller/testing/policyservice/{fixture,policyservice}.go` (a database mode over
  `testing/postgres`; 49 consumer files keep using its `...AndWait` helpers), `identity/auth/testing/svid.go`,
  and the Python/other writers listed above. Split by area for parallel workers: (i) Go fixture and
  `identity/auth/testing`; (ii) `egress/testing/policy_service.py`, `egress/test_proxy.py`; (iii)
  `history_service/testing/go_service.py`, `sandboxes/testing/kubernetes.py`; (iv) `system_tests/driver/identity.py`,
  `app/test_api.py`, `app/test_live.py`, `app/browser/...`, `system_tests/deployment/test_render.py`.
- Prerequisites: 4.4 (not 4.5: claims are empty in tests until owners register). Parallel with 4.5 to 4.7.
- Staging risk: none (tests); state which tests still use the Kubernetes backend.
- Acceptance: the migrated suites pass against the database backend.

**4.9 Cutover** (`IDENTITY_DB_CUTOVER`), operator-driven, one way. Sequence:

1. Preconditions (checked, not assumed): 4.1 to 4.8 merged and deployed with `identity_store: kubernetes`; the
   operator confirms no Session is running and none from before is revived; every Sandbox is Suspended
   (a running one would be replaced, see above). Backups of the other databases are not a gate (operator,
   2026-11-30); the flip touches none of them but invalidates UID pins in them.
2. Record the "before" list: `kubectl get identities`, Connections and their `bound_identity`, Sandboxes naming
   an Identity.
3. Provider first: it is already installed and rehearsed on staging (a PR after 4.6).
4. The flip PR (Flux): `identity_store: database`; cdk8s emits the five declared Identities as the provider's kind
   (`haku-ui`, `haku-ci-egress`, `claude-ai`, `haku-agent`, `public-coder-openclaw`); `policy_controller_rbac.py`
   drops the `identities` rule; `claim_owners` and the owners' claim settings on.
5. Window (short, because the declared objects exist before the flip): from the new Policy Controller's first ready replica until the provider reconciles the five, every
   Identity view is empty and Identity-subject callers (standing workloads, Connections) are refused; the PR
   states it is expected to be minutes. The Policy Controller rolls with `maxUnavailable=0`, and PolicyService
   stays ready only when its store is, so a half-rolled state does not mix backends (old replicas serve the old
   CRDs until the CRD goes; the CRD removal comes after the last old replica is gone).
6. Checks, each observed: the five Identities listed through `WatchIdentities` with UIDs; each object's
   `status.atProvider.uid` equals the record UID; `claude-ai`'s Connection rebound by the operator (it pins the
   old UID; tokens are refused until then, `Identity is missing or no longer current`); one Sandbox started
   under `claude-ai`/`haku-agent` shows a `WorkloadCredential` naming the new UID and its SVID resolves; standing
   workloads (`haku-ui`, `haku-ci-egress`) authenticate with no change; a launcher flow (`CreateIdentity`, grant,
   `CreateEnvironment`) works end to end; delete of an Identity with a registered claim is refused and
   succeeds after release.
7. Loss, stated exactly: all 21 non-declared Identities on staging (2026-11-30) and their owned bindings; the UID
   pins in Sessions, inboxes, grants and Connections stop matching; retained History stays readable. Operator
   accepted ([section 2](#2-where-the-identity-record-lives)); this PR text repeats it.
8. No rollback. Fix forward; Identities are recreated by the operator.

- Prerequisites: 4.3, 4.6, 4.7 (a to c), 4.8, the operator's decisions (all decided). Not parallel.
- Acceptance: the checks above are the acceptance; evidence goes in this plan's follow-up and the DAG node closes.

**4.10 Cleanup** (`IDENTITY_DB_CLEANUP`). Remove the Kubernetes backend, `identity_store`, the informer,
`policyapi.Identity`/`IdentityList` types and scheme entries, `//agentplane/crds:identity` and its tests,
`PutIdentity`'s CR type, Kubernetes-mode fixtures, the stale doc lines above, and the CLEANUP tombstones from
4.2 and 4.3. Prerequisite: 4.9 observed. Staging risk: none beyond a normal rollout.

### Parallelism map

```text
wave 1 (no prerequisites):  4.1 wire   4.2 database   4.3 binding labels
wave 2 (after 4.1 + 4.2):   4.4 records                 4.6 provider (builds on 4.1)
wave 3 (after 4.4):         4.5 claims     4.8 test support (4 areas)     4.6 acceptance
wave 4 (after 4.5):         4.7a Sandbox Controller   4.7b Dispatcher   4.7c MCP edge
wave 5 (after 4.3, 4.6, 4.7, 4.8 and decisions): 4.9 cutover  ->  4.10 cleanup
```

Conflicts are not dependencies: 4.3 and 4.4 both edit `identities.go`, and 4.4 and 4.8 both touch the
fixture; whoever lands second rebases. Workers run the waves concurrently; only 4.9 is serial.

### Decisions needed

- **D1, the provider's API group: decided** (`agentplane.m.allegedly.works`, section 2).
- **D2, what deleting a declaration does: decided** (Crossplane's `Delete` is honored; claims hold the object
  by its finalizer, section 2).
- **D3, the cutover window: decided** (minutes of refusals are acceptable, section 2).

## Operator decisions

### Settled, operator 2026-11-30

| Decision            | Choice                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | Still open                                                                                                                                                                         |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 2. Store            | Identity record in Agentplane's database; the CR goes away; an optional Crossplane (or equivalent) controller may reconcile a Kubernetes-declared Identity into it ([section 2](#2-where-the-identity-record-lives)).                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | Database owner; intent kind's name; migration and cutover.                                                                                                                         |
| 1. Binding          | Hosting and attachment relations, the same-Identity invariant, bind/unbind on both sides, use-time check where possible, state rules for hosted Sessions, stopped-Session reference ([section 1](#1-binding-sessions-and-sandboxes-to-an-identity)).                                                                                                                                                                                                                                                                                                                                                                                                                                     | A Session's own Identity change; whether hosted `CreateSession` names the Identity; database home of `Sandbox.spec.identity`; hosted extra attachments; Sandbox incarnation field. |
| 3. Delete rule      | Blocked while any Sandbox, open Session or Connection names the Identity ([section 3](#3-deleting-an-identity)).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | The Connection check is advisory (may race) until the database holds the claims.                                                                                                   |
| 4. Finished Session | Stopping a Session drops its claim on its Identity. Resuming a stopped Session whose Identity was deleted is refused until it is rebound to a live Identity. Stop is not the app archive flag.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | Rebind is decision 1's Session bind. Past turns keep their Identity; History stays readable.                                                                                       |
| 5. CreateSession    | `CreateSession` names the Identity the Session is created with (operator, 2026-11-30; they had said either was fine, with a slight preference for naming it). Dispatcher checks it equals the Identity the Session will run as: the host Sandbox's live execution Identity for a hosted Session, the executor Sandbox's for central V1. A mismatch is refused, so a caller cannot believe it created a Session as P when the Sandbox is Q, and bind is one operation for both placements. Today the Identity is recorded from the Sandbox and no request field names it; not implemented. A caller still needs the existing grant to create a Session as an Identity other than its own. |
| Stale view          | Every verifier stays fail-closed after the grace; the Sandbox Controller gates only starts on a stale view (#20889).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | Nothing.                                                                                                                                                                           |

### Open

- **1. Binding remainder:** the OPEN items in
  [section 1](#1-binding-sessions-and-sandboxes-to-an-identity).
- **Database owner** (decision 2), with `RECORD_COLOCATION_DESIGN`.
- **5. Teardown owner.** Not decided; depends on the durable owner named for decision 2's database.
  Candidates: an app-driven checklist of idempotent steps (nothing new, no unattended finish), or a
  backend "finish agent" operation (resumable, unattended) owned by Dispatcher or by the database's
  owner. The app may not own it ([dependency rule](../docs/service_boundaries.md)). Delete-driven
  teardown (deleting the Identity finishes Sessions and deletes Sandboxes) is out: the delete rule
  blocks it.
- **Migration and cutover** (section 2): sequenced in [Phase 4 slices](#phase-4-slices); no open items there.

## Follow-ups

- Readers behind PolicyService (section 2): in flight; remaining steps listed there.
- Sandbox delete dialog: use the dry run for "delete identity too" (decision 3); retire the
  name-matched Session check.
- File nodes for rule enforcement, the Session stop state, the bind/unbind operations, the use-time
  check at the execution service and the teardown owner. The reference tables above are the first input to
  [`RECORD_COLOCATION_DESIGN`](task_dag.md#record_colocation_design--which-records-share-a-database-or-service)
  and the Identity trace of `KUBERNETES_DECOUPLING_DESIGN`.
- Not verified: staging data (no live counts, no race observed); Connection and inbox behaviour on a
  deleted Identity is read from code, not exercised.
