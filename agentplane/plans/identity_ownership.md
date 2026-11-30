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

Open:

- **What deleting a declaration does.** Crossplane's deletion policy would delete the record, which
  the claims table can refuse, leaving the object held by its finalizer until the claims release. A
  Flux prune of a declaration would then hang instead of failing fast.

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
- **Migration and cutover design** (section 2).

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
