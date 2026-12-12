# Session lifecycle: stopped and restartable Sessions

> Stop settlement and cleanup are not implemented. Status and dependencies live in the
> [task DAG](task_dag.md#session_and_inbox_lifetime--decide-session-and-inbox-lifetimes)
> (`SESSION_AND_INBOX_LIFETIME`). Implemented behavior is in the
> [Dispatcher SPEC](../session_dispatcher/dispatcher/SPEC.md#session-admission-state).

The operator, 2026-12-05 00:56 UTC: "I guess we should walk through the session state machine too -
there are more states to think about. For example "stopped but can be restarted, e.g. it's sandbox
hosted and its sandbox still exists - or centrally hosted and restartable; vs it is stopped and we do
not have capability to continue it bc e.g. sandbox is deleted"". Earlier that hour: "I've already
proposed having a state of a session where we retain it but don't allow further messages unless
restarted, and we iirc also unsub it" and "Generally the stopped state and restart should be possible
to do from the web ui".

The baseline in “Today” is devel `29712d2e`. On 2026-12-10 the operator chose Dispatcher-owned
archive state with `archived ⇒ closed`: archive closes admission, unarchive leaves it closed, and
reopen is explicit. [#23411](https://github.com/agentydragon/ducktape/pull/23411),
[#23418](https://github.com/agentydragon/ducktape/pull/23418), and
[#23424](https://github.com/agentydragon/ducktape/pull/23424) implement that change and its
cutover; they do not establish that execution has stopped or release claims and subscriptions.
This file proposes those remaining lifecycle changes.

## Today

### What is stored per Session

A Session has no single lifecycle field. Six independent facts describe it:

| Fact                 | Values                                                                                                              | Owner and field                               | Changes when                                                                                                                                                                                                |
| -------------------- | ------------------------------------------------------------------------------------------------------------------- | --------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Materialization      | `WAITING`, `IN_PROGRESS`, `ACCEPTED`, `FAILED`, `UNKNOWN`                                                           | Dispatcher, `session.state_value`             | The placement owner admits or rejects the opening. Sandbox deletion turns `WAITING` into `FAILED` and `IN_PROGRESS` into `UNKNOWN`.                                                                         |
| Required environment | `AVAILABLE`, `DELETED`                                                                                              | Dispatcher, `session.environment_deleted_at`  | `EndSandbox`, after the delivery reconcile confirms the exact Sandbox UID is gone. Permanent.                                                                                                               |
| Admission            | `OPEN`, `CLOSED`                                                                                                    | Dispatcher, `session.closed_at`               | `CloseSession` and `ReopenSession`, served to the App's service identity only.                                                                                                                              |
| Activity             | Observed HarnessHost Session; Unknown (`NOT_YET_OBSERVED`, `STREAM_LOST`); EnvironmentDown (`SUSPENDED`, `DELETED`) | Dispatcher, observed from HarnessHost watches | Observation, not intent. Central Sessions never read EnvironmentDown.                                                                                                                                       |
| Identity claim       | held or released                                                                                                    | PolicyService claim keyed by Session ID       | Registered by `CreateSession`; released after `EndSandbox`. The claim sync treats a Session as open while `environment_deleted_at IS NULL` ([`claims.go`](../session_dispatcher/internal/store/claims.go)). |
| Archived             | true or false                                                                                                       | App database, Thread metadata                 | App archive and unarchive. Archive is refused while a turn, a pending command or setup runs, or while activity is Unknown.                                                                                  |

Outside the Session row: the Sandbox (`operatingMode` Running or Suspended, `stopStage`, deletion),
the Runtime's per-incarnation seal (suspending a Sandbox seals its Sessions' journals; the next
incarnation reopens them), and Notification Service subscriptions (active, cancelled, expired).

### Reachable states

Admission and required environment are the two stored facts that gate work. All four combinations
are reachable:

```mermaid
stateDiagram-v2
    direction LR
    state "Open" as Open
    state "Closed" as Closed
    state "Open, environment deleted" as OpenGone
    state "Closed, environment deleted" as ClosedGone
    [*] --> Open: CreateSession
    Open --> Closed: CloseSession
    Closed --> Open: ReopenSession
    Open --> OpenGone: Sandbox deleted
    Closed --> ClosedGone: Sandbox deleted
    OpenGone --> ClosedGone: CloseSession
    ClosedGone --> OpenGone: ReopenSession
```

The thread's ⋮ menu offers "Close Session (stops the current turn)" and "Reopen Session"
([`conversation.tsx`](../app/frontend/sessions/conversation.tsx)). Archive is orthogonal to all four.

### What each state does

| Behavior               | Open                                 | Closed                                                                                          | Open, environment deleted                                                                  |
| ---------------------- | ------------------------------------ | ----------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| New commands           | Queued                               | `FAILED_PRECONDITION`                                                                           | `FAILED_PRECONDITION` (UID deletion fence)                                                 |
| Queued commands        | Delivered; may wake per `wakeOnSend` | Held with the `SESSION_CLOSED` blocker; cancellable; never wake                                 | Settled at deletion: unsent `FAILED`, possibly forwarded `UNKNOWN`                         |
| Current turn           | Runs                                 | Interrupted once (`close-abort:<session>:<turn>`) if activity shows it and the Sandbox is Ready | Sealed by the Runtime during deletion                                                      |
| Mailbox appends, acks  | Accepted                             | `FAILED_PRECONDITION`; reads and watches work                                                   | Accepted                                                                                   |
| Inbox notices          | Debounced `SubmitInput`              | None; announced after reopen                                                                    | None; entries wait unannounced (the notice scan skips these Sessions: a band-aid, for now) |
| Identity claim         | Held                                 | Held                                                                                            | Released                                                                                   |
| Provider subscriptions | Active                               | Active; each append is refused and recorded as `processing_error`, retried after 60 s           | Active; appends accepted                                                                   |

Three findings:

1. **Open with its environment deleted is incoherent.** It accepts mailbox appends it can never
   announce. The notice worker looped on them (the "mailbox notices unavailable; retrying" log) until a
   band-aid made the scan skip such Sessions
   ([`MAILBOX_NOTICE_DELETED_ENVIRONMENT`](task_dag.md#mailbox_notice_deleted_environment--remove-the-notice-scan-band-aid-at-the-root-fix)). Nothing closes a Session when its
   Sandbox is deleted ([`terminal.go`](../session_dispatcher/internal/store/terminal.go)).
2. **Close keeps the Identity claim.** Identity ownership
   [decision 4](identity_ownership.md#settled-operator-2026-11-30) says "Stopping a Session drops its
   claim on its Identity". The claim sync still counts every Session whose environment exists, and
   the SPEC's [Identity claims](../session_dispatcher/dispatcher/SPEC.md#identity-claims) section
   predates `CloseSession` ("The Dispatcher has no stop, close, delete or rebind operation").
3. **Reopen cannot restart anything new.** It clears `closed_at` and releases held commands. It does
   not check that the Session can continue, re-register a claim, or attach a new environment. Reopening
   a Session whose Sandbox is gone succeeds and does nothing useful.

## Proposed model

### One stored state; restartability derived

Make today's admission the user-facing lifecycle: **Open** and **Stopped** (today's `CLOSED`). Do not
store "stopped and cannot continue" as its own state. Derive it from facts the Session already has
([`STYLE.md`](../../STYLE.md) § SQLAlchemy, "Store facts, derive state"):

| Can continue   | Derived from                                                                                                                                                                                                                             | Restart                                                                                                      |
| -------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| Yes            | Hosted: the host Sandbox UID exists, running or suspended, and is not being deleted. Central V1: the executor Sandbox UID exists. Future central Sessions with zero or more attachments: always, since Agentplane owns the continuation. | Allowed                                                                                                      |
| After a rebind | The recorded Identity incarnation is gone, or the Sandbox now names another one.                                                                                                                                                         | Refused until the Session is rebound ([decision 4](identity_ownership.md#stopped-sessions))                  |
| No             | Hosted or central V1: the required environment is `DELETED`. Any placement: materialization `FAILED` (the owner rejected the opening).                                                                                                   | Refused with `FAILED_PRECONDITION` naming the cause. The Session stays readable: History, mailbox, receipts. |

The UI then shows "Stopped" with a Restart button, "Stopped, needs a live Identity", or "Stopped, its
Sandbox was deleted" with no Restart. Continuing the work elsewhere is a new Session UUID, not a
restart.

Why derived rather than a stored terminal state: "cannot continue" is a property of the placement,
not of the Session. A central Session on the planned attachment model survives losing an
environment, and a hosted one could continue if native state transfer is ever designed
([decision 4 there](session_environment_model.md#decisions-this-proposal-asks-for)). A stored `ENDED`
would duplicate `environment_deleted_at` and need a migration when either changes. No Sandbox UID is
required to derive it for a central Session.

```mermaid
stateDiagram-v2
    direction LR
    state "Open" as Open
    state "Stopped" as Stopped
    [*] --> Open: CreateSession
    Open --> Stopped: Stop, or its Sandbox is deleted
    Stopped --> Open: Restart, if it can continue
    Stopped --> [*]: explicit Session deletion (future)
```

### A deleted Sandbox stops its Sessions

`EndSandbox` also sets `closed_at` in the same transaction, for hosted and central V1 Sessions. This
removes the incoherent state for good. It holds whichever answer `SANDBOX_DELETE_OPEN_SESSIONS`
gets (block, confirm or cascade, below): after any of them no Session stays open on a deleted
Sandbox, and `EndSandbox` is the backstop for deletions that bypass EnvironmentService.

This removes the notice-scan band-aid in [`MAILBOX_NOTICE_DELETED_ENVIRONMENT`](task_dag.md#mailbox_notice_deleted_environment--remove-the-notice-scan-band-aid-at-the-root-fix): the scan already
skips closed Sessions. Sessions already open on a deleted Sandbox need a one-off close, in its own
data PR (or by hand from the thread menu: one staging Session looped on 2026-12-05, per #22045).
To the operator's "I suppose the existing pings might be just leftovers we would clean up as a one
off?": the existing ones yes, but a new Sandbox deletion would recreate the loop until deletion
stops its Sessions.

It changes one selected policy. [The lifetime decision](session_environment_model.md#decision-session-and-inbox-lifetimes-after-environment-deletion)
keeps subscriptions active and collects entries after the environment is deleted. A stopped Session
refuses appends, so collection stops. The operator asked on 2026-11-21 to revisit stranded
notifications when the environment is permanently gone; question 2 settles what replaces it.

### Settle a close before releasing its Identity

A closed admission is a fence against **new Dispatcher work**, not evidence that execution has
stopped. A command can already be in delivery, and today's interrupt only targets a turn the live
activity observation shows. An unknown observation or a turn starting after that observation can
leave work running. Releasing the Identity claim on `closed_at` alone can therefore allow Identity
deletion while that work still uses it. Preserve the claim until a separate, durable close
settlement has proved the relevant execution and deliveries are fenced.

The implementation needs a per-close generation and a host-side Session fence: after the host
acknowledges that generation, neither an already-forwarded command nor a later host restart may
start work for it. Settle already-delivering commands with their actual outcome, stop or account
for the active turn, and preserve History and command receipts. Persist the settlement result so
restarts and multiple Dispatcher replicas cannot turn an unknown outcome into success. A host that
is unavailable or whose state is unknown leaves settlement pending. For a hosted Session, deletion
can establish settlement only when the relevant Runtime termination and journal-seal evidence is
actually confirmed. Central sampling executes separately from its executor Sandbox: deleting that
Sandbox alone does not prove an admitted sampling turn stopped. Closing one Session must not
suspend a shared Sandbox. The exact host RPC and durable representation belong in the
implementation design; an activity snapshot or a one-shot interrupt is not that fence.

Release the claim only after settlement. Reopening must confirm continuation is possible and
register the exact Identity incarnation before admitting work. Serialize release, reopen and
reconciliation across replicas and fence every completion to the close generation: a delayed release
from an older close must not remove the claim of a reopened Session. The existing in-process
`SessionClaims` gate does not serialize replicas. Its streaming synchronization can list before
PolicyService has acquired its fence, and an unconditional release keyed only by Session can remove
a later registration. Today's Sandbox-deletion cleanup releases all Session claims for that UID;
central turns require their own settlement proof before that release can be safe. If PolicyService
or the host is unavailable, retain the claim and expose pending or unknown cleanup rather than
asserting completion.

Acceptance: exercise a command forwarded before close that reaches the host after close, an
unknown or disconnected host, repeated close and reopen, deletion during close, process restart,
and concurrent reconcilers. Verify retained History and queued receipts, that other Sessions on
the same Sandbox still work, and that Identity deletion cannot pass while the old generation can
execute. Verify the host fence before allowing any claim-release PR to merge.

### Settle subscriptions independently

The intended subscription follow-up cancels active subscriptions on close and records what was
cancelled for the agent to read after a restart. A closed mailbox currently rejects ordinary
appends, so this needs a narrowly authorized lifecycle notice and a durable retry path. Existing
inbox entries remain readable; do not cancel the underlying Action or discard source evidence.

Subscription creation and close live in different databases. A single `GetSession` before
creation does not prevent close racing a later subscription insert. Reconciliation must converge
for subscriptions created concurrently with close, retry after service restart and watch loss, and
use close generations so delayed cleanup cannot cancel a new subscription after reopen. Preserve
idempotent retries of an already-created subscription. Acceptance covers creation racing close,
close/reopen/close, duplicate notices, Notification or Dispatcher outage, and the post-restart
notice and resubscription workflow. No active subscription from the closed generation may remain
after settlement; until then the UI must not present subscription cleanup as complete.

### Stop and Restart

**Stop** (today's Close Session, from the thread menu):

1. Close admission and hold the queue (implemented).
2. Interrupt the turn the activity shows (implemented).
3. Settle execution and delivery, then release the Identity claim (not implemented).
4. Settle subscription cancellation and the restart notice (not implemented).

Stop does not suspend the Sandbox: other Sessions can share it, and idle suspend works as today.

**Restart** (today's Reopen Session):

1. Refuse unless the Session can continue (table above).
2. Register the Identity claim before reopening, as `CreateSession` does before committing; a dead
   incarnation refuses the restart.
3. Reopen admission: held commands and notices resume in order (implemented). A suspended host wakes
   only through the existing wake policy when the first held command or notice is delivered.

Naming: the UI says Stop and Restart; renaming `CloseSession`/`ReopenSession` and `ADMISSION_CLOSED`
to match is a detail for the build PR.

## Decisions and open questions

Open questions are asked one at a time. Each has a suggested default.

### 1. Is "cannot continue" derived or stored?

- **A, suggested.** One Stopped state; restartability derived as above.
- **B.** A separate stored terminal state (for example `ENDED`), written when continuation is lost.
  Explicit in lists and filters, but duplicates the environment fact and must be undone if a future
  placement can continue.

### 2. What does Stop do to subscriptions?

The operator's candidate, 2026-12-05 00:52 UTC: "enqueue a message to the effect of "hey you are
being stopped, this removes your active subscriptions, which are those: ... - if/when you get
restarted make sure you reconnect and reread their state and resub to them if you care about them"".

- **A, suggested: the operator's candidate.** Stop cancels the Session's active subscriptions and
  leaves one mailbox entry listing them, read after a restart. Nothing accumulates for a Session that
  stays stopped.
- **B.** Keep subscriptions and collect entries while stopped. Needs a stopped mailbox to accept
  appends, and a Session stopped for good collects forever.
- **C.** Pause subscriptions and resume them on restart. Notification Service would need a paused
  state and a catch-up read per source.

Shape suggested for A, keeping today's dependency direction (Notification Service calls the
Dispatcher, not the reverse, and stays optional):

- Notification Service watches Sessions (`WatchSessions`) and, on Stopped, cancels that Session's
  active subscriptions with a recorded reason (`session_stopped`). Today `CancelSubscription` serves
  only the owning Identity, so this is a new service-side path.
- It then appends one lifecycle entry listing them. A stopped mailbox refuses appends today, so the
  Dispatcher admits exactly this entry kind from the Notification Service SVID while stopped.
- `CreateSubscription` refuses a stopped Session (it already reads `GetSession`). Acceptance: no
  active subscription remains once the cancel settles, including one created concurrently with Stop.
- A managed agent's reconciler recreates its required subscriptions after Restart (question 4).

### 3. How does archive relate to Stopped?

The operator chose **archive implies closed admission**, with the archive flag in Dispatcher.
Unarchive changes visibility but leaves admission closed; an explicit reopen is required.
An archived Session can still have cleanup pending, because admission closure is not proof of
execution settlement. The [migration PR](https://github.com/agentydragon/ducktape/pull/23418) includes a cutover
runbook to preserve old flags and History while moving ownership.

### 4. Stop and start versus Crossplane reconciliation

The operator: "Stopping / starting state and xpln reconciliation. I guess we might wanna think about
that too". Declared through `crossplane-provider-agentplane` today: Identity, PolicySet,
PolicyBinding and Kubernetes account intent. Planned: a SandboxTemplate kind and probably an
Environment kind ([#22042](https://github.com/agentydragon/ducktape/pull/22042)). Declared Sessions
are the managed agents of [persistent agents](persistent_agents.md), whose reconciler restores
cancelled required subscriptions (option B there).

- **Identity.** Deleting a declared Identity is held by its finalizer while claims exist and retried
  with backoff. Stop releasing claims (Stop, step 3) lets that deletion finish once the
  Sessions are stopped. Today only Sandbox deletion releases them.
- **Environment kind.** If the declaration carried the run state, a suspend from the UI would be drift
  the provider reverts. Suggested: run state is operational, not declared. The declaration holds
  template, Identity and settings; suspend and resume stay EnvironmentService operations.
- **Managed agents.** A reconciler that restores subscriptions would undo a Stop. Options: (a) the
  declaration carries desired run state, and the UI refuses Stop on a managed Session; (b) operator
  Stop wins, the reconciler skips stopped Sessions and reports Stopped on the CR's status, and Restart
  resumes reconciliation, which resubscribes; (c) the reconciler restarts stopped Sessions.
  Suggested: (b), which matches "Operator stop and resource deletion win over reconciliation" in that
  plan.

### 5. Deleting a Sandbox with open Sessions

The operator: "it would be good to make it either impossible or hard to delete a sandbox while it
has open sessions", then "Or maybe deleting it should cascade? Idk. Tbd. It might be a similar question
to identities." Options are recorded on [`SANDBOX_DELETE_OPEN_SESSIONS`](task_dag.md#sandbox_delete_open_sessions--what-deleting-a-sandbox-does-to-its-open-sessions): block, confirm,
cascade. That node decides it together with Identity deletion in `RECORD_COLOCATION_DESIGN`.

Two facts bear on it. The App offers Delete only for a suspended Sandbox
([`lifecycle.tsx`](../app/frontend/sandboxes/lifecycle.tsx)), and suspension seals every Session at
the Runtime, so a UI delete never cuts a running turn; the question is about admission and bindings.
Environments already asks the Dispatcher before an Identity change
([settled 2026-11-30](identity_ownership.md#where-each-check-runs)); a block check can reuse that call,
with the same non-atomic window. Under any option, `EndSandbox` stopping Sessions is the backstop. A
declared Environment under block behaves like a declared Identity under claims: Git removal stays
pending until its Sessions are stopped.

### 6. Who may Stop and Restart?

Today only the App's service identity. Suggested: keep it so; extending to `session_delegation` or the
agent CLI for an agent's own child Sessions is a later question.

## Out of scope

- **Explicit Session deletion** ("There would be probably more to wire up if we do a proper session
  _deletion_ beyond that"). Stopped is the natural precondition: delete only a stopped Session. The
  draft is [#15436](https://github.com/agentydragon/ducktape/pull/15436).
- **Changing a Session's Identity** ([identity ownership OPEN](identity_ownership.md#open)).
- **Central Sessions without an environment** (`CENTRAL_SESSION_WITHOUT_ENVIRONMENT`). The model above
  needs no Sandbox UID for them.

## Slices once decided

1. Add and verify the host-side close fence and durable settlement. Then release the Identity claim
   and re-register it on reopen, with cross-replica generation fencing; update the claims SPEC.
2. `EndSandbox` closes admission; a separate data PR closes Sessions already open on a deleted Sandbox.
3. Subscriptions on Stop (question 2).
4. Restart refuses a Session that cannot continue; the UI shows Stop, Restart and the derived reason.
