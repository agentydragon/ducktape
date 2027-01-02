# Sampler contract

## HarnessHost

The authenticated sampler listener serves `agentplane.harness_host.HarnessHost` and
`SamplerAdminService`. Creation and the four commands use the same admission, immutable configuration,
service owner, command idempotency and turn fencing. HarnessHost creation takes `session_id`, `spec`, `setup_script`, and
`execution_identity`.

`ListSessions` and `WatchSessions` send the shared Session status version in initial metadata and
expose only the admitted service owner's Sessions. Each
`agentplane.harness_host.Session` has the `central_sampler_v1` host case, the currently driven turn
and admitted commands that have not been applied to the loop. The active command is excluded from
that count even while its durable run outcome remains accepted. Setup is the script on the executor,
or `NOT_REQUIRED` without a script. Failed/interrupted setup explains its own permanent refusal.
Other blocked Sessions carry a typed cause: pending or unresolved intent, then a cell with no live
host, then a process without a terminal result, then unconfirmed effects. The same cause builder
produces the retained recovery prose; `detail` retains the driver error and recovery explanation for
the operator.

A watch subscribes to `central_sampler_activity` before taking its consistent database snapshot.
Postgres triggers wake it on changes to Session status, queue membership and possible blocking
causes. Notifications identify affected Sessions. The watch batches distinct IDs and rereads only
those rows in a fresh owner-scoped snapshot. Notifications during that read form the next batch.
Streaming text alone wakes History export without making the watch reread the inventory.
It sends snapshot upserts and `CaughtUp` even for an empty snapshot. Later wakeups send
only changed upserts followed by `CaughtUp`; a wakeup with no visible changes sends nothing.
There is no database polling, event replay or resume token.
Reconnect starts a full snapshot. A removed Session or lost wakeup connection ends the stream so the
caller can reconcile a fresh snapshot. Idle streams periodically revalidate service admission without
reading Session rows, and slow sends are bounded by the RPC timeout.

## Identity and admission

`HarnessHost.CreateSession` binds a canonical public Session UUID
to a `SessionSpec` whose placement is `central_sampler_v1` with one `executor_environment_uid`.
The authenticated caller’s exact service SPIFFE ID is its owner key. The sampler builds its fixed
`EnvironmentDestination` from the placement's executor UID. Retained configurations
can carry an executor name, a legacy namespace and a matching owner. A retry compares the exact Environment and all
other admission fields without rewriting that original destination or its History journal pin.
The public creation request carries no executor destination or expected incarnation.
Its first fresh Executor `OpenSession` through Environments omits that precondition. Environments resolves the exact
Environment and verifies its current Runtime connection, binds the forwarded request to that
incarnation, and returns it in the first response. Before using the execution session, the sampler
atomically stores that verified incarnation and the execution-session ID under its owner lease.
All later calls fence on that incarnation. Retained legacy Session configurations keep their
existing executor and incarnation binding through a separate, wire-compatible stored configuration
message. Creation retries compare immutable configuration,
independently of changes to the stored incarnation. History announcements carry the derived
`EnvironmentDestination` and repeat the placement equality check. The
Dispatcher supplies the execution Identity named by the executor's Environment. The Sampler requires its
UID and retains the UID alone in the immutable configuration across retries and restarts. The authenticated sampler
actor remains the journal producer identity and is retained separately by History. History and
Executor connections verify the exact receiver service URI and present
`spiffe://agentplane/central-sampler` over mTLS. `identity_executor.tls.server_uri` must be
`spiffe://agentplane/session-dispatcher`, the Control Plane's server identity.
The Dispatcher uses its one configured central sampler target; callers select the V1 placement. Model and effort must be server-configured. HarnessHost RPCs require a verified client
service SVID with a grant for that exact RPC in `service_caller_methods`. The same rule applies to
`SamplerAdminService` compaction and recovery RPCs. The receiver does not use bearer tokens,
ServiceAccount admission or TokenReview. The admitted service SPIFFE ID is the owner key; it is
stored separately from account UIDs, and existing account-owned Sessions never become service-owned
implicitly. Session UUID knowledge grants no authority. Service admission requires verified client
TLS with the configured trust bundle and never falls back to bearer verification.

The sampler acts for that Identity under the [delegated authorization contract](../docs/delegated_authorization.md): it
authenticates as itself with its central sampler service SVID and holds no
agent key, and each History push names the retained Identity as effective caller and the Session as
provenance. LLM ingress receives the same typed proof when the connection selects
`auth.agentplane_ingress`; the deployed connection uses the central sampler
service SVID. Neither JavaScript nor tool arguments can name or override the typed delegation; History
refuses a push whose announced Identity, Session or journal kind differs from the envelope, and both
receivers refuse an Identity incarnation that no longer exists, as they refuse an Environment whose
Identity is gone. Direct Anthropic connections carry no delegation. The Sampler sends the retained Identity and Session provenance
on every Executor call, including stream opens and reconnects. The journal keeps the Session;
the wire scope carries the incarnation fence without attribution. Environments checks the live
Identity against the fixed Environment binding and supplies Identity attribution. A denial is final.

When the journal has live process handles, the Sampler resumes the retained native execution
session under the same Identity. It never replaces a session in response to an ownership
denial or replays a start to recover from it.

The [binding schema](migrations/00111_executor_binding.sql) keys a native session, shell and
incarnation fence by the Session's unique conversation and the Environment UID. A targeted
process references that same pair. A null process target belongs to the fixed-Environment
contract, whose binding stays on the conversation and stored Session configuration.

Reusing an identifier with a different payload conflicts. The integration app owns neither this
admission nor the continuation database.

## RPC listeners

`rpc` serves both application services with the sampler's verified workload-CA server SVID. The
separate plaintext `health_listen` listener defaults to `:8081` and serves only gRPC health, so
kubelet probes do not require TLS. There is no plaintext application RPC listener.

`SamplerAdminService` owns `RecoverSession` and `Compact`. They are not part of the Session Dispatcher delivery API. HarnessHost
owns Session creation, control and current status, including `ListSessions` and `WatchSessions`.

`spec.instructions` is the caller's briefing. Callers that expose an additive
`additional_instructions` parameter map it to this field; it never replaces Agentplane guidance.
At first durable creation, the Store composes the configured `platform_instructions`, the child
Session ID, then the caller briefing. It persists
that effective prompt separately from the raw creation request, which remains the idempotency key.
An exact duplicate create reuses the stored prompt even if the configured guide has changed; a new
Session receives the current guide. Provider and harness base instructions remain separate.

If `platform_instructions` is omitted, startup logs a warning and new Sessions get the caller-only
prompt; a configured guide must be nonempty. Only the operator controls this, never a Session's
opening request, and changing the guide affects only new Sessions.

Creating or briefing a Session does not start a provider turn. Optional setup may execute first, but
the first model turn starts only after an explicit `SubmitInput`.

`SubmitInput`, `ChangeModel`, `ChangeReasoningEffort` and `InterruptTurn` admit durable,
idempotent commands. An admission confirms persistence. History serves command and turn
evidence after export. `HarnessHost.ListSessions` provides persisted status without the executor
or History. Interrupts target the current turn and bypass ordinary
queued input while work is running. Compaction preserves standing instructions and opaque provider
continuation, replacing context transactionally with the compaction command outcome.
Each interrupt request also records its target turn. Completing or failing that turn settles its
requests atomically, so a late interrupt cannot cancel the next queued turn under the same owner.

Input submitted while an input turn runs steers that turn, as in Codex: at the next sampling step,
after the previous step's tool outputs and queued `notify()` outputs, the queued `SubmitInput`
commands at the head of the queue join the turn in admission order. Each becomes a user message in
the conversation, a `HarnessUserMessageConfirmed` with the active turn's ID and an `APPLIED`
command outcome, in one transaction, so it is recorded exactly once. A turn whose model just
answered continues instead of ending. Queued `ChangeModel` and `ChangeReasoningEffort` commands join at
the same step, in admission order with the input (see [model changes](#model-changes)), so the next
sampling request uses the new model and effort. An effort change joins only a step that samples again: when
the turn would end there, it applies after the turn, and commands behind it wait. Input admitted behind
another kind of command waits for a later turn, and a pending interrupt of the turn takes precedence. While the model waits on a running
`exec` or `wait` observation, queued input asks the host to yield it (`operation/yield`) so the cell
keeps running and the model reads the input at once; a model or effort change alone does not. As in Codex, `yield-observation` is offered as an
optional capability and used only when the host acknowledges it; otherwise the input waits for the
observation to return. During sampling, queued input (including an inbox notice) can cut the in-flight
request or end its retry wait. The turn stays open and reads the input before its next request. Model
and effort changes alone do not cut. A completed or buffered terminal response settles normally.
The cut attempt retains provider usage but publishes no partial output. The replacement step, including
its retries, cannot be cut by steering; new input waits for the next step. Codex keeps
`notify()` outputs and user input in one arrival-ordered queue; the sampler records a step's
`notify()` outputs before its steering input.

Dispatcher routes `SessionSpec.placement=central_sampler_v1` directly to a configured sampler. Its
native `HarnessHostClient` continues to serve wrapped Codex/Claude selected by
`environment_hosted.harness`. There is no central-to-native fallback. Initial open
requires a ready incarnation; later central commands do not wake or wait for executor readiness.
The executor Environment UID is fixed for the Session (V1 requires an exact executor environment). A verified new incarnation of that same Environment can be adopted at
execution-session initialization, including after suspend and resume.

The executor `OpenSession` initialization handshake has its own positive
`executor_initialize_timeout` setting, independent of `rpc_timeout`. The Code Mode host binding does not depend on executor reachability:
attaching the JavaScript host does not open an executor stream. The sampler lazily acquires or
resumes that stream when a command, patch, configured setup script, or other executor RPC needs it.
Workspace creation is likewise deferred until `exec_command`, `apply_patch`, or configured setup
needs the working directory. Restoring live process handles retains their exact native session ID;
a new executor binding with no live remote handles may start a fresh native session. Live JS cells
alone do not require a native executor session.

The deployment rolls sampler replicas when the public trust ConfigMap changes so new
processes load the new roots. Rollout uses the normal bounded drain and ownership
reconciliation described below; an in-flight provider request may be interrupted.

Provider requests have independent `provider_response_header_timeout` and
`provider_idle_timeout` budgets. The header budget
covers request transmission through response headers; each model route may override this budget with
`response_header_timeout`. The selected budget also extends that attempt's initial lease. The
header budget preserves the connection's configured
transport and TLS behavior. The semantic-idle budget bounds provider silence: time the sampler
waits on the stream for the next semantic event. It starts after the response head is durably
recorded and stops while any provider evidence is being written, so a slow store never counts as a
silent provider, cancels a healthy stream or aborts its own write; each write is bounded by the
store's operation timeout (`database_operation_timeout`) instead. Recording a validated semantic event
starts a fresh window: nonempty content,
function-argument, and custom-tool-input deltas; first valid item-added/item-done transitions for a
real item identity; and valid message start or finish transitions. SSE comments, keep-alives, ping
events, empty deltas, duplicate item transitions and unknown event types do not. Sampling and
compaction use the same budgets. A turn has no elapsed deadline while it keeps making progress.

An attempted executor-session initialization or reconnect is recorded as its own intent. If it fails,
the requested nested operation is returned as a catchable JavaScript tool error when it was not
dispatched; an unknown initialization result remains unknown in the journal. It does not by itself
block the Session or poison the Code Mode host binding. A later explicit executor tool call may
open a new empty native session if no ID was retained, or retry a resume if one was retained. An
uncertain first open may leave an empty native session until Codex's normal 30-second
detached-session expiry; no requested command was sent by that failed call. Within the same incarnation, a retained native session ID must be resumed exactly. The sampler never substitutes a fresh native session for a failed or ambiguous
resume. Within one incarnation, fresh-session substitution is allowed only after the
documented definitive-loss rejection and complete native evidence are durably recorded; the
operation that found the lost session is not dispatched, affected process handles are abandoned,
and the model is notified before later operations can use the fresh session.

An authenticated Environments proxy may report `ExecutionEnvironmentFailure` after it verifies the exact
Environment UID and refuses a request before forwarding it. Scoped Runtime may report a local
readiness refusal before native dispatch. The catchable error is an `ExecutionFailure`
([`executor_intent.proto`](internal/executorintent/executor_intent.proto)) in protojson with proto
field names: for example `"environment_state": "STATE_SUSPENDED"` and
`"request_outcome": "OUTCOME_NOT_DISPATCHED"`. It never wakes, resumes, provisions or retries the operation.
The outer `remote_outcome` is `OUTCOME_NOT_DISPATCHED` for a refused process start. If a refused
`process/read` was observing a process started earlier, that process outcome is `OUTCOME_UNKNOWN`: the
handle is abandoned with its last sequence cursor and buffered output, while the nested read intent
records `request_outcome: OUTCOME_NOT_DISPATCHED`. A later model-requested operation may try again after
the environment is available; no current request is replayed and the JavaScript host remains
attached.

A typed `EnvironmentIncarnationChanged` detail from the authenticated Environments proxy or Runner permits the
sampler to adopt a new incarnation only when its Environment UID matches the fixed destination. The
new fence, retirement of old execution handles, and a model-visible notice commit atomically before
a fresh native session opens. The notice names the old/new incarnation and explains lost process
state and unknown unfinished outcomes. Buffered process output is retained and central JavaScript
cells and `store()` / `load()` values remain intact. Workspace preparation may continue into a new
command immediately; an operation using an old handle is rejected. Previously dispatched mutations
are never replayed. A plain error string, missing UID, foreign Environment UID or unavailable destination
does not authorize rebinding. Only one fresh open is attempted per call; if it fails, the durable
new fence allows a later explicit call to initialize there. Pending provider tool calls receive
the notice after their tool result and before the next model request.

Non-empty setup scripts (at most 65,536 UTF-8 bytes) execute once through the bound exec-server
with `/bin/sh -eu -c`, before any provider request or queued command. Setup stdout and stderr
retain separate byte streams and lifecycle events in History. A failed or interrupted setup blocks
continuation. A durable attempt marker prevents replay after restart, including an uncertain lost
completion acknowledgement. Successful setup is not repeated when later commands attach.

## Runtime and effects

Each sampler replica runs the provider loop and owns one lazy upstream Codex JavaScript host process.
The host starts when the first code-mode Session needs it and stays up until runtime shutdown or
host failure. It multiplexes logical Session IDs over one reader/writer, with globally allocated operation and
delegate IDs; each Session retains its own executor/delegate and process-handle namespace. Each
sampler Session has a stable upstream protocol-session ID across idle drivers and lease generations.
Protocol-session ownership is separate from the active owner and executor binding. Each code-mode
cell runs in a fresh V8 isolate/thread with no JavaScript globals shared across cells; provider
continuation stays in the sampler. Interrupting one Session does not stop the
shared process. A host failure fails pending work for every attached Session. Future opens can start
a new host. Uncertain executor effects are never replayed; unfinished provider sampling resumes
through the bounded attempt chain described below.

### Action tools

When `actions` is configured, each replica opens two watches shared across Session identities.
This assumes common tool visibility. `WatchActionGroups` selects executor kind, availability
and Actions across all groups. The sampler publishes a replacement only at `caught_up`,
then applies upserts by group key. `WatchExecutionProfiles` replaces the profile set on connect.
The two watches reconnect independently and retain their last complete views across outages.
A cell never waits for either stream. Before the group snapshot arrives, only native tools are
available. Discovery and invocation withhold an Action while any referenced profile is missing.
Submission always uses current server-side authorization.

The sampler exposes Action catalog entries as namespaced code-mode
`tools`. Their descriptions include the complete catalog input schemas in `ALL_TOOLS`. For a profiled
Action, the sampler offers only IDs in its advertised `allowed_profile_ids`.
The nested tool takes `{arguments, execution_profile_id}`. The
Action's original JSON input schema stays under `arguments`, and the selected profile ID is sent as
submission metadata. For reflected RPC tools, an omitted ID invokes the target directly as the
Session Identity. If the binding is unavailable, that call fails. Submitting through Actions
requires explicitly selecting the advertised service profile.
Unprofiled Actions keep their original raw input shape.

Profile descriptions give the model the profile's ID, mode, and server-provided description. A
`caller_identity` profile makes the Session's retained Identity incarnation the effective principal;
an `action_service` profile uses the Action Service's own service identity. Profile mode does not
determine the approval result: policy evaluation may include an exact `execution_profile_id`, and a
policy without that selector matches only unprofiled submissions. If no policy approves a request,
it waits for an operator decision.

The Go delegate handler submits each invocation under the exact Identity retained with its logical
Session. Neither JavaScript nor Action arguments supply that effective caller. The sampler
authenticates with its own service SVID and sends the shared typed Session delegation envelope;
this path needs no Environment, executor destination or environment lookup. Executor tools use the
configured Executor route and are only offered when an executor is bound.

A nested intent is committed before submission and supplies the Action idempotency key. For profiled
Actions, that intent retains the original typed wrapper and profile choice. Submission and receipt
lookup wait for a connection within their unary deadlines. A lost response is recovered by the same
key, never by resubmitting. If recovery cannot confirm a receipt, the live delegate records a tool
error and rejects the JavaScript call with the key and the unknown outcome. Action Service owns
execution retries. Its receipt carries the effective
profile snapshot, including its implicit choice for a sole allowed profile. Accepted receipt IDs and
keys remain in protocol evidence before waiting. The delegate awaits a terminal receipt
asynchronously, without an overall approval deadline, so other cells and tools continue while the
operator decides. Watches reconnect with the same receipt ID and reauthorize. Cancellation does not
cancel the Action or settle an unknown effect as completed. Terminal results use the same MCP
`CallToolResult` and typed `ExecutionError` ProtoJSON conversion as the MCP edge, including denied
and unknown outcomes.

### Session residency and work wakeups

A replica retains one authoritative database ownership lease for each Session whose JavaScript
state lives in its local host, including across idle turns. A lightweight local driver and lease
heartbeat remain resident until drain or actual ownership loss; an idle turn does not release or
move the lease. The lease token and generation fence owner writes and effects. The upstream
protocol-session ID and recorded host instance stay stable across ordinary idle turns and are
separate from lease generation. `max_live_sessions` limits concurrent active-execution slots; idle
resident Sessions and provider backoff do not consume those slots. Backoff retains the owner
heartbeat and any live host/handles; repeated work hints do not reserve capacity until the retry
is due. `store()` / `load()` values remain volatile and are not
restored after host loss.

Any replica may authenticate and durably admit a command. In the same database transaction as a
new admission, it emits a payloadless `NOTIFY` on `central_sampler_work`. The existing PostgreSQL
wakeups Hub listens on both `central_sampler_work` and `central_sampler_outbox`: the work channel
signals the runtime to query all pending work for Sessions whose lease tokens it holds locally,
including setup, accepted commands and live handles. The separate outbox channel wakes History
export. Notifications are only wakeups, not durable work or routing information. The committed
command row remains authoritative, and the two channels remain separate. An owner never receives
a command by direct replica or Pod RPC. Independently, a replica
may claim pending work only when the Session lease is unowned or expired.

Both work scans include accepted commands after the previous turn stopped, including a known
provider rejection. The conversation's stopped flag prevents further sampling for that turn;
it does not prevent processing newly admitted input. An idle Session with no pending work is not
selected. A blocked Session is excluded unless its recorded JavaScript host is not the scanning
runtime's, or nothing outside the sampler can still change its blocked work: setup finished, no
cell or process is live, and every unresolved intent is a provider sampling request. Either is selected so
that its new owner settles and unblocks it (see host loss below), the second even with no other
pending work. Admission and wakeups never clear a blocked Session or replay a rejected or uncertain
effect.

Reconciliation is level-triggered: the runtime subscribes before its initial ownership/work scan,
then work notifications and listener reconnects wake further scans of committed rows. Periodic
scans also read those rows, so missed or coalesced notifications do not strand work.

Pod CPU and memory limits are aggregate bounds for the Go service and the shared host, so container
exhaustion can interrupt all live Sessions. `store()` / `load()` values and live JavaScript cells
remain process memory and cannot be restored after host exit. Completed-cell outcomes and provider
continuation are checkpointed in PostgreSQL. The sampler abandons lost cells and records uncertain effects before
continuation. Executor operations whose transport outcome is unknown are settled as abandoned and
remain inspectable without blocking the JavaScript cell, model step, or Session. Model-facing `exec`
and `wait`, yielded process handles, stdin and external interrupts use the pinned upstream protocol.
For an ordinary step, the originating `exec` or `wait` result reports the outcome: a yield includes
the opaque cell ID, and completion, failure or termination is reported in the paired result.
`tools.exec_command` returns a running process's `session_id` to JavaScript for
`tools.write_stdin`; the cell can include that ID in its own output if the model needs it.
There is no separate inventory at startup, yield or settlement. See the recorded
[Codex rust-v0.162.1 yield/wait requests][codex-yield-wait].

[codex-yield-wait]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/tests/suite/code_mode.rs#L4812-L4964

If `process/read` loses its transport after observing output, its nested tool promise rejects with a
JSON `ExecutionFailure` rejection string containing the original failure, `remote_outcome: OUTCOME_UNKNOWN`,
`automatic_replay: false`, the last observed `after_seq` cursor (a protojson string), process and executor intent IDs,
where available, and a text view of at most 8 KiB of retained bytes plus an omission marker. Byte counts distinguish
bytes omitted by the retained head/tail buffer from bytes hidden only in the error view. The complete
retained bytes are base64 in `buffered.retained` of the `tool` result `BoundaryRecord` in History after export.
Correlate by process ID and the executor intent ID when available. The process remains abandoned and no exit is inferred. Other nested failures
retain their ordinary string messages unless Environments proxy or scoped Runtime supplies a typed,
pre-dispatch environment failure. That structured error includes `environment_state` and
`request_outcome`; a process/read error also retains the observed cursor and output. Large result records use the normal `record_id` and
`fragment_index` reassembly contract.

Code-mode request sends and execution-start acknowledgements use `rpc_timeout`.
`code_mode_max_yield_time` caps each requested JavaScript yield time; an observation reply has
that capped wait plus the RPC budget. The cap applies to both
execute and wait hints, before duration conversion. A timeout sends a best-effort cancellation
signal, but proves neither that the cell stopped nor that an external effect was absent. Recovery
retains the existing uncertainty and no-replay rules.

The pinned code-mode host V1 passes `delegate/response` errors to JavaScript as primitive strings:
the delegate response has a `message` field but no structured error or cause field. Catching code
must parse the JSON string for these fields; native `Error` properties require a host protocol change.

Process handles inherit upstream's detached retention limit: pinned Codex 0.171.0 retains a
disconnected native session for 30 seconds, then expires it and terminates processes still running
in that session. This is upstream behavior, not sampler or adapter persistence. The adapter's gRPC
`OpenSession` stream owns its local WebSocket connection to that Codex session; stream lifetime and
native-session lifetime are distinct. Closing the stream closes the WebSocket without issuing a
process-termination request.

`notify(value)` follows Codex: the host's `notification/delivered` acknowledgement is sent only after
the text is durably queued for the active turn; without one it is rejected as "no active turn", and
blank text is a no-op. Queued outputs follow the current step's tool outputs and precede the next
provider request, with Codex's 12,000-token middle truncation. Responses records them as extra
`custom_tool_call_output` items for the emitting freeform `exec` call. If compaction removed the
answered call from the active context, the sampler adds a notice there with the call and cell IDs
and retains the provider's normal asynchronous output in the full transcript. Outputs queued
after the last step are appended when the turn completes. An interrupted or effect-uncertain
turn discards them, as Codex does on abort.
**Deviation:** a failed turn also discards them, because its unresolved intent must precede any
later output. Boundary evidence records each output as `recorded` or `discarded`.

For routes configured with `exec_tool_encoding: EXEC_ENCODING_FREEFORM`, the model sees Codex's Code Mode Only
surface at the pinned version: freeform `exec` (Lark grammar,
optional `// @exec:` pragma with `yield_time_ms` and `max_output_tokens`) described by Codex's
template with a TypeScript declaration per nested tool, and function `wait` with Codex's schema
and defaults. Results carry Codex's status header and token-budget truncation. Deviations: the
`exec` description omits Codex's deferred-tool guidance and shared MCP TypeScript types until the
sampler has MCP/Action tools and tool search or deferred tools; `wait`
accepts only a live cell this Session recorded (rejected before dispatch rather than reported as a
missing cell), unknown or `null` tool arguments are rejected, and audio truncation estimates
tokens from data URL size rather than decoded duration.

### Provider continuation

A flat top-level `models` map allowlists public route IDs and reasoning efforts. Each entry binds a
named `connection`, explicit `provider_model`, `api` (`responses`, `anthropic_messages` or `chat_completions`) and
`exec_tool_encoding`. Connections declare a base URL and one `auth` method (`bearer`, `agentplane_ingress` or
`anthropic_api_key`). Bearer and Anthropic API key connections require exactly one inline credential
or rotating credential file. Agentplane ingress accepts that credential mode or, with `tls`, a
verified LLM ingress server and central sampler client SVID; SVID mode carries the same typed
Identity and Session delegation without an Authorization header. URLs cannot contain credentials,
query strings or fragments. Callers cannot select connections. Responses settings declare an
`api_dialect` (`RESPONSES_DIALECT_LITE` or `RESPONSES_DIALECT_STANDARD`) and may set `store: true` to send the Responses `store` field as
true. Stored routes may set `continuation: RESPONSES_CONTINUATION_PREVIOUS_RESPONSE`: a sampling request then
sends `previous_response_id` and only the items after the previous request's input and its response's output,
provided every other request field is unchanged. Compaction requests, the first request after a restart or lease
move, and any other request carry the full context. A continued request the provider refuses before streaming is
resent once in full within the same attempt. With `transport: RESPONSES_TRANSPORT_WEBSOCKET`, each sampling request
is one `response.create` frame on a Responses WebSocket that the resident Session keeps open. The Session reads the
socket between calls too, so it answers the provider's pings. `continuation` continues the socket's previous response
without `store`. The handshake carries the Session's attribution but no
step or attempt. A Session opens a socket on its first sampling request and replaces it after 50 minutes, after any
failure other than a refusal, or when the handshake would change; a new socket starts with a full request. A call that
ends early on a turn interrupt or a steering cut sends `response.interrupt` with `discard_partial_items`
and keeps the socket when the provider acknowledges it and ends the response within one second. The
next request then carries the full context. HTTP sampling cancels the request on a steering cut. A socket
that fails before the response starts after sitting idle gets one full resend on a new socket within the same
attempt. When the handshake fails, the request goes over HTTP in full. Compaction requests use HTTP. `store`,
`continuation` and `transport` do not affect model-change eligibility.
Anthropic settings declare native request features and require JSON exec. With `message_threads: true`, a full
sampling request also sends `thread: {type: create}` (beta `message-threads-2026-08-12`). The next request sends
`thread: {type: continue, previous_message_id}` with only the messages after the previous request's messages and its
response, and without `system` and `tools`, provided every field other than `messages` and `diagnostics` is unchanged.
Compaction requests, and every request whose history holds a compaction block, are sent in full without a thread, so a
Session stops threading after its first compaction. Refusals before streaming and model-change eligibility follow the
Responses continuation rules above. Unknown APIs, mixed API settings and invalid feature combinations are rejected.

The top-level startup failure log identifies the failed operation and error type. Settings
validation also reports the static setting field and rule. Raw parser, filesystem, database and
transport error text is omitted from that summary so configuration values and credentials cannot
leak through the top-level diagnostic.

### JSON exec tool encoding

JSON encoding exposes a single
function `exec`. Exactly one of `code` (execute JavaScript) or `cell_id` (resume a yielded cell)
is required; both accept optional `yield_time_ms` and `max_output_tokens`, and only the resume
variant accepts `terminate`. JSON source does not accept the native exec pragma. The adapter
validates arguments before dispatch and uses the same host operations, journal and recovery
rules as freeform calls. Configured calls are dispatched only when both their name and item type
match the selected route. A syntactically valid call using a name not exposed by that route is
retained in provider history and answered with the matching function or custom tool output and an
unsupported-call error; it is not dispatched, and the model may continue. Malformed call shapes,
unsupported output items, duplicate call IDs, and configured names used with the wrong item type
remain validation failures.

### Model changes

Model changes preserve the Session's API and current reasoning effort. Aliases for the same
connection, provider model, dialect, exec encoding and provider continuation settings remain
eligible.

A Session can switch between ChatGPT subscription Responses Lite models on the
same Agentplane ingress connection and tool encoding. Retained sampling and compaction requests
must match the endpoint, account, API and history projection. This evidence also covers removed
routes. A message queued after the switch uses the selected replacement. The sampler sends the active conversation window
unchanged, including any opaque compaction, and preserves the full transcript. The provider may
omit incompatible reasoning, as documented in
[OpenAI's Responses reasoning guide](https://developers.openai.com/api/docs/guides/reasoning#reasoning-item-removal-across-requests).

The top-level `context_compatibility_route_groups` map names groups of route IDs from `models`
(`group: {routes: [...]}`). Each route can appear at most once across the groups. Membership declares that each
model can consume the context windows produced by every other member, including retained
reasoning, tool calls and results, and compaction. All members must use one API shape.
Responses Lite and Standard count as distinct shapes. The sampler rejects a mixed group at startup.

Chat Completions, Responses and Anthropic Messages support switching between group members.
Both routes must share their connection, exec encoding and dialect or chat compaction settings.
Each recorded sampling and compaction request must also match the endpoint and history projection and come
from a compatible provider model; Chat Completions history is not exempt, since replayed reasoning text is model-specific. The ChatGPT subscription policy
above also recognizes historical subscription models. A subsequent input uses the replacement model
and the existing conversation window.

A switch applies only when every tool call has its result and no provider or executor intent is
unresolved. An idle Session must be settled at admission. A switch admitted while an input turn runs
waits in the queue and joins the turn at its next step: after the step's tool results are recorded,
before the next sampling request, which uses the replacement. That request sends the active window in
full, since the previous route's provider continuation does not carry over. A switch behind other
queued commands applies when the queue reaches it. Until then the Session can still sample on its
current model and on models named by earlier queued switches, so the target must accept their history
under the same rules. A switch that reaches the head of the queue while tool calls are still unresolved
fails.

An idle Session on a removed route can switch to a group member when every recorded request came from that group, under the
same checks; a Session with no recorded request cannot leave a removed route. Other route changes
require the original continuation contract. The sampler declines incompatible switches with
`FAILED_PRECONDITION`.
Anthropic requires matching Messages options and replays signed thinking and compaction blocks with the original system prompt and tools. The provider can omit unreadable thinking for the current turn. See [preserved thinking](https://platform.claude.com/docs/en/build-with-claude/preserved-thinking). Route contracts must remain fixed
for retained Sessions; changing a contract requires a new route ID. Model changes require the
target to allow the current effort; effort changes must be allowed by the current model.
Admission validates the projected model and effort after earlier queued commands under the
Session transaction lock.

Lite mode retains the Codex wire contract described below. Standard mode sends top-level `tools`,
omits the Lite header, `additional_tools`, private client metadata and `reasoning.context`, and
requests reasoning only when an effort is selected. The standard request adapter emits text-only
function results as strings, preserving multimodal content arrays and opaque provider items.
In standard mode or with JSON exec encoding, repeated `notify()` outputs for a completed call
become asynchronous developer messages identifying the original call, without modifying the
durable Codex transcript. In standard Responses mode, the sampler rejects explicit compaction at
admission and rejects automatic compaction settings at startup.

Streamed `response.output_item.done` items are authoritative for execution and
continuation, matching Codex. `response.completed.output` does not replace or supplement them
and is not retained: Antigravity through LiteLLM can rewrite reasoning and add terminal-only
messages, which only the proxy's trace keeps ([provider recording](../docs/adr_provider_recording.md)).

Each conversation is pinned to its API and retains its native items or messages. Protocol adapters own input rendering,
call/result pairing, completion, effort controls, and compaction. They derive generic tool invocations
with call IDs and native source-record ordinals; these execution decisions are not extra conversation
records. The shared runtime owns effect intents, execution, leases, interruption, and recovery.
A context entry can pair a native record with a sampler source. Environment records point to an
immutable update with the Session ID and the typed before and after values. Execution-handle
records point to an immutable snapshot with the conversation ID and the cells and processes
included in the notice. Submitted and steering user input reference their commands. Sampling
output, settled tool results, and compaction handoffs reference their sampler intents.
Records without a source have unknown origin.

The database keeps a conversation-scoped tool-call index with opaque byte IDs and one-based
absolute transcript ordinals. Tool outputs link to their own transcript records, so repeated
asynchronous output remains separate from the call's first result. Cell and nested execution
intents link to the originating model call and, once known, its cell handle under the same owner
generation. These links survive compaction without renumbering the original transcript. Provider
records remain the source for rendering and continuation; an output link does not authorize another
execution.

A retained item carries its source through compaction. Two native occurrences can reference the
same source, such as an environment diff in the transcript and a full rendering in the active
context. The projection on each entry identifies a diff or shortened user text. Provider requests
use the native payload. Current `notify()` output uses its existing tool-call and cell provenance.

The sampler can commit a result and the next intent together in either direction between a
provider and a connected code host. After the last tool output, it checks for queued input,
notifications, interrupts and recovery work under the conversation and Session locks. If any
are present, the host changed, or compaction may be due, it saves just the result and returns
to the turn loop. Input admitted after the check waits for the next step. The sampler only
sends a prepared request after commit and a fresh check of the owner and attempt leases.

The native API packages receive a provider-neutral evidence sink. Each
stream event and its derived History observations commit atomically before parsing continues;
evidence failure stops the stream without acknowledging the pending effect.
After the first projection commits, a drained HTTP stream buffer allows one read to overlap
a parsed batch write. The read stays in memory until the previous batch commits.
Only then can the parser consume it. If the write fails, the sampler cancels and joins the read
and discards any uncommitted bytes.
Each provider-evidence write also requires its sampling or compaction intent to remain the current
open intent under the owner fence, so late stream evidence from a settled or superseded intent is rejected.

Chat Completions streams one choice over `/v1/chat/completions` using JSON `exec`. A valid
`stop` or `tool_calls` followed by `[DONE]` commits the assembled assistant message.
Tool arguments must be complete JSON objects before any call can execute. The store retains
reasoning content when supplied and pairs each tool result with its native call ID. Later
notifications use system messages. The route uses the provider's default reasoning setting.
Image tool results become text notices.

A model route that supports compaction can set `auto_compact_tokens` alongside its API and provider
model. Before a new sample, the sampler compares the threshold to the last streamed usage total.
Newly appended input and tool results can exceed provider limits before another usage report.

A Chat Completions route with `chat_compaction` supports manual compaction.

The summarizer receives the full active context, including earlier handoffs, assistant messages,
reasoning and tool exchanges. The request reuses the system message and tool definitions, appends a
handoff instruction, disables tool choice and sets `max_tokens` for the response. A provider
context-limit failure or incomplete response leaves the active context intact.

The replacement carries recent authored user messages in chronological order, a fresh environment
baseline and one generated handoff. Earlier assistant messages, reasoning, tool calls and tool
results remain in History. The user budget `keep_recent_tokens` counts an estimated token per four
UTF-8 bytes plus five tokens of framing per message. Starting with the newest user message, the
sampler keeps whole messages while they fit. It can keep one older message with marked middle
truncation at UTF-8 boundaries. The minimum configured budget is nine tokens, enough for a marker
and framing. A partial message is omitted when the remaining budget cannot fit its marker. History
retains the complete authored text.

Chat environment notices and execution snapshots consume no authored-user budget. User messages
retain their source command identity at their new record positions. The origin records shortened
content as a truncated projection of that command. User-role records with absent or unrecognized
origin remain eligible, even when their content matches an environment notice.

The sampler compares serialized bytes for the whole candidate replacement and original active
context before committing it. It freezes the request body before dispatch and reuses it on retry.
Recovery rejects an in-flight summary prepared under a different retention or replacement policy.
Automatic compaction requires a settled context with material the replacement can discard.
A prior handoff alone does not trigger another compaction.

Each model with `chat_compaction` must configure `summary_prompt_template` and `replacement`.
Both Go text templates receive `.KeepRecentTokens`. The replacement template also receives
`.Summary` and must include it verbatim. Choose `CHAT_ROLE_ASSISTANT` or `CHAT_ROLE_USER` for `replacement.message_role`.

```yaml
auto_compact_tokens: 160000
chat_compaction:
  max_tokens: 8192
  keep_recent_tokens: 16000
  summary_prompt_template: |
    Write a handoff with the user’s goals, decisions, and open work.
    The continuation receives the same system instructions and tool definitions. Omit restatements of them.
  replacement:
    message_role: CHAT_ROLE_USER
    template: |
      <handoff>
      {{.Summary}}
      </handoff>
```

[Codex rust-v0.162.1 local compaction](https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/compact.rs).

Anthropic preserves signed thinking, redacted thinking and compaction content without translating
their fields.
Native text/thinking/tool observations reference the original event evidence. `message_stop` with
`end_turn` completes a turn; `tool_use` requires at least one complete object input. Eager JSON
fragments are observed but never executed before terminal validation. Errors, unsupported blocks,
inconsistent stop reasons and incomplete JSON cannot execute partial calls. A stream that ends
before `message_stop` is a transient truncated-stream failure.

Anthropic's stable `system` contains base and standing instructions. Environment and active-handle
changes append durable user context. Automatic prompt caching uses configured `5m` or `1h` TTL.
Cache diagnostics reference the immediately previous provider response in the active context,
including after restart; after a compaction, that is the compaction response. Native usage preserves cache counters and compaction
iterations. Context estimates include input, cache-creation, cache-read and output tokens.

With `per_message_effort`, the launch `output_config.effort` stays fixed. Applying an effort command
stores an inline `role: system`, empty-content output-config control, enabled with
`mid-conversation-output-config-2026-07-01`. Anthropic applies the new level from the next user message
with new input; a step that sends only tool results keeps the earlier level, so a change during a turn
takes effect at the turn's next steering input or at the next turn. Binding validation uses
`thinking-binding-controls-2026-08-01`. Strict `exec` schemas and `eager_input_streaming` are per-tool
settings; host-side XOR, type and numeric validation remains authoritative before dispatch.

Anthropic manual and automatic compaction use `compaction: {type: summarize}` and
`compact-2026-09-04`. The request uses the same model, system and tools as ordinary sampling.
The sampler compacts only a settled prefix, optionally retaining complete recent turns unchanged.
It never inserts a control between the summary and kept turns. A result must contain exactly one
nonempty signed compaction block and shrink serialized active context. A single transaction swaps
context and settles the command under the original-context/lease fence; original conversation and
History survive. Summarized effort stops applying at the provider, so restoration is deferred until
the first new user message after kept turns. The signed summary comes first, followed directly
by the retained turns. The current environment follows the retained turns without activating
the deferred effort. Background compaction and dynamic definitions are deferred.

Nested `exec_command` and `write_stdin` follow Codex 0.162.1 unified exec for one remote environment:
upstream schemas and result objects (`chunk_id`, `wall_time_seconds`,
`exit_code`, numeric `session_id`, `original_token_count`, `output`), yield bounds, `max_output_tokens`
truncation and the unified exec environment overlay. For nested tools and the setup script,
`executor_inherit` selects the executor variables to inherit (`all`, `core` or `none`).
The Sampler sets the Session's variables over them. The native backend applies the
[configured restrictions](../env/runtime/execution/SPEC.md#session-process-environment) last.
Commands run in the executor-reported shell, as
a login shell unless `login: false`; a requested `shell` must match it, and an executor that reports
none falls back to `/bin/sh`. Processes have no stdin pipe without `tty`; there a sole Ctrl-C
interrupts. Session numbers are random in upstream's range and unique among a conversation's
processes until their exit is reported. Argument and session errors reject the nested call in
JavaScript instead of failing the Session, as do exec-server rejections, which have no effect.

`exec_command` also accepts optional `expected_incarnation_uid`, supplied from authorized
environment/scope inspection when the caller needs a per-call fence. The sampler carries that UID
on session admission and each execution operation, so a stale value is rejected before workspace
or command dispatch. A same-Environment incarnation change is adopted only after a fresh authenticated
session open succeeds; old process and file handles are retired before the new binding can prepare
the workspace. The structured rejection returns the current UID only after the target has been
authorized. Omitting the argument preserves the existing verified same-Environment adoption behavior.
This UID fences the proxy-visible execution incarnation; it does not detect an executor-container
restart inside the same Pod, and native process/file handles remain bound to their original
execution session.

**Deviation:** `exec_command` omits upstream's approval parameters (`sandbox_permissions`,
`justification`, `prefix_rule`); Agentplane's Environment, egress and Action Service own those
boundaries, and sampler approvals are out of scope.

TODO: Revisit the approval parameters upstream `exec_command` includes if the sampler gains an
approval flow.

The provider boundary uses a small typed adapter for Codex Responses requests, streamed events,
terminal responses, items and content parts. The public OpenAI SDK types do not model Codex's
`additional_tools` input item or the private `remote_compaction_v2` request and response items, so
the sampler constructs those wire shapes directly. Buffered SSE framing retains events as raw
JSON. Provider-owned fields remain opaque on items and content parts; durable continuation
preserves image, audio, compaction and reasoning data and numeric precision. Response objects are
recorded as their [summary](../journal/responsesummary/summary.go), whose usage keeps numeric precision.
Provider requests ask for `reasoning.summary: "auto"`, as wrapped Codex does for Agentplane's model
routes; summary text streams to History as the reasoning item's text, its parts joined by newlines.
Compaction requests carry the same summary and context but no effort.

Responses Lite compaction sends the final `compaction_trigger` input item and the
`x-codex-beta-features: remote_compaction_v2` header to the sampler's ordinary Responses endpoint.
The completed stream must contain exactly one `compaction` item with nonempty opaque
`encrypted_content`. The item must be smaller in serialized bytes than the old active context.
The sampler preserves unknown fields and places current environment context before the opaque
item. A rejected summary preserves the old context.
The terminal event can omit `response.completed.output` when the item arrives through
`response.output_item.done`. [Compaction validation](providers/responses/compaction.go)

Agent turns have no elapsed-time deadline by default. Optional `turn_timeout` sets a positive
elapsed-time limit while a driver serves a command, including provider retries and backoff; a new
owner starts a fresh limit. Expiry cancels active work and joins it before settlement. A completed
provider response persisted during cancellation can finish its exact active input turn from the durable
settled transcript, under the same ownership fence. Otherwise expiry settles provider-only failure and
preserves uncertain executor effects for reconciliation. Provider phase budgets, durable attempt budgets,
database operation limits and native observation limits still bound each step. Shutdown and explicit
interruption also cancel active work. Setup has a separate `setup_script_timeout` limit, covering
the executor open and the setup script. `setup_executor_retry` retries an open explicitly refused
before dispatch because the Environment is starting, not ready, or missing its Runtime control route.
Setup never retries workspace or script effects. Setup policy and Session ownership leases do not set the turn limit.

Database-clock leases and generations fence stale sampler writes. They cannot atomically fence an
external shell effect: a dispatched operation with no observed result is uncertain. The persisted
intent/result journal distinguishes this from an operation known not to have been dispatched.
On service shutdown, the runtime stops starting Session work and claiming unowned or expired work,
wakes idle resident drivers to release their leases, and lets active top-level effects reach their
durable result within the existing drain window. The gRPC server can continue durably admitting
commands until graceful stop; other replicas continue admitting commands throughout. A Session
with an effect in flight (an unresolved nested intent or a pending provider step) keeps its owner
until that effect settles. A live JavaScript cell or process handle keeps its owner while a
command is active: the owner continues serving the turn, including the model's `wait` on the cell
and the cell's own nested executor calls, until no live cell, handle or unresolved intent remains,
then releases. A Session whose turn is complete releases at once, even with a background cell or
handle still live. Active owners
keep renewing their leases during drain. The runtime joins resident drivers and completes
ownership release before shutting down the shared host;
the next replica can then claim the released Session and resume its committed command.
`shutdown_budget` must fit within the Pod's termination grace and leave at least 15 seconds
after the `shutdown_drain_timeout` deadline for cancellation and cleanup. At the drain deadline, the runtime cancels active work
and retains any unresolved intent and partial evidence. A provider attempt cut off there is abandoned as
`draining` and grants its step one more attempt, so a rollout does not spend the attempt budget; if that
write fails, the attempt settles as ordinary host loss. The next owner reconciles provider attempts
without replaying uncertain executor effects. Claim, release and every result write
remain fenced, including late writes from the old generation. During shutdown, lease release has
a five-second timeout; an unreleased owner remains fenced by lease expiry. Shutdown waits for
ownership acquisition and release to finish.

Executor failure leaves continuation and retained conversation outside the failed Environment.

The conversation records the actual Code Mode host process generation after its logical Session
opens. A host restart within one Pod rotates that generation. Before the next model step, a new
owner compares it under the lease fence. If it differs, or an older owner generation left an intent
or live cell behind without blocking the Session (that generation is fenced and can never settle
them), the sampler settles the lost work in one transaction and continues; it never blocks the
Session on it. A block on the current host that only a provider sampling request keeps, such as one left
by a database stall while a turn failed, settles the same way; a block with no remaining
unresolved work is cleared with a `RECOVERY` boundary. A block that a cell, process, other
intent or setup keeps on the current host still requires review. If the settling transaction
itself exceeds the store's operation timeout, the owner releases the Session with its work intact
for the next claim instead of failing the turn. Every unresolved
intent is abandoned as an unknown remote outcome with no automatic replay: nested tool and executor
intents, the cell intent of the running cell, and a pending provider sampling or compaction
intent, whose partial stream is not committed as model output (`ConversationReconciled` marks its
observed items `ABSENT`). Provider continuation uses fresh reset context within the same step's
remaining attempt budget, as sampling is not an external mutation. Live cells and nonterminal
process handles become `abandoned`, keeping each handle's last
read cursor and retained output; no remote process is killed or reported exited. The model tool
call of a lost cell receives a failed output naming the nested calls with unknown outcome; pending
model tool calls proven undispatched receive the no-dispatch output; unrelated calls follow their
ordinary dispatcher path. The sampler then advances the durable JavaScript epoch, appends a
model-visible notice that prior `store()` / `load()` values and live handles were lost (listing
the abandoned calls), records a `CODE_HOST_LOSS` boundary with what was abandoned, and unblocks a
Session an earlier owner had blocked on this state. The turn continues so the model decides what
to do. The transaction clears the old host marker, so a retry cannot duplicate the notice. The
marker is set again only after a logical Session is created on a real host. A first use with no
marker and an ordinary same-host reacquisition do not add a notice. Work scans select a blocked
Session whose recorded host is not the scanning runtime's, or whose block only a provider
sampling request keeps, so a wedge never outlives the host or the failure that caused it.

Invalid `exec`/`wait` arguments and unknown, completed or foreign JavaScript cell handles return
error text in the matching model tool output without dispatching to the runtime or executor.
The call intent is completed and the model may continue in the same turn, preserving JavaScript
state and other live cells/processes. JavaScript syntax errors and exceptions likewise return the
normal `Script failed` output. Internal store, host-protocol and transport failures are not
classified as model input errors.

Provider sampling and compaction use one time window for transient failures. Every provider reports
a failure kind, and one table decides which kinds are retried
([`providerFailureRetry`](internal/residentruntime/session/provider_recovery.go)). Transient:
transport failures, streams that end before their terminal event, HTTP 408, 429 and 5xx, the matching
error codes (rate limit, quota exhaustion, overload or capacity, server error, `request_timeout`),
the Responses `Request blocked.` failure, and response-head/semantic-idle timeouts. Quota exhaustion
is retried for now, like the other 429 responses it arrives as. No tool from the rejected sample has run.
After the joined call ends, the
owner abandons its exact intent, retains raw evidence,
and passes only the failure class and the provider's `Retry-After` hint; the store alone computes
the retry due time and window in PostgreSQL. The delay follows `provider_retry` (an `ExponentialBackoff`), raised to `Retry-After` and capped at its `max`; its `max_attempts`, when set, also ends
retries. A retry has a fresh intent ID, the same accepted command and step,
and the frozen prepared body. Steering can supersede the retry of a cuttable sampling step without
spending a retry attempt. Compaction and the replacement step settle normally.
The sampler retries transient failures until `provider_retry_window` has elapsed since the first transient
failure (zero disables retries). An eligible failure before that deadline schedules the next attempt
at the usual backoff, even if it comes due just after the deadline. The window does not cancel an in-flight
request. PostgreSQL retains the deadline across sampler restarts. The stored attempt number supports up to
32,767 total attempts per step.
`provider_attempt_budget` governs host-loss recovery, but does not cap transient retries.
Changed routing or parser profiles fail the command rather than silently rerouting its request.
Compaction also pins its kept-suffix and effort-restoration policy, so a configuration change
cannot apply a frozen summary to a different suffix.

Compaction takes a settled provider context. Yielded cells can keep using their existing host and
finish nested tools under the lease that dispatched them. Compaction writes no cell or executor
state. One transaction installs the replacement with the environment current at commit and the
notifications queued during the summary request. That transaction also appends one snapshot of the
current model-visible execution handles to the replacement context, since compaction may discard
the tool outputs that introduced the handles. The snapshot is empty if all handles have settled;
an opaque summary can still refer to them. Later samples use ordinary tool results for changes.
Other provider failures are permanent, because the frozen request would fail the same way again:
reaching the output token limit, content filtering, refusals, context overflow, other provider
rejections, and malformed output (undecodable or inconsistent events, an empty or malformed tool
call, a stream past 64 MiB). The sampler logs a warning when Chat Completions finishes with
`tool_calls` but sends none. An unrecognized failure kind is logged and treated as permanent. Permanent failure or exhausted attempts atomically fails
only the original command and turn, leaving the Session usable and known live cells/processes
intact. Unresolved native effects prevent this settlement, except for effects that a live cell
can still settle independently of a failed compaction. No partial response dispatches a model
tool call. Explicit interruption suppresses the remaining retry chain.
Confirmed input retains its effected receipt in History; the failed turn records the later
provider failure. A failed explicit compaction receives a command-failure observation.

Evidence/progress persistence failures, lost ownership and caller cancellation retain durable
recovery state rather than becoming upstream retry classifications. A fully validated response
whose Finish reply is lost is read back under the exact intent and owner fence. If still open,
only persistence of that in-memory response may be retried; a confirmed commit is never sampled
again. A durable interrupt prevents a new provider result commit.
The original driver error is retained in command and turn failure reasons and, for blocked sessions,
in the HarnessHost Session’s `central_sampler_v1.blocked.detail`.
An explicit Code Mode `operation/response` with `status: "error"` is returned to the model as a failed
tool result with the host message and method/phase evidence. For `session/execute`, the host's operation
error is emitted before it starts a cell, so the result records that no execution started; errors in the
later `execute/initialResponse` phase remain operational. An explicit wait or terminate error does not
establish whether the request had effects: it leaves the observed cell state unchanged and reports neither
a successful observation nor a confirmed termination. Missing replies, transport loss, malformed or
unknown response statuses, missing error messages, and journal/store failures for Code Mode host
operations remain operational failures. Executor reachability and individual executor outcomes are
scoped to the requested nested tool. An initial connection or reconnect failure rejects that tool
promise and records the initialization intent separately; it does not stop the JavaScript cell or
block the Session by itself. When a typed executor operation has an unknown outcome, its nested tool
promise is also rejected with the method, intent ID, and process ID where available. Its result
records `remote_outcome: OUTCOME_UNKNOWN` and `automatic_replay: false`; an affected process is marked
`abandoned`, retaining its last read cursor and observed output without claiming it exited.
Abandoned handles are excluded from scheduling and global blocking but remain inspectable;
`write_stdin` rejects them before sending input. JavaScript may catch the rejection and continue, or
an uncaught rejection produces the normal `Script failed` result for the model to handle.

After an ordinary connection failure, a later explicit executor tool call may reconnect under the
current Environment incarnation fence and resume the same retained exec-server session, or follow the
authenticated incarnation-change initialization described above. The failed
call itself is never replayed. Only cursor-based `process/read` may be retried within its original
call, because it does not consume remote output. If idle process reconciliation exhausts its
reconnect window or its retried read also fails, it marks that process abandoned with its last
observed cursor and buffered output, then lets the scheduler continue. Failures to persist operation results,
native frames, or ownership state remain operational failures rather than catchable remote tool
errors.
The Sampler's required `tool_budgets` block controls nested tool waits, image sizes, and model-facing Code Mode output:

- `foreground_yield_ms` (minimum 250) caps `exec_command` and nonempty `write_stdin`.
- `background_yield_ms` (minimum 5000) caps empty `write_stdin` polls.
- `view_image_bytes` limits raw file bytes before and during reading (1–33554432).
- `prompt_image_input_bytes` limits each inline image's base64 payload before decoding
  (1–1073741824). The separate Code Mode frame and image resizing limits still apply.
- `code_mode_default_output_tokens` is the positive token budget for model-facing Code Mode
  `exec` and `wait` output when the call doesn't supply one. The Sampler applies it after the
  host returns its raw observation.

Nested `view_image` has no external effect: missing, unreadable, oversized
or non-image files reject the cell's tool promise with upstream's message and resolve the intent.
Its reads and result journal digests, not image bytes. Images a cell emits are prepared like upstream
tool output (bounded to high- or original-detail size, labelled with their real MIME type) before
entering the conversation; ones that cannot be prepared become upstream's placeholder text.
A submitted input is effected in History when it is confirmed and retained in the conversation;
a later turn failure may still leave the stored command outcome as `FAILED` or `UNKNOWN`. The failure settles the turn
without changing that confirmed input outcome, while queued commands follow the existing failure policy.

Process exit can precede stdout/stderr closure. Setup, tool reads and idle reconciliation retain the
process until `process/read` reports closed streams and an empty output page, preserving late output.
Tool reads stop waiting for output at their yield deadline even when a process has exited but its
output remains open; RPC, reconnect and evidence writes have separate bounded budgets. In that state
they return the known exit code and retain a session ID for reading late output; input is not sent to
the exited process. This retained handle differs from Codex's exit handling. Executor
notifications wake foreground and idle cursor reads, and an initial read catches up after connection
or reconnect. Unchanged exit observations do not count as reconciliation progress. Once the output
is drained, the idle owner releases driver/host capacity without a model poll. An exited process with
open output retains capacity until it closes. Unread output per handle remains in PostgreSQL as
upstream's 1 MiB head and tail with an omission count: `buffered_output` stores head bytes followed
by tail bytes, `omitted_bytes` stores the dropped count, and model-facing output inserts
`... N bytes omitted ...` between the halves. It can be consumed by an empty `write_stdin`, including
after the old executor session expires. The sampler never advances a read cursor until
the corresponding page is durably recorded. Once an uncertain process operation is settled as abandoned,
that operation does not by itself block continuation. An abandoned process keeps its last observed
cursor and buffered output for inspection, but retains no runtime slot. Truly running processes and
live JS cells retain a runtime slot.

A transport failure during cursor-based `process/read` permits one read retry within the
call's deadline. The sampler resumes the retained exec-server session under the same Environment
incarnation fence and reuses the read intent, process ID and cursor. The read does not consume remote
output; only its durable result advances the sampler's cursor. An expired session, changed session
ID, failed reconnect or second transport failure settles the affected intent and process as unknown.
For a retained session, a reconnect retries `OpenSession` on `Unavailable` or an attempt deadline
until the separate `executor_reconnect_timeout` budget or the
caller's earlier deadline. The first open uses `executor_initialize_timeout`. Each attempt
has a five-second handshake limit and a separate durable initialization intent. The old stream ends
before another attempt starts. A temporary proxy outage therefore leaves the native session ID,
process handles and read cursor intact while reconnection is in progress, including during idle
process reconciliation. Once the retry budget expires, the failed read is settled as unknown and its
handle is abandoned with the last observed output. A read can occupy its driver for the initial RPC,
the reconnect window, and a final read or fresh-session handshake, plus the configured effect
journal timeout (up to 185 seconds with the default 30-second RPC and initialization limits);
caller cancellation and shutdown drain stop the wait. Other
typed operations keep their ordinary RPC deadline and are never replayed.
The original and retried read RPCs keep their prior per-page deadline (the requested wait plus
five seconds for foreground reads, or the reconciliation page timeout); only the enclosing read
operation can wait through the reconnect window.
The exact native rejection `unknown session id <retained-id>` with JSON-RPC code `-32600` is definitive
session loss only when both its native response frames and semantic rejection result are durably
recorded. The sampler then abandons live process handles while retaining observed output, clears the
stale session binding, and durably records a model notice before opening a fresh exec-server session
under the same Environment incarnation. If the model's outer exec call is still pending, the notice is
queued and appended after that call's tool result, before the next sample; otherwise it is appended
directly. The operation that discovered the lost session is returned as not dispatched and is never
replayed; only later model-requested operations may use the fresh session. A generic `Unavailable`,
other rejected status, unknown outcome, changed session ID, failed resume or incomplete response
evidence is not proof of session loss and never triggers fresh-session substitution. After those
failures, a future operation may attempt to resume the retained session again. Process starts, stdin
writes, signals and other effectful operations are never automatically retried.

A confirmed native executor rejection becomes a rejected promise for that nested tool call after
native-frame evidence and the executor intent result are committed. A rejected `process/start` also
releases its local process row only after that row is recorded as exited; evidence or process
settlement failures remain operational errors. A rejected `process/read` abandons the stale handle
with its last observed cursor and buffered output, records the remote process outcome as unknown, and
does not replay the command or report it exited. The same settlement applies during idle process
reconciliation, which continues with unrelated live handles. The delegate binding remains available
for later tool calls; uncaught JavaScript promise rejections still follow the normal cell failure
behavior.

### Automatic recovery after execution failure or incomplete interrupt cleanup

A driver failure ends the turn as failed. An interrupt with uncertain cleanup ends it as interrupted.
When effects are uncertain, the affected command retains its unknown outcome. In the same transaction,
the fenced owner pairs unanswered model calls with failed outputs, abandons outstanding native intents
and live handles, advances the JavaScript epoch and releases ownership. The recovery event records
`automatic_recovery`, the abandoned work and `automatic_replay: false`. The next owner can process
queued or newly admitted input. Recovery itself never starts a new turn.

The next model request includes a notice describing lost JavaScript state, possible external effects,
and available operation and process IDs. A process may still be running after its handle is abandoned.
For Action submissions the tool intent ID is the idempotency key. Reconcile external state before
repeating work. Recovery keeps the executor incarnation fence and never reissues an uncertain operation.

Setup failures remain terminal. Unresolved provider requests require separate stream reconciliation.
If the sampler cannot validate the pending intent or its ownership, it leaves the Session blocked or
rejects the transaction. HarnessHost reports persistent blocks in `central_sampler_v1.blocked`.
A block that only a provider sampling request keeps settles at the next claim (see host loss above).

An authenticated caller for the same account can
call `SamplerAdminService.RecoverSession` with the reviewed History cursor and an operator note
to abandon a blocked cell/runtime or provider-sampling failure. Its transaction locks the conversation
before its session and requires an expired owner lease and an exact cursor match. It supports
unresolved cell, nested tool, and executor intents or lost live cells/processes. It also supports one
pending provider-sampling intent only when it is the sole unresolved effect, exactly matches the
pending pointer, has no live cell/process, and no model tool call remains unanswered. The provider
may have completed the request or incurred charges, but a partial stream is not committed as model
output and no sampler tool call from that response is dispatched before `Finish`. Recovery retains
the stream evidence and atomically emits `ConversationReconciled`, marking every observed item
linked to that sampling intent `ABSENT`, including completed reasoning or tool-call items within
the unfinished response. Earlier committed responses and executed tools remain unchanged, including
earlier steps in the same turn. Recovery explicitly abandons the response and requires new user
input on the same Session; the original command stays `UNKNOWN`. Compaction and setup uncertainty remain unsupported.
Recovery stores an
`abandoned` result with unknown remote outcome and no automatic replay, completes unanswered model
calls with matching aborted outputs, retains provider history, and adds a model-visible warning.
It marks live cells and nonterminal processes `abandoned` without killing remote processes or
reporting them exited. It advances the owner generation and durable JavaScript session epoch in the
same transaction, fencing late writes and forcing a new logical JavaScript session on any replica.
The continuation cannot access prior `store()` / `load()` values or live-cell handles; old shared-host
memory may remain inaccessible until that host exits. Operator recovery never retries an uncertain
executor operation or the provider request it explicitly abandoned. An optional operator-supplied `replacement_incarnation_uid` rebinds only the
incarnation of the same Environment, clears retained native-session identity, and records old/new UIDs
after old handles are abandoned. Ordinary same-Environment incarnation changes can also rebind automatically at initialization as described
above; this operator path remains for a blocked Session. See [blocked Session recovery](docs/blocked_session_recovery.md).

The Sampler uses one generated typed `Executor` client for direct local tests and Environments.
Environments checks the delegated Identity against the Environment binding and routes the
call to the Runner by Environment UID and incarnation. The Runner reaches only its configured
loopback adapter. No caller-chosen executor URL crosses the API. The Runner's adapter holds its local WebSocket on the server-streaming
`OpenSession` connection. An active stream blocks executor Environment autosuspend until it closes.
Dispatcher does not relay tools.

The adapter limits open or opening `OpenSession` streams per Runner via
`environment.executor.max_open_connections` (default 32). This is a limit
on live adapter connections, not Codex native sessions, sampler conversations, or the sampler's
`max_live_sessions` setting. The sampler releases its connection when no live cells or processes
require it; Runner drain or observer fencing closes it as well. A stream loss leaves the native Codex session detached for up
to 30 seconds, after which pinned Codex 0.171.0 expires it and terminates remaining processes. See
the [Executor API resource and lifecycle contract](../env/runtime/execution/SPEC.md) for connection budgets
and ownership.

Each unary operation carries the sampler's Environment scope, execution-session ID and durable nested
intent ID as `request_id`. The ID correlates the typed call and its exact native-frame evidence; it
does not provide deduplication or a cached receipt. A lost reply to a mutation remains unknown and
the JavaScript promise is rejected without replay. Cursor-based `process/read` may reconnect to the
same execution session and retry once with the same ID and cursor. The adapter returns exact native
frames to the sampler's existing boundary journal without exposing native JSON as an execution API.
For `view_image` block reads, frame payloads are stored as byte counts and SHA-256 digests so raw
image bytes remain excluded from the journal. Every provider
request carries Codex's `gpt-6.1-sol` base instructions as Responses `instructions` or Anthropic
`system`, whatever the model. The stored effective Session prompt is added as standing guidance;
it does not replace the provider/harness base. Standing instructions are supported; remote
AGENTS.md discovery, subagents, skills/MCP and approvals/hooks are deferred.

The conversation carries Codex's `<environment_context>` with the Session cwd, the name of
the executor-reported shell that `exec_command` launches (omitted for an executor that reports none,
although `exec_command` then falls back to `/bin/sh`) and the sampler's local date. The full context
precedes the first input; afterwards an update is recorded before a turn's input, or before a
sampling step after that step's queued `notify()` outputs, whenever a value changed (a date rollover
renders only the date). Responses and Anthropic encode the environment as user-role context.
Chat Completions uses a system notice so environment updates do not count as authored turns.
All three restore the full environment in the replacement. Timezone and
Codex's network, filesystem, permission-profile and subagents sections are omitted; Agentplane owns
those boundaries. **Deviation:** the executor connects lazily, so a shell first learned after the
initial context renders an update; Codex resolves the shell before its first render.

### Provider request steering

The Dispatcher owns the operator-only `SessionOptions.mid_request_input` option. The Sampler reads it
before dispatching each sampling request; only explicit `CUT` opts in. Unset, `WAIT`, and an unavailable
options read keep existing behavior: pending input waits for sampling to finish and queues at the ordinary
turn boundary. An update cannot change the policy of an in-flight request or its retry wait. Environment-hosted
Codex and compaction do not participate.

With `CUT`, a queued user message or notice that would request a foreground yield can also stop the
in-flight sampling request: cancel HTTP, or interrupt a Responses WebSocket with `discard_partial_items`.
A provider completion already received wins, including terminal frames buffered before the parser or during
interrupt settlement. The cut does not end the turn or its cells. The Sampler withholds cuttable response
output from the transcript and History until the request settles. When it cuts, it discards the output,
records a distinct steering outcome and any reported usage, and applies the waiting input at the existing
foreground-yield boundary. A standalone model or effort change does not cut.

A transient failure from a cuttable request can also cut its pending retry wait. A cut spends no retry
budget and starts a new step. That replacement and its retries cannot be cut again; later input waits as
usual. Cuts increment the provider steering counter with only the API as a label.

## Evidence and continuation

Provider request recipes, parsed results, tool intents and outcomes, commands and context
checkpoints commit in the sampler DB. Each provider intent commits immutable context/profile references before dispatch.
Preparation returns the rendered bytes directly to the dispatcher; provider objects and rendered
bytes are absent from the persisted intent. The retained contract is equivalent provider JSON.
Dispatch boundaries expose the request ID and route. The profile and context references
stay private to Sampler, which reconstructs the request internally for retries.
The sampler retains HTTP status and request ID, ordered native events, errors, final content and
usage. Credentials and authentication headers are excluded. A response stream past 64 MiB fails
permanently, without resampling. [HTTP diagnostics](README.md#provider-http-diagnostics)
exclude raw response bodies, including error bodies and incomplete SSE tails. The parser can
preserve the JSON of a complete provider event without recording its HTTP or SSE framing.

Database operations are bounded by `database_operation_timeout` and the caller's earlier cancellation or
deadline. Expiry does not establish the outcome of a dispatched effect.
`executor_cleanup_timeout` bounds individual executor process and cell termination requests
and transport close waits; `interrupt_cleanup_timeout` bounds the
interrupt cleanup context. Termination requests honor the interrupt deadline;
transport close uses its own timeout and its in-process mutex is not deadline-aware.
`history_export_timeout` bounds History connection and push attempts.
A received executor response gets a bounded evidence and outcome journal window independent of the
RPC deadline, configured by `effect_journal_timeout`. Each write is also
bounded by the store's database operation timeout and checks the owner lease. A DB write failure prevents further effect
dispatch or leaves an already-dispatched intent unknown. History is a separate retained evidence/read model. A transactional event outbox emits
raw `BoundaryRecord` observations plus source-linked normalized reasoning, text, tool and turn
records. `ExecutionProgress` preserves code-cell visibility where upstream native APIs lack it.
Successful sampling and compaction audits retain the terminal response's summary (identity,
status, model, timestamps, error details, stop reason and usage without `usage.attribution`) and
HTTP metadata, without an embedded `events` array. Their result boundary and individual ordered provider boundaries share the
intent ID as `correlation_id` within the Session. Read that stream for the provider events; derived
observations retain exact fragment references in `source_sequences`. Failure diagnostics may retain
transient event collections. History exposes this same compact result shape.
Thread is a lossy display projection; it is not suitable for reconstructing provider continuation.
Raw records use at most 1 MiB byte fragments with a shared record ID, zero-based fragment index
and total count. When all fragments are available, concatenating their payloads in index order
reconstructs the exact payload described by `media_type`. Derived Events reference every fragment
sequence. Normalized display strings cap at
256 KiB with an explicit truncation marker. Exact full content remains in raw evidence and
continuation. At startup and during periodic reconciliation, a replica queries pending commands
for locally held lease tokens and scans pending work whose Session lease is unowned or expired.
One lightweight driver and heartbeat remain for each locally owned Session, including while idle;
resident count may exceed `max_live_sessions`, which caps concurrent active-execution slots. An
idle resident waits for a work wakeup or reconciliation without occupying a slot. All Sessions on
a replica share its one lazy Codex host process.

The exporter uses existing `SessionJournalIngress.Push` with an explicitly authorized sampler announcement,
then replays original immutable entries. Any sampler replica can export any Session, independently
of agent-loop ownership; any History replica can receive it. Concurrent copies of the same journal
are valid. An acknowledgement covers the Session's durable History prefix, including entries another
copier supplied, and may exceed this stream's sent page or announced snapshot. Acknowledgements
never decrease within a call, must not report a seal, and cannot exceed the current committed
sampler journal. The exporter validates newer cursors against a fresh source read. Its sent cursor
remains separate from the acknowledged cursor: entries within one stream stay consecutive even
when a peer advances History ahead of it. Gaps and conflicting retained entries remain errors.

Legacy `provider_wire/received` fragments keep the SHA-256 digest of the original fragment
payload after cleanup. Sampler exports the retained journal entries without reattaching
bodies. Recovery uses source links, the request recipe and parsed observations.

The durable local export checkpoint records a completed snapshot, not an intermediate data ACK.
It advances monotonically to the announced snapshot's cursor only after History covers that cursor
and the RPC ends successfully, confirming the snapshot was committed or superseded. A partial
quantum or failed RPC leaves the Session pending, even when History already has all its entries.
Reconnecting reconciles the remote cursor before sending, including the crash window after History
commit but before local acknowledgement; metadata-only catch-up therefore needs no entry replay.
Exported sampler metadata changes advance the journal in the same transaction, so snapshots are
ordered by cursor. Newer commits receive a fresh announcement. A sampler Pod replacement does not
seal its Sessions' logical journals. History export never retries model/tool operations.

Bounded pages and concurrent send/ack handling apply backpressure independently of sampling.
The exporter reuses its connection for pending pages. Optional collection delays queue admission
for short backlogs on active turns after the first completed snapshot. The deadline starts at the
first pending scan and stays fixed across wakeups. Startup and recovery scans, first snapshots,
terminal and idle work and incomplete snapshots bypass collection. A finished
snapshot advances the checkpoint before new commits become eligible for their own window.
Cancellation leaves durable pending work for the next replica to catch up.
Bounded exporter scheduling quanta share exporter capacity between Sessions, independently of
active-execution slots. The shared PostgreSQL wakeups Hub dispatches `central_sampler_work` signals
to resident Session drivers and `central_sampler_outbox` signals to the idle exporter. Listener
reconnection triggers durable catch-up scans for both paths; periodic reconciliation also remains
enabled for Session work. Within exporter scheduling, only export failures incur retry backoff,
per Session, exponential, and reset by progress. Caught-up
archives retain no streams or tasks. History unavailability delays display while the sampler
retains its outbox.

Public Session ID is the inference correlation key. Executor Environment/incarnation are distinct
metadata. Explicitly trusted LLM ingress callers may claim a canonical Session UUID for Langfuse,
and a Session executing as an Identity is attributed to that Identity through the delegated call
(§ Identity and admission); arbitrary workload identity metadata remains rejected/stripped.
Credentials and auth headers are not evidence payloads. Existing History reader authorization
continues to govern retained reads.

## Implementation and database ownership

The service and provider/tool loop run in Go; the pinned upstream JavaScript host is a child
process of the sampler. Production requires no Python interpreter. The existing gRPC API and
sampler-owned `sampler_*` table layout remain the boundary for clients and durable state. The Go
service applies its Goose migrations before serving. Repeated startup preserves
Session identities, conversation, effect-journal, process, command, evidence and export state.
Acceptance tests start the actual Go binary and inspect its database separately. Durable sampler
state, owner fencing, content projections and evidence commits are implemented in
`internal/sessionstore`; runtime scheduling and provider I/O stay in `internal/residentruntime`, and
executor effects in `internal/executor`. Pure provider tool schemas shared by those layers live in
`internal/toolcontract`. The History exporter depends on the narrow `historyexport.Outbox` contract.

`sampler_conversation.api` pins the native protocol. `sampler_content` stores typed, content-addressed
complete OpenAI items and Anthropic messages/content blocks. An OpenAI item retains its message
parts, tool arguments/results, images and opaque reasoning inline. An Anthropic message references
its ordered complete blocks; each block retains all text, signatures, image data and nested content
inline. Content addressing shares these native units across requests and transcript/request views,
without extracting their scalar fields or changing their order. Request profiles share system
instructions and tool definitions separately; unknown provider fields survive.
Content IDs hash the kind and standard-JSON payload with a versioned domain separator. Payloads are
bytes, avoiding JSONB number normalization after hashing. This is a provider representation, not a
general JSON node format or serializer.

Native `anthropic`/`responses`/`chatcompletions` packages own their private stored types, packing/reconstruction
codecs, API types, request construction, streaming and continuation semantics. They use the
sampler-private `internal/content` content reader/writer: typed IDs/kinds, standard JSON encoding,
content hashing and integrity checks. The content package imports no provider package, uses only
the `protocol.ErrInvalid` sentinel from `protocol`, and does not interpret provider payloads. The shared `protocol` package defines
semantic contracts, not persisted records. The sampler owns PostgreSQL, transactions, context roots,
authorization and request history. The shared table holds native item/block JSON, small
provider-specific message/profile references, and sampler context entries with sources.

`sampler_context` represents an immutable ordered prefix plus a content reference. Each entry
points either to bare native content or to a `sampler_context_record` containing the native
content ID and its source reference. Identical native content can be shared by entries with
different sources. Appending an item shares the prior prefix. The conversation retains the full
transcript across compaction. With no replacement context, the transcript is the active context.
The [transcript index and compaction adoptions](docs/continuation_storage.md) retain original
ordinals and the relationship between the summarized and replacement heads. Restore reads the
indexed tail and verifies its settled boundary against the adoption when one is known.
Small controls retain Anthropic deferred effort and the execution snapshot baseline. A frozen
sampling retry compares native records and controls. A frozen compaction retry also pins the
source-bearing context because its sources can affect retention.
Each `sampler_request_recipe` retains the route and its headers, the retry condition, frozen profile,
ordered request-only references, and provider-ready history root. A source root and versioned
API/dialect/encoding projection key permit projecting only newly appended native records. A changed
prefix never becomes the parent of the stable history chain. Loaded contexts retain append checkpoints.
Normal persistence packs and hashes only new records. Native context arrays are private and retained
entries are immutable. Compaction starts a replacement view while retaining shared content.

A `sampler_model_step` owns the command and retry budget. Every `sampler_provider_attempt` retains its
intent ID, dispatch order, predecessor, lease and retry state. The generic intent keeps effect
settlement and the journal links used for partial-stream recovery. Attempts on the same step share
the recipe on ordinary retries: a retry links its predecessor's recipe by ID. A host reset can require a fresh
recipe under the same step and budget.
Request inspection verifies Session ownership and resolves the attempt ID to its recipe.

A recipe's typed columns are its record: everything SQL reads, including the retry condition's context
and pending effort. Its `request_proto` is a binary `ProviderRequest`
([`intent_record.proto`](internal/intentrecord/intent_record.proto)) holding the rest.
[Intent reads](internal/sessionstore/intents.go) prefer the intent's own input when present: JSON an
earlier release recorded, or `NoProviderRequest` for an attempt without a recipe. Otherwise the linked
recipe supplies the input. A retry saves the superseded attempt's budget in `budget_at_retry`.
The frontier uses the step's current budget. Generic intent settlement distinguishes SQL NULL
from a JSON null result.

[Model-change admission](internal/sessionstore/request_plan.go) checks every distinct recorded
route (API, connection, provider model and URL) and projection key.

Profiles share instructions/system text and individual tool definitions; per-call attribution does
not duplicate them. The first request's authored system/instructions and tool definitions remain
fixed across sampler rolls. Preparation runs against the authoritative conversation in the intent
transaction and constructs a reference-based request recipe before rendering. Reconstruction uses
these concrete native fields and Go's standard JSON encoder, rather than rerunning current prompt
policy. Input/messages follows from the pinned API. Rendered bytes leave preparation only after
commit. Separate provider calls retain distinct request IDs even when their inputs are identical.

For a fresh sampling call, the owner prepares execution and environment notices together with
the request in the intent transaction. It keeps the decoded transcript and active context until
the call settles. Preparation and Finish can reuse those items after checking the context heads
and control values under the owner lock. If either changed, the sampler loads the current items.
The journal cursor, interrupts and lease checks still come from PostgreSQL at the time of use.

Each sampling or compaction intent records the owner generation. Its attempt records the step,
1-based attempt number, predecessor, PostgreSQL-clock lease and any retry due time. The step
records the accepted command and finite budget. The conversation
owner lock remains the first fence: attempt expiry is observable but never transfers
Session ownership. Renew, evidence writes and Finish require the current owner generation and a live
attempt lease. Retry begin creates a fresh intent ID in the same step only after the predecessor is
due and the same model-visible source context still validates; it returns the exact stored prepared
wire request rather than reconstructing from live transcript or JavaScript state. A host-loss
frontier carries a named suppression reason and cannot reuse that frozen request; continuation
after the model-visible reset uses a fresh prepared request in the runtime recovery path. Partial
sampling evidence remains retained, while observed response items are reconciled `ABSENT`; no
partial tool call is committed or dispatched before Finish. Semantic progress renews the attempt
lease in the transaction that records the event and its projected observations. The local idle
timer is paused during that transaction and starts a fresh window after it commits; time spent
writing other evidence is likewise excluded. Because the idle clock excludes store time, slow
non-semantic writes can outlast a progress lease; the next evidence append then fails its live-lease
check rather than duplicating the attempt. Initial leases cover response-head and semantic-idle
budgets plus three bounded database operations. On semantic progress, the sampler adds the idle
budget and two operation budgets to the PostgreSQL time and rounds the expiry up to the next
`provider_progress_lease_coalescing` boundary. It writes the attempt row only when that deadline changes. Every evidence
append still checks the live lease and owner generation.
A new owner can abandon an unfinished provider intent while old-owner writes remain fenced.
Proven host loss prepares fresh model-visible reset context while preserving step ancestry,
attempt count and budget. There is no elapsed turn deadline.

### Sampling recovery

[Reconciliation](internal/sessionstore/sampling_recovery.go) uses the attempt's dispatch turn
and final dispatch-boundary sequence on `sampler_intent`, the source sequences referenced by
`ItemStarted` and the started item IDs. It produces the same sorted, deduplicated source sequences
and `ABSENT` items without reading old journal entries or contacting History. A dispatch outside
a turn records an empty turn ID. NULL dispatch metadata, out-of-range sequences or item IDs
without sources (or vice versa) fail recovery and leave the attempt unresolved. Successful
settlement clears the projection in its transaction.

Every writer must record dispatch and source-linked item facts in the same transactions as the
journal events. A journal append without them can leave dispatch metadata present but stale, so
these checks cannot prove that all started items were recorded.

### Continuation and schema compatibility

Sampling appends new records without editing the sampled prefix, including historical handle
notices and encrypted reasoning. Prepared requests still replay their original records and controls.
Compaction writes its deterministically ordered snapshot only to the new active context.

Compaction atomically verifies the expected active context and lease before replacing it and
settling its intent/command. It never rewrites the transcript. New responses append to both the
transcript and active context using shared content records.

For databases older than the [Sampler baseline](../postgres/migrate/README.md#postgresql-baselines),
follow the previous migration chain, including the [recipe backfills and writer cutovers](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/sampler/SPEC.md#L1109-L1152).
The [current schema](migrations/00085_baseline.sql) requires
provider-attempt metadata on sampling and compaction intents. A binary that omits it cannot
write those intents. A schema rollback requires the matching database backup and service image.
Preserve work accepted since the backup.

The staging sampler Deployment uses two rolling replicas. Compatible migrations can roll normally.
The host-instance marker is nullable.
