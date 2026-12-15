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
([`SANDBOX_QUIESCENCE_DESIGN`](task_dag.md#sandbox_quiescence_design--redesign-sandbox-stopping-and-session-settlement)).

## Current Identity store

Policy Controller's PostgreSQL database is the only authoritative store for Identity records. GitOps
may declare an `Identity` through the Crossplane provider in `agentplane.m.allegedly.works`; the
provider uses PolicyService, and the declaration's status reports the record UID. The declaration is
not authoritative. `Sandbox.spec.identity` supplies a name, while the Environments record stores
the exact acting Identity UID. `WorkloadCredential` and `PolicyBinding` subjects pin the PostgreSQL
Identity UID; names remain as projections where their contracts need them.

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

| Record or declaration                                              | Store and reference                                                                                                             | Removed by; gate                                                                                                      |
| ------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| Identity record                                                    | Policy Controller PostgreSQL; name and record UID                                                                               | `DeleteIdentity`; claims, unowned PolicyBindings and live WorkloadCredentials can block it.                           |
| Crossplane `Identity` declaration                                  | Kubernetes managed resource in `agentplane.m.allegedly.works`; external name and status UID                                     | Crossplane calls PolicyService; its finalizer waits while the record cannot be deleted.                               |
| Identity-owned `PolicyBinding` record                              | Policy Controller PostgreSQL; owner Identity UID                                                                                | Removed in the Identity deletion transaction.                                                                         |
| Unowned `PolicyBinding` record                                     | Policy Controller PostgreSQL; subject pinned by Identity UID, with a name projection                                            | Its author removes it; it blocks deletion while it pins that Identity UID. A same-name successor does not inherit it. |
| `Sandbox`                                                          | Kubernetes CR `spec.identity.name`; Environments record stores the exact acting Identity UID                                    | `DeleteEnvironment`; must be Suspended ([`beginTeardown`](../environments/internal/service/management/access.go)).    |
| Sandbox `WorkloadCredential`                                       | Policy Controller PostgreSQL; owned by the Sandbox UID and optionally bound to its accepted Pod or VMI                          | Sandbox stop and owner cleanup, through PolicyService.                                                                |
| Standing `WorkloadCredential` (`haku-ui`, `haku-gitlab-ci-egress`) | Policy Controller PostgreSQL; Identity name with a UID pin, resolved for a new registration                                     | Its author, through the Crossplane `StandingWorkloadRegistration` declaration.                                        |
| Dispatcher Session                                                 | Dispatcher database; name and UID ([`Session.identity`](../session_dispatcher/dispatcher/api/session/session_dispatcher.proto)) | Nothing: explicit deletion not implemented.                                                                           |
| App archive flag                                                   | App database; via the Session                                                                                                   | App; refuses unknown activity.                                                                                        |
| Inbox                                                              | Notification database; owner name and UID, `NOT NULL` (`inbox.owner_identity_*`); subscriptions hang off the inbox              | Nothing until Session deletion.                                                                                       |
| History                                                            | History database; writer and execution Identity name and UID (`session_history.*_identity_*`)                                   | Retained by design.                                                                                                   |

Staging later verified the Environment record's acting Identity and template UID pins, and the
Policy subject pins. The detailed scope and evidence are in
[`UID_CANONICAL_REFERENCES`](task_dag.md#uid_canonical_references--use-uids-as-canonical-references-and-names-for-lookup);
this verifies the inspected records only, not every client or supported rollback image.

### Other pinned copies

Traced 2026-11-30 from the code, not from staging data. Every copy pins name and UID, so a same-name
successor inherits none of them. None of them blocks `DeleteIdentity`.

| Copy                                                                                                                                           | Store                 | When the Identity goes                                                                                                                                                                                                                                                                                                                                                                          |
| ---------------------------------------------------------------------------------------------------------------------------------------------- | --------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Connection `bound_identity`, grant `original_identity`, enrollment `caller_identity` ([`store.go`](../mcp_edge/internal/connections/store.go)) | MCP edge database     | Tokens refused (`Identity is missing or no longer current`, [`authorizations.go`](../mcp_edge/internal/connections/authorizations.go)). The Connection stays bound to the dead UID until an operator rebinds it. The picker lists live Identities only.                                                                                                                                         |
| Dispatcher Session `creator_identity_*` and `execution_identity_*`; mailbox `sender_identity_*`                                                | Dispatcher database   | Dispatch refuses (`sandbox execution identity changed`); retained reads still work.                                                                                                                                                                                                                                                                                                             |
| Notification inbox `owner_identity_*`                                                                                                          | Notification database | Inbox stays; nothing retires it (`SESSION_AND_INBOX_LIFETIME`).                                                                                                                                                                                                                                                                                                                                 |
| History writer and execution Identity                                                                                                          | History database      | Retained by design.                                                                                                                                                                                                                                                                                                                                                                             |
| `orchestration_v1` launch origin (`caller_identity`)                                                                                           | request only          | Not stored: [`validateLaunchOrigin`](../environments/internal/service/management.go) reads it once. Its stored effect is the launcher grant `PolicyBinding`, owned by the Sandbox and, for an Identity caller, also by the launcher Identity ([`launch.go`](../action_service/orchestration_v1/launch.go)). Deleting the launcher Identity removes that grant in the same database transaction. |
| App Thread                                                                                                                                     | App database          | Holds no Identity (`id`, `name`, `created_at`). Archive state is owned by Dispatcher.                                                                                                                                                                                                                                                                                                           |

`orchestration_v1` also checks Sandboxes itself before deleting the Identity of a refused launch
(`deleteLaunchIdentity`): a fourth reference check beside the three below.

### Three delete checks that disagree

| Check              | Policy Controller | Identity page, list row | Sandbox dialog "delete identity too"      |
| ------------------ | ----------------- | ----------------------- | ----------------------------------------- |
| Flux label         | refuses           | blocks                  | blocks                                    |
| Unowned binding    | refuses           | blocks                  | blocks                                    |
| WorkloadCredential | refuses           | **cannot see**          | **cannot see**                            |
| Sandbox naming it  | —                 | —                       | blocks (except the one being deleted)     |
| Session naming it  | —                 | —                       | UID exact; missing UID is unknown by name |

The browser cannot read WorkloadCredentials, so its local reference scan can miss a running workload
that the controller will refuse. The current Session scan matches `identity.uid`; only a Session
without a UID falls back to the name, and the UI labels that reference "unknown Identity UID"
([`references.ts`](../app/frontend/identities/references.ts)). A known earlier same-name incarnation
does not block the current Identity. This scan is advisory; the final UID-targeted delete is still
checked by PolicyService. None of the client-side checks is atomic with creating a reference.

### What deleting does

- **Running Sandbox:** its Identity claim is tied to the exact UID, and its WorkloadCredential
  reference makes `DeleteIdentity`
  refuse. The controller never stops a running workload when its Identity is deleted
  ([`identityGate`](../environments/internal/controller/identity.go)); the controller also refuses
  to start against a same-name Identity with a different UID.
- **Suspended Sandbox:** it has no WorkloadCredential, but its Identity claim still blocks deletion.
  After unbinding, it cannot start until it is rebound to a live Identity.
- **Sessions:** pinned to the UID, so dispatch fails (`sandbox execution identity changed`). A
  same-name successor does not revive them. Retained reads use the recorded UID.
- **Deleted Identity record:** `DeleteIdentity` checks references and removes the record in
  PostgreSQL. `WatchIdentities` publishes the removed UID; readers fail closed when their view is
  stale. A Crossplane declaration is separate: its finalizer stays while PolicyService refuses the
  delete and is removed after the record is gone.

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

**Invariant:** an Environment serves at most one Identity at a time. A Session has at most
one bound Identity at a time. It must never act as another
Identity, whether through a host, an attached executor or a direct service call. An unbound
Session cannot act. The proposed guard requires every running Environment hosting or attached
to a Session to match its exact Identity UID. Apply it to every attachment, including when a
stopped Environment restarts. A central Session with zero attachments still needs the same
guarantee for direct calls.

### What each binding authorizes

**Clarified 2026-12-14.** Suppose a Session bound to Identity I submits an Action
and runs a command that fetches a private repository.

- **Session binding.** Actions and other Agentplane services evaluate requests on the
  Session's behalf under I's current grants and approval rules, even without an executor.
  [Acting as I](../docs/adr_environment_rules.md) includes executing commands on compute
  bound to the same Identity UID. It does not by itself authorize rebinding that compute.
- **Compute binding.** When the command contacts the repository, the local proxy presents
  the workload's SVID to the central egress proxy. The proxy resolves the authenticated
  workload through its [registration](../docs/workload_authentication.md#workload-registrations)
  to I and applies I's current egress rules, including any permitted credential substitution.

On host replacement, check the new compute's binding against each Session before it runs
there. Reattaching a workspace or harness store confers no authority.

**Open question.** Agentplane services and the egress proxy use the same Identity object
today. Should they ever use separate Identities? If so, specify when a Session authorized
to execute on a host may use that host's egress grants through the commands it runs.

### Changing Identity together

**Open: should either binding be mutable?** The operator leans yes for both (2026-12-14),
but has managed without Session swaps. Treat this as a useful option, not a prerequisite.

Sessions A and B start with the same Identity. Later B needs different grants while A keeps
its original Identity. What must survive the split?

- If selected context suffices, could B continue in a new Session and fresh Environment under
  the new Identity, leaving both original bindings intact?
- In the proposed many-to-many model, could a central B keep its Session ID, detach from
  A's Environment and change Identity before attaching to another executor?
- A [hosted B](session_environment_model.md#session-relationships) must keep its host and
  harness storage. If A and B share that host, they cannot continue there under different
  Identities. If B has a dedicated host, could changing both bindings preserve B?

Moving an Environment and **all** its Sessions together is a separate use case: it preserves
their shared authority and cannot by itself split A from B. If supported, consider a single
operator action to move the group from Identity X to Y. The stopped-only rules below are an
earlier proposal for comparison.

Walk through an Environment hosting Claude Code and Codex, also attached to a central Session.
Native commands use the [Environment's egress authority](../egress/SPEC.md#identity).
The [central sampler](../sampler/SPEC.md#action-tools) submits code-mode Actions for the
Session even without an executor. Track the submitting Identity separately from the
execution profile an Action uses. Pausing the Environment alone does not pause those submissions.

- **Pause and restart.** Pause the Environment, change its Identity, change the Sessions,
  then restart. What keeps an automatic wake or concurrent attachment from exposing a
  partial change? If the operation stops halfway, who can finish or undo it?
- **Live change.** Could the bindings switch atomically while work continues? Identify the
  last use of X and first use of Y on each path. A database commit alone does not switch
  running processes, open streams, workload credentials or delegated requests.
- **Other options.** Could detaching an executor or briefly blocking new work suffice?
  Repeat with a central Session also attached to a second running Environment still acting
  as X. Decide whether to detach, include that Environment in the change or refuse the move.

For each option, distinguish **authority** from **retained information**. Proxy substitution
keeps upstream credentials out of commands, but commands can save results. Stopping compute
can end processes without clearing workspaces, harness state, sampler context or VM checkpoints.
Which state may cross the change? A command started under X could submit a fresh placeholder
request under Y without ever seeing a secret. Can new work still use X through an old stream?
Keep past turns attributed to the Identity that ran them.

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
not implemented. Rebinding after a lost incarnation is also a proposal.

### OPEN

- Changing a Session's own Identity. Today it is immutable: Dispatcher, the sampler, the Runtime record
  and History pin it. A change needs fencing of old work and credentials, History provenance, and no
  replay of uncertain effects, and must handle accepted but undelivered commands, native harness state
  (Claude Code, Codex) and sampler continuation state from the old Identity, inbox and subscription
  ownership, and delegation in flight.
- Where the acting Identity binding belongs in the database-backed Environment model — the record
  is an Environments database row since 2026-12-05 — and whether it shares a transaction with the
  Identity it names. Today the controller requests the Sandbox's `WorkloadCredential` before a
  start, its required subject the record's Identity by name and UID, read live
  ([Environments SPEC](../environments/SPEC.md)). [Environment model](service_and_storage_boundaries.md#what-is-an-environment-across-backends)
- Whether a hosted native Session may also have extra attachments.
- Whether Sandbox-side bindings need an incarnation or generation field.

### Today

Every Session has exactly one Sandbox; central V1 requires its executor Sandbox. `CreateSession`
records "the exact Identity its Sandbox names now" for both placements, and dispatch refuses when they
later differ. A rebind patches only the Sandbox: `SetEnvironmentIdentity` sets or clears `spec.identity`
on a stopped Sandbox ([`SetIdentity`](../environments/internal/service/management/access.go);
[`identity.tsx`](../app/frontend/sandboxes/identity.tsx)). Sessions keep their pinned UID and fail
dispatch on a mismatch. [Retained Sessions do not block the Sandbox change](../environments/internal/service/SPEC.md#caller-and-object-authorization).
Several attachments per Session are future work
([Sandbox-free central Sessions](task_dag.md#sandbox-free-central-sessions)).

## 2. Where the Identity record lives

**Implemented:** the old native Identity storage CR was retired. The Crossplane `Identity`
declaration remains an optional intent; `crossplane-provider-agentplane` creates and deletes its
record through PolicyService, which stores it in PostgreSQL. Git-declared Identities stay read-only
in the app.

Reason (operator, 2026-11-26): Identity is "a pretty clear case" for an Agentplane-owned record,
because the reference invariants (bindings, delete rule) need one transaction and Kubernetes has none
across objects. Sessions stay in a database (volume; agent traces stay out of etcd). Portability away
from Kubernetes is not the reason.

PolicyService provides the watch API. Crossplane reconciles declared intent. Identity-owned policy
bindings now share the Identity deletion transaction.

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
owns the record it reconciles into. The record carries no marker of the declaration, and no record is
protected from `DeleteIdentity` (see the next decision). Following Crossplane's convention, the object's name is the
external name by default, and the record's own UID is reported in the object's status: it is not the
object's `metadata.uid`, which a re-applied manifest changes.

The [cutover](https://github.com/agentydragon/ducktape/pull/21106) started with new UIDs.
Pre-cutover UID pins in Sessions, inboxes, grants and Connections refer to the old Identities.
History retains its attribution. Staging recovery is forward-only. The
[remaining consumer checks](task_dag.md#identity_db_cutover--verify-identity-consumers-on-staging)
cover credential issuance and Connection rebinding.

**Decided, operator 2026-11-30: Crossplane has no special RPCs.** The provider reads, creates and deletes its
records with `GetIdentity`, `CreateIdentity` (idempotency key from its object's UID) and `DeleteIdentity` (with the
UID it recorded), as every writer does, and is listed in `reader_services` and `writer_services`. There is no
`Identity.declared`, no `declaration` column, no `declaration_services` role and no rule that `DeleteIdentity`
refuses a declared record: a non-Crossplane caller may delete a Crossplane-declared record, and the provider then
reports the loss rather than recreating it. A record the object did not create (same name, other UID) is a
conflict the provider reports and never adopts or deletes. `forProvider.description` is immutable for now (the
provider refuses a change; changing it would need a new UID).

**Decided, operator 2026-11-30: deleting a declaration deletes the Identity if it is deletable.**
Crossplane's `Delete` management policy is honored. When Crossplane asks for the deletion, PolicyService
deletes the record unless claims exist; while claims exist the object is held by its finalizer, which
Agentplane does not release until nothing uses the Identity. A Flux prune of a declaration therefore
waits for its claims, which is the intended behavior.

### Readers behind PolicyService

Operator choice, 2026-11-26: a shared client keeps one `WatchIdentities` stream per process and answers
lookups locally (name to UID, deleting counts as gone), refusing when its stream is not current.
Revocation then follows watch propagation instead of the resolver's per-request uncached GET. Rejected:
a PolicyService RPC per authenticated request, which makes the Policy Controller a hard dependency of
all authentication and adds a hop. Consequence: while its view is stale past the grace, a service's
`policy/reader` reports unavailable when its PolicyService Identity watch stays stale past the grace.

Read-your-writes: a watch view can miss an Identity created moments ago, so a launcher's
`CreateIdentity` then `CreateEnvironment` was refused (#20273 system tests). The cache keeps the
interim read-through: on a miss in a current view it calls reader-only `GetIdentity`; hits stay local,
and a stale view still refuses. Database writes and `WatchIdentities` now carry monotonic catalog
revisions. `Cache.WaitFor` waits on the writer's own view; a create in one service used in another
still needs the read-through or a downstream `min_revision` field. The read-through remains the
smaller contract (`TODO` in `policy/identitycache/cache.go`).
Stale view: every verifier stays fail-closed after the grace; the Sandbox Controller
gates only starts (operator, 2026-11-30; #20889).

Roll out PolicyService's reader allowlist before restarting clients that need it to populate their
Identity view. `sandboxreader` resolves Sandbox Identities in the policy namespace; staging uses
one namespace for both.

## 3. Deleting an Identity

**Decided, operator 2026-11-30:** deleting an Identity is blocked if any Sandbox, open (not stopped)
Session, or Connection is bound to that Identity UID. An unowned binding pinned to it and a
WorkloadCredential acting as it keep blocking, as today. This amends the settled "deleting an Identity leaves an environment naming it
unable to start" only as far as a Sandbox naming it now blocks the delete; the Sandbox dialog deletes
the Sandbox first.

Does not block: a stopped Session; History; owned bindings; a Session pinned to another incarnation.

**Direction for separate storage and compute (2026-12-14).** Keeping a workspace or
harness storage alone should never block Identity deletion. The Environment acts as the
Identity through attached compute: its proxy uses the mounted workload credential to
authenticate outbound requests. Once that compute is gone and its credential retired,
the files can remain. Open Sessions still have their own claims. Today's bound Sandbox
blocks deletion even while suspended, so the operator must still unbind or rebind it.

**Preferred resume behavior.** When releasing compute, the Environment remembers the
configured Identity's name and UID. This reference alone should not block Identity deletion.
On resume, reuse that Identity if it still exists and is authorized. If it was deleted,
require explicit selection of another Identity, even if one now has the same name.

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
delete dialog still makes a fresh client-side reference scan before issuing its UID-targeted delete;
the delete itself is rechecked by PolicyService, but the dialog does not request `validate_only`
first. Its Session scan uses exact UIDs and keeps a conservative, labeled name fallback only when a
retained Session has no UID. Decide whether that legacy warning should continue to block the cleanup
choice; do not infer a UID from the current name. The concurrent-reference race stays advisory until
the database holds the claims, as the [operator UI plan](identity_and_kubernetes_accounts.md#operator-ui)
accepts. The `orchestration_v1` rollback check moves into the same rule.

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

### Proposed PolicyBinding Actions

Expose one `policy_bindings` Action group with `list`, `get`, `create`, `update` and `delete`.
Callers should be able to inspect and revoke a binding by name and record UID without knowing
which RPC created it. PolicyService must still check who may grant which PolicySets to which
subjects and who may change or revoke each binding. Permission to grant a particular PolicySet
does not imply general binding administration.

Leave ownership and deletion semantics to the
[architecture review](service_and_storage_boundaries.md#how-should-deleting-a-record-treat-the-records-linked-to-it).
The proposed Action names do not settle whether callers choose an owner, how the service records
that relationship, or which existing grant and revoke RPCs the Actions use.

## Operator decisions

### Settled, operator 2026-11-30

| Decision            | Choice                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | Still open                                                                                                                                                                         |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 2. Store            | Identity record in Policy Controller PostgreSQL; the old native storage CR is retired, and the Crossplane provider reconciles its declaration through PolicyService ([section 2](#2-where-the-identity-record-lives)).                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | Remaining staging consumer checks.                                                                                                                                                 |
| 1. Binding          | Hosting and attachment relations, the same-Identity invariant, bind/unbind on both sides, use-time check where possible, state rules for hosted Sessions, stopped-Session reference ([section 1](#1-binding-sessions-and-sandboxes-to-an-identity)).                                                                                                                                                                                                                                                                                                                                                                                                                                     | A Session's own Identity change; whether hosted `CreateSession` names the Identity; database home of `Sandbox.spec.identity`; hosted extra attachments; Sandbox incarnation field. |
| 3. Delete rule      | Blocked while any Sandbox, open Session or Connection names the Identity ([section 3](#3-deleting-an-identity)).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | The Connection check is advisory (may race) until the database holds the claims.                                                                                                   |
| 4. Finished Session | Stopping a Session drops its claim on its Identity. Resuming a stopped Session whose Identity was deleted is refused until it is rebound to a live Identity. Stop is not the app archive flag.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | Rebind is decision 1's Session bind. Past turns keep their Identity; History stays readable.                                                                                       |
| 5. CreateSession    | `CreateSession` names the Identity the Session is created with (operator, 2026-11-30; they had said either was fine, with a slight preference for naming it). Dispatcher checks it equals the Identity the Session will run as: the host Sandbox's live execution Identity for a hosted Session, the executor Sandbox's for central V1. A mismatch is refused, so a caller cannot believe it created a Session as P when the Sandbox is Q, and bind is one operation for both placements. Today the Identity is recorded from the Sandbox and no request field names it; not implemented. A caller still needs the existing grant to create a Session as an Identity other than its own. |
| Stale view          | Every verifier stays fail-closed after the grace; the Sandbox Controller gates only starts on a stale view (#20889).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | Nothing.                                                                                                                                                                           |

### Open

- **1. Binding remainder:** the OPEN items in
  [section 1](#1-binding-sessions-and-sandboxes-to-an-identity).
- **5. Teardown owner.** Not decided.
  Candidates: an app-driven checklist of idempotent steps (nothing new, no unattended finish), or a
  backend "finish agent" operation (resumable, unattended) owned by Dispatcher or by the database's
  owner. The app may not own it ([dependency rule](../docs/service_boundaries.md)). Delete-driven
  teardown (deleting the Identity finishes Sessions and deletes Sandboxes) is out: the delete rule
  blocks it.

## Follow-ups

- Sandbox delete dialog: use the dry run for "delete identity too" (decision 3); review whether the
  labeled missing-UID Session fallback should block cleanup. Known Session UIDs are already matched
  exactly; never resolve a retained name to a successor.
- File nodes for rule enforcement, the Session stop state, the bind/unbind operations, the use-time
  check at the execution service and the teardown owner. The reference tables above are the first input to
  [`RECORD_COLOCATION_DESIGN`](task_dag.md#record_colocation_design--which-records-share-a-database-or-service)
  and the Identity trace of `KUBERNETES_DECOUPLING_DESIGN`.
- Not verified: staging data (no live counts, no race observed); Connection and inbox behaviour on a
  deleted Identity is read from code, not exercised.
