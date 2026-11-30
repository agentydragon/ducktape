# Identity ownership

**Design, no direction chosen.** DAG node:
[`IDENTITY_OWNERSHIP_DESIGN`](task_dag.md#identity_ownership_design--who-owns-an-identity-and-what-binds-to-it).
Four linked questions:

1. how Sessions and Sandboxes bind to an Identity, and how a rebind moves it;
2. where the authoritative Identity record lives;
3. when an Identity may be deleted, and who enforces it;
4. the order in which an agent's Sessions, Sandbox and Identity end.

Absorbs the former `IDENTITY_CLEANUP_REFERENCE_DECISION`. Settled inputs stay where they are:
[Identity lifetime](identity_and_kubernetes_accounts.md#identity-lifetime) (the creator decides it;
deleting an environment never deletes its Identity; deleting an Identity leaves an environment naming
it unable to start) and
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

## 1. Binding: a Session and its Sandboxes share one Identity

Operator, 2026-11-26: a Session and every Sandbox attached to it have the same Identity, for native
Sessions (harness in the Sandbox) and central sampler Sessions (harness in the sampler, the Sandbox as
executor) alike. With one Sandbox the Session acts as that Sandbox's Identity, or none when it has
none. With several, all carry the Session's Identity, so attaching a Sandbox requires it. With none,
nothing constrains it.

Today every Session has exactly one Sandbox; central V1 requires its executor Sandbox. `CreateSession`
records "the exact Identity its Sandbox names now" for both placements, and dispatch refuses when they
later differ ([`api.go`](../session_dispatcher/dispatcher/api.go)). Sessions with no Sandbox or several
are a future shape ([Sandbox-free central Sessions](task_dag.md#sandbox-free-central-sessions)).

### Rebind and unbind

Changing a Sandbox's Identity changes the Identity of every Session attached to it, and with it the
required Identity of every other Sandbox those Sessions have. A rebind therefore moves the whole
connected set of Sessions and Sandboxes, or detaches the Sandbox first. Today the set is one Sandbox
and its Sessions.

Today a rebind moves only the Sandbox. `SetEnvironmentIdentity` patches `spec.identity` on a stopped
Sandbox, or clears it ([`SetIdentity`](../environments/internal/service/management/access.go)); the
app exposes it as the clearable "Identity for next start"
([`identity.tsx`](../app/frontend/sandboxes/identity.tsx)). Sessions keep their pinned UID, so after a
rebind they fail dispatch, and #15445 refuses the rebind while a retained Session names another
incarnation.

The Identity itself is independent of both (operator, 2026-11-26): it can exist before any Session
names it, and many Sessions can name the same one; no Session or Sandbox owns its lifetime, as
[settled](session_environment_model.md#session-scoped-identities-and-native-creation-order). The
shapes below differ only in which record holds the authoritative Session-to-Identity reference.

Candidate shapes; **how any works is not designed**:

- **Derive:** a Session with Sandboxes stores no Identity; each dispatch uses its Sandboxes' common
  Identity, and History records the Identity per turn. Breaks down with several Sandboxes: rebinding
  one makes them disagree.
- **Session holds the reference:** the Session records which Identity it acts as; its Sandboxes must
  match. Rebinding is an operation on the Session that moves every attached Sandbox, all suspended.
  The Identity is still neither created nor deleted by it.
- **Move together:** rebind or unbind of a suspended Sandbox rewrites its Sessions' pinned Identity in
  the same Dispatcher-coordinated operation.

Open for each: commands Dispatcher accepted under the old Identity but has not delivered; native
harness state in the Sandbox (Claude Code, Codex) and central sampler continuation state from runs as
the old Identity; inbox and subscription ownership; delegation issued to the old Identity and still in
flight; the Sandbox and Dispatcher writes not being one transaction; what a Session with no Identity
shows and accepts. Past turns keep the Identity they ran as.

## 2. Where the Identity record lives

The binding rule (section 1) and the delete rule (section 3) are invariants across Identities,
Sandboxes and Sessions. Sessions must stay in a database (volume; agent traces stay out of etcd).
Kubernetes has no multi-object transactions, so the only way to check those invariants in one
transaction is to hold the Identity, and its Sandbox bindings, in the database too.

Operator, 2026-11-26: Identity is "a pretty clear case" for an Agentplane-owned record, for that
reason; portability away from Kubernetes is not the reason. Lean, low confidence on the details: the
authoritative record in Agentplane's database, with a controller reconciling it against an optional
Flux-managed Identity CR. Git-declared Identities stay read-only in the app; deleting the CR requests
deletion under the same reference rule.

| Store                    | Delete semantics                                                                      | Costs                                                                                                                                                                                                                               |
| ------------------------ | ------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| CR plus in-use finalizer | Terminating, no new references, gone once unreferenced; **cannot be cancelled**       | `policy/reader` must treat Terminating as gone; Dispatcher `CreateSession` must refuse it; the controller must read Session references from Dispatcher. The cross-store check stays non-transactional                               |
| Agentplane-owned record  | Same draining contract, **cancellable**; reference checks transactional with Sessions | A watch API replacing the `policy/reader` informers; a Flux reconciler; owned bindings lose Kubernetes GC unless they move too; no `kubectl`. A database owner: PolicyService has none; Dispatcher's would co-locate Session claims |

Readers behind PolicyService (below) keep that move internal to PolicyService: no caller reads the
CRs. Moving the record would change `CreateIdentity` to return once its transaction commits and
readers' views reflect it, and drop the read-through on a cache miss and `GetIdentity`.

The Agentplane record pays off fully only if Sandbox-to-Identity bindings (`spec.identity`) move into
the database and the Sandbox Controller reads them there; otherwise a group rebind is a database write
plus CR patches. The [trace above](#what-names-an-identity) and decision 2 answer that.

### Readers behind PolicyService

Approved by the operator, 2026-11-26, as the step that pays off on either store: only PolicyService
reads or writes Identity CRs, so a later store change is internal to it. DAG node
[`IDENTITY_READERS_BEHIND_POLICY_SERVICE`](task_dag.md#identity_readers_behind_policy_service--only-policyservice-touches-identity-crs).

Operator choice, 2026-11-26: a shared client keeps one `WatchIdentities` stream per process and answers
lookups locally (name to UID, deleting counts as gone), refusing when its stream is not current.
Revocation then follows watch propagation instead of the resolver's per-request uncached GET. Rejected:
a PolicyService RPC per authenticated request, which makes the Policy Controller a hard dependency of
all authentication and adds a hop. Consequence: while its view is stale past the grace, a service's
`policy/reader` reports unavailable, as it does today on an API-server watch failure.

Read-your-writes: a watch view misses an Identity created moments ago, so a launcher's `CreateIdentity`
then `CreateEnvironment` was refused (#20273 system tests). Interim fix (#20298, operator-approved
2026-11-26): on a miss in a current view, the cache reads through a reader-only `GetIdentity` that reads
the API server. Hits stay local; a stale view still refuses. If the record moves into Agentplane's
database, `CreateIdentity` instead returns only once its transaction has committed and readers' views
reflect it, and the read-through and `GetIdentity` go (`TODO` in `policy/identitycache/cache.go`).

**State, 2026-11-26.** Every Identity reader except the Sandbox Controller reconciler runs on the
cache in staging: the MCP edge (#20240), then History, LLM ingress, Notifications, egress, Action
Service, Session Dispatcher (wake path included, #20272) and Environments (#20273), with the
read-through (#20298). Each still holds its Kubernetes fallback, `policy_namespace` and `identities`
RBAC. Rollout gotcha: services that restart before the Policy Controller's new allowlist is applied are
refused (`PermissionDenied`, stale view) until it is; on staging that lasted about 30 seconds.

Remaining:

1. Per service, contract: require the block and drop the Kubernetes Identity reads; drop
   `policy_namespace`, the `identities` RBAC and API-server egress from the manifests; then drop the
   field. Settings reject unknown keys, so a field leaves the manifests before the code.
2. Cleanup after the per-service contracts (#20306–#20314): delete the shared Kubernetes Identity
   readers no live caller uses (`reader.KubernetesIdentities`, `auth.KubernetesIdentityUIDs` and
   kin). Replace the test PolicyService fakes the contracts added (Go: Notifications, Action
   Service, Environments; Python: History, Session Dispatcher), and the older per-test ones where
   they fit (`policy/reader`, `app/internal/server`, `app/browser/test_environment_identity_browser.py`), with
   the real Policy Controller service over the tests' envtest API server: a testing package exposing
   `policy_controller/internal/rpc`, plus a small server binary for the Python harnesses that start
   real Go services.
3. [Verifier contract](../docs/workload_authentication.md) step 5 wording: Identity revocation follows the
   watch, with the grace bound while it is down. Lands with the first contract PR that removes a
   resolver's Kubernetes read.
4. Sandbox Controller reconciler: already on the view; delete its Kubernetes fallback and RBAC
   ([plan](sandbox_controller_identity_read.md)).
5. `orchestration_v1` creates and deletes Identities through `CreateIdentity`/`DeleteIdentity`.
6. Only the Policy Controller keeps `identities` RBAC.

Auth-path and RBAC steps follow [changes that can break staging](../AGENTS.md#changes-that-can-break-staging).
`sandboxreader` reads a Sandbox's Identity from the policy namespace; staging uses one namespace for
both, and the reader documents the assumption.

## 3. Deleting an Identity

### Live references (draft rule)

Blocks delete: an unowned binding naming it; a WorkloadCredential acting as it; a Sandbox naming it,
other than one being deleted. Sessions count through their Sandbox; once Sessions with no Sandbox or
several exist, an unfinished one pinned to the UID counts directly.

Does not block: a finished Session; History; owned bindings; a Session pinned to another incarnation.

Every enforcement must cover: already referenced, a reference created concurrently with the delete, a
reference removed, same-name replacement, failure and recovery. A UID/resourceVersion precondition on
the Identity alone does not serialize references held in Kubernetes and Dispatcher.

### Dry-run check

The identity page and list dry-run `DeleteIdentity` (`validate_only`, see its RPC comment) when the
confirm dialog opens; the controller's reasons are the only rule the app shows (operator-verified on
staging, 2026-11-26). A refusal describes the operation, so it is not a field on `Identity`. The Sandbox
delete dialog's "delete identity too" still applies its own Sandbox and Session checks. The
concurrent-reference race stays advisory until the draining contract of section 2 lands, as the
[operator UI plan](identity_and_kubernetes_accounts.md#operator-ui) accepts.

## 4. Agent teardown

"Finish with this agent" (the settled operator operation) for an app-created Identity. Each reference
is released one of two ways: **retire** the object, or **release** the Identity from it and keep the
object.

1. **Sessions.** Follow their Sandbox (step 2), or finish: no new turns; History and inbox stay
   readable (`SESSION_ARCHIVE_CONTRACT`).
2. **Sandbox.** Suspend it (revokes its WorkloadCredential), then delete it, or unbind / rebind it
   while suspended, carrying its Sessions per section 1.
3. **Identity.** Delete; owned bindings go with it. Refused while a live reference remains.

Steps are independent operations, each idempotent and resumable from any partial state. A standing
(Flux) Identity skips 3. A Session-managed Identity (`SESSION_IDENTITY_PROVISIONING_DESIGN`) runs 1 and
3 only.

Example: keep a paused Sandbox, its workspace and its Thread history, but retire the agent's grants:
unbind the suspended Sandbox (its Sessions now have no Identity and cannot run), then delete the
Identity. Rebinding later gives the Sandbox and its Sessions the new Identity's grants.

Who runs it:

- **Separate operations, presented as a checklist:** each step shows the controller's reasons and its
  own progress.
- **A backend "finish agent" operation:** resumable, survives the browser closing. The app may not own
  it ([dependency rule](../docs/service_boundaries.md)). Owner candidates: Dispatcher (owns Sessions,
  reads Sandboxes and Identities) or the Policy Controller (owns Identity).
- **Delete-driven:** deleting the Identity finishes its Sessions and deletes its Sandboxes.
  Contradicts the settled "deleting an Identity leaves an environment naming it unable to start" and
  lets one delete destroy a Sandbox's state; listed for completeness.

## Operator decisions

Recommendations are mine, not decided. Confidence is my own estimate.

### Order

```text
4 finished Session ──► 3 delete rule ──► 1 binding ──► 2 store ──► 5 teardown owner
```

- **4 first.** It is shared with `SESSION_ARCHIVE_CONTRACT`, is the cheapest, and fixes what counts as a
  live Session reference.
- **3 next.** The rule needs no store choice; only its enforcement does.
- **1 before 2.** The binding shape decides whether any invariant spans Dispatcher and the Identity
  record. Only if one does is a database needed.
- **5 last.** It needs an owner with a durable record, which is decision 2's answer.

### 4. What "finished" means for a Session

Today the app archive flag lives in the app database (`app/internal/threads/store.go`), backend code
may not read it ([dependency rule](../docs/service_boundaries.md)), and the Sandbox dialog counts
Sessions by name in any state ([`references.ts`](../app/frontend/identities/references.ts)).

| Option                                                           | Consequence                                                                                                                                                                                 |
| ---------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A. Finished is app archive                                       | Backend cannot enforce it; the delete rule would read an app table. Breaks the dependency rule.                                                                                             |
| B. Finished is a Dispatcher Session state, explicit and undoable | Dispatcher refuses new turns and drops the Session's claim on its Identity. Undo needs the pinned Identity UID to be live, else a rebind. Adds a column and an RPC; History and inbox stay. |
| C. No finished state; Sessions never block                       | Deleting an Identity ends its Sessions: the pinned UID never matches again. Simplest. No undo, and the UI must warn.                                                                        |

**Recommendation: B**, confidence 55%. A is out on the dependency rule. C is real if the operator accepts
deleting the Identity as the finish. Evidence that changes it: the operator wanting finish to survive
Identity deletion (B plus rebind), or archive staying purely cosmetic (C). App archive can later call B.
Sessions already archived stay unfinished until someone finishes them.

### 3. Does a live reference block delete?

Today the Policy Controller counts unowned bindings and WorkloadCredentials only
([`identities.go:61-117`](../policy_controller/internal/rpc/identities.go)). A Sandbox naming the
Identity does not block; it cannot start (`identityGate`,
[`identity.go`](../environments/internal/controller/identity.go)). Sessions and Connections do not
block either.

| Option                                                             | Consequence                                                                                                                                                                                    |
| ------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A. Keep: only running workloads block                              | No change. Suspended Sandboxes and Connections are left naming a dead UID; the app dialog and the controller keep disagreeing.                                                                 |
| B. Also block on any Sandbox naming it (draft rule)                | One rule everywhere; no dead Sandbox references. The controller must list Sandboxes (new RBAC) or read a claim registry. Amends the settled "cannot start". Unbinding makes it cheap to clear. |
| C. B plus unfinished Sessions (by UID) and Connections bound to it | Closest to "nothing live names it". Needs reads of Dispatcher and the MCP edge, so sound only with decision 2's database or claim registry.                                                    |

**Recommendation: B now, C once Sessions can exist without a Sandbox**, confidence 65%. It matches the
operator's note that the controller "eventually refuses while a Sandbox or Session names it". Evidence
that changes it: the operator wanting a bound Connection to survive Identity deletion. Under any
option the Sandbox dialog and list rows use the dry run, and the `orchestration_v1` rollback check
moves into the same rule.

### 1. Binding shape

Today `CreateSession` pins the Sandbox's Identity (name + UID) on the Session
([`api.go:461-470`](../session_dispatcher/dispatcher/api.go)); dispatch refuses when the Sandbox names
another ([`api.go:195-223`](../session_dispatcher/dispatcher/api.go)). A rebind patches only the Sandbox
([`SetIdentity`](../environments/internal/service/management/access.go); CRD admission allows it only
while nothing runs, [`crd-sandboxes.yaml:461`](../crds/manifests/crd-sandboxes.yaml)). The Sandbox keeps
its own `spec.identity` in every option: the controller mints the WorkloadCredential from it.

| Option                            | Consequence                                                                                                                                                                                                                                                                                            |
| --------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| A. Derive from the Sandbox        | Session stores none; History already records the Identity per entry. Fails for a Session with no Sandbox (the central sampler acts for the Session's Identity) and with several Sandboxes that disagree.                                                                                               |
| B. Session holds the reference    | Today's pin becomes authoritative; Sandboxes must match at attach and dispatch (the check exists). Rebind is a Session operation that patches suspended Sandboxes. Two stores, so it runs as a recorded intent: patch each Sandbox with a UID precondition, retry, finish. Fits Sandbox-free Sessions. |
| C. Pinned on both, moved together | Same data as B, but a Sandbox rebind drives and rewrites its Sessions. Two initiators give two partial states (Sandbox moved, Sessions not, and the reverse). Same intent protocol needed.                                                                                                             |

Detach: allow a suspended Sandbox to leave the connected set without moving it, so the others keep their
Identity. Without it every rebind moves all (today the set is one Sandbox).

**Recommendation: B with detach allowed**, confidence 60%. The open items stay open in every option:
accepted-undelivered commands, native harness state, inbox ownership, delegation in flight. Evidence that
changes it: the operator ruling out Sandbox-free Sessions (then A is enough).

### 2. Where the Identity record lives

Trace answer: **`spec.identity` should stay on the Sandbox CR.** Its readers are the controller
(`readIdentity`, credential issuance), Dispatcher placement checks, `sandboxreader`, the app list and
`orchestration_v1`'s rollback. Moving it makes Sandbox start depend on a database the controller does not
reach, and drops the CEL rule above. This fits the proposed test: move a kind when an invariant spans it
and database-held state.

| Option                                                  | Consequence                                                                                                                                                                                                                                                                                                                                                 |
| ------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A. CR plus in-use finalizer                             | Terminating blocks new references; cannot be cancelled. Enough if decision 1 is A. The cross-store check stays non-transactional. `policy/reader` must treat Terminating as gone. Cheapest; no migration.                                                                                                                                                   |
| B. Record in an Agentplane database                     | Cancellable draining; reference checks transactional with whatever shares the database. Needs a watch API replacing informers, a Flux reconciler, explicit cascade for owned bindings; loses `kubectl`. Tests swap PolicyService fakes for the real service. Migration must keep UIDs for existing Sessions and grants ([staging data rule](../AGENTS.md)). |
| C. CR stays; claim registry in a PolicyService database | PolicyService gets a database only for `(Identity UID, holder kind, holder id)` claims. Dispatcher claims before it creates a Session row and releases on finish; delete checks claims in one transaction. A claim leaked by a crash is reaped by comparing with Dispatcher. Flux and GC stay. Smaller than B.                                              |

Colocation (`RECORD_COLOCATION_DESIGN`): PolicyService has no database. Putting the Identity in
Dispatcher's would tie every service's authentication to Dispatcher's database. The inbox, History and
Connection copies stay in their own databases as UID pins and learn "Identity gone" from the existing
watch; they need no co-location.

**Recommendation: A if decision 1 is A, otherwise C**, confidence 45%. The operator leaned to B; I would
choose B only if delete must be cancellable or Flux leaves the Identity path. Evidence that changes it: a
measured race (a Sandbox or Session created during a delete) on staging, or the operator wanting Identities
with no Kubernetes at all.

### 5. Who runs agent teardown

| Option                              | Consequence                                                                                                                                                                              |
| ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A. Checklist of idempotent steps    | The app drives; each step shows the controller's reasons. A closed browser is recovered by reopening, since each step resumes from state. Nothing new to build. No unattended finish.    |
| B. Backend "finish agent" operation | Resumable and unattended. Needs an owner with a durable intent record: Dispatcher (has a database, reads Sandboxes) or PolicyService under decision 2 C. The Policy Controller has none. |
| C. Delete-driven                    | Contradicts the settled "deleting an Identity leaves an environment unable to start" and lets one delete destroy a Sandbox's state. Not recommended.                                     |

**Recommendation: A now; B once decision 2 names a record owner**, confidence 60%. Evidence that changes
it: the operator wanting finish to run unattended, or a half-finished teardown seen on staging.

## Follow-ups

- Readers behind PolicyService (section 2): in flight; remaining steps listed there.
- Versioned Identity view, read-your-writes and one test fixture: [plan](identity_view_consistency.md).
- Sandbox delete dialog: use the dry run for "delete identity too" once decision 3 lands; retire the
  name-matched Session check with decision 4.
- After the decisions, file nodes for rule enforcement, the Session finish state, the rebind operation and
  the teardown owner. The reference tables above are the first input to
  [`RECORD_COLOCATION_DESIGN`](task_dag.md#record_colocation_design--which-records-share-a-database-or-service)
  and the Identity trace of `KUBERNETES_DECOUPLING_DESIGN`.
- Not verified: staging data (no live counts, no race observed); Connection and inbox behaviour on a
  deleted Identity is read from code, not exercised.
