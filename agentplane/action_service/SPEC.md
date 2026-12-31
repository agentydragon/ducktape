# Action Service

The service owns durable ActionRequests, Decisions, and single-shot Executions. Authenticated
callers see only their own requests; the separate operator interface can review and decide them.
Caller-provided provenance never assigns authority. A caller-scoped idempotency key is accepted
once: a repeated key is refused, and the request it named is recovered by looking it up by key,
never by another submission.

The `agentplane guide /actions/index.md` command and MCP Edge's read-only `get_guide` tool use the shared
agent-facing Markdown guide assets. Documentation describes
workflows; live Action schemas, policy and backend admission determine current capabilities and access.

The public `LinkageService` gRPC API completes MCP OAuth callbacks and returns the shared Client ID Metadata
Document. It requires no bearer: callback state is a single-use, expiring capability and the metadata is public.
The app and MCP edge present these operations over HTTP at the public protocol boundary.

## Configuration

`AGENTPLANE_ACTIONS_CONFIG_FILE` names the required YAML file. Unknown keys and multiple documents
are refused; scalar and nested environment variables do not override static settings. The Python
`Settings` model describes the complete non-secret file rendered by the deployment.

`rpc.listen_address` accepts a TCP bind address or an [inherited TCP listener](../net/listener/README.md)
such as `fd:3`. Both use the same TLS and authentication settings.

The database URL comes only from `AGENTPLANE_ACTIONS_DATABASE_URL`; the VAPID key comes only from
`AGENTPLANE_ACTIONS_WEB_PUSH__PRIVATE_KEY_PEM`. MCP OAuth client IDs may use `client_id_file` to
read an existing projected Secret instead of a literal `client_id`. A server selects exactly one
of those sources or shared CIMD. Startup reads these inputs and validates the effective configuration
before serving.

## Metrics

The Action Service exports an OAuth token-request histogram over OTLP with seconds, operation and
outcome dimensions, and explicit bucket boundaries. The OTLP stream also includes selected Go runtime values
(goroutines, heap allocation/in-use/reserved bytes, GC count and cumulative pause time) and Linux
process values (CPU time, resident memory and open file descriptors). These OTLP metrics are not
series-equivalent to the former Prometheus Go and process collectors: in particular they do not preserve the
complete `go_memstats_*` family or `go_gc_duration_seconds` histogram/quantiles. Cumulative temporality
is required by the shared Alloy-to-Mimir conversion pipeline.

## Durable storage

The service owns the `actions` database. Action identity and lookup fields use SQL columns;
immutable event actors and decision policy evidence use the canonical `Principal` and
`PolicyEvidence` protobuf messages as binary snapshots. Arguments, execution profiles, results and
errors use PostgreSQL `json` to preserve opaque values, including escaped NUL and lone surrogates.
Service executors serialize RPC replies with protobuf field names and include any public
response wrapper. Store that JSON once. Replay never decodes it against the current RPC schema.

The service applies Goose migrations before opening listeners or starting workers. Replicas use
the environment's rolling deployment profile, and a startup probe waits for migration and service
initialization before normal health checks begin. Goose serializes concurrent starts with its
PostgreSQL session lock. Schema changes must remain compatible with old and new replicas during a
roll. Empty databases start at [baseline 39](migrations/00039_baseline.sql). For older backups,
follow the [restore procedure](../postgres/migrate/README.md#postgresql-baselines).

Nullable delegated actor snapshots and typed Session or Connection/grant UUID columns record
attribution. Absence denotes a direct call or an admitting writer that predates attribution
recording. Readers never infer missing proof.

## Built-in input contracts

Sandbox and orchestration Action inputs have one Go contract per wire shape. The same typed
contract produces the advertised JSON Schema and validates arguments before decoding them for its
executor. Objects reject unknown properties, including nested objects. Optional nullable fields
accept absence and explicit null; required fields remain required. Integer inputs use Go's standard
JSON decoding: send integer literals such as `60`. Field constraints enforce their allowed ranges.
Invalid arguments expose no validator detail that could quote their values.

Sandbox exec admission advertises the deployment's current timeout and output maxima. Execution
accepts the stable hard ceilings (3600 seconds and 1,000,000 bytes), then clips to the current
deployment maxima. This lets an already-admitted request execute across a settings change that
lowers those maxima. Both profiles derive from the same typed input contract.

Reflected service Actions use exact protobuf RPC method names for discovery, submission, policy
matching and execution. The separate Action annotation name has been retired. Historical request
receipts retain their stored Action name and RPC method pin and remain readable; frontend renderers
key by that method pin. Go and Python Sandbox Action names
are generated from a shared JSON Schema enum. Externally supplied MCP schemas and policy-authored
argument schemas retain their own JSON Schema contracts.
The Action Service compiles `pattern` and `patternProperties` in Unicode-aware ECMAScript mode.
An MCP tool whose input schema is a JSON object but cannot be compiled remains available with an
input schema warning: Agentplane forwards object arguments without checking that tool schema at
admission or execution. The backend may validate them. Policy schemas and built-in input contracts
remain enforced. Action reads report a typed input-schema validation status: enforced, not enforced
with a compile-failed reason, or unknown. Missing status means unknown. Group inspection and the MCP
servers page derive warnings from this status. Warnings clear when discovery observes a usable schema.
The `argument_pattern_budget` setting (1 second by default) bounds the pattern matches of
one schema check. Checks of one schema that has patterns run one at a time; waiting for an earlier
check is bounded by the caller's own deadline, not by this budget. If a compiled pattern exceeds the
budget or the matcher fails, Action Service refuses the schema check. Admission returns
`UNAVAILABLE` and execution records `INTERNAL` before contacting the backend. An evaluation failure
during compilation makes the MCP tool unavailable.

## Caller admission and Connection authority

The shared TLS listener admits workload Identity SVIDs and exact service SPIFFE IDs. A workload
certificate resolves to the live Identity incarnation named by its WorkloadCredential, and requires
a live PolicyBinding. Owned workloads retain their existing incarnation checks; a standing workload
requires no Environment or Pod. The service reads every Identity through PolicyService (required `policy_service`
setting). Service certificates supply no workload, ServiceAccount or Pod proof.
Kubernetes bearer tokens are refused, including valid tokens for the former audience. No TokenReview
client is constructed for receiver admission. `reader_accounts` and `connection_delegation_actor` are
not accepted receiver settings. The shared listener schema has one authentication mode, `spiffe`, and
refuses any other mode while decoding, so a `kubernetes_bearer` entry stops startup rather than
granting nothing.
Operator RPCs retain their separately verified OIDC contract and explicit service-plus-OIDC exception.

The Gate admits only explicitly listed full gRPC method names; any other method is denied before
its handler runs. ActionService methods use workload admission, while OperatorActionService,
WebPushService and the MCP Edge's explicitly supplied ConnectionService methods use operator OIDC.
Health methods remain public. Linkage methods remain bearer-free because the callback verifies its
single-use state itself and the client metadata document is public. A new RPC stays denied until it
is assigned an explicit boundary.

Operator integration summaries use only the saved request UUID. GitHub resolves up to eight distinct label names from a recorded issue update through the linked MCP server and returns their colors. Gmail reads thread subjects for
recorded thread reads, relabeling, draft replies and search results. Its resource summary reads
draft and message subjects, label names and filter rules. For message and thread receipts, Gmail
resolves label IDs in the successful saved result after verifying that the current mailbox
contains the exact message or thread. Draft replacements and deletions, label changes and filter
deletions look up the target only while approval is pending. Tana reads node and
workspace names for supported Actions using an allowlist of recorded ID fields. Tana's
`list_workspaces` has no filter, so the service returns only the workspace named in the saved
request. The service uses fixed read tools and tries up to eight distinct IDs within its shared
two-second lookup budget. It omits unavailable results. These reads create no Action request,
Decision or Execution. Provider metadata can change later. The original IDs stay on the receipt.

`GetGitHubPushFilesPreview` resolves the recorded target branch of a pending `github.push_files`
request through the linked GitHub MCP server. It then reads up to eight distinct, unambiguous
paths at that commit under the same two-second budget. The response includes only verified text
up to 64 KiB per file. A missing branch or file, unreadable content, or changed approval state
leaves the comparison unavailable. GitHub can move the branch before execution.

The shell command preview uses the recorded SSH or pod exec presentation contract to interpret the
command as shell text or an argv array. It can unwrap a recognized shell invocation such as
`bash -euc` from pod argv or a standalone literal SSH command, returning the wrapper and any
positional arguments separately. It uses no live reads.
Missing, oversized, unsupported or unparseable commands have no preview. The formatter checks
the parsed structure, but changes to layout can still affect line-sensitive behavior. The recorded
arguments remain authoritative and the operator can view them alongside the preview.

`GetGoogleCalendarEventPreview` takes the UUID of a pending Calendar Action. For an explicit
calendar ID it requests `list_events` with a one-event limit and returns only the page's calendar
title and requested ID. A get, update, delete or list-instances request also looks up its event or
series with one `get_event`, projecting identity, title, provider link, time and scope. Both reads
use the execution credential and share a two-second budget. IDs come from the stored arguments.
An unavailable preview leaves the recorded ID visible. Receipts use recorded data, including the
calendar title that `list_events` returns.

`GetGrocyReferenceSummaries` resolves exact numeric references from pending Grocy SF requests.
It reads only the types and fields defined for each supported tool, using `entities_get` and
`stock_entries_list` within the same two-second lookup budget. Product edit and shopping-item
edit or remove previews include current values for the referenced records. The Grocy server
resolves shopping-item names from the exact linked product, list and unit during the item read.
The preview reads up to 32 product-edit items and batches exact IDs by entity type. For those
product edits it resolves an old linked name only if the Action changes or clears that field.
Name-only product requests show the supplied name and proposed fields. Once a request leaves
pending review, the UI uses the names and identifiers in its saved inputs and result.

An external MCP
bearer is resolved by the edge to an active grant and Connection bound to an exact live Identity;
the edge delegates as its own component caller and carries typed Connection/grant provenance. It
does not mint or forward a workload ServiceAccount token. Nothing is admitted before the relevant
identity watch has synced.

The operator can inspect Connections, rename them, bind or unbind them to an eligible Identity, and
review their grants. Updates carry the reviewed version; an already-unbound Connection returns
unchanged. A Connection's UUID survives rename and rebind; names need not be unique. Each grant
retains its original caller and immutable grant revision, while future requests from its existing
token act as the Connection's current bound Identity incarnation. Rebinding does not require issuing
another token.

A grant is created active in the transaction that issues its OAuth tokens. Reconnect revokes the
previous grants and creates a new revision. Unbind, revocation, or loss of the bound Identity's live
admission refuses subsequent MCP authority resolution. Revoking an old grant cannot revoke its
replacement, and no Connection or grant history is deleted.

The core receives a direct workload Identity or an explicitly granted service principal. The
delegated MCP path preserves the edge service actor independently of its effective Identity caller.
The core retains the authenticated delegating actor and typed Connection/grant provenance on
its admission receipt, alongside the effective caller incarnation. It does not resolve or own
Connections, and correlation grants no authority. A service actor is its exact certificate SPIFFE ID;
historical receipts retain their recorded legacy ServiceAccount incarnation and Pod binding.
The receipt also supports typed central Session UUID provenance; accepting a Session-delegated call
requires a separate method grant. The effective caller alone governs policy, ownership and idempotency,
and is carried into execution payloads. Attribution comes only from the admitted context, never Action
arguments or the current receipt reader. Direct calls carry no delegated actor or provenance. Requests
whose admitting writer did not store the required incarnation remain explicitly unknown, including
writes by older replicas during a roll. The service never looks up a same-name live subject to fill
it in, and a caller-delegating executor must refuse requests whose required caller proof is absent.

The optional `session_delegation_service` setting admits only the Central Sampler's exact service
SVID, `spiffe://agentplane/central-sampler`, on `ListActionGroups`, `ListExecutionProfiles`, `GetExecutionProfile`,
`SubmitActionRequest`, `CancelActionRequest`,
`QueryActionRequests`, `GetActionRequest`, `WatchActionRequest`, `GetActionPolicy` and
`ListActionRequestEvents`. These calls require typed Session
provenance and a live effective Identity; the sampler gains no direct read, caller, or operator role.
Its admitted service actor and Session UUID are retained as optional receipt attribution, while the
effective Identity remains the owner and policy subject. The setting is disabled by default and
requires listener SPIFFE client trust. It is a separate admission map: the MCP edge keeps its
Connection-only methods and cannot use Session provenance.

When the Action Service mounts its own API as a `grpc` group, its SVID, `spiffe://agentplane/actions`,
can read reflection and call annotated methods. With typed Action provenance it calls as the effective
Identity. The Action Service profile sends no delegation: `QueryActionRequests` and
`ListActionRequestEvents` read every request, and `GetActionPolicy` requires an explicit Identity UID.
Only an Identity caller can omit the policy selector.

An Identity caller is admitted while a live `PolicyBinding` of the policy namespace names its
Identity incarnation, whether or not the binding grants an Action rule; the index answers only
while that Identity of that UID exists, and a watch rechecks it before every frame. While the index
cannot tell, as readiness reports, every Identity caller is refused `UNAVAILABLE` rather than
`UNAUTHENTICATED`, so a live caller retries. No Identity is a service reader. It is recorded by
name and UID on its requests and cancellation events, and owns,
reads, cancels and spends idempotency keys by incarnation: a later Identity of the same name shares
nothing with it, as it shares none of its bindings. Its policy is the bindings naming its Identity.
The [Session delegation executor](#session-delegation-actions) uses the recorded Identity
incarnation or the Action Service principal according to the selected execution profile. MCP groups
run for the Identity, and the `sandbox` group gives it boxes of its own. If an older release cannot
interpret a stored caller kind, its receipt omits the caller and has no workload owner. Executors
that act as the caller refuse that request.

Ownership reads, PolicySet subject matching and submission idempotency for direct ServiceAccount
callers remain scoped by the ServiceAccount namespace and name. A same-name replacement therefore
shares that existing read and idempotency scope: it can read the retained request and reusing its
key is refused, while that request still carries its original UID and does not become a request
from the replacement account. MCP Connections resolve to their current effective Identity; callers
with the same Identity incarnation share receipt reads and idempotency, while a different
incarnation remains isolated. Rebinding never rewrites the caller recorded on an existing Action.
Revoking a Connection stops further requests; it does not cancel an Action the core has already
accepted. Decisions stay linked to their ActionRequest rather than duplicating its caller identity;
caller-authored event actors record their verified UID when known.

## Action policies

A `PolicySet` holds typed Action auto-approval rules. A `PolicyBinding` joins an Identity or
all live Identities to sets, optionally until `expiresAt`.
PolicyService stores both in PostgreSQL and streams them to the Action Service for its configured
policy namespace. Crossplane declarations can manage records through PolicyService.
Every caller is an Identity: workload and MCP Connection bindings name Identities. The rule parser reads `PolicySet.spec`. A set with a rule that does
not parse contributes nothing; a set a binding names that is missing or refused does not stop its other sets
from granting. The operator's Action policy view reports the missing and refused sets beside the
resolved sets and effective rules. These diagnostics come from the same current resolution as
admission; the Action Service does not persist a readiness condition. It never judges a binding's
`expiresAt`: the Policy Controller deletes an expired binding.

An Identity's request for an Action of a group with a `caller_profile_id`, under that profile, is allowed
at admission without a rule: such a group (History waits) calls an Agentplane service, which authorizes the
Identity itself. Its Decision has reason `OWN_IDENTITY` and no evidence. Discovery includes each such
Action/profile pair among the auto-approval candidates whatever the caller's bindings hold.

For rules listing Actions, a string `policy.executionProfileId` matches that exact resolved
profile ID. A null or omitted selector matches only unprofiled requests. Within that scope, `exact_actions` matches a listed Action by name; `argument_schema`
also requires the arguments to satisfy a JSON Schema with plain JSON Schema semantics, so
`properties` alone never implies presence. `github_repository` requires a listed GitHub MCP call to
target one configured `owner`/`repository`: string `owner`/`repo` arguments compared
case-insensitively, a pull-request search with no query-level `repo:` qualifier, a code search
with exactly one unquoted `repo:owner/repo` qualifier. `github_public_repository` derives the
target the same way and requires a live unauthenticated GitHub lookup to confirm it public; a
lookup that fails or is unavailable matches nothing, so the request stays on the human path and is
never denied for it. `home_assistant_entity_control` confines Home Assistant's one generic
service-call tool, `ha_call_service`, to configured entities and the services configured for each:
the call must name exactly one configured entity, that entity's own domain and one of its
services, and carry no argument the kind has not reviewed and no `data` that retargets it;
anything else matches nothing and stays on the human path. This version decides from
`autoApprove` grants; there is no deny form.

Policies are evaluated once, at admission, against the objects as the service holds them then:
the caller's bindings, whose subject is matched from the verified direct caller or the effective
Identity on a delegated MCP request, and never from an untrusted request field; the existing valid
sets they name; and the first auto-approval rule that matches. A match
auto-approves with an Execution. No match leaves the request on the human path. A pattern
evaluation failure stops the policy chain and leaves the request on the human path, or refuses a
`decided_only` request before persistence. Until the watch has synced, every caller is human-only.
A later edit, expiry or deletion changes the next Action's Decision. Dispatch re-checks only caller
authority. The Decision records bindings with their resource versions, sets with their generations,
and the matching policy.
A Decision names exactly one decider: an operator, with the operator's note, or a policy, with its reason code,
description and evidence. A stored reason code this release does not name fails the read.
The request is persisted only once evaluation has finished, together with any auto-decision, so a
request is observable as pending only while it waits for a human.

An admitted workload can read its own effective policy by omitting the selector in `GetActionPolicy`.
Workloads and operators can select any ServiceAccount by namespace and name (`subject`), or any
Identity incarnation in the policy namespace by UID (`identity_uid`). The UID is a canonical UUID. An operator
must select a subject. Selecting both or supplying a malformed selector returns `INVALID_ARGUMENT`.
Service readers receive `PERMISSION_DENIED`. The typed request selects a ServiceAccount with `subject`
or an Identity incarnation with `identity_uid`.

The response identifies the selected subject and lists the bindings, resolved sets, and auto-approve
entries from the same resolution admission uses. Auto-approve entries follow evaluation order and name
the matching policy as Decision evidence does. A subject with no matching bindings has an empty policy.
This includes an unknown or retired Identity incarnation, even if a same-name successor has bindings.
While `synced` is false every request takes the human path. Verdicts, validation reports and labels
are only visible to operators. The workload view omits missing and refused sets.

`WatchActionPolicy` uses the same subject and viewer rules as `GetActionPolicy`. It sends the current
policy followed by changed snapshots, including changes in the index's availability; intermediate
states may be coalesced. Reconnection starts with a fresh snapshot. The service rechecks the credentials
while the stream is idle and before each frame; it does not impose a fixed watch lifetime.

## External OAuth consent

An enrollment names one validated OAuth authorization and expires within fifteen minutes. Its
first authenticated preview pins it to that operator's issuer and subject. That operator can
approve an eligible Identity and either a new Connection name or an explicitly confirmed
existing Connection and its reviewed version. Denial grants no authority. A different operator
cannot inspect or decide the enrollment; browser identity does not supply authority.

A decision is accepted once. Any later decision, including an identical retry after a lost
answer, is refused and requires restarting authorization. An enrollment version or existing
Connection version that changed since review also refuses the decision or activation.

The upstream authenticated operator must match the consent operator before token issuance. Consent
alone does not activate a grant. An approved enrollment permits one token-family exchange claim;
an ambiguous failure after that claim requires fresh authorization. Activation creates the grant
active in the same transaction as token issuance and revokes replaced grants. An old authorization
cannot acquire replacement consent by reusing its client, redirect and PKCE tuple.

## Cancellation

Only the authenticated owning caller can cancel a request. Session and Connection tools call as
the delegated Identity. The Action Service profile calls as the service itself, which owns no
requests. A missing or non-owned request returns a confirmed `NOT_FOUND` RPC error.
Cancellation takes no expected version;
operator-all review authority does not grant a cancellation override. Pending Decisions and approved
but unclaimed Executions can be cancelled atomically against approval and dispatch. Success guarantees
the request cannot subsequently execute, including after restart or late approval. The dispatch
claim is the cutoff, even before the executor has physically started; dispatching, running and
execution-unknown requests refuse cancellation. No interruption is propagated to executors.

Already-cancelled requests return idempotent success; denied, succeeded and failed requests return
unchanged finished receipts. Cancellation preserves prior Decisions and records the authenticated
actor and time in the canonical event history. The cancelled request stays readable by its
submission idempotency key; an intentional new attempt requires a new key.

## Receipt reads and waits

Browser Web Push signals changes to pending requests. The service worker reads current receipts before choosing
notification content or decision buttons, and owns their presentation.

`ActionService.GetActionRequest` reads the current receipt once. `WatchActionRequest` streams that
receipt immediately and then on committed changes until `WatchUntil` holds or the client deadline
ends; the last received receipt is current state. The integration app forwards the generated RPC
over Connect. The receipt read has no wait options.

Every Action Service watch bounds waiting for a stream write to clear transport backpressure at five
seconds; an exceeded bound ends the stream with `DEADLINE_EXCEEDED`. That bound does not guarantee
when the peer receives a frame: an HTTP transport may have queued it before the flush. Idle drain
behavior keeps each watch's protocol: watches with a `reconnect_required` frame send it when no write
is outstanding, while a drain that ends an outstanding write ends the stream without another frame.

MCP tools retain their bounded `wait.wait_seconds` and `wait.wait_until` options. A receipt wait can
return immediately or wait up to the MCP edge's configured `max_wait` (30 seconds by default)
for either a resolved Decision or an Execution outcome. Direct MCP tools initially wait for the edge's
`direct_wait_seconds` (30 seconds by default), bounded by that same maximum, before returning a request
ID for a still-running Action.

Allowed but undispatched/running work satisfies the Decision predicate only. Denied, cancelled,
succeeded, failed, and execution-unknown receipts satisfy both predicates. Execution-unknown is a
returnable outcome, not proof of success or permission to replay.

Waits use pushed committed-state invalidations, including updates written by another process. The
durable receipt remains authoritative; duplicate/coalesced notifications do not manufacture transitions.
Setup cannot miss a concurrent commit. A deadline returns the current receipt, while disconnect or
wait cancellation only releases the wait and never cancels or resubmits the Action. Loss of the
notification channel fails waiting explicitly; immediate reads remain available and there is no
periodic state-query fallback.

`QueryActionRequests` returns the requests the caller may read with arguments, Decision and Execution, newest
submission first or, in `ORDER_LEFT_PENDING`, only those that left `ACTION_STATE_DECISION_PENDING`, newest first by
when each first left it. Pages of `limit` continue by `cursor` or `after_id`. It filters by state, idempotency
key, submitting Identity, group, Action name (with group), a creation window that includes `created_since` and
excludes `created_before`, and whether a policy allowed the request without an operator. A `field_mask` of `ActionRequest` paths keeps only those fields of
each request, and always `id`; a path `ActionRequest` lacks fails `INVALID_ARGUMENT`. A caller confined to its own requests that names another Identity fails `PERMISSION_DENIED`. It is the
Action Service's only Action. Callers read their own requests directly. The service profile
can read every request, subject to the service profile's Action policy.

## MCP edge request path

The standalone MCP edge serves the external `/mcp` and OAuth protocol endpoints and owns
ConnectionService. It resolves an external bearer to the Connection's current Identity and calls
Action Service as its own component caller with the delegated Identity and typed Connection/grant
provenance. Action Service does not serve the external MCP or OAuth endpoints.

The edge exposes a generic MCP frontend backed by Action Service, with the same catalog,
admission, Decision, Execution, and receipt authority as its gRPC interface. Its fixed tools
discover Actions, submit/cancel requests, read receipts and results, and page durable events. A result
reads as the tool that ran answered, an MCP backend's own result exactly with every content block, and a
request without one says what it is waiting on or why it has none. A submission answers the same way once
its bounded wait ends, unless its caller asks for the receipt. A receipt reports an execution's state,
error and timing but never its result, which is only ever answered as the tool answered it. Catalog
responses omit input schemas and full descriptions unless explicitly requested. Lists and wait
durations are bounded, and backend configuration is never exposed.

A caller on an external Connection also sees direct tools: the Actions its group's reviewed
configuration names, each as an MCP tool of its own, listed where a policy bound to the caller could
auto-approve its configured direct-tool profile. A multi-profile direct tool names one allowed
profile explicitly; a change to that selection invalidates the registered call. A direct call is an ordinary Action with the same caller scope, admission, Decision and Execution. One that no policy decides is refused before anything is persisted, with the reason, so
it never waits for a human; one still running after a bounded wait answers with its request instead
of its result.

Every MCP HTTP request authenticates an access token issued by the edge's OAuth server. Reused MCP
session identifiers confer no authority. The edge resolves each bearer against the current grant
and Connection state; the Action Service separately authenticates the workload identity used for
its core calls. Operator bearers, unexchanged credential placeholders, and caller-supplied
identity/policy claims cannot acquire this authority. An Origin header does not grant authority or
categorically disqualify a caller. Browser cookies are not authentication on this endpoint.
Clients may use DCR registration or HTTPS Client ID Metadata Documents (CIMD). The edge's
authorization server metadata advertises CIMD support and public-client token authentication
(`none`); Claude requires both before it selects CIMD. Neither registration nor metadata discovery
is authority. Consent binds one eligible Identity and named Connection to the validated
authorization interaction and approving operator; upstream issuer/subject must match the explicit
operator mapping before token issuance.
One consent permits at most one token family. Ambiguous post-claim issuance requires fresh
authorization.

Refresh and bearer admission resolve current canonical grant validity and the current Connection
binding. External receipts and idempotency are scoped to the delegated Identity incarnation.
Connections retain their grant history; accepted Actions retain their submitting caller
independently of later Connection changes.
In-cluster Actions RPCs use exact service SPIFFE ID authentication for component calls and SVID
Identity authentication or delegated Identity authority for workload calls; workload tokens
do not authenticate to `/mcp`. Neither path accepts operator credentials as a caller bypass. OAuth protocol state is durable across replacement and replicas. Recoverable upstream refresh
tokens are stored in the service database; issued opaque token values are stored only as hashes. Enabling these contracts does not imply deployed client acceptance.

MCP cancellation uses the same owner-only, pre-dispatch-claim cutoff and typed outcomes as the
gRPC cancellation method. It requires no version and never stops in-progress execution. This is
an explicit tool operation, separate from cancelling or disconnecting a receipt wait.

## Execution ownership and shutdown

Execution renews its ownership lease throughout MCP argument validation and the tool call, and
throughout a sandbox command for as long as its own timeout allows.
Renewal proves that the local owner is alive, not that the backend is making progress. Loss of
ownership, inability to renew, or an execution deadline stops local waiting and reports an unknown
outcome. None is evidence that a remote side effect stopped or permission to replay it.

Termination removes readiness and refuses new traffic before draining gRPC. Queued
work is left unclaimed for another replica. A claim already in progress belongs to the draining
replica, which keeps execution and executor liveness active while waiting for its outcome.
Completed work is persisted before adapters and database connections close. The drain has a bounded
budget; forced cancellation records uncertainty when storage is available, otherwise lease expiry
recovers it. Claimed work is never automatically replayed.

Command/build PodTemplates may be offline, without an egress sidecar. Template admission requires
`automountServiceAccountToken: false` and refuses projected ServiceAccount tokens mounted in workload
containers; it checks those invariants at startup and again on creation. It also refuses a template
defining the `workload-svid` volume or a mount at `/run/agentplane/workload-svid`. The deployed
offline boxes retain their DNS-only network fence and receive no proxy settings or credentials.

Each box has a workload registration in PolicyService of the box Pod's name, subject the caller, bound to the box's Pod
once it exists. Create waits for the record's unbound credential, starts the
Pod with that credential's Secret mounted into its egress sidecar alone, and then binds the Pod,
which accepts that credential ID. A box made from a template without a sidecar mounts nothing.
The box Pod's `workload-credential-uid` annotation pins the record. A ServiceAccount caller is rejected by the Sandbox
executor; a box runs on the group namespace's `default`
ServiceAccount, and its record names the caller's exact Identity incarnation and has no owner:
acting as an Identity confers no authority over a box's lifecycle, so the box lives until it is
disposed of, and deleting the Identity only revokes its SVID. Boxes are found by their caller's
labels: a later Identity of the same name reaches none of them, and its create of a box of the same
name is refused while that box exists. Dispose deletes the record before the Pod, so the box's SVID
stops resolving before the Pod has stopped. A new box of the same name gets a fresh credential ID,
so the earlier box's SVID never resolves against it.

## Session delegation Actions

Previously admitted caller requests and caller-profile history waits forward the recorded Identity
incarnation. The Action Service authenticates as the delegating actor and includes the effective
Identity, Action request UUID and Execution UUID in the shared delegation envelope. The receivers
check the live Identity and apply its resource permissions. A missing Identity UID or retained
ServiceAccount caller cannot use this path.

An `action_service` profile calls the receivers directly with the Action Service SVID. Each receiver
enforces its configured RPC grants. A selected service profile can reach resources that the caller's
Identity cannot see. For service-authorized Session mutations that name an Environment, Actions
confirms its exact namespace, name and UID with Environment Service and passes the UID to Dispatcher
as a precondition. Execution uses the same authority throughout. A refusal never causes a retry with
another principal. Ambiguous mutation replies end as `execution_unknown` without replay.

Reflection compiles annotated unary methods into bindings shared by discovery and dispatch.
Sampler and MCP Edge call those methods directly as the agent. Only an explicit
`service_profile_id` selection can submit a new reflected Action. The worker retains
`caller_profile_id` to execute outstanding requests against the original method and
authority. Hand-written history waits still support both profiles. A service request
must match the policy's profile ID, Action and arguments for automatic approval.
A request with no matching rule waits for an operator
unless the caller required a policy decision. The decision covers that request's Action, arguments
and profile. Each receiver still enforces its grants at execution.

For reflected unary Actions, admission records the full RPC path independently of the Action
name. Hand-written Actions such as `history_wait/wait_for_turn` own their behavior and have no RPC pin. Under
the lease, the worker rejects a missing Action, a changed method, a switch between local
and unary handlers, or an authority no longer supported. This pins the method, not a schema
revision. Drain older unary requests before upgrading: they lack the required method pin.

A `grpc` group offers the annotated unary methods of the service it names on its endpoint, under the
group's own key, title and description. Each of its Actions allows only the group's service profile: an
agent calls the same RPCs as itself through MCP Edge or the Sampler, with no Action. A stored request under
another profile is refused. Its Actions withdraw while the service does not answer reflection. Settings refuse a `grpc_endpoints` entry that no group names.

`environments/ListEnvironments` and `environments/GetEnvironment` return the current snapshot immediately. Caller Identity
inventory contains only Environments bound to that exact live Identity. A service profile can return
the namespace inventory when the Environment Service grants Actions that read. Both paths scope
pagination to the selected authority. Explicit resume uses the exact target and a fresh resume
token. Environment Service evaluates the Identity's `resume` grant and target lifecycle policy for
caller execution. Service execution requires the configured direct `ResumeEnvironment` operator
grant. Automatic wake follows the separate wake-on-send policy. The `sessions` group
exposes creation, input submission with caller-minted command IDs, input-delivery and History
observation, cancellation by command ID before possible forwarding,
interruption of the exact observed turn, retained Dispatcher Session and History-summary reads, and
paginated retained turns with explicit coverage and source errors. For `sessions/CreateSession`, both
execution modes require an explicit `identity.uid`, including for self. Caller execution requires
`create` on the Identity and `bind_session` on the Environment specified in `spec.placement`.
Dispatcher checks the exact Environment and execution
Identity at admission. Retained projections preserve facts already observed when another source is
unavailable and require no live Environment lookup. Session creation leaves the caller to submit
the first task separately. `spec.instructions` supplies an additive standing brief. These
Actions operate on existing Environments under existing grants.

`environments/CreateEnvironment` and `environments/DeleteEnvironment` forward one Environment Service RPC each.
Create names an existing acting Identity and a
[typed spec](../controlplane/environments/internal/service/SPEC.md#environment-specs) with its Volumes. It does not create an Identity, assign policies or grant the caller
access. The app's preset label is not an Action argument.
Review the exact Identity, spec and Volume UIDs before authorizing a service profile.
Delete requires the exact Environment UID and requests teardown after suspension.
With the Environment Service's `service_deleters` grant, an approved request can target
an Environment created by any service.
It does not suspend the Environment or delete its Identity or Volumes.

`environments/SetEnvironmentIdentity` and the pool writes `CreateStoragePool`, `UpdateStoragePool` and
`DeleteStoragePool` refuse every caller Identity. They run only under a service profile whose SVID the
Environment Service lists in `identity_binders` or `storage_pool_writers`.

Storage Actions use the same profile selection as other `environments` Actions. Without
a configured allowlist, they delegate to the recorded caller Identity.
The Environment Service checks the selected principal's grants on every call.
Use the pool UID returned by `ListStoragePools` or `GetStoragePool` (by name) for
`CreateVolume`. The other Volume Actions are `GetVolume`, `ListVolumes` and
`DeleteVolume`. Each list accepts the previous page's `next_after_uid` as `after_uid`.
These Actions grant no streaming or attachment capability.

Review a creation as a single request with a caller-minted UUID, the Identity whose Environments may attach it,
immutable pool UID, purpose, layout and exact positive byte count. For example:

```json
{
  "uid": "b89feaa4-47cf-4711-9cc4-e404b4d41714",
  "identity_uid": "5d0f7a52-2c1e-4b9e-9b3a-0f6c2f1d7e40",
  "pool_uid": "39116e9c-6f2d-4d70-8fbd-ce81eaf29870",
  "purpose": "VOLUME_PURPOSE_WORKSPACE",
  "layout": "VOLUME_LAYOUT_DIRECTORY_TREE",
  "capacity_bytes": "21474836480"
}
```

Use the enum names advertised in the Action schema for purpose and layout. Numeric values
and `UNSPECIFIED` are invalid. Keep the byte count as a decimal string. The returned Volume
reports the attachment by `environment_uid` and the claim and state under `kubernetes`.
If provisioning is uncertain, check `get_volume`
by UID and retry creation with the identical request. A fresh UID allocates another Volume.
Deletion targets one UID and destroys its backing data. Check that same UID if deletion
remains unconfirmed.

MCP Edge names direct tools `<group>__<action>` (for example `sessions__SubmitInput`) while the
Action catalog retains the reviewed group/action pair. Successful output is structured JSON from
the owning protobuf or typed Session projection. Source-specific partial and unavailable facts stay
explicit. A reflected direct tool carries the RPC's own description under its group's configured title.
A failed call answers with the receiver's gRPC code and message, or with why its arguments were refused
before any call. A write the receiver did not answer may still have been applied.

## Optional MCP backends

Backend availability is independent of Action Service readiness and public OAuth availability.
Malformed local bindings fail startup; unavailable peers, runtime credentials, linkage, and
invalid discovered catalogs affect only their group and recover without a service restart.
Each replica serves and executes from its own supervised catalog. Tool-list and linkage change
notifications withdraw the affected snapshot and invalidate any discovery in flight. Periodic
refresh covers silent servers and missed notifications. A silent change can remain unseen for the
snapshot lifetime, at most five minutes after successful discovery. A failed refresh, expiration or
observed session loss withdraws the tools until discovery succeeds again. Group diagnostics report
replica-local health without exposing credentials.
The same diagnostics are also available to operators, for every mcp-kind group regardless of
whether it uses OAuth linkage or a mounted credential.

Configured remote OAuth linkages identify their client with either a fixed client ID or the Action
Service's one shared public Client ID Metadata Document. CIMD uses that URL as the client ID and
lists the redirect URIs for every linkage that uses it. Linking with the shared CIMD is offered only
when the remote authorization server advertises CIMD support. Both modes retain the configured
redirect URI and PKCE flow.

Approved work remains durably unclaimed during temporary backend outages. Revoked authority
still becomes terminal; removed Actions and incompatible schemas are not treated as outages.
Execution validates arguments against the published schema without listing tools again. It checks
the session, snapshot freshness and schema again after renewing its lease. A changed OAuth bearer
requires discovery on a new session. These checks do not replace authorization or backend validation.
Execution pins one connection generation and never automatically replays an ambiguous call.
A tool's own error output is one of its two valid answers and completes the Action; the caller receives it flagged as an error. Either answer is kept whole: every content block the tool returned, including images, audio and resources, and its structured content. Only unreachable backends and unknown outcomes fail an execution. Draining stops new claims and reconnects while keeping
in-flight execution leases and connections through bounded result persistence.

### MCP presentation contracts

A reviewed MCP binding can set `presentation_contracts`, a mapping from advertised
tool names to stable IDs of the form `family.operation`, and a unique
`presentation_binding_id`. The catalog applies this mapping to offered tools;
neither tool discovery metadata nor the caller chooses a presentation contract.
Requests snapshot the contract at admission. Unmapped tools and older requests
without a recorded contract use the ordinary presentation fallback.

Gmail, Grocy, GitHub, Tana, and Google Calendar select their specialized UI, notification copy, and applicable
live lookups by contract. The UI still validates the recorded arguments and result.
Live lookups use the recorded binding ID to find the provider; they return no live
data if that binding is no longer configured. A mount rename can keep the binding
ID; a different account or backend must get a different ID. A contract ID can be
shared across bindings. These fields do not change execution or policy routing.
