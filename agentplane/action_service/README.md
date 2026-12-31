# Agentplane Action Service

This package is the standalone canonical coordinator for ActionRequests. It owns its PostgreSQL
schema and ActionRequest lifecycle; the Agentplane integration app, Haku Console, BFFs, and
external harnesses remain clients rather than state owners.

Agent entry point: `agentplane guide /actions/index.md` ([source](docs/agents/index.md)), with lifecycle,
recovery and Kubernetes/grant workflows. The Action, operator decision, and linkage APIs are
defined by their [protobuf contracts](api/README.md); the Web Push schema remains in
[web_push_service.proto](api/web_push_service.proto). The integration app forwards browser
calls through its Connect transport at `/upstream/actions`. `ActionService` and
`OperatorActionService` are native gRPC APIs; their protobuf contracts do not define REST bindings.

[`client/`](client/) holds the packages other components import: `actionresult` (an ActionRequest's MCP tool
result), `actionstate` (lifecycle states and their storage names) and `executionprofile` (the authority an Action
can select).

All Action, operator, linkage, Web Push and health RPCs use one listener on 8080.
The TLS listener accepts verified workload and exact service SVIDs. A workload certificate resolves
to the live Identity incarnation its WorkloadCredential names; that Identity's PolicyBindings govern
admission and Action approval. Kubernetes bearer tokens grant no admission. Operator APIs require
their configured OIDC issuer, and linkage callbacks retain their single-use state authorization.

**For an agent, this is where a call to the outside world goes**, mediated rather than direct: an
`ActionGroup` mounts one MCP server, mirrors its `tools/list` into the catalog, and this service
initiates `tools/call` itself, so the harness never holds an MCP client of its own. The standalone
MCP edge exposes approved Actions to external MCP clients and forwards each call here. A call is
either auto-approved by a reviewed policy or held for the operator to decide. That is the same
role Haku Console's MCP endpoint serves for its agents — one function with two implementations,
Console's being the one to retire, not two systems that happen to resemble each other.

## External Connections

External MCP Connections are owned by [`mcp_edge/internal/connections`](../mcp_edge/internal/connections/); the
generated [`ConnectionService`](../mcp_edge/api/connection_service.proto) defines its operator API.
Consent selects an eligible live Identity. The MCP edge resolves each Connection grant to its
current bound Identity and delegates using its exact service SVID. ActionRequests record the
effective Identity incarnation, authenticated service actor, and typed Connection/grant provenance.
Rebinding changes the Identity for future calls; unbinding revokes the Connection's grants.
Requests already submitted continue through the Action lifecycle.
The operator can list or watch Connections, rename, rebind, and unbind them; the
integration app presents the operator UI ([consent UI](../app/README.md)). See the
[ConnectionService implementation](../mcp_edge/internal/connections/service.go) and
[authorization server](../mcp_edge/internal/authserver/authserver.go).

EnvironmentService calls use the Environment Controller's every-replica `environments:8082`
listener, presenting the Actions service SVID and verifying the Controller SVID. Delegated
list/get/resume keep their typed effective-Identity envelope. Session Dispatcher and History
connections keep their existing peers and authentication.

The executable contract is deliberately small:

- one invariant request envelope, carrying a required caller-authored `title` (at most 60
  characters) and optional `description` (at most 250 characters) projected verbatim to the
  deciding operator;
- caller-own and operator-all reads that return the same request view to every reader;
- a human operator Decision route, with expected-version and idempotency protection and one
  `decision_note` (optional, at most 2000 characters), shared unchanged with caller and operator;
  Action policy evaluation runs first, and a policy Decision carries a `reason_code`, a bounded
  `reason_description` and the policy evidence instead of an operator and note;
- automatic dispatch after allow, exactly one `Execution`, and no retry after dispatch may begin;
- owner-only cancellation before the atomic dispatch claim, with no expected-version requirement;
- restart recovery: pending dispatches resume immediately; dispatching/running work is left alone
  until its own bounded lease expires, then becomes `execution_unknown` and may later be reconciled
  by an authenticated late completion — see
  [`docs/executor_liveness.md`](docs/executor_liveness.md);
- MCP adapters to reviewed upstream servers, with test-only injected executors in unit tests; and
- a durable, restart-surviving Action event sequence as the result-delivery surface: a caller polls
  `ListActionRequestEvents` with `after_sequence` from `decision_pending` to a terminal state, and
  every submit/Decision/dispatch/terminal/`execution_unknown` transition appends exactly one ordered
  event.

Notes are not a secret channel: do not put credentials in them.

## Consent transactions

The Go authorization server creates an enrollment with each OAuth authorization and sends the
browser to the integration app with an opaque handle; PostgreSQL stores its hash.
`ConnectionService` pins the enrollment to the operator who first previews it. Preview returns the
client presentation, redirect URI, expiry, and decision version, not the upstream URL or PKCE
challenge.

A decision is one-shot and version-checked. Allow selects an eligible live Identity and a
new Connection name or an explicitly confirmed reconnect target at its reviewed version; deny
grants no authority. Consent alone does not create a grant. At successful OAuth code exchange, the
authorization server rechecks the enrollment, selected caller, and reconnect version, then creates
an active grant; reconnect also revokes the Connection's previous grants. Grant changes and token
issuance share the code-exchange transaction. See the
[enrollment store](../mcp_edge/internal/connections/enrollments.go),
[authorization store](../mcp_edge/internal/connections/authorizations.go),
[consent API](../mcp_edge/api/connection_service.proto), and
[OAuth code exchange](../mcp_edge/internal/authserver/tokens.go).

## Caller UID provenance

Current workload and delegated admission retain the effective Identity's exact UID. Historical
ServiceAccount requests keep their recorded `caller_uid`; never reconstruct it from a current
ServiceAccount lookup. Caller-delegating executors refuse requests whose required stored incarnation
proof is absent.

The Environment, Session Dispatcher and History executors share caller delegation. Their approved
schemas, direct MCP name mapping, typed result shapes and unknown-outcome behavior are documented
in [Service Actions](session_delegation/README.md). The shared backend trust contract
is [delegated authorization](../docs/delegated_authorization.md).

Ownership reads, PolicySet matching, and request idempotency continue using caller namespace and name.
A ServiceAccount recreated under the same name can still read the older request and receives the
existing idempotency conflict when reusing its key, but the receipt keeps the original UID and does
not rebind the request to the replacement. Request-linked Decisions do not duplicate caller data.

## Decision providers

All configured synchronous providers run to completion; any deny dominates, otherwise any allow
wins, otherwise the request remains on the human-review path. Timeouts and exceptions contribute
`no_opinion` with bounded reason codes. Provider explanations are bounded audit evidence, not
unrestricted reasoning. Providers run before the request is persisted and a decisive vote commits
with the insert, so no human decision or cancellation can race it and no reader sees the request
as pending (<docs/action_policies.md> § Evaluate once). Mandatory authorization bounds for future configurable policies are distinct
from these optional votes.

## Execution profiles

An execution profile is a service-configured authority context referenced by stable ID. Configure profiles
on the group with `caller_profile_id` and `service_profile_id`. A `grpc` group requires an explicit
service profile and may offer a caller Identity profile with `allow_named_identity`. Other
one-profile Actions select their profile implicitly. An Action with multiple profiles requires the caller
to send `execution_profile_id` in the request
envelope, outside its arguments. The Action Service rejects unknown or disallowed IDs and never
falls back to another profile. It stores the resolved profile snapshot with the request so a pending
approval and its eventual execution retain the selected context.

`ListExecutionProfiles` and `GetExecutionProfile` expose each profile's ID, mode and description.
`GetAction` lists the IDs accepted for that Action. In `caller_identity` mode the backend checks the
authenticated caller. In `action_service` mode Actions uses its workload SVID.

Invoke reflected RPCs as yourself through Code Mode, MCP Edge or the CLI. The receiver checks
your Identity directly. To request execution as a different operator Identity, get its live
UID with `agentplane rpc policy GetIdentity '{"name":"<identity-name>"}'`. Submit that UID
as `acting_identity_uid` on an enabled caller Identity profile. It belongs in the request
envelope and is separate from the submitting Identity and the Action arguments. The request
always waits for a human decision; `decided_only` refuses it without creating a request.
Only the operator login declared on the named Identity can approve it, though any operator
can deny it. A workload submitting a reflected Action on the caller profile must name a different
Identity. Operators whose verified login maps to an Identity can use that profile to submit as
themselves.

Enable `allow_named_identity` on staging only after the approval card displays the selected
Identity, the system test for named approvals has landed, every Action replica checks the
approver's login, and every configured receiver is ready for delegated operator Identities.

[Agent RPC authority](../docs/agent_rpc_authority.md) describes how the tool hosts call those RPCs as the agent.

Rules listing Actions match the resolved profile ID, Action and arguments. For these rules a null
or omitted `policy.executionProfileId` matches only unprofiled requests.
A request without a matching rule waits for the operator, or is refused when submitted as
`decided_only`. Use `agentplane rpc actions GetActionPolicy '{}'` or MCP `get_action_policy` to inspect the caller's
effective rules.

For example, an executor-generated Action can receive a profile allowlist without duplicating its
schema or description:

```yaml
execution_profiles:
  caller_identity:
    execution_mode: EXECUTION_PROFILE_MODE_CALLER_IDENTITY
    description: >-
      Use the Identity that submitted this Action request. The owning backend checks the caller's current permissions.
  action_service:
    execution_mode: EXECUTION_PROFILE_MODE_ACTION_SERVICE
    description: >-
      Use the Actions workload SVID after verifying the target Environment UID.
action_groups:
  history_wait:
    caller_profile_id: caller_identity
    service_profile_id: action_service
```

Install the selector-aware PolicySet CRD and roll PolicyService, the Crossplane provider and Actions
before publishing rules with a named selector. Older readers can ignore the field and broaden a
grant. Withdraw those rules before rolling back to a version that ignores the selector.

## Cancellation

`CancelActionRequest` takes a request ID and returns a `CancelActionRequestResponse`: an `outcome`
and the current caller-safe `request` receipt. Only the
authenticated owning principal may cancel; operator-all read/decision authority grants no override.
The submitting Identity owns the request across Sessions. Call the tool directly with that
Identity. Unknown and non-owned requests both fail `NOT_FOUND`; the Action Service profile
uses the service's own SVID and owns no requests.

| Request state                                 | Outcome             | Effect                                                         |
| --------------------------------------------- | ------------------- | -------------------------------------------------------------- |
| `decision_pending`                            | `cancelled`         | Cancel without creating a Decision or Execution.               |
| `allowed`, Execution `pending_dispatch`       | `cancelled`         | Preserve the Decision; mark the unstarted Execution cancelled. |
| `dispatching`, `running`, `execution_unknown` | `too_late`          | Leave unchanged; execution may already have started.           |
| `cancelled`                                   | `already_cancelled` | Idempotent success, no new event.                              |
| `denied`, `succeeded`, `failed`               | `already_finished`  | Return the unchanged receipt.                                  |

The request row lock serializes cancellation with Decision commits and the dispatch claim. A
successful cancellation guarantees no executor will run for that request, including after restart,
a queued dispatch task, or a late approval. Claiming is the cutoff even before
the executor is invoked. Cancellation does not signal executors or kill processes; disconnecting
or cancelling an HTTP/MCP wait does not cancel the underlying ActionRequest.

A successful cancellation appends one canonical `cancelled` event with the authenticated `actor`
and timestamp; every other event leaves `actor` null. An unclaimed Execution retains null
`started_at`, result and error, with `completed_at` set to the cancellation time. The cancelled
request stays readable by its submission idempotency key; an intentional new attempt needs a new
key.

## Delivery: durable events and bounded waits

The durable Action event sequence (`action_event`, exposed at `.../events`) is the
result-delivery surface. `after_sequence` is the last sequence number the caller already holds;
polling with it is a cheap, idempotent no-op once no new events exist, so a caller can safely poll
from submission to a terminal state without missing or duplicating a transition.

Actions publishes this sequence to the `subscription_dispatcher` peer for
[Action subscriptions](../subscriptions/docs/api.md), whichever Action groups are configured.

`ActionService.GetActionRequest` reads a receipt once; `WatchActionRequest` sends its current
receipt and follows committed changes until the requested Decision or terminal state, or the client
deadline. The app forwards these RPCs over Connect. MCP tools expose bounded waits through the Go MCP frontend. The Go watch subscribes to
store notifications before reading, so a commit racing setup is observed; a reconnected listener
wakes the watch to reread durable state. See [receipt reads and waits](SPEC.md#receipt-reads-and-waits).

The dispatch coordinator re-reads every pending dispatch at startup and whenever the API's broker
wakes it: inserting an Execution in `pending_dispatch` notifies a payload-free channel in the same
transaction, a group regaining health wakes it on its own replica, and losing or re-registering
the listener wakes it too, so a commit made while the listener was down is still found. A failed
re-read retries with exponential backoff; there is no periodic re-read.

`//agentplane/action_service/internal/worker:integration_test` runs with Go's race detector. Its concurrent-worker
case holds five dispatch rows until two workers are waiting, then verifies each request runs once.

### Trusted read-only services

`service_readers` grants exact service SPIFFE IDs read-only access to the request and catalog
methods. Ordinary callers remain owner-scoped. Service readers receive the same request view as
its owner and no submission, cancellation, operator, or delegation grant. The Actions subscription
provider verifies source ownership before exposing Action events to a subscriber.

## External MCP frontend

The standalone [MCP edge](../mcp_edge/README.md) serves `/mcp` and OAuth protocol routes. It
authenticates external bearers, resolves each Connection to its current live Identity, and delegates with the MCP edge service
SVID and typed Connection provenance. The Action Service does not
serve `/mcp`, ConnectionService, or the external OAuth protocol. See the edge's
[MCP handler](../mcp_edge/internal/mcpserver/server.go) and [bearer verifier](../mcp_edge/internal/authserver/tokens.go).
The `basic` `PolicySet` controls Environment egress; it does not grant MCP edge authority.

### External OAuth

The MCP edge's optional `oauth` settings enable its Go authorization server: discovery, dynamic client
registration (DCR), CIMD, authorization, token (code and refresh), revocation, and callback
endpoints. It pins an upstream OIDC issuer, client, and operator subject; only a verified sign-in of
that operator completes authorization. The consent page chooses a new Connection or a confirmed
reconnect and a live Identity. A consent decision is one-shot and
version-checked; code exchange rechecks the choice, activates the grant, and issues local tokens in
one database transaction. Replaying an exchanged code revokes that grant.

Local access and refresh tokens are opaque; PostgreSQL stores their SHA-256 digests. The upstream
provider refresh token must be recoverable for renewal, so it is stored as plaintext in
the MCP edge database's `oauth_authorization.upstream_refresh_token`; the current design accepts
plaintext database storage. Each `/mcp` request resolves the grant to its Connection's live bound Identity. Grant
identity and provenance are retained on newly admitted Action receipts, with the authenticated
component actor kept separate from the effective Identity. Actions does not resolve the Connection
or treat its IDs as authority. Receipts written before attribution recording, and direct calls, have
no delegated actor or provenance; neither is reconstructed. Local token revocation revokes the
grant; upstream account revocation is separate.

Configure `base_url`, `integration_app_url`, `upstream_issuer`, `upstream_client_id`,
`upstream_client_secret_file`, `upstream_subject`, and `approving_operator` in the optional `oauth`
settings. See the edge's [Go OAuth configuration](../mcp_edge/cmd/config.go), the
[authorization server](../mcp_edge/internal/authserver/authserver.go), and the
[ConnectionService contract](../mcp_edge/api/connection_service.proto).

| Tool                         | Use                                                                                                                                                                   |
| ---------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `list_actions`               | Compact `{group, name, available, allowed_profiles}` entries; optional group filter, `limit` (default 30, max 100), keyset `after`/`next_after`.                      |
| `get_action_group`           | One group's availability, MCP connection state and per-tool schema warnings.                                                                                          |
| `get_action_policy`          | The effective policy of a `target`: `"self"` (default) or an Identity by UID; its bindings, the sets that resolved, and the auto-approval list.                       |
| `get_action`                 | One definition by group/name, including accepted profile IDs and schema-validation status. `include_fields` selects `input_schema` and `description`.                 |
| `list_execution_profiles`    | Configured profile IDs and non-secret descriptions.                                                                                                                   |
| `get_execution_profile`      | One configured profile's ID, mode and description.                                                                                                                    |
| `request_action`             | The request envelope under `request`, including optional `execution_profile_id`; a used key is refused. Answers like `get_action_result`, or `respond_with: receipt`. |
| `get_action_request`         | One own-caller receipt by exactly one of `request_id` or `idempotency_key`; the key lookup recovers a submission whose response was lost.                             |
| `get_action_result`          | The outcome as the tool that ran answered, named and waited on like `get_action_request`; see below.                                                                  |
| `cancel_action_request`      | Own-caller pre-claim cancellation by request ID, without a version; returns canonical outcome and receipt.                                                            |
| `list_action_request_events` | One own-caller event page; `after_sequence`, `limit`, optional `next_after_sequence`.                                                                                 |

Every tool that returns a wide model takes `include_fields` as a **pure allowlist over every
top-level field of that model** (top-level only, never a dotted path into a nested one), defaulting
to a curated compact list rather than `None`, so the default is visible directly in the tool's own
schema instead of living only in prose: the catalog reads (`get_action`/`list_actions`) default to
neither `input_schema` nor `description`; `get_action_policy` defaults to `subject`/`synced`/
`bindings`, widened by naming `auto_approve_if`; and
`get_action_request`/`cancel_action_request`, and `request_action` under `respond_with: receipt`,
default to `id`/`state`/`version`/
`created_at`/`updated_at`/`execution_profile` on the receipt -- `state` alone already distinguishes
pending/allowed/denied/dispatching/running/succeeded/failed/cancelled without naming `execution` --
widened by naming `input` (the submitted `idempotency_key`/`action`/`arguments`/`title`/
`description`/`execution_profile_id`, echoed back as one unit), `caller`, `caller_uid`, `decision`,
`execution`, or `execution_profile`.
Naming only the wide fields you want **replaces** the default rather
than adding to it, so keeping the compact fields alongside a widened one means naming both.
`cancel_action_request`'s nested `request` is gated the same way, under its own `include_fields`.
An unrecognized name in any `include_fields` fails the call rather than being ignored, and so does
a `request_action` `include_fields` without `respond_with: receipt`.

`cancel_action_request(request_id)` explicitly withdraws an own-caller request before dispatch
claim, without a version parameter. It returns the canonical outcome (`cancelled`,
`already_cancelled`, `already_finished`, or `too_late`) and receipt; it never interrupts an
executor. The cancelled receipt stays readable by request ID or submission key. It is independent
of cancelling or disconnecting a wait.

`get_action_result` uses the [Action result formatter](client/actionresult/results.go) shared with the sampler.
It relays an MCP group's stored `CallToolResult` with all content blocks. For other supported executors,
it returns the stored JSON object as structured content and repeats that JSON in one text block.
A request still waiting on its decision or execution says so as an ordinary result. A denied, cancelled, failed
or unknown one is an error result carrying the decision's note or reason, or the executor's error.
`request_action` answers the same way once its wait ends unless asked for its receipt, so an Action a
policy approves comes back as its tool's own answer from the one call. A receipt's `execution` has
its state, error and timing but no result.

MCP submission, receipt and result tools take one shared `wait` object (`wait_seconds`, 0 through the
MCP edge's `max_wait` setting, default 0; the setting defaults to 30 seconds;
`wait_until`, `decision` or `terminal` default terminal) rather than two flat parameters each.
Set the edge's `max_wait` and `direct_wait` in its typed settings file. The edge
does not accept environment overrides for static settings.
Waits use commit notifications rather than periodic queries. A deadline returns a receipt, not a
cancellation. On an ambiguous response, reuse the original request/key; transport or notification
failure must not prompt a new Action. Workload authorization is revalidated after a bounded wait,
before returning data. The generic MCP tool schemas never expand the dynamic Action catalog, and no
Action output-schema metadata is added.

`GetActionRequest` reads one current receipt; it has no wait options. `WatchActionRequest` is the
generated server stream, beginning with the current receipt and continuing on committed changes
until the `until` condition holds or the client deadline ends. The MCP wait options above remain
available to MCP callers.

`QueryActionRequests` reads whole requests, newest submission first. `order` `ORDER_LEFT_PENDING` instead
keeps only requests that have left `ACTION_STATE_DECISION_PENDING`, newest first by when each first left it; a
later state change keeps that place. It takes `limit` (1 through 128; 50 when absent)
and one of two continuations: `cursor`, the previous page's `next_cursor` in the same order (absent on the last
page), or `after_id`, the last request the caller already has. The page starts after that position in the
order, whatever filter applies. An `after_id` the caller may not read fails `NOT_FOUND`; one still pending in
`ORDER_LEFT_PENDING` fails `INVALID_ARGUMENT`. It filters by
`idempotency_key`, `caller_identity_uids`, `states`, `group`, `name` (needs `group`), `created_since`
(inclusive) and `created_before` (exclusive), and `exclude_policy_allowed` leaves out requests a policy
allowed without an operator. `field_mask` keeps only the
named `ActionRequest` paths of each request, and always `id`. An Identity naming another Identity's UID fails
`PERMISSION_DENIED`. It is the one RPC of this API annotated as an
Action, and its handler checks the request's protovalidate rules. A `grpc` group mounting this service on a
`grpc_endpoints` peer that dials the Action Service itself offers it to agents.

Workflow: list identifiers, fetch one input schema if needed, submit once, then wait/read the
request ID or resume events. Discovery/read failures cannot submit anything; a wrong caller sees
the same not-found response as an absent request. Discovery projects no executor configuration,
group descriptions, or hidden schemas through nested payloads.

### Direct tools

MCP Edge and the Central Sampler call annotated unary RPCs as the agent, with no Action
([agent RPC authority](../docs/agent_rpc_authority.md)). To request service authority through Actions, pass
`service_profile_id`'s value as `execution_profile_id`. The hand-written `history_wait` group still pins
`wait_for_turn` to the caller.

Other groups list explicit direct tools, which submit Actions with `decided_only`.
The generic `request_action` tool can submit any allowed profile and wait for an operator when needed.

A group's `direct_tools` names Actions an external Connection also gets as MCP tools of their own
([implementation](../mcp_edge/internal/mcpserver/direct.go)), named `<group>__<action>` with the Action's
schema, description, title and annotations (mirrored from an MCP backend's `tools/list`, declared by
the Sandbox roster). `/mcp` lists only those currently offered Actions that the caller's policy
marks auto-approvable. A group offering them must not have `__` in its key, and a Sandbox group's
names must be in its roster at startup.

A call is submitted as decided-only with a server-minted idempotency key and the title
`Direct tool call`. If no policy approves it, nothing is persisted; the MCP error gives the policy
reasons and points at `request_action`. A decided call waits up to the MCP edge's
`direct_wait` setting, capped by `max_wait`, and answers through the same MCP result
formatter as `get_action_result`, so an
unfinished one names its request to keep waiting on. A configured name the caller's
policy does not cover still resolves, so it is refused with a reason rather than unknown. Listing
is per request with no `tools/list_changed`: a client holding an older list only meets refusals,
and `request_action` reaches any Action whatever the list says.

**Direct-tool retry limitation:** every direct-tool call uses a fresh server-minted
`direct-<uuid>` idempotency key. If its first response is lost after submission, the caller
has neither the request ID nor that key; calling the same tool again can submit and execute
another Action, even with identical arguments. An unfinished result names its request for later
reads; a completed direct-tool response relays the backend result.
For side-effectful calls requiring recovery from a lost first reply, use `request_action`
with a caller-chosen idempotency key and recover by that key instead.
Do not infer that repeating arguments is a safe deduplication rule: two identical calls may be
intentional.

## Action catalog

`catalog.Catalog` is the Agent-facing discovery seam: an `ActionGroup` (e.g. `github`) is the
executor/backend ownership unit, and each child `Action` (e.g. `get_file`) is namespaced under it as
the pair `(github, get_file)`. `ListActionGroups` lists every configured group with its Actions'
descriptions and input schemas; `GetAction` looks up one Action directly and fails `NOT_FOUND` for
an unknown group or action. Both are workload-authenticated reads with no owner-scoping, since the
catalog is the same for every caller.

Group bindings are reviewed runtime configuration, not a dynamic registry: each Action Service
replica reads `action_groups` from the settings file when it starts ([configuration](cmd/config.go)).
`catalog.MCPBinding.config` is never exposed by discovery; only the human-authored executor description is.

The catalog is also the admission and routing authority: `ActionService` resolves the submitted
structured `action: {group, name}`, rejects unknown or unavailable groups/Actions and unbound groups before persistence,
and validates arguments against the advertised JSON Schema before persistence or provider
evaluation. Invalid arguments fail `INVALID_ARGUMENT` without reserving the idempotency key. An accepted
key is reserved for its caller: `SubmitActionRequest` refuses a repeat with `ALREADY_EXISTS`, and
`QueryActionRequests` with `idempotency_key` returns the request it named, combinable with the other filters.
Dispatch uses the executor bound to that group. `store.Store` owns persistence and lifecycle,
not a second admission registry. Built-in executors supply their typed contracts' definitions at
startup; the catalog owns admission and routing thereafter.
Dispatch resolves the identity again, so a removed action is terminally refused rather than rerouted or
retried. Each service replica may own its own current MCP session; the database-backed
single-Execution claim and lease token, not the MCP connection, fence dispatch and keep a lost
attempt from being replayed.

`cmd/main.go` builds a supervised `mcpexec.Executor` for each `catalog.MCPBinding`, a
`sandbox.Executor` for each `catalog.PodBinding` and the owning service executor for each
`catalog.ServiceBinding`. The MCP executor discovers upstream tools through
its Go SDK session; Sandbox Actions come from the configured template roster and are offered after
startup validation ([sandbox Actions](sandbox/README.md)).
[Service Actions](session_delegation/README.md) use the selected execution profile for every backend call.
Echo is only an explicitly injected test executor, never a production default.

An empty catalog starts with no offered actions. An explicitly configured missing/non-file YAML
path aborts startup rather than silently selecting that empty catalog. Missing bindings and unsupported kinds fail
settings validation without echoing input values. All bindings are validated before any server is
launched. All MCP groups start unavailable with independent supervisors; service startup does not
await a backend. Connection/initialization and discovery are bounded to 15 seconds; retries use
exponential jitter (up to 30 seconds), reset after 30 seconds of stable availability. Mounted
credentials and OAuth linkage recover without restarting the service. Invalid catalogs clear
offered Actions and retry on the connected session; transport failures replace the client and
retire that generation without cancelling concurrent calls. Connected sessions refresh periodically
and on tools-list/linkage notifications. Group diagnostics expose replica-local lifecycle, safe
reason, last successful discovery, consecutive failures, and next retry time.

Authorized pending dispatches stay unclaimed while their group is unavailable; the group's return
to health wakes the dispatch coordinator to retry eligibility. Canonical grant checks precede the availability gate under
the claim's row locks, so revocation still fails unstarted work. Removed groups/Actions and
incompatible schemas remain terminal. New requests to known unavailable groups return an explicit
`UNAVAILABLE` error, not unknown-action. Replica-local health is never stored in Postgres.

### Authoring RPC-backed Actions

A `grpc` group publishes a service's annotated gRPC methods. Set
[`action`](../proto/action.proto) on each published unary method, with an effect and an agent-facing
description. [`serviceexec`](internal/serviceexec/binding.go) derives the input schema from the request
message and its protovalidate rules, using the endpoint's reflected descriptor. Use `agent_field_description` for guidance the type and rules
do not convey and `action_omit` for fields that have no meaning in the Action. A write that fails
without a definite backend refusal ends with an unknown outcome. A refusal from the backend's
admission, or an error its handler returned, is definite.

An `EXECUTOR_KIND_GRPC` group names a `grpc_endpoints` key and a service's full name; its key, title
and description are the group's own, so one service can be mounted as several groups, on one endpoint
or several. Its Actions are the service's annotated unary methods, reflected on each read, and each
allows only the group's `service_profile_id`: agents call the same methods directly as themselves. A receiver's `service_delegation` covers its Action
methods without listing them ([`ServiceDelegationFromConfig`](../identity/auth/service.go)), so a new Action
needs no delegation setting. The group takes no per-Action settings. Discovery exposes the full RPC method, and requests retain
the method recorded at admission. The App keys its presentations by that method, so one renderer serves
every mount. A `history_wait` group names its History endpoint the same way.

### Authoring built-in inputs

For Actions without an annotated RPC, keep names, wire input structs, constraints and metadata in
the group's lightweight `contract` package. Construct `catalog.Input[T]` with `catalog.NewInput[T]`: reflection uses `T`,
and `Decode` returns that same type after schema validation. Use `json`/`jsonschema` field tags for
presence, nullability and constraints, and plain `int` fields for integers. A deployment
constraint belongs in the contract builder's schema configuration, applied to a fresh schema.
Do not maintain a parallel argument-schema document, decoder destination map, or Python model for these inputs.

The shared Sandbox Action vocabulary lives in [action.schema.json](sandbox/contract/action.schema.json).
The pinned `quicktype-core` generates both language enums: Go uses `just-types-and-package` with
`package=contract`; Python uses `just-types`. Python callers read the standard `Enum` members'
`.value` strings. Deployment-owned group keys stay in cdk8s configuration.

```mermaid
flowchart LR
    go["Go contract package<br/>names, structs, field constraints"] --> reflect["catalog.NewInput[T]<br/>invopop/jsonschema"]
    binding["Deployment constraints"] --> reflect
    reflect --> schema["Draft 2020-12 JSON Schema<br/>local reference graph"]
    schema --> advertise["Executor.Actions → catalog<br/>admission and discovery"]
    schema --> compile["argumentschema.Compile<br/>santhosh-tekuri/jsonschema"]
    compile --> decode["Input[T].Decode → typed handler"]
    names["JSON Schema Action-name enum"] --> gen["quicktype_codegen → quicktype-core<br/>Go and Python enum renderers"]
    gen --> go
    gen --> cdk8s["cdk8s staging and policies"]
```

Sandbox builds admission and execution profiles for exec from the same type. Admission uses current
binding maxima; execution uses stable hard ceilings and clips requests to current maxima in the
inventory. Preserve that distinction when changing the builder: a previously admitted request must
survive a settings change. Other input constraints agree across advertisement and typed decoding.

### MCP discovery and execution

The supervisor publishes one complete, compiled catalog per group and replica. Execution checks the
arguments against that snapshot without a separate `tools/list`. Before `tools/call`, it renews the
lease and checks that the session and schema are still current. A notification invalidates the
snapshot immediately, including a discovery already in flight. The supervisor lists again before
dispatch resumes. A late notification from a retired session has no effect.

Every group also polls, including servers that send no notifications. With the default timings,
the supervisor starts a refresh 15 seconds before the five-minute snapshot expires. A slow refresh
can leave a gap in availability. A silent change can go undetected until the next refresh, so the
backend must still enforce its own schema and permissions. The SDK's list cache cannot extend this
window. Operator previews perform their own read-only discovery.

Discovery never grants authority. Dispatch still checks grants under the claim locks. OAuth
requests check the live linkage and reject a changed bearer until a new session discovers its
tools. If availability changes after the claim, execution can fail with
`EXECUTION_ERROR_KIND_MCP_UNAVAILABLE` before sending the call. Check the group's last discovery
and lifecycle diagnostics for the cause. No request timings are attached to a local refusal.
A transport failure during the call leaves the outcome unknown. Never replay the call automatically.

Operators follow linkage with the `OperatorActionService.WatchMcpServers` stream, which opens with one
`upsert` per linkage and `caught_up`, then sends later `upsert` frames, or `reconnect_required`. They manage it
with `StartMcpServerLinkage` and `DisconnectMcpServer`; the provider returns to the app's
unauthenticated `/mcp-linkage/callback?state&code` endpoint, which calls
`LinkageService.CompleteCallback` with the single-use state. Operators also call
`ActionService.ListActionGroups` through the app's Connect transport: the same group diagnostics
above (lifecycle, reason, last
discovery, failures, retry time), for every mcp-kind group regardless of auth mechanism, so a
static-bearer group's connectivity is visible to operators too, not only OAuth-linked ones. Startup
unwinds already-opened adapters, including a partially started adapter. Drain fences claims and
reconnects but retains published connections through execution completion persistence. Shutdown
joins supervisors and bounded connection cleanup after draining service tasks, then closes Kubernetes
and database resources.

Each linked MCP server is configured with either a fixed `client_id` or `use_shared_cimd`. The
Action Service has one `mcp_client_metadata` setting for its public CIMD identity. The MCP edge serves
the document without authentication at `/oauth/client-metadata.json`, retrieving it from Actions over
gRPC. The document uses its own URL as `client_id`, lists the callbacks of every
configured MCP linkage using it, and declares public token authentication. Link start uses the
shared CIMD only when authorization-server discovery advertises
`client_id_metadata_document_supported`; it fails closed otherwise.

Requests, execution payloads and durable rows use `action: {"group": "everything", "name": "echo"}`.
The fields remain separate throughout discovery, validation and dispatch; no concatenated identity
is accepted.

## Action policy sets and bindings

`PolicySet` and `PolicyBinding` supply Action policies. The Go
[`informer`](internal/admission/informer/informer.go) watches the policy namespace's sets, bindings and
Identities and maintains the effective Action-rule index. The generated policy view and admission use
the same missing, refused and resolved-set information; the Action Service does not write PolicyBinding
status. The Go
[`policies.Provider`](internal/admission/policies/provider.go) evaluates `autoApprove` grants at admission;
a matching allow records `PolicyEvidence`, including the matched rule and any resolved GitHub
repository. A set has no deny form: no match leaves the request for a human. The Go
[`rpc.SubmitActionRequest`](internal/rpc/submit.go) validates arguments and decides before persistence.

The Go admission implementation lives under `internal/admission`; the Python `policies/`
authoring package and its `resources` target remain at their existing path for cdk8s and
system-test consumers.

Use `GetActionPolicy` or `WatchActionPolicy` with `identity_uid` to inspect an exact
Identity incarnation. Both methods also accept `subject.namespace` and `subject.name` for a
ServiceAccount. See the [policy read and watch contract](SPEC.md#action-policies).

The Go integration app obtains PolicySet names from the Policy Controller's
`ListPolicySetNames` gRPC API through [`AppService.GetEnvironmentForm`](../app/internal/httpapi/appconfigapi.go).
Its effective action-policy view comes from the Action Service's generated `WatchActionPolicy`
response. The Python
`policies/resources` parser remains in cdk8s policy authoring and Python test support; Python Pydantic
models are used by test clients, not by the app runtime. Policy resolution and admission remain in the
Go informer and provider. Actions calls [GitHub Observer](../github_observer/README.md#reads-for-actions)
over mTLS for anonymous repository visibility. If the peer is missing or cannot confirm public
visibility, the public-repository rule cannot auto-approve the request.

The end-to-end proof is the `test_pod` Session delegation case ([scenario](../system_tests/scenarios/session_delegation.py)),
in which one Identity creates and drives a Session of another under a PolicySet grant (see [the system tests README](../system_tests/README.md)). The Go service's startup, MCP execution recovery
and OAuth edge composition are covered by `//agentplane/action_service/cmd:integration_test`.

## Authentication boundaries

`caller_service_account_namespaces` is the namespace allowlist for workload SVIDs resolved through
PolicyService. `policy_namespace` names where Identities, PolicySets and PolicyBindings are read.
Neither setting approves Actions or selects an MCP destination.

If the policy index is unavailable, `policy_recovery_wait` bounds how long a new RPC can wait for
recovery before admission. Omit it or set it to `0s` to fail immediately. The RPC deadline and
service shutdown can end the wait earlier. On recovery the gate checks credentials and bindings
again before calling the handler. A denied caller never waits for a grant.

The [workload resolver](../identity/auth/) resolves a verified client certificate to the live Identity
its WorkloadCredential names. It rechecks credential validity and the Identity incarnation on calls
and watches. Owned workloads retain their existing incarnation checks; standing workloads require
no Environment or Pod. A service certificate proves only its exact SPIFFE ID and supplies no workload,
ServiceAccount or Pod proof. Headers never choose the caller.

An external-MCP-only installation can omit `caller_service_account_namespaces` and configure only
remote MCP Action groups. In that mode Actions does not load Kubernetes configuration; workload SVID
calls are refused, while service SVID authentication and the MCP edge's Connection delegation remain
available. When workload namespaces are configured, every workload SVID is resolved through
PolicyService and those namespaces bound the lookup. Pod groups still require Kubernetes at startup
for execution, inventory and provisioning. The namespace setting defaults to
an empty list and should be omitted in service-only mode.

Operator/BFF calls use `OperatorActionService`, gated by the configured OIDC verifier. Without
`operator_oidc`, operator requests are refused.

The service image runs Goose migrations before opening listeners or starting workers. Its
`--migrate-only` mode uses the same code path for fixture checks. Each deployed environment gives
the service its own `actions` database and login role on the namespace's shared
CNPG cluster `postgres` (`cluster/cdk8s/agentplane/`),
separate from the integration app's database. Schema versions, adoption and rollback:
[SPEC.md § Durable storage](SPEC.md#durable-storage).

Actions stores the public JSON result at completion for every group, including Threads.
Retries and history reads return that document even if the backend RPC schema changes.

### Service certificate admission

Optional `service_readers` grants exact service SPIFFE IDs the existing read/catalog methods.
These principals remain read-only and carry no Kubernetes account or Pod proof. `operator_services`
names transport actors allowed to carry a separately verified operator OIDC token; a certificate
alone grants no operator authority, and a Kubernetes bearer cannot supply that proof.
`connection_delegation_service` names the exact MCP edge certificate actor for the existing
Connection delegation methods. The live effective Identity's PolicyBindings remain its only Action
grants. An actor's own bindings or reader role never become the effective caller's grants.

The optional `session_delegation_service` setting names only the Central Sampler SVID. It admits
Session-provenance calls to `ListActionGroups`, `ListExecutionProfiles`, `GetExecutionProfile`,
`SubmitActionRequest`, `CancelActionRequest`, `QueryActionRequests`,
`GetActionRequest`, `WatchActionRequest`, `GetActionPolicy` and `ListActionRequestEvents`. The sampler receives
no direct service-reader or bearer role, and its effective Identity still needs its own live Action
PolicyBinding. This receiver setting defaults to disabled. Release and pin the receiver image before
enabling it or deploying a sampler client that calls these methods.

The service always admits its own SVID to reflection on its own API, for the `grpc` executor. When
`service_delegation` names that SVID, it also admits it to each Action method: with Action provenance as the
request's caller or, under an Action Service profile, as itself. It can query every request and
read its events. It must name an Identity to read policy.

These settings require the listener's SPIFFE client trust and default to no service grants.
Receiver settings no longer accept `reader_accounts` or `connection_delegation_actor`; Connection
delegation is configured by `connection_delegation_service`. The listener admits only SPIFFE client
certificates (`spiffe`).
Mixed service/bearer credentials fail closed except the explicit service-plus-operator-OIDC
path. The listener verifies every presented certificate before method authorization.

## MCP executor transports

The Go `mcpexec.Executor` keeps one MCP session for each configured group. Its
`catalog.MCPBinding.config` accepts a stdio launch (`command`, optional `args`, `env`, `cwd`, and
`transport: stdio`) or a streamable-HTTP endpoint ([configuration](internal/mcpexec/config.go)):

```yaml
transport: streamable-http
url: http://127.0.0.1:8000/mcp
auth: none # or `oauth` with `server_id`, or `static_bearer` with `bearer_file`
```

HTTP uses the Go MCP SDK's Streamable HTTP client transport and session, including JSON/SSE
responses and session shutdown. Both transports use the same catalog refresh, live schema
validation, result recording, and ambiguous-call failure path; a failed `tools/call` transport
exchange is not retried. The Execution's `result` is the tool's `CallToolResult` in MCP wire shape
(`content` blocks of every type, `structuredContent`, `isError`, `_meta`), tool errors included.
HTTP config rejects userinfo and URL queries/fragments, stdio launch fields, and `Authorization`
in configured headers. `auth: none` sends no credentials. `auth: oauth` names a
configured `mcp_servers` linkage through `server_id`; the Go SDK's OAuth handler reads that
linkage's current access token for each request, and the group stays unavailable until the linkage
authority reports a current link ([§ Action catalog](#action-catalog)). `auth: static_bearer`
reads `bearer_file`, a mounted secret, once when the transport is built and sends it as the bearer
on every request; an unreadable or empty file makes the group unavailable. The production
composition uses this same transport selection. Invalid discovered schemas or duplicate supported tool names
make the entire group unavailable, clearing stale Actions. Invalid live schemas are refused before
`tools/call`. Production startup and shutdown report only the group and failure category, not raw
transport exceptions or endpoint values.

### OIDC operator adapter

`operator_oidc` selects pinned RS256 JWT verification for the Action audience. Authentik's target
provider policy governs who can obtain that audience; the service does not maintain a second subject
allowlist. The destination records the actual token issuer and subject, not a shared BFF identity. The deployment writes `operator_oidc` in the required Action Service YAML settings file; staging
targets the Authentik `agentplane-staging-actions` provider. See
[`../docs/operator_federation.md`](../docs/operator_federation.md) for settings and test evidence.

## Action live updates and approval Web Push

`ActionService.WatchActionRequests` subscribes before reading the set it opens with, then wakes on PostgreSQL
Action commit notifications. Each replica has its own LISTEN connection; none depends on the process
which accepted the write. Notification loss terminates streams explicitly. Reconnection obtains an
authoritative opening rather than treating NOTIFY as a durable log. Operator bearer authorization
is rechecked on updates and keepalives. The app forwards this stream over Connect.

`OperatorActionService.WatchMcpServers` follows committed linkage/token-state changes on every
replica, and sends an `upsert` when a linked token expires without a write. The watch opens
with one `upsert` per linkage and `caught_up`, then sends `upsert` frames as rows change.
The service rechecks authorization before every frame and ends at bearer expiry or with
`reconnect_required`.

`WatchActionGroups` includes every executor kind by default. The MCP tab selects the MCP executor
kind in its request for replica-local health.
An optional field mask selects fields relative to each group. The key always survives.
Only changes to the authorized projection trigger upserts. `WatchExecutionProfiles`
sends a complete snapshot on connect and renews on drain. Profile configuration is static
per replica. Its optional mask always retains the profile ID.
The app
follows the MCP linkage and group watches independently and joins their latest snapshots by group key/server ID
rather than coupling their change rates.

The optional `web_push` configuration enables browser subscription storage and background delivery:

- `private_key_pem`: stable VAPID private key, supplied through deployment secret management;
- `subject`: VAPID contact URI;
- `public_base_url`: integration-app origin used for Action links;
- `allowed_push_hosts`: exact reviewed HTTPS browser push-service hostnames.

Staging enables it (`cluster/cdk8s/agentplane/staging.py`): the VAPID key comes
from the SOPS Secret `agentplane-staging-web-push-vapid` through
`AGENTPLANE_ACTIONS_WEB_PUSH__PRIVATE_KEY_PEM`, `public_base_url` is the staging app origin, and
the allowed hosts are FCM and Mozilla's push service. Testing configures no `web_push`; its
`CreatePushSubscription` call answers `FAILED_PRECONDITION`. Browser subscriptions are registered,
listed, watched and removed through the operator-authenticated native gRPC `WebPushService`; the
integration app forwards its browser management requests through federation, so Authentik controls
access at registration and on later operator API requests. A registration stores the
`x-agentplane-browser-user-agent` metadata value, if supplied, truncated to 300 characters. Stored
subscriptions are notification-only and do not confer decision authority. Background delivery has no
operator bearer with which to recheck Authentik policy, so revoking an account does not retroactively
delete an existing subscription; remove it on the next authenticated management request or through the subscription store. The sender
rejects other endpoint hosts, credentials in URLs, non-HTTPS ports, and redirects; deployed network
policy must also constrain push-service access. VAPID rotation requires browser resubscription.

Delivery uses committed Action state, PostgreSQL NOTIFY wakeups, and per-browser delivery records.
A short subscription-row lock serializes network sends from different replicas without holding an
Action row lock. Successful send acknowledgement advances the delivery record; transient failure
leaves it retryable. Startup/reconnect and a 30-second background recovery sweep find missed work.
The open Actions page does not poll. Browser deletion cascades its delivery records. A crash after
send but before commit may resend; stable notification tags/topics collapse repeats. This is not
exactly-once delivery and a push-service acknowledgement is not proof of device display.

Only pending requests need an actionable notification. Requests resolved before reconciliation
need no new alert. Chrome revokes notification permission from origins it judges spammy (many
notifications, little engagement; seen on Android), so a browser gets at most one push per
reconciliation, covering every change since its last one, under one push `Topic` so a push service
holding messages for an offline device keeps only the newest. The service worker answers each push
by listing the Actions waiting now and showing one notification under one tag: the Action itself
with Approve/Deny when one waits, a count and first titles when several do, nothing when none do
(shown and closed at once, since Chrome requires a visible notification per push). Push payloads
contain Action identity/version, not arguments, credentials, or results. Notification buttons use
the integration app's ordinary operator session and canonical Decision contract.

## Shutdown budgets

SIGTERM/SIGINT mark readiness unavailable, stop admission, and drain dispatch and background
supervisors. The gRPC server allows five seconds for open calls to finish before closing its
connections; execution shutdown is owned by the worker. Both deployments allow 60 seconds for
termination. Go probes use gRPC health: the default readiness service and `livez` for liveness.
See [service shutdown](cmd/main.go) and [execution ownership](SPEC.md#execution-ownership-and-shutdown).

Execution renewals run every third of the granted lease duration, with each renewal RPC bounded by
the same interval, so a call outlasts its lease window rather than being swept from under it. The
entire MCP execution exchange has a 10-minute deadline; a sandbox command is bounded by the
`timeout_seconds` it was submitted with. Cancellation joins the local exchange and renewal tasks;
it cannot establish that a remote effect was cancelled.
