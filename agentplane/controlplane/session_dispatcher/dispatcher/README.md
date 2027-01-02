# Session Dispatcher

The durable command queue is the Dispatcher role of the
[Sessions binary](../README.md). The Go integration app and GitHub Observer use the
Session Dispatcher gRPC contract; the stable `controlplane` Service maps port `8080` to the binary's
shared TLS listener. The credential-holding Environment relay reaches that same listener through
central-proxy CONNECT and presents its Runner SVID. Dispatcher methods retain their caller rules,
exact service grants and typed delegation policy. EnvironmentService has its own listener. The worker
delivers through the standalone Runtime Gateway once the exact Environment is ready, with a
per-Session PostgreSQL delivery lease.

[Queue recovery](queue_recovery_integration_test.go) uses two authenticated Dispatcher replicas and PostgreSQL.
The [K3s Dispatcher tests](../../../system_tests/README.md#dispatcher-queue-and-replicas) cover Runtime admission,
Pod replacement, and wake with deployed services.

## Contract

- **One RPC per command**: `SubmitInput`, `ChangeModel`, `ChangeReasoningEffort`, and `InterruptTurn`.
  `CreateSession`, `GetSession`, and `ListSessions` create and read logical Session records; the
  other Session RPCs operate on them. `GetDispatch`, `BatchGetDispatches`, `ListSessionDispatches`,
  `WatchDispatches`, and `CancelDispatch` read or cancel command receipts
  ([proto](../api/session_dispatcher.proto)). Commands name the Session; Dispatcher resolves its placement.
  `command_id` is the idempotency key across every command RPC.
- **Watching**: `WatchDispatches` sends current Dispatch rows in scope,
  ordered by version, then a `CaughtUp` checkpoint. It replays versions after the request's opaque,
  filter-bound `resume_token`; every response carries a token, and `CaughtUp` may recur after later
  changes. A checkpoint advances even when a change is outside the filter. Tokens carry no caller
  identity, so every request is authorized normally. Reusing a token with a different filter returns
  `INVALID_ARGUMENT`. A watch
  selects one Session ID or Environment UID. `DispatchFilter.command_ids` (up to `dispatch_limits.filter_commands`, default 1000) narrows either
  scope to those commands. `GetDispatch` and `WatchDispatches` read current rows.
  The App persists a cursor with its applied local receipts; `session_client` carries one in the input
  observation token.
- **Browser access**: the app serves an authenticated HTTP/JSON facade and calls the Dispatcher over native gRPC.
- **Delivery states** say where a command is: `DELIVERY_STATE_QUEUED_IN_DISPATCHER`,
  `DELIVERY_STATE_DELIVERING_TO_RUNNER`, `DELIVERY_STATE_RUNNER_ADMITTED`,
  `DELIVERY_STATE_FAILED`, `DELIVERY_STATE_CANCELLED_IN_DISPATCHER`, and
  `DELIVERY_STATE_UNKNOWN` (an unconfirmed effect or a deleted Environment's command).
  The `reason` describes queue or terminal state; `delivery_blocker` and `wake_assessment` separately
  expose the current environment blocker and latest typed wake observation. A denied or disabled wake
  leaves delivery queued.
- **Order**: commands, including `InterruptTurn`, are delivered first in, first out per Session.
  The Runtime checks the interrupt’s exact target at admission; it never interrupts a successor turn.
  A delayed or uncertain delivery follows the same receipt and recovery rules as other commands.
- **Creating a Session**: `CreateSession` durably commits the logical Session using the caller-minted
  canonical lowercase UUID `session_id` and returns a minimal `Session` resource. Its `placement`
  and `placement_generation` describe the checked attachment without exposing instructions.
  The creation spec retains the initial target for idempotent retries. `status` reports owner materialization, not harness readiness
  ([contract](SPEC.md#session-resource)).
  `environment_hosted.environment_uid` selects the native Claude/Codex host.
  New Central Sampler Sessions use `central_sampler_v1: {}` with no fixed executor, setup script,
  or working directory. Existing fixed-executor placements remain readable and usable.
  For native placement, Dispatcher reads the live Environment by UID. A same-name replacement cannot satisfy the
  request. A missing UID in live inventory returns `NOT_FOUND`.
  An exact retry uses retained Session-read authority and returns the same Session without reading live
  Environment or execution-account inventory. It compares the same immutable placement, exact target, spec and
  optional `setup_script` as transactional creation; a mismatch is `ALREADY_EXISTS` only for an authorized
  caller. Unauthorized retries return `NOT_FOUND` before comparing the request. A retry never updates
  attribution, binds an identity, wakes, requeues or materializes work, including failed or uncertain
  Sessions. If the row has been cleaned up, ordinary fresh-admission checks apply; the retry is not evidence
  that it still exists. Once the Environment is `Ready` the placement owner's `CreateSession` receives
  the logical Session before any of its commands; a central sampler Session bypasses executor
  readiness. The separate streaming `Executor.OpenSession` handshake opens an execution connection
  when needed; it is not the logical Session creation call. A
  matching runner retry returns its durable Session reservation; native preparation waits for work.
  A reservation does not assert a running harness; `ALREADY_EXISTS` means a requested spec or
  setup conflicts, which the Dispatcher records as failed Session materialization.
  Native creation rejection and unconfirmed owner outcomes fence dependent queued commands; see
  [the outcome contract](SPEC.md#opening-outcomes-and-dependent-commands).
  Session records follow the deletion and retention rules below.
- **Discovering Sessions**: `ListSessions` returns one bounded
  page of current Session records, including waiting and failed materialization before
  any Runtime or History record exists. It uses the same retained-owner read scope as
  `GetSession`, without contacting a live environment or History. `limit` defaults to 50 and
  is capped at 100; `page_token` continues in ascending Session UUID order. A cursor grants no
  authority. Pages are current reads, not a frozen snapshot: concurrent creation before the cursor
  is seen on a fresh listing. Session rows remain after Environment deletion. This includes today's
  environment-bound central Sessions without defining environment-free
  central Sessions. The CLI exposes it as `agentplane rpc sessions ListSessions '{"limit":50}'`;
  `agentplane rpc sessions CreateSession @create.json` creates one. Supply
  `{"sessionId":"SESSION_UUID","identityUid":"IDENTITY_UID","spec":{}}` with the intended placement and Session settings in `spec`. The `sessions/GetSession` Action reads this
  record alone; the Session's independent History summary answers through `history/GetSessionSummary`.
- **Session options**: The operator can supply typed options on creation and read them on the Session record.
  The App and approved `sessions/UpdateSessionOptions` Actions acting as a Sessions admin operator
  may update existing options. The mutable `mid_request_input` applies at the next central Sampler
  request. An empty mask is a no-op.
- **Watching Sessions**: `WatchSessions` streams the same authorized records, including Sessions
  History has not recorded, then `CaughtUp` and changed current records. Its opaque `resume_token`
  binds the version to the effective read scope; another scope is `INVALID_ARGUMENT`. Retained
  rows allow tokens to resume without expiry. A PostgreSQL listener reconnect replays a full
  snapshot. The generated JSON route is `GET /v1/sessions:watch`; see the
  [watch contract](SPEC.md#session-watch). Materialization and required-Environment state do not
  assert running or idle status.
- **Caller authority**: live workload Identity SVIDs retain exact Identity ownership checks; configured
  service SVIDs carry the separate component role. Typed service delegation preserves the effective
  Identity independently of its service actor. Kubernetes bearers grant no admission. Historical
  attribution remains readable, and retries never rewrite it.
- **Create before Ready**: configured component callers preserve existing admission and deferred
  execution-Identity binding behavior. Delivery still rechecks the live target and exact ownership;
  receiver retirement does not adopt unowned rows or change attachment cardinality.
- **Queue**: no TTL; at most `max_queued_per_session` queued commands per Session, then
  `RESOURCE_EXHAUSTED`. A command for an Environment that does not exist is refused `NOT_FOUND` and stores nothing.
- **Mailbox**: each Session has one mailbox, created with it, holding provider events and direct
  messages under one gapless cursor. Appends are for Dispatcher service callers; reads, watches and
  acknowledgements follow Session owner scope. A direct message is limited to
  `mailbox_message_body_limit_bytes`, and one sender Identity may hold at most
  `unacknowledged_mailbox_messages_per_sender` unacknowledged messages (`RESOURCE_EXHAUSTED`).
- **[Session admission](SPEC.md#session-admission-state)** governs who may close, reopen, archive
  and unarchive a Session. Closing holds queued commands, stops new work and interrupts the visible
  turn. Reopening resumes the held commands in order.
- **Messages**: an Identity workload sends to a Session's mailbox as itself, with the sender and its Environment
  taken from its credential. A Session takes messages from its own Identity without a grant; any other Identity
  needs a [Session grant](../../../policy/client/sessionaccess/README.md) with `send_inbox_message` on the Session's execution
  Identity. Revoking a grant never withdraws an accepted message. A service caller cannot send messages.
  Under the mailbox lock, a retry by sender UID and key returns the original attribution even
  from another Environment. No live lookup is needed to recover the receipt.
- **Inbox notices**: each class has a quiet window from its newest unannounced entry.
  Only explicit `BATCHING_CLASS_BATCHABLE` observations use `mailbox_notice_batchable_quiet`;
  other entries use `mailbox_notice_quiet`. The first delivery fixes the class. Each class
  caps the wait from its own oldest pending entry using `mailbox_notice_batchable_max_wait`
  or `mailbox_notice_max_wait` respectively. At the earliest class deadline the Dispatcher
  queues one `SubmitInput` naming the
  unacknowledged entries (`covered` advances in the same transaction). It is an ordinary command from the
  Dispatcher's own service identity, so wake follows `wakeOnSend` and Environments' `wake_service_callers`. The next
  notice waits until the previous one is runner-admitted, failed, cancelled or unknown; harness
  confirmation is not tracked.
  `WatchMailboxStatus` streams the mailbox counters and the latest notice with its delivery state and why the next
  one waits (debounce, previous notice in flight, or due); entries come from `FollowMailbox`.
- **Environment deletion** leaves Session admission unchanged. Check
  [reachable states](SPEC.md#reachable-states) before closing a detached
  Session. Eligible native Sessions keep unattempted input in order.
  [Settlement](SPEC.md#possible-command-forwarding-and-deletion-outcomes)
  preserves receipts and distinguishes known failure from possible forwarding.
- **Deletion admission fence**: cleanup retains an exact-UID tombstone in Dispatcher PostgreSQL.
  Later Session creation requests and queued commands cannot recreate deleted state, even from
  another replica's stale inventory. Admissions that commit before cleanup are included in cleanup.
  This starts at Dispatcher cleanup, not the Kubernetes deletion instant; see
  [the deletion contract](SPEC.md#deletion-admission-fence).
- **Retention**: accepted commands and their delivery outcomes stay with their Session across Environment deletion.
- **Delivery leases**: each head step acquires its Session's PostgreSQL lease before wake or
  materialization, renews it while the step runs, and releases it after settlement or a persisted
  deferral. The database clock decides expiry; each acquisition has a fresh holder UUID. Every
  worker write locks and checks that live token. A successor requeues only that Session's
  in-flight work and preserves `delivery_attempted` and command IDs. The lease key needs no
  Environment. Current Session creation still requires an Environment.
  No replica owns an Environment or queue. Environment deletion serializes with
  worker attempts and settlements through the deletion advisory lock and Session lease rows.
  Why a Session key and a timed lease: [decision record](../docs/adr_session_delivery_lease.md).
- **Runner statuses**: `ABORTED` (quiescing) returns the command to the queue until the Environment has a new
  incarnation; `UNAVAILABLE` and deadline retry with backoff;
  other command errors are `FAILED` with the runner's status. The runner deduplicates redelivery on `command_id`.
  Native Session materialization uses the separate outcome contract above; an arbitrary error is not
  proof of rejection.
- **Automatic wake**: `wakeOnSend` opts an Environment into wake attempts; it is not a permission grant.
  Each automatic attempt calls `WakeEnvironment`, where Environments checks the live target UID and
  expected generation and the row's retained caller or a configured service broker. Action-attributed
  rows request as their Actions service actor; the effective Identity remains stored for Session
  authority. Admission-time eligibility does not grant wake authority. A `SuspendedBy=Requested`
  stop stays sticky for ordinary sends and automatic wakes. Interrupts follow the same wake rules as
  other queued commands.

  Each queued Dispatch and pending Session creation stores a typed `delivery_blocker` and `wake_assessment`.
  The receipt remains `QUEUED_IN_DISPATCHER` through disabled, denied, rate-limited, failed and
  uncertain wake outcomes; those observations never become command failures. `observed_at`, target
  generation, optional retry time and structured status details describe the latest decision. A
  rate-limited result is retried at its shared-budget `retry_at`. After an uncertain wake, the worker
  waits for a newer Environment generation before retrying. A replica may still see an older generation.
  A failed `WakeEnvironment` call is a failed assessment, retried with backoff: Environments writes
  only at the expected generation, so a repeat cannot wake twice.
  The deployment sets `wake_budget.attempts_per_caller` to 10 distinct guarded wake generations
  per caller in a rolling `wake_budget.window` of 60 seconds. The reservation precedes Environments' decision, so a denied attempt
  spends its generation's reservation. Identities use their
  namespace/name/UID and services use their SPIFFE ID; every reservation
  is scoped by target Environment UID and generation. Retries of a generation reuse its reservation. After a successful wake
  request, delivery waits for the Environment to become `Ready`; if it remains unready for
  `wake_budget.deadline` (ten minutes in staging),
  the existing queue deadline fails the work with the current Ready condition details. A central
  sampler Session bypasses execution-Environment readiness and wake so its input remains deliverable
  while the execution environment is suspended.

Keep replicas on the same policy: during
a change each applies its own limits to the shared rows, and a shorter window can prune attempts
that a longer window would still count. A changed deadline applies to pending wakes from their
original request time.

Delivery enqueues the affected Session on a committed command or Session change (keyed PostgreSQL
`NOTIFY`), an Environment inventory event, or a per-Session retry deadline. Startup and listener reconnect
resync pending and in-flight Sessions; there is no periodic delivery rescan. A held lease schedules
that Session at expiry; transient claim errors use exponential backoff. Active steps renew their
Session lease every ten seconds; a lease lasts thirty seconds. See the
[recovery contract](SPEC.md#delivery-scheduling-and-recovery).

## Deviations and gaps

- A Dispatcher admission proves only that the Runner journaled the command. History owns command outcomes,
  including its separate `no_op` outcome.
- Environment Pods keep their proxy-only egress. The relay reaches the shared TLS gRPC listener through
  central CONNECT and authenticates with its Runner SVID. Managed Environments omit a CLI bearer
  credential for Sessions; Dispatcher applies its method grants to the authenticated caller.

The detailed delivery and transport contract is in [SPEC.md](SPEC.md).

## Running

Build the serving binary at `//agentplane/controlplane/cmd:control-plane` or the
Sessions image at `//agentplane/controlplane/cmd:image`. See the
[Sessions settings](../README.md#source-and-tests) for TLS and caller grants. The binary uses
`AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL` to apply the embedded Goose migrations before
opening the listener. Run the same binary with `--migrate-only` for explicit fixture or
maintenance use. The startup probe waits for initialization before `grpc.health.v1` readiness.

Automatic wake execution and its budget contract live in [`wake`](wake/manager.go): the shared store
charges the requester when the guarded generation write commits. Separate stores reserve
before calling `WakeEnvironment`. Both paths apply the
[`lifecycle` policy](../../environments/lifecycle/SPEC.md) and write only at the expected generation.
Environments owns explicit resume, which reserves no budget. An uncertain outcome is never replayed.
