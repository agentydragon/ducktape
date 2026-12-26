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
not authoritative. The Environments record names its acting Identity and stores its exact UID. `WorkloadCredential` and `PolicyBinding` subjects pin the PostgreSQL
Identity UID; names remain as projections where their contracts need them.

## Launcher grants: proposed subject and target

A launcher that asks for `send_message` on a new Sandbox gets a permission with
three parts: the **launcher's Identity UID**, the **created Sandbox name and UID**,
and the **requested operations**. The Identity assigned to the child Sandbox may
be different. Deleting the child should retire that permission. No step here
requires deciding whether to delete either Identity along with a Sandbox.

**Current writers.** [The launch action](../action_service/orchestration_v1/launch.go)
is the sole in-tree production caller of `PutSandboxLauncherGrant`. It can pass an
Identity or a ServiceAccount. [Policy Controller](../policy_controller/internal/rpc/launcher.go)
already pins inbox and Action rules to the target UID. It stores the generated
PolicySet and binding under `<sandbox-name>.launcher`, with a Sandbox owner reference
on both. For an Identity subject, the binding also records the Identity UID.
A retry checks the Sandbox owner, but does not compare the stored subject and operations.
The code inventory does not tell us which caller types are active in deployments.

**Proposed write contract.** Keep one grant per launched Sandbox. Key the reserved
generated set and binding by `<sandbox-uid>.launcher`; store the binding under the
launcher's Identity UID. Record the Sandbox as a cleanup target separately from
binding ownership. Keep generated sets private to this write path: ordinary
binding creation or mutation must not attach another subject to one. Compare the
subject UID, target name and UID, and the sorted, deduplicated operation set
inside the policy write transaction. An identical retry succeeds; any difference
returns a conflict without changing either record. Resolve the current Identity
in that transaction. Reject a ServiceAccount requesting grants before creating the
child Identity or Sandbox; a launch requesting no grants needs no launcher binding.

**Removal and rollout.** Verify the target incarnation when applying the permission:
a database transaction cannot lock the Kubernetes Sandbox. If deletion races a
write, the old UID cannot authorize operations against its successor. Reconcile
absent or deleting target UIDs by removing the generated pair together. Identity
deletion removes its binding; also collect the unreferenced generated set. Neither
cleanup path deletes a principal. Keep the existing revoker and owner-reference
cleanup working for legacy pairs.

1. Inventory live launcher grants by subject kind and identify launch configurations
   requesting grants as a ServiceAccount. Move those callers to explicit Identities
   or remove their grant requests before enforcing the new contract.
2. Deploy a reader/revoker that recognizes both representations, then switch the
   Actions caller and controller writer. While both exist, check the legacy pair
   for the target before issuing a grant. Only an exact Identity retry may reuse
   it. Never infer an Identity from a ServiceAccount name or reissue authority for
   a recreated target. Drain legacy records before removing the old RPC fields.
3. Verify with the real policy store: replay reordered grants; refuse a changed
   subject or operation set; delete and recreate each side under the same name;
   reconcile a target deleted during grant creation. Check the surviving Identity
   still has its unrelated permissions and the successor inherits none.

## Today

### What names an Identity

| Record or declaration                                              | Store and reference                                                                                                                          | Removed by; gate                                                                                                                |
| ------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| Identity record                                                    | Policy Controller PostgreSQL; name and record UID                                                                                            | `DeleteIdentity`; claims, unowned PolicyBindings and live WorkloadCredentials can block it.                                     |
| Crossplane `Identity` declaration                                  | Kubernetes managed resource in `agentplane.m.allegedly.works`; external name and status UID                                                  | Crossplane calls PolicyService; its finalizer waits while the record cannot be deleted.                                         |
| Identity-owned `PolicyBinding` record                              | Policy Controller PostgreSQL; owner Identity UID                                                                                             | Removed in the Identity deletion transaction.                                                                                   |
| Unowned `PolicyBinding` record                                     | Policy Controller PostgreSQL; [subject Identity UID only](../policy/SPEC.md#reference-resolution)                                            | Its author removes it; it blocks deletion while it pins that Identity UID. A same-name successor does not inherit it.           |
| `Sandbox`                                                          | Environments record; acting Identity name and exact UID                                                                                      | `DeleteEnvironment`; must be Suspended ([`beginTeardown`](../controlplane/environments/internal/service/management/access.go)). |
| Sandbox `WorkloadCredential`                                       | Policy Controller PostgreSQL; owned by the Sandbox UID and optionally bound to its accepted Pod or VMI                                       | Sandbox stop and owner cleanup, through PolicyService.                                                                          |
| Standing `WorkloadCredential` (`haku-ui`, `haku-gitlab-ci-egress`) | Policy Controller PostgreSQL; Identity name with a UID pin, resolved for a new registration                                                  | Its author, through the Crossplane `StandingWorkloadRegistration` declaration.                                                  |
| Dispatcher Session                                                 | Dispatcher database; name and UID ([`Session.identity`](../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher.proto)) | Nothing: explicit deletion not implemented.                                                                                     |
| Session archive                                                    | Dispatcher database, via the Session                                                                                                         | Archive closes admission. Unarchive leaves it closed.                                                                           |
| Mailbox                                                            | Dispatcher database; keyed by the Session (`session_mailbox`), whose row holds the Identity; subscriptions cascade from it                   | Nothing until Session deletion.                                                                                                 |
| History                                                            | History database; writer and execution Identity name and UID (`session_history.*_identity_*`)                                                | Retained by design.                                                                                                             |

### Other pinned copies

Traced 2026-11-30 from the code, not from staging data. Every copy pins name and UID, so a same-name
successor inherits none of them. None of them blocks `DeleteIdentity`.

| Copy                                                                                                                                           | Store               | When the Identity goes                                                                                                                                                                                                                                                                                                                                                                                       |
| ---------------------------------------------------------------------------------------------------------------------------------------------- | ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Connection `bound_identity`, grant `original_identity`, enrollment `caller_identity` ([`store.go`](../mcp_edge/internal/connections/store.go)) | MCP edge database   | Tokens refused (`Identity is missing or no longer current`, [`authorizations.go`](../mcp_edge/internal/connections/authorizations.go)). The Connection stays bound to the dead UID until an operator rebinds it. The picker lists live Identities only.                                                                                                                                                      |
| Dispatcher Session `creator_identity_*` and `execution_identity_*`; mailbox `sender_identity_*`                                                | Dispatcher database | Dispatch refuses (`sandbox execution identity changed`); retained reads still work.                                                                                                                                                                                                                                                                                                                          |
| Dispatcher mailbox (`session_mailbox`, keyed by the Session)                                                                                   | Dispatcher database | Mailbox stays; nothing retires it (`SESSION_AND_INBOX_LIFETIME`).                                                                                                                                                                                                                                                                                                                                            |
| History writer and execution Identity                                                                                                          | History database    | Retained by design.                                                                                                                                                                                                                                                                                                                                                                                          |
| `orchestration_v1` launch origin (`caller_identity`)                                                                                           | request only        | Not stored: [`validateLaunchOrigin`](../controlplane/environments/internal/service/management.go) reads it once. Its stored effect is the launcher grant `PolicyBinding`, owned by the Sandbox and, for an Identity caller, also by the launcher Identity ([`launch.go`](../action_service/orchestration_v1/launch.go)). Deleting the launcher Identity removes that grant in the same database transaction. |
| App Thread                                                                                                                                     | App database        | Holds no Identity (`id`, `name`, `created_at`). Archive state is owned by Dispatcher.                                                                                                                                                                                                                                                                                                                        |

`orchestration_v1` also checks Sandboxes itself before deleting the Identity of a refused launch
(`deleteLaunchIdentity`): a fourth reference check beside the three below.

### Three delete checks that disagree

| Check              | Policy Controller | Identity page, list row | Sandbox dialog "delete identity too"          |
| ------------------ | ----------------- | ----------------------- | --------------------------------------------- |
| Flux label         | refuses           | dry-run refusal         | blocks                                        |
| Unowned binding    | refuses           | dry-run refusal         | blocks                                        |
| WorkloadCredential | refuses           | dry-run refusal         | **cannot see**                                |
| Sandbox claim      | refuses           | dry-run refusal         | blocks (except the one being deleted)         |
| Session claim      | refuses           | dry-run refusal         | scans retained Sessions, even without a claim |
| Connection claim   | refuses           | dry-run refusal         | outside this scan                             |

The Identity page and list row dry-run `DeleteIdentity` and show the controller's refusal
([`delete.tsx`](../app/frontend/identities/delete.tsx)). The Sandbox dialog still scans locally; the
browser cannot read WorkloadCredentials, so it can miss a running workload that the controller will
refuse. The current Session scan matches `identity.uid`; only a Session
without a UID falls back to the name, and the UI labels that reference "unknown Identity UID"
([`references.ts`](../app/frontend/identities/references.ts)). A known earlier same-name incarnation
does not block the current Identity. This scan is advisory; the final UID-targeted delete is still
checked by PolicyService. None of the client-side checks is atomic with creating a reference.

### What deleting does

- **Running Sandbox:** its Identity claim is tied to the exact UID, and its WorkloadCredential
  reference makes `DeleteIdentity`
  refuse. The controller never stops a running workload when its Identity is deleted
  ([`identityGate`](../controlplane/environments/internal/controller/identity.go)); the controller also refuses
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
  ([`api.go`](../controlplane/session_dispatcher/dispatcher/api.go), lines 223, 255, 501). That is a dispatch-time
  check, not a use-time one.
- A hosted harness authenticates outward with the Sandbox's own `WorkloadCredential` SVID, so a hosted
  Session's effective Identity is the host incarnation's. The hosted binding is a recorded label that
  must equal it; the checks prevent mistakes, not a hostile process in the Sandbox (equality is an
  admission rule, not isolation:
  [session_environment_model](session_environment_model.md#why-the-restriction-fits-todays-isolation-boundary)).
- An incarnation's Identity is fixed for its life: a fresh `WorkloadCredential` per start, and
  `spec.identity` changes only while stopped ([Environments SPEC](../controlplane/environments/SPEC.md#identity),
  lines 292-301). Compare against the running incarnation's Identity, not `spec.identity`.

**Settled, operator 2026-11-30 ("environments asking dispatcher sounds okay"):** Environments asks
Dispatcher before allowing a Sandbox Identity change, although that check is not atomic with a new
attach. Justification: the incarnation fence plus the use-time check at the execution service close the
race. An attach that races a rebind names the old incarnation, and the use-time check refuses it.

### Stopped Sessions

**Decision 4 under UID pinning.** Release the claim only after
[settlement](session_lifecycle.md#what-must-stop-settle), retaining the
name and UID for attribution. Refuse restart after Identity loss until
an explicit rebind, even with a same-name successor. Preserve past turns.

[Current claim selection](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states)
still protects closed Sessions on live placements.

### Hosted Sessions today

`CreateSession` names the exact Identity incarnation, which must equal the Identity the placement's
Sandbox names now ([#21009](https://github.com/agentydragon/ducktape/pull/21009)). The Session's
Identity is then immutable. After a Sandbox rebind the Session keeps the old UID and dispatch fails
(`sandbox execution identity changed`). Rebinding a Session after a lost incarnation is a proposal.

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
  ([Environments SPEC](../controlplane/environments/SPEC.md)). [Environment model](service_and_storage_boundaries.md#what-is-an-environment-across-backends)
- Whether a hosted native Session may also have extra attachments.
- Whether Sandbox-side bindings need an incarnation or generation field.

### Today

Every Session has exactly one Sandbox; central V1 requires its executor Sandbox. `CreateSession`
records "the exact Identity its Sandbox names now" for both placements, and dispatch refuses when they
later differ. A rebind changes only the Sandbox: `SetEnvironmentIdentity` sets or clears its acting
Identity while it is stopped ([`SetIdentity`](../controlplane/environments/internal/service/management/access.go);
[`identity.tsx`](../app/frontend/sandboxes/identity.tsx)). Sessions keep their pinned UID and fail
dispatch on a mismatch. [Retained Sessions do not block the Sandbox change](../controlplane/environments/internal/service/SPEC.md#caller-and-object-authorization).
Several attachments per Session are future work
([Sandbox-free central Sessions](task_dag.md#sandbox-free-central-sessions)).

## 2. Where the Identity record lives

Decided and implemented: see the [Identities ADR](../docs/adr_identities.md#the-record-and-its-declaration).
Open: a create in one service used in another relies on the identity cache's read-through on a miss.
Database writes and `WatchIdentities` carry monotonic catalog revisions, so a downstream
`min_revision` field could replace it; the read-through remains the smaller contract (see
`GetIdentityUID` in `policy/identitycache/cache.go`).

## 3. Deleting an Identity

**Target rule (operator, 2026-11-30)** — deleting an Identity is blocked if any Sandbox, open (not stopped)
Session, or Connection is bound to that Identity UID. An unowned binding pinned to it and a
WorkloadCredential acting as it keep blocking, as today. This amends the settled "deleting an Identity leaves an environment naming it
unable to start" only as far as a Sandbox naming it now blocks the delete; the Sandbox dialog deletes
the Sandbox first.

Under that rule a settled stop releases the claim. Today [closing admission](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states)
retains a claim while the required Environment exists. After Environment deletion only
an open Session with retained input admission keeps its claim. History, owned bindings
and Sessions pinned to another incarnation do not block deletion.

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

[PolicyService](../policy/SPEC.md#identity-claims) serializes claim registration and
deletion on the Identity row. The Sandbox controller, Dispatcher and
[MCP edge](../mcp_edge/internal/connections/claims.go) register claims for the exact UID
before committing a reference. If deletion wins, registration fails. If registration
wins, PolicyService refuses deletion until release or reconciliation clears the claim.
MCP edge keeps Connection data in its own database and syncs bound Connection claims.

### Dry-run check

The identity page and list dry-run `DeleteIdentity` (`validate_only`, see its RPC comment) when the
confirm dialog opens; the controller's reasons are the only rule the app shows (operator-verified on
staging, 2026-11-26). A refusal describes the operation, so it is not a field on `Identity`. The Sandbox
delete dialog still makes a fresh client-side reference scan before issuing its UID-targeted delete;
the delete itself is rechecked by PolicyService, but the dialog does not request `validate_only`
first. Its Session scan uses exact UIDs and keeps a conservative, labeled name fallback only when a
retained Session has no UID. Decide whether that legacy warning should continue to block the cleanup
choice; do not infer a UID from the current name. The preview can go stale.
[Launch rollback](../action_service/orchestration_v1/launch.go) still prechecks Sandbox
names before the authoritative UID-targeted delete.

## 4. Agent teardown

"Finish with this agent" (the settled operator operation) for an app-created Identity. Each reference
is released one of two ways: **retire** the object, or **release** the Identity from it and keep the
object.

1. **Sessions.** Settle work and release claims under the proposed stop contract. History and inbox stay
   readable.
2. **Sandbox.** Suspend it (revokes its WorkloadCredential), then delete it, or unbind / rebind it
   while suspended with `SetEnvironmentIdentity`.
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

| Decision            | Choice                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | Still open                                                                                        |
| ------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| 2. Store            | Identity record in Policy Controller PostgreSQL; the old native storage CR is retired, and the Crossplane provider reconciles its declaration through PolicyService ([section 2](#2-where-the-identity-record-lives)).                                                                                                                                                                                                                                                                                                                                                                                                                                                | Remaining staging consumer checks.                                                                |
| 1. Binding          | Hosting and attachment relations, the same-Identity invariant, bind/unbind on both sides, use-time check where possible, state rules for hosted Sessions, stopped-Session reference ([section 1](#1-binding-sessions-and-sandboxes-to-an-identity)).                                                                                                                                                                                                                                                                                                                                                                                                                  | A Session's own Identity change; hosted extra attachments; Sandbox incarnation field.             |
| 3. Delete rule      | Blocked while any Sandbox, open Session or Connection names the Identity ([section 3](#3-deleting-an-identity)).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | PolicyService enforces claims. Closing admission alone still retains a claim on a live placement. |
| 4. Finished Session | Stopping a Session drops its claim on its Identity. Resuming a stopped Session whose Identity was deleted is refused until it is rebound to a live Identity. Archiving closes admission without settling work.                                                                                                                                                                                                                                                                                                                                                                                                                                                        | Rebind is decision 1's Session bind. Past turns keep their Identity; History stays readable.      |
| 5. CreateSession    | `CreateSession` names the Identity the Session is created with (operator, 2026-11-30; they had said either was fine, with a slight preference for naming it). Dispatcher checks it equals the Identity the Session will run as: the host Sandbox's live execution Identity for a hosted Session, the executor Sandbox's for central V1. A mismatch is refused, so a caller cannot believe it created a Session as P when the Sandbox is Q, and bind is one operation for both placements. Implemented ([#21009](https://github.com/agentydragon/ducktape/pull/21009)). A caller still needs the existing grant to create a Session as an Identity other than its own. | Nothing.                                                                                          |
| Stale view          | Every verifier stays fail-closed after the grace; the Sandbox Controller gates only starts on a stale view (#20889).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | Nothing.                                                                                          |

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
