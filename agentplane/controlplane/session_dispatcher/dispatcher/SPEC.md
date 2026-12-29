# Session Dispatcher caller authority

This contract governs SessionDispatcher gRPC methods served by Sessions and the generated
HTTP/JSON facade served by the App.
It scopes existing Sessions and existing environments; it does not create environments or select templates.

## Process bootstrap

The Sessions process loads strict YAML settings from `AGENTPLANE_SESSIONS_CONFIG_FILE`.
The database URL comes from the explicit runtime Secret input
`AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL`.

## Caller proof

- The TLS listener at `controlplane:8080` serves Dispatcher and gRPC health. Dispatcher admits
  live workload Identity SVIDs, configured exact service SVIDs and configured typed service
  delegation. Environments serves EnvironmentService, Runtime proxy, HarnessHost and Executor
  on its own listener.
- Workload traffic reaches the shared TLS listener through central-proxy CONNECT and presents its
  own SVID. Live credential and Identity UID resolution accepts standing credentials with no
  Environment or Pod, so no Environment attachment is required.
- Request fields never assert caller identity. A service principal carries no fabricated account
  UID or Pod, and certificate-plus-bearer authentication is refused. Historical Session and Dispatch
  records attributed only to a ServiceAccount or a delegated Identity stay readable as unattributed
  and cannot wake.
- Creator/broker identity is retained for provenance, not Session ownership. The exact Identity
  creator may recover only its matching `CreateSession` receipt; that narrow retry authority does not
  grant `GetSession`, command, cancellation or watch access to the resulting Session.

## Service certificate callers

`dispatcher_service_callers` grants exact service SPIFFE IDs the component Dispatcher role.
These callers have their own typed principal and attribution; no account UID or Pod is fabricated.
`dispatcher_service_delegation` independently grants exact certificate actors and exact Dispatcher
RPCs typed Identity delegation. It requires Action provenance and a fresh effective Identity UID.
Delegated actors never inherit the direct component role. Action-attributed rows use their service
actor's independent wake grant while keeping the effective Identity in attribution. Direct services
require a separate service wake grant.
Both allowlists default empty and are configured only after receiver image pins.

Additive migration 19 retains service actor, optional effective Identity and Action correlation in
separate service attribution columns. Service wake attempts use their own budget table keyed by SPIFFE ID, never
an account-shaped synthetic key. Old binaries see new actor attribution as absent, so rollback to
an old receiver must precede caller enablement or explicitly assess pending service-attributed work.

## Delegated callers

- `dispatcher_service_delegation` names exact service actors and exact Dispatcher RPC methods.
  Middleware verifies the actor's SVID, typed Action provenance and the effective Identity's live
  UID before handlers run.
- Delegated calls use ordinary Identity Session ownership and `bind_session` checks. Actor grants
  never confer component privileges on the effective Identity. The Action actor's service broker
  grant applies only to automatic wake and does not lend component authority to that Identity.
  Session creation resolves the selected Environment's live execution Identity, which the request must
  name, and which may differ from the creator only under the existing explicit policy grant.
- Durable openings and dispatch rows retain the service actor, effective Identity and Action correlation
  separately. Request and execution UUIDs are correlation only; Session/command IDs and domain
  request equality retain their reconciliation meaning. Retries cannot rewrite admission evidence.
- Wake eligibility ordinarily uses the effective Identity. A row carrying Action proof uses its
  verified service actor's independent exact service grant; the effective Identity remains in row
  attribution. No credential or Action lease token is persisted, and Dispatcher does no Actions or
  App lookup.

## Session binding

For native Sessions, the durable deletion timestamp marks detachment. The snapshot
retains the last exact Environment and generation for provenance. While detached,
no live harness, delivery blocker or wake assessment from that host is authoritative.
Detachment alone does not prove that execution has stopped or storage can be resumed.

### Reachable states

Admission and loss of the required Environment are independent. Check
`Session.status` before using a retained placement. Materialization and
observed activity answer separate questions.

| Admission | Required Environment | Work and recovery                                                                   | Identity claim when enabled             |
| --------- | -------------------- | ----------------------------------------------------------------------------------- | --------------------------------------- |
| Open      | Present              | Delivery can proceed subject to readiness and wake policy.                          | Held                                    |
| Closed    | Present              | Queue held. Unarchive if necessary, then explicitly reopen.                         | Held                                    |
| Open      | Deleted              | No delivery. `accepts_detached_input` permits queueing, without promising recovery. | Held only with retained input admission |
| Closed    | Deleted              | No reopen or native restore. Authorized reads remain available.                     | Released on cleanup or sync             |

Owners of open, accepted native Sessions with retained input admission can
queue and cancel input while detached. Only
[explicit reattachment](../README.md#reattaching-a-native-session)
can resume delivery. A pending transfer reservation blocks close and
archive. **Closing a detached Session is irreversible.** Central sampler
V1 has a fixed executor and no native handoff.

While open, mailbox collection can continue after deletion.
[Notice selection](../internal/sqlcdb/mailbox_notice.sql) skips deleted
placements even when `WatchMailboxStatus` reports a notice due.
[Command outcomes](#possible-command-forwarding-and-deletion-outcomes) ·
[Claim selection](../internal/sqlcdb/session.sql) (`ListOpenSessionClaims`).

### Historical Sessions

The App can record an archive decision for a canonical UUID with no Dispatcher Session.
`ArchiveHistoricalSession` creates or archives the record. `UnarchiveHistoricalSession` retains the
record and clears its archive mark. Repeating either decision returns the same current state and
watch position. `ListHistoricalSessions` and `WatchHistoricalSessions` include both states.
All four RPCs require the direct App service principal. The historical catalog carries no Identity
or placement and grants no access to History.

Historical and executable Sessions share an exclusive UUID namespace, including after unarchive.
Only executable Sessions support commands, admission, mailboxes and delivery. The database enforces exclusion
across rolling upgrades through a shared primary key claimed when either record commits.

### Session admission state

The Dispatcher owns a durable admission state per Session (`session.closed_at`; absent means open),
independent of materialization and Environment availability. `OPEN` permits commands to enter the durable
queue. It does not imply an active turn, an attached harness, or a running Environment.

The app's service identity may close, reopen, archive and unarchive a Session. An Identity may
also call `CloseSession` on its own Sessions and those it has `control` access to. Other Dispatcher
services receive `PERMISSION_DENIED` on all four operations. Each operation is idempotent.

`CLOSED`:

- refuses new commands, mailbox appends and mailbox acknowledgements with `FAILED_PRECONDITION`. A retry
  of a command accepted before the close still answers with its original receipt. Mailbox reads and
  watches keep working;
- holds queued commands: each queued dispatch carries the `SESSION_CLOSED` delivery blocker, and
  cancellation still works. The Dispatcher orders close against its authorization to request an Environment
  wake, materialize a Session, or forward a command. An RPC authorized before close may still reach its
  destination. Delivery records its outcome or preserves the evidence of possible forwarding when it
  requeues. The Identity claim remains held while the required Environment exists;
- stops inbox notices: entries wait unannounced, and the Session is told about them after reopening;
- cancels active subscriptions and appends one summary of the cancelled sources in the same transaction
  ([subscription management](../README.md#subscription-management)). Reopening leaves them cancelled.
  Suspending an Environment leaves subscriptions alone, and underlying Actions keep running;
- interrupts the turn the Session's live activity shows, when its Environment is Ready. The interrupt goes
  through delivery without a queue slot, under the command ID `close-abort:<session>:<turn>`, and is
  retried with backoff if delivery fails. A turn the activity does not show (activity unknown, Environment
  not Ready) is not interrupted, and a turn that starts after the close is not either: closing does not
  stop the host.

`ArchiveSession` atomically closes admission and marks the Session archived. `UnarchiveSession`
clears the archive mark without reopening. Reopening an archived Session fails with
`FAILED_PRECONDITION`. The database also enforces that archived Sessions are closed.

`ReopenSession` refuses a Session whose required Environment was deleted. Otherwise it clears the
close and the `SESSION_CLOSED` blockers. Held commands resume in their original order and notices
resume. Reopening is explicit and does not happen through App unarchive or
Environment resume.

Pausing an Environment does not change Session admission. An open Session can retain queued work while
the Environment is paused. `wakeOnSend` controls whether delivery may request a guarded Environment wake.
With wake disabled, delivery remains blocked until an explicit Environment resume. Closed Sessions do
not wake under any policy. This preserves the same open/closed Session partition across an Environment
pause and later resume.

### Dispatcher-owned mailboxes

Session creation creates one mailbox record in the Dispatcher transaction. Dispatcher owns mailbox
admission, entry cursors, acknowledgements, entry idempotency, quotas, retention, and watches.
Dispatcher also owns subscription records ([subscription management](../README.md#subscription-management)).
The GitHub observation service owns source-specific authorization and retry state.
Dispatcher reserves the `sessions` provider for [Session status subscriptions](../README.md#session-status-subscriptions).
It rechecks the recipient's read access before appending the current `WatchSessions` snapshot.
The same transaction records provider progress, including on a timestamp-only change that skips the append.

[`AppendMailboxEvent`](../api/session_dispatcher.proto) accepts a provider, event key,
matched subscription identifiers, and immutable payload. Within a Session, the provider and event key
identify one entry. Replaying the same payload adds any new subscription IDs at the original cursor.
The Dispatcher rejects different payload bytes under the same key.

Acknowledging an entry advances the acknowledgement cursor and keeps the payload. Mailbox entries have no
time-based expiry or total entry cap. Expiring a provider's source data leaves the mailbox copy intact.
See [mailbox limits and retention](../../../plans/task_dag.md#dispatcher_mailbox_limits--consider-mailbox-entry-limits-and-retention).

`AppendMailboxMessage` is the direct-message path. It accepts sender
identity, sender idempotency key, and message body, then applies sender access policy and the
per-sender unacknowledged-message quota. Both paths use the mailbox admission check and append to
the same cursor sequence.

Closing a Session freezes the mailbox: appends and acknowledgements are refused until reopening, and
providers retry their appends. Reads stay available.

### Placement and creation

- Dispatcher preserves the original creation request for retries. The
  `session_placement` row records the current Environment name, UID and generation.
  `Session.placement` exposes the Environment UID and harness selection.
  The name comes from an authoritative UID lookup for internal projections and policy.
  `Session.placement_generation` fences delivery and handoff. Generation starts at one, advances on native handoff
  and survives Runtime restart. Older servers omit it.
- Central sampler V1 keeps today's Environment-backed identity, admission, notification and wake
  semantics. Its executor environment is required and fixed for the Session. This is not an optional
  attachment API, and it does not permit a central Session to open without an Environment.
- `CreateSession` requires `identity.uid` (`INVALID_ARGUMENT` if absent).
  [Dispatcher](api.go) fills an omitted Identity name from the placement's live
  Environment binding, or from the retained execution Identity on an authorized retry.
  A mismatch fails fresh creation with `FAILED_PRECONDITION` and an authorized
  retry with `ALREADY_EXISTS`. Naming the Identity grants no authority.
  [Creation and retry cases](create_session_identity_integration_test.go).
- `CreateSession` requires `session_id` to be a canonical lowercase UUID before reading Environment state or recording a
  Session. Exact retries and authorized reads still find the record after its required Environment disappears.
  Explicit Session deletion is separate and not yet implemented; callers must not deliberately reuse a Session UUID
  after explicit deletion, and retained History can reject conflicting reuse.
- A configured service caller keeps its privileged `CreateSession` path.
  An Identity caller needs [both grants](api.go) for either placement —
  `create` on the execution Identity and `bind_session` on the exact live
  Environment. Refuse unbound Environments, pending deletion and operator-requested
  stops. [Admission tests](environment_grants_integration_test.go).
- An existing `CreateSession` request is a read-only idempotent retry. Before comparing its immutable request,
  Dispatcher checks the same retained owner UID or configured service-caller authority as receipt reads; an
  Identity creator can recover its receipt only when the retained creator Identity name and UID match. An
  unauthorized caller gets `NOT_FOUND` without conflict details. The comparison is shared with
  transactional creation and includes the original Environment UID, named Identity, deterministic spec
  bytes and optional setup bytes. Dispatcher requires direct placement UIDs and rejects the retired nested
  target even when a matching UID is present. A handoff retains the original creation bytes.
  Matching retries do not consult live environment inventory or change materialization,
  attribution or wake state. Delegated calls still pass middleware's current
  effective-identity validation and never inherit their actor's privilege. An absent row still requires
  normal fresh admission; this path provides no historical deletion registry.
- Every new opening retains the target execution Identity as its immutable logical principal and stores the
  authenticated creator separately. Ordinary Session reads continue to follow execution ownership; receipt
  recovery follows only the exact creator check above.
- Dispatcher is the authority for the Identity a Session executes as. Every new opening records the
  Identity its Environment names in `spec.identity`, read live with its UID, beside any execution ServiceAccount;
  an Environment naming an absent Identity cannot open a Session (`FAILED_PRECONDITION`). An Environment naming an
  Identity whose managed ServiceAccount is absent opens Identity-run Sessions, which record the Identity and
  no ServiceAccount: only privileged and Identity callers open them, and placement and delivery check only the
  Identity. Dispatcher
  passes both to the runtime or central sampler when it places the Session. Placement and command delivery
  require the Environment to still name that exact Identity incarnation, or none for a Session recorded with none;
  otherwise the work fails `execution_identity_changed`. A stopped Environment can change its Identity while Sessions
  are retained. Session admission, placement and every command delivery recheck the live Identity;
  retained Sessions keep their recorded Identity and fail their next command after a rebind.
  `Session.identity` reads that Identity back (absent when the Environment named none), beside
  `Session.execution_identity`, the execution ServiceAccount.
- An Identity caller (a workload SVID naming an Identity, admitted under the configured
  `policy_namespace`) is never privileged. A native or central `CreateSession` requires an explicit `bind_session`
  grant even on an Environment acting as the caller; acting as the Identity alone does not authorize lifecycle control.
  It reads, writes, cancels and watches only Sessions whose recorded execution
  Identity is that incarnation; writes and cancellation also
  require the Environment to still name it. Its rows record the Identity and its Pod as creator or actor. Its queued work requests an automatic wake as the Identity,
  which the lifecycle manager authorizes as follows: the target Environment
  must act as that live Identity incarnation and its `resumePolicy.allowOwnServiceAccount` must permit its
  own principal to resume it. Messaging between Sessions of one Identity, and the wake it causes, is implied;
  a direct resume or wake request by an Identity still has no rule type and is refused.

## Identity claims

With `identity_claims: enabled`, PolicyService blocks deletion of the exact
Identity incarnation while a [Session claim](../../../policy/SPEC.md#identity-claims)
exists. See [reachable states](#reachable-states) for which Sessions hold
claims. Each claim uses the Session ID. PolicyService derives
`CLAIM_OWNER_KIND_SESSION` from the Sessions SVID (`spiffe://agentplane/sessions`)
via `claim_owner_kinds`. Set `identity_claims` explicitly. Set `identity_claim_sync_interval`
and `identity_claim_timeout` only with `enabled`, which requires both.
`disabled` makes no claim call.

- **Detached input.** Older deletions never regain claims. Roll out the new
  [claim readers](../README.md#rollout) everywhere before enabling retention.
  An older sync could release a detached Session's claim.
- **Create.** `CreateSession` registers the claim on the Identity the Environment runs as (the one the request names, verified
  equal) before the Session commits, under the same `session_id` key. A failed commit releases the claim unless the Session
  exists. A dead incarnation fails `FAILED_PRECONDITION`; an unavailable PolicyService fails `UNAVAILABLE`; no Session is
  recorded either way. An exact retry of a committed create is a read and registers nothing; a retry that races the original
  registers the same claim again, which is idempotent.
- **Release.** After `EndEnvironment` commits, release only the claims no longer needed. A failed release is logged and
  left to the sync.
- **Sync.** At startup and every interval, a sync replaces the Dispatcher's claims from `ListOpenSessionClaims`,
  repairing a crash between register and commit and a missed release. Within one process, syncs and binds are serialized
  (a bind holds a shared gate from register to commit, a sync the exclusive one), so a sync never sweeps a claim whose
  Session has not committed yet. Another replica's uncommitted claim can be swept and is restored by the next sync.
- **Roll.** The new settings arrive with their manifest values; a pod with the new manifest and the old image crash-loops
  (unknown keys) until the image rolls, while the old pods keep serving.

## Method scope

- SubmitInput, ChangeModel, ChangeReasoningEffort and InterruptTurn require an existing Dispatcher Session
  record for every caller, including configured service callers. Dispatcher checks the live Environment by its recorded UID
  and verifies the retained name when live execution is required. Missing records and records hidden from the caller return `NOT_FOUND`, before command
  conflict details. No Session record is reconstructed from Runtime journals or History.
- Normal Session commands and CancelDispatch require the caller to match
  the opening's execution Identity and Environment UID. Normal calls also require the Environment to still name that
  Identity incarnation; a changed or missing Identity cannot authorize a write.
- GetSession, ListSessions, WatchSessions, GetDispatch and ListDispatches filter retained rows by the recorded execution Identity.
  These reads do not require a live Environment or Identity. Old rows without a trustworthy owner are hidden
  from Identity callers but remain visible to service callers.
- GetDispatch includes the full typed command as stored by Dispatcher. Command mutation responses omit the
  field so older ProtoJSON clients can still decode their receipts.
  ListDispatches and WatchDispatches return summaries. BatchGetDispatches reads originals by Session
  and command IDs. Presence of an original supplies
  no evidence of Runner admission.
- WatchDispatches applies the retained Session read scope to current rows, authorizes
  every request, and resumes from an opaque filter-bound version token. The token carries no caller identity;
  a filter mismatch returns `INVALID_ARGUMENT`, and a cursor below the retained legacy floor returns `OUT_OF_RANGE`.
- Commands name the Session. Dispatcher resolves the exact placement from its Session record.
- Queued-command admissions recheck caller, Session existence and target Environment binding in the same
  PostgreSQL transaction that appends work, including internal admissions and privileged backends. A row lock
  prevents Session deletion or owner changes from committing between that check and admission. Exact command
  retries still return the original receipt after authorization, including terminal opening outcomes.
  Cancellation keeps its existing retained-receipt authority, including privileged backend access.
  Interrupts use this same durable admission, delivery and cancellation path, with the target turn ID
  checked by the Runtime at admission. A delayed interrupt cannot target a successor turn.
- The worker checks the live execution Identity before placement and again
  immediately before Runner delivery. Source errors fail closed and retry, while
  a changed Identity fails queued work instead of delivering it under the replacement.
- The delivery router requires the Session record and checks its stored Environment name and UID for
  native and central Sessions before selecting the backend. A missing record never falls back to
  a native Runtime. This check is not an atomic fence against deletion after the read; managed
  quiescence and Runtime's admission barrier remain separate.
- Automatic wake is attempted only when the live Environment has `spec.wakeOnSend: true`. The shared lifecycle service
  rechecks the target UID and retained caller: for an Identity caller, that the Environment acts as that live
  Identity incarnation under its current `resumePolicy`; an unattributed row is never authorized.
  `wake_service_callers` is an automatic-only broker grant. An Action-attributed row is assessed
  as its verified service actor through the Dispatcher's exact service broker grant; its effective Identity
  remains in the row attribution for Session authority. These grants do not authorize explicit resume or
  override `SuspendedBy=Requested`. Admission-time eligibility never grants wake authority.
- A queued opening denied wake for its creator does not suppress an authorized queued input or unattended
  notification. Dispatcher assesses downstream wake under each command's own retained effective identity,
  without forwarding commands ahead of the opening. Only a proven caller-authorization denial permits trying
  another command's wake authority. Requested and uncertain wake outcomes, and an unexpired rate limit,
  block other downstream wake attempts while the opening remains queued, including after cancellation or
  process restart. A wake call's uncertainty is persisted before calling lifecycle; cancellation retains it.
- `Dispatch` and `Session` keep materialization state separate from wake state. `Session.status.materialization`
  maps queued, delivering, admitted, failed and unknown outcomes to
  `MATERIALIZATION_WAITING`, `MATERIALIZATION_IN_PROGRESS`,
  `MATERIALIZATION_ACCEPTED`, `MATERIALIZATION_FAILED` and
  `MATERIALIZATION_UNKNOWN`; `reason`, `delivery_blocker` and the typed
  `wake_assessment` are persisted with the receipt and published transactionally to active watches, including updates
  that leave delivery state and reason unchanged. Disabled, denied, rate-limited, failed and uncertain wake outcomes
  remain queued; only the existing post-request readiness deadline can terminally fail work. The assessment records
  its observation time, observed generation, optional retry time and structured status details. The shared lifecycle
  budget charges caller namespace/name/UID plus Environment UID and generation. After an uncertain patch result,
  only a strictly newer observed generation permits retrying that wake.
- Both placements use one HarnessHost client for creation and the four commands. Central delivery
  selects the configured sampler target; hosted delivery selects Environments and sends the exact
  Environment routing metadata. Both present the Sessions service SVID.
- Central sampler openings and their inputs bypass executor readiness and automatic wake. The suspended execution
  environment does not block delivery to the central sampler.

## Transport boundary

Environment Pods retain proxy-only egress. Their credential-holding relay reaches the shared TLS gRPC
listener through central CONNECT; the listener authenticates the Runner SVID before applying the
Dispatcher method rules. EnvironmentService has its own listener. The configured CLI credential string
remains inert for compatibility. Backend callers use the same listener with the configured
Dispatcher certificate admission and exact grants.

## Typed delivery observations

Dispatch and Session-opening receipts carry an optional `delivery_blocker` and a typed
`wake_assessment`, independently of their delivery state. These fields round-trip through durable
storage, Get/List/Watch and `sessions__GetDispatch`. A changed assessment is a watch update even
when delivery state and reason are unchanged. An absent stored assessment reads as
`WAKE_STATE_NOT_EVALUATED`; this does not claim a wake request was authorized or attempted.

The delivery worker preserves row attribution and reserves the requester's wake budget before
calling `EnvironmentService.WakeEnvironment`. Environments checks the requester and expected
generation before changing the Environment. The worker records the typed assessment; Action proof
selects the service actor as requester. See the [lifecycle contract](../../environments/lifecycle/SPEC.md).

## Deletion admission fence

Once Dispatcher cleanup for an exact Environment UID commits, new Sessions and
commands targeting that UID fail with `FAILED_PRECONDITION`, including
privileged callers with stale inventory. The fence survives process restart.
[Detached input](#reachable-states) belongs to the Session and cannot run
through the deleted UID. A same-name Environment with a different UID has
independent admission.

Cleanup retains Sessions with their last placement and execution principal. It records that
the required Environment is deleted separately from owner materialization: a not-yet-sent opening
becomes `FAILED`, an opening in progress becomes `UNKNOWN`, and accepted or already-terminal
materialization keeps its evidence. `GetSession`, `ListSessions` and exact `CreateSession` retries
expose `SessionStatus.required_environment=DELETED` to authorized callers. No command can be
admitted or routed through the deleted UID. Retained Session rows are excluded from the cleanup
inventory so reconciliation does not repeat the deletion indefinitely.

Admission transactions and cleanup serialize per Environment UID. Admission that commits first is
included in cleanup; cleanup that commits first prevents admission. Existing terminal dispatch
notifications remain in the cleanup transaction. This fence neither cancels already issued native
effects nor replays them, and it does not delete native stores, sampler Sessions or retained History.

Cleanup collects candidate UIDs from stored work absent from the synchronized inventory. It then
confirms absence with a complete uncached EnvironmentService list, after fixing the candidate set: a
new live environment omitted by the earlier snapshot cannot be permanently fenced. Failure to
confirm absence aborts cleanup. This is not an atomic commit with Kubernetes deletion: if a removed environment has no stored work, a first admission
using stale inventory can still commit before cleanup observes its row. The next reconciliation
fences the deleted UID and retains the Session. During a rolling upgrade, the fence applies only after
all admitting/cleanup Sessions replicas use this protocol; the additive migration alone does not
fence old writers.

## Opening outcomes and dependent commands

The Dispatcher retains logical existence and the immutable creation request after its placement owner
rejects materialization. An exact opening retry reads that receipt; changing configuration requires
a new Session UUID. Placement-owner admission reserves a Session, not a running harness.

A native Runtime `CreateSession` response of `INVALID_ARGUMENT` proves validation rejected the request before
reservation; `ALREADY_EXISTS` reports a conflicting retained request. Dispatcher records these as
`MATERIALIZATION_FAILED` and, in the same transaction, fails commands still `QUEUED_IN_DISPATCHER` and never forwarded with
`session_rejected`; a previously attempted command becomes `UNKNOWN`. It does not alter delivering or admitted commands. Admission and
settlement serialize on the Session ID, and settlement checks the current Session lease holder.
A command admitted first is included; a later new queued command is refused with
`FAILED_PRECONDITION` without a stored receipt. Exact existing-command retries still return the
original receipt after ordinary caller authorization.

`ABORTED`, `UNAVAILABLE` and deadline responses keep the existing same-ID reservation reconciliation
and backoff. The placement owner recovers its durable reservation before preparation; these retries do
not authorize replay of uncertain effects. Other opening errors, including
`INTERNAL`, `UNKNOWN`, `RESOURCE_EXHAUSTED` and unproven preconditions, become `UNKNOWN`. Their
pending commands remain queued with `session_unconfirmed`; they do not wake the environment
or reach the placement owner. New queued commands are refused as above. Older `FAILED` openings lack proof of
rejection and receive the same hold without rewriting their stored outcome. Held commands remain
cancellable. Automatic resolution of those held openings is not provided.

For central openings, `INVALID_ARGUMENT` and `ALREADY_EXISTS` are also unconfirmed: the sampler
may validate current configuration before checking a reservation from an earlier timed-out attempt.
The command hold rules apply to both placements after all Dispatcher replicas run this protocol.

## Possible command forwarding and deletion outcomes

Before a queued command RPC leaves Dispatcher, its current fenced worker commits a sticky
`delivery_attempted` fact under the same deletion fence used by environment cleanup. A removed row
or stale owner cannot acquire that permission. Storage uncertainty is retried before forwarding;
cancellation or ownership loss prevents forwarding. A worker crash, requeue or owner recovery
retains the fact. Only an original command ID and payload may be reconciled; this is never permission
to replay unknown native effects or target a replacement environment.

Cancellation is available only before possible forwarding. A later identity/policy/wake failure or
bare RPC error cannot prove that a prior attempt had no effects. Unavailable/deadline replies keep
the existing same-ID journal reconciliation; other unproven terminal RPC errors become `UNKNOWN`.
A HarnessHost refusal code ([`harness_host.proto`](../../../harness_host/harness_host.proto)) proves that its
call admitted nothing: on a command's first attempt it ends `FAILED` with `runner <Code>: <message>`, after an
earlier attempt `UNKNOWN`.
An actual returned Runtime admission remains admission evidence. An admitted input can have an
unknown later execution/effect outcome on deletion; its terminal snapshot retains the admission
entry and cursor. `UNKNOWN` does not negate that proven journal acceptance. An unmarked command, including a claimed row still before the forwarding marker, can fail
as known-unsent. For open, materialized native Sessions, unmarked input instead stays queued
in position. Their owners can submit or cancel input while detached. Deletion does not wait
for a turn or prove it has stopped. A requeued possibly-forwarded command becomes `UNKNOWN` on environment deletion.

The [managed deletion fence](../../environments/runtimeproxy/SPEC.md#managed-environment-deletion)
cuts off admission at the Runtime. Dispatcher cleanup commits the Session status and delivery
outcomes together. The retained Session owns
the original commands and their receipts. Authorized Get, List and Watch reads continue across
Environment deletion and Dispatcher restart. During a rolling upgrade, a pre-`00029` replica may
revisit every retained Environment UID on each full reconciliation. Migration `00029` suppresses its
cleanup deletes for owned commands, so those extra scans preserve terminal outcomes and versions.
The active Dispatcher stores accepted commands with their Session. Runtime journals and History retain their own evidence.

Treating an unmarked claim as known-unsent requires a cutover with no old command writers still
running; overlapping old writers do not provide this evidence. A lost marker-commit reply is retried
under ownership before any RPC. If ownership or the request is lost, no RPC is issued; a committed
marker without a send remains conservatively uncertain.
The migration adds the column without altering authored data or History. A rollback to old writers
loses the forwarding-evidence guarantee even if the column remains present.

## Paged command discovery

`ListSessionDispatches` pages one retained Session's current Dispatch rows in descending submission
position. Each page checks the Session's recorded owner and exact placement. Its metadata includes
the full delivery reason and positive database receipt revision. The ProtoJSON `receiptVersion`
is a decimal string and changes on each row update. Use `GetDispatch` for individual admission evidence. The default page
contains up to 25 rows and the maximum is 100.

The first page fixes membership for later admissions. Receipt updates read at each page's snapshot
do not change the order. The continuation token binds the position and version frontier to the
Session and read scope. It also carries the retained legacy cursor floor: tokens below that floor
return `OUT_OF_RANGE` and must restart from the first page. The floor remains fixed after deletion
readers are retired. An empty `next_page_token` completes the current-row enumeration.
`coverage=COVERAGE_RETAINED_DISPATCH_ROWS` includes current Dispatch rows. Absence cannot establish
that a command was never accepted.
Older servers return `UNIMPLEMENTED` for the RPC.

`BatchGetDispatches` reads up to 16 distinct command IDs from one authorized Session. Each
result corresponds to the requested ID at the same position. A `dispatch` result contains the
original command and current positive receipt version. A `not_found` result means the Session has
no current row for that ID; it cannot establish that the command was never accepted and cannot
authorize replay or release of the caller's original. An unauthorized Session
returns `NOT_FOUND` for the whole batch. Batches larger than 4 MiB return `RESOURCE_EXHAUSTED`.

Returned originals stay available after Environment deletion for the lifetime of the retained
Session. An older server returns `UNIMPLEMENTED` before it supports this RPC. A client holding the
sole authored copy can release it only after a successful read that matches that copy and its destination.

## Versioned dispatch watches

Migration `00024` backfills each Dispatch with a sequence-backed version and installs database triggers
that assign a fresh version on every later insert or update, including writes from older application
images. The durable version sequence also distinguishes updates if a command ID is reused. The retained
Session row supplies ownership and read scope. `dispatch_watch_retention.pruned_through` preserves the
legacy global cursor floor so older resume tokens remain invalid after deletion readers are retired.
The floor no longer advances.

`WatchDispatches` uses notifications from `postgres/wakeups.Hub` to wake versioned database reads. Each
notification carries the Session ID; a Session-scoped watch wakes only for its own Session, an Environment-scoped
watch for every Session. A fresh snapshot includes matching current Dispatch rows, ordered by version.
Incremental reads return rows with a version greater than the cursor. Both apply the existing Session
read scope. Environment filters match the retained Session’s Environment UID. Token encoding and decoding use
the shared `dispatcher/internal/resumetoken` package; wakeups use `postgres/wakeups.Hub`.
When `postgres/wakeups.Hub.Generation()` changes after a listener reconnect, the receiver rescans from its current
durable cursor so commits made during the disconnect are covered.

The request and every response carry an opaque, versioned `resume_token` containing the last version and a
digest of the request filter, but no principal. Every request performs ordinary authorization. A token used
with another filter returns `INVALID_ARGUMENT`. If its cursor is below the retained legacy cursor floor,
the server returns `OUT_OF_RANGE` with resynchronization detail. The global floor is conservative: it can
require a fresh snapshot even when the filtered scope had no deleted rows before it was recorded.

`CaughtUp` marks the checkpoint after the initial snapshot and each incremental read; it can appear more
than once. Its token carries the read frontier even when changes at that frontier did not match the filter.
This lets unrelated writes advance a watch without causing repeated reads of the same range. A quiet
Session-scoped watch is not woken by them; its next read, at the latest when the watch lease ends and the
client resumes, advances the token past them.

The App retains the cursor with its locally applied command receipts and effective filter. Reconnects
resume from that cursor; recurring or resumed `CaughtUp` frames do not imply any unchanged command is
missing. Only a fresh snapshot reconciles missing receipts. `OUT_OF_RANGE` clears the cursor and starts
a fresh snapshot, while a visible coverage warning remains because earlier changes below the cursor floor
are no longer available. The fresh snapshot includes current rows.
Callers hold the two cursors separately: `sessions/GetDispatch` answers for one command ID from
the current row or a typed not-found, and `history/wait_for_turn` advances a History cursor of its own.
Both clients advance only after applying a response frame; the App waits for the first `CaughtUp`
before checkpointing a fresh snapshot, so an interrupted snapshot repeats missing-row reconciliation.

**Sequence allocation is not commit order.** Before establishing a checkpoint, the reader takes a brief
PostgreSQL `SHARE` lock on `dispatch`, so a writer that already allocated a lower version commits before
the cursor advances. That transaction reads only the indexed version maximum and singleton retention
floor, then commits. The batch query runs afterward with `version > after AND version <= through` in a
separate read-only MVCC snapshot, which permits dispatch writers to proceed throughout the query. It
rechecks the stable legacy floor in the same snapshot as the rows. Updates after the frontier may
coalesce into the next batch.
No transaction spans a stream send. Frontier transactions remain per stream: Hub wakeups coalesce per
subscriber and have no shared notification epoch suitable for safely invalidating a replica-wide cache.

Direct `GetDispatch`, `ListDispatches`, and `WatchDispatches` read current rows. Supported rollback
images must serve versioned watches and keep migration `00024` installed.

### Session delivery workset

`WatchDispatches` accepts `workset_session_id` in place of its ordinary filter. The workset
uses the same Session authorization. `dispatch_limits.active` bounds queued or delivering commands
(default 1,024). `dispatch_limits.recent_per_category` bounds each of two groups: recent failed
or unknown receipts, and recent admissions or cancellations (default 20 each).
The last group lets the browser bridge the interval between delivery and History projection.
Each group indicates overflow. Recent issues are current Dispatch rows. A reason excerpt
carries `reason_truncated` when a command-ID-filtered ordinary watch is needed to show the
full retained reason. Payloads and journal entries remain available through their existing
reads. History determines command effects. Each item includes its positive Dispatcher receipt version.

Each replacement includes its effective bounds. Clients set `accept_dispatch_limits` to accept
larger snapshots. For older clients, the Dispatcher clips each group at the smaller of the
configured and original bounds, with the same overflow flags.

`dispatch_limits.filter_commands` caps the number of command IDs per ordinary List or Watch
request (default 1,000, before deduplication). An oversized watch with `accept_dispatch_limits`
gets a single `filter_limit` frame and no checkpoint. Split the request into smaller filters;
only reuse a token for the identical filter. Other oversized requests get `INVALID_ARGUMENT`.
Upgrade clients before lowering this limit. Wait for all Dispatcher replicas to upgrade before
depending on larger limits.

The first workset frame on every connection replaces the previous workset. Later replacements follow
Session-specific Dispatch changes. A PostgreSQL listener interruption ends the stream with
`UNAVAILABLE`. A resume token is scoped to the workset and Session; a token below the retained
legacy cursor floor returns `OUT_OF_RANGE`. Clearing the token requests a new current snapshot.
Omission from a workset gives no evidence that a command was unsent. Older facades and Dispatchers
reject requests that omit the ordinary filter.

## Session resource

`SessionSpec.placement` carries `environment_hosted` or `central_sampler_v1`; there is no flat harness
field and no Dispatcher-level placement or `initial_executor` field.

The logical creation and read operations are `CreateSession`, `GetSession` and `ListSessions` across
Dispatcher, App, Environment Runtime and central Sampler. `CreateSession` commits the Dispatcher
Session before owner materialization; an exact retry with the same caller-chosen ID and immutable
creation request returns that Session, and a conflicting reuse fails. Reconcile an uncertain create
by reading the same ID; never blindly replay native, provider or executor effects. The distinct
`Executor.OpenSession` stream is the execution-connection handshake, not a logical Session creation
API.

`Session` is a minimal authorized projection: `session_id`, `placement`, creation/update timestamps,
nested `SessionStatus` and the exact execution Identity incarnation (`identity`). It does not
expose the immutable `SessionSpec` or instructions.
`SessionStatus.materialization` is placement-owner progress, not harness state
([values](#method-scope)): `MATERIALIZATION_ACCEPTED` means the owner durably admitted the
logical Session, not that a harness is ready, a turn completed or History projected a Session view.

**Gotcha:** each migration baseline adopts only a database whose previous chain has completed:
Dispatcher migration 13, central sampler migration 14 and History migration 17. A database restored
from before them must run an image that still carries those migrations first.

## Session delivery lease

A head step holds one PostgreSQL lease keyed by Session ID, beginning before wake or Session
materialization and ending after settlement or a durably recorded deferral. Its expiry uses
`clock_timestamp()`; each acquisition names a fresh holder UUID. Each worker mutation fences the
live holder in the mutation transaction. Renewal cannot revive an expired or superseded holder.
No transaction stays open across an external RPC. Loss cancels local step work; an RPC already
in flight can still arrive, so Runtime command-ID deduplication remains required.

A new holder requeues only its Session's in-flight materialization and commands. It preserves the
committed `delivery_attempted` fact and command IDs. Pending-work scans include in-flight work
with no runnable queued head. The head rule continues to serialize commands within a Session.
Acquiring a lease requires only the Session ID, including when no Environment exists.

Worker writes take the shared side of the existing Environment deletion advisory lock, then the
Session admission advisory lock, then fence the Session lease. Environment cleanup takes the
exclusive deletion lock while settling Dispatch outcomes and marking Sessions. This
serializes `MarkDeliveryAttempt` and settlement with deletion without holding the lock between
transactions or across an RPC.

Cleanup also locks every affected Session lease before touching delivery rows. It creates an
expired placeholder when a lease row is missing, in sorted Session order, so lease acquisition
serializes with cleanup. The no-op conflict update keeps an existing holder and expiry unchanged
while locking it. Cleanup invalidates those leases in its transaction. A marker committed first
remains possible forwarding evidence; cleanup committed first prevents a marker or settlement
from reviving work.

## Delivery scheduling and recovery

Each replica feeds a rate-limited workqueue keyed by Session ID. A committed command or Session
change sends its bare Session ID on the delivery `NOTIFY` channel. The listener hands every payload
directly to the deduplicating queue; bounded channels never discard distinct Session keys. A head
step that completes requeues its Session for the next head. Transient claim errors in command
and Session materialization schedule that Session's exponential backoff, from 500 ms up to 30 s.
Other transient processing and delivery errors use the same keyed retry path. Wake retry times
and readiness deadlines retain their existing per-Session delayed scheduling.

A replica subscribes before its startup resync, which lists current Environments, confirms deletion
candidates with the API server, and seeds all Sessions with pending or in-flight work, including
work without a lease row. `Ready` closes after the first successful complete resync. Once LISTEN is
re-established, the payload subscription signals the worker to run another full resync. Commits in the connection gap are recovered from PostgreSQL.
Notifications delivered while listening are lossless in-process. There is no periodic delivery
rescan and no recovery promise for a deliberately suppressed notification on a healthy connection.

If another replica holds the Session lease, the worker schedules that exact Session at the reported
lease expiry. It rechecks the lease then, rescheduling if renewed, or recovering only that Session's
in-flight work under a fresh holder. A crashed holder therefore needs no inventory sweep: other
replicas already saw the same committed work notification, or seed it on startup/reconnect.

Environment inventory adds, updates and removals enqueue the exact Environment UID. The inventory follows
`WatchEnvironments`; the snapshot after a reconnect replaces the view and enqueues every Environment it
changed or no longer lists, so a watch gap retains deletion detection. Reconciliation reads only that
UID's Sessions and enqueues them; absence confirmed by an uncached `GetEnvironment` (only its
`NotFound`) runs `EndEnvironment` for that UID. Cached absence and a same-name replacement
cannot authorize delivery or bypass the deletion fence. Database and API failures retry the affected
Environment key.

## Session watch

`WatchSessions` and its generated `GET /v1/sessions:watch` JSON facade use exactly
`ListSessions`' retained-owner read scope, including waiting and failed materialization without
History or a live Environment. Configured component services read all Sessions; Identity callers
read only their exact retained execution Identity. Typed delegation remains method-scoped.

An empty `resume_token` streams current Session records in version order, then `CaughtUp`.
Every frame includes an opaque, versioned resume token containing the last version and a digest
of the resource and effective read filter. A nonempty token resumes current records with
`version > last`; intermediate writes to one Session can coalesce. Tokens carry no authority.
Malformed, unsupported, future-version or different-filter tokens return `INVALID_ARGUMENT`.
The read filter is the authenticated caller's retained owner scope, not a client-supplied Identity.
There is no token expiry or retention floor: Session rows are never deleted, and every changed
record remains available at its latest version. This is a state watch, not an audit log.

Every Session insert/update advances a transactional database counter, including old binaries'
writes during a roll. The counter lock serializes version allocation through commit, so a reader
cannot advance past a smaller uncommitted version. The additive migration backfills retained rows.
Notifications contain only routing keys for all-Sessions and exact-Identity subscribers; streams
re-read committed rows through `postgres/wakeups.Hub` and keep no per-Session deduplication map.
Reads are bounded batches. Listener loss/reconnect changes its generation; active watches replay
a full current snapshot followed by `CaughtUp`, even if unchanged rows precede their prior token.
Clients upsert by Session ID and retain the newest frame's token, including after that replay.
A disconnected listener is not marked caught up. Streams end at the configured Dispatcher
watch lease for renewed authorization (`reconnect_required` when idle); slow writes have the same
bound as Dispatch watches.

`SessionStatus.activity` is shared by Get, List and Watch. It records a timestamp and either
an observed HarnessHost Session verbatim, Unknown (`REASON_NOT_YET_OBSERVED` or `REASON_STREAM_LOST`), or
EnvironmentDown (`CAUSE_SUSPENDED` or `CAUSE_DELETED`). A missing record reads as Unknown/REASON_NOT_YET_OBSERVED,
with the Session creation time as its timestamp. Hosted Sessions are observed through one HarnessHost watch per Environment, using the Environments
proxy under the Sessions SVID. Central Sessions use one watch of the configured sampler under the same SVID. Without a configured sampler they remain Unknown.
Stored records decode as protobuf with unknown fields preserved. Undecodable records and
unrecognized future activity variants read as Unknown/REASON_STREAM_LOST, never idle.
Activity updates use the same transactional Session versions and authorized publication path.

## HarnessHost activity observation

Each Dispatcher replica runs a HostActivityObserver independently of delivery workers. Environment
inventory events and committed Session versions identify exact Environment UIDs with hosted Sessions.
Listener reconnect rescans committed rows. A PostgreSQL `session_activity_watch` lease grants one
replica authoritative observation per Environment; contenders retry at its database-reported expiry.
Replica loss permits takeover after expiry. Lease renewal failure cancels the stream.

The observer requires exactly one `x-agentplane-harness-host-session-version: 1` response header
before decoding the first frame. Older Runtimes, missing/duplicate headers and unsupported versions
read Unknown; they cannot be interpreted as an idle Session. Connections use the same exact Environment
routing and Sessions service SVID as native command delivery. No Environment restart is automatic.

Every connection starts a fresh snapshot. Upserts are buffered through each CaughtUp before being
stored verbatim as Observed. Missing Sessions remain Unknown. Stream loss publishes REASON_STREAM_LOST;
reconnect uses bounded backoff and a fresh snapshot. There is no host polling or resume token.
The forwarded stream ends when Environments' Runtime connection ends, fencing its incarnation.
Each stream additionally gets a UUID epoch: activity transactions lock and check both the live
PostgreSQL lease and its current epoch, so late callbacks cannot overwrite a newer stream.
Reads project Observed or CAUSE_SUSPENDED without a matching live lease/epoch as Unknown/REASON_STREAM_LOST, even
before takeover publishes the invalidation. Every stored activity update uses the existing
transactional Session versions and authorized WatchSessions publication.

EnvironmentDown is written only after an uncached exact-UID `GetEnvironment` confirms suspension
(operating mode suspended and stop stage `Stopped`) or deletion; the lease-fenced transaction repeats
that check. Unready, unreachable and absent cached objects never prove a stopped Environment.
Environment observations do not write activity for central Sessions, even when they share an executor Environment.

A suspended Environment keeps the observer lease while the inventory watches for lifecycle changes.
Lease renewal revalidates suspension with an uncached `GetEnvironment`; uncertainty ends the observation.
CAUSE_DELETED is permanent for the exact UID and survives observer loss.

Central observation reuses the same stream processing, wire-version guard, lease renewal and epoch
fencing. The existing `central_sampler` target supplies its connection and Sessions SVID. Its
singleton `central_sampler=true` row in `session_activity_watch` leases one sampler watch across all
Dispatcher replicas, independently of every executor Environment. Hosted rows
retain their unique Environment UID; exactly one key kind is present per row. A lost replica is replaced
after lease expiry, with a new epoch and full snapshot. The sampler admits the Sessions SVID and
filters snapshots to the service owner's Sessions. Only locally recorded central Sessions are
updated, and a central observation must carry the `central_sampler_v1` host variant. Central
Sessions never read EnvironmentDown, including when their executor is suspended or deleted. A lost
stream, incompatible wire shape, expired lease or stale epoch reads Unknown/REASON_STREAM_LOST. NULL remains
Unknown/REASON_NOT_YET_OBSERVED. Get, List and Watch publish the host's Session verbatim, preserving fields
from newer writers.
