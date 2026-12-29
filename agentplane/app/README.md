# Agentplane integration app

The human-facing API is a Go service built from `//agentplane/app/cmd:agentplane-app` and packaged as
`//agentplane/app:image`. It proxies Environment management through the Environment Controller
`EnvironmentService` with its App service SVID, creates Sessions and submits commands through
the Session Dispatcher, and reads live Runtime diagnostics through
`EnvironmentService.GetRuntimeDiagnostics`. The App enforces operator authority at its browser
boundary and uses its App SVID on the backend connection. Diagnostic evidence includes exact
Environment, incarnation and boot identity; unavailable evidence never means idle. Running marks follow the Dispatcher's `WatchSessions` through the plain
`/upstream/dispatcher/` proxy. Unknown observations and disconnected watches never imply idle;
EnvironmentDown is shown only when the Dispatcher confirms it. The browser sends archive mutations
to Dispatcher, which closes admission atomically and leaves the Session closed after unarchive.
The UI disables archive while it observes unfinished work or unknown activity. It reads archived Session conversation history from the
History Service, Session membership and materialization from the Dispatcher, and serves History's
reads to the browser, which folds the Session view from them. It also presents
Actions, operator decisions and Connection consent. The staging instance lives in
`cluster/k8s/agentplane-staging/`.

EnvironmentService calls, diagnostics included, use the required `environment_service` peer and pin
`spiffe://agentplane/sandbox-controller`.
The separate `session_dispatcher_tls` pin remains `spiffe://agentplane/session-dispatcher`.

The published API image runs Go. Python remains only for the settings schema consumed by cdk8s,
test fixtures, and HTTP test clients; app integration tests start the real Go executable.
The Go app runs embedded Goose migrations under its stable advisory lock before opening the
HTTP listener. [Baseline 12](migrations/00019_baseline.sql) creates the schema on
an empty database. Goose skips it where version 12 is already applied, retaining operator sessions
and Session metadata. Later migrations must support older replicas still serving during the roll.

The API image contains no browser assets. The separate [static frontend](../frontend/serving/README.md)
serves the SPA and service worker on the same public origin through Gateway path routing; API,
authentication and streaming requests reach this service directly.

`AGENTPLANE_CONFIG_FILE` is the only environment setting that selects the
static configuration file; database and OIDC credentials are separate Secret inputs. Deploy the image
and `app-config` together; during a brief image/config mismatch the new binary fails startup until
both converge.

Direct archive readers use the History Connect facade's `ReadSessionEvents` pages. Connect JSON clients
receive 64-bit integers as decimal strings. Readers advance only
through the returned entries and reported settlement/removal ranges; the page's global watermark
can be ahead of a full page. Completion predicates belong to the reader: waiting for a successful
turn requires its exact input command's admission and durable terminal event in a covered prefix. The
facade also serves History's `FollowSession` as a Connect server stream; native backend clients call it
over gRPC.

## Browser RPC transport

The browser uses Connect-Web with binary protobuf. It sends POST requests to
`/upstream/{backend}/{fully-qualified-service}/{method}`. Unary calls use `application/proto`
and server streams use `application/connect+proto`. Connect-Web and Connect-Go handle message
framing, final status and cancellation. App links Connect-Go into the existing server process.
The [cluster HTTPRoute](../../cluster/cdk8s/agentplane/app.py) already sends these paths to App.

App handles its own `AppService` methods in process. For upstream services it registers Connect
procedures only for methods that opt in with [`browser_access`](../proto/browser_access.proto).
Use `BROWSER_ACCESS_CALLER` for authenticated callers or `BROWSER_ACCESS_OPERATOR` to require
an operator session. Omitted or private methods have no browser route. Each upstream uses a native
gRPC connection with App credentials and a deadline for unary calls. Streams end on client
disconnect, logout or drain. Actions and Connections receive an exchanged operator bearer.
Console SSE, authentication and OAuth callbacks keep their own protocols.

Deploy the App server and browser bundle together. The old REST and NDJSON paths are gone.
During a rolling update, an old tab or mismatched replica can return a 404. Refresh open tabs
once both deployments converge. On rollback, restore both images and refresh again. This change
does not restart running Sessions. Reconcile an interrupted mutation before submitting it again.

## Environments health configuration rollout

The status page probes the same `environment_service` peer that the App uses for Environment operations.

## Environment lifecycle ownership

The Environment Controller serves `EnvironmentService` on every replica for Environment creation, templates, suspend, delete, wake
policy, idle suspend policy, and stopped-Environment identity changes. The app authenticates the operator and forwards Connect requests over native
gRPC with its App service SVID, verifying the exact Environment Controller server SVID. The service applies configured default policy
sets and fences mutations on Environment UID and resourceVersion. Identity changes additionally use
Dispatcher's per-Environment Session admission lock and retained-Session check. The app still reads Environment inventory
through its existing read routes and watch. The Environment Controller reconciles the requested `spec`
and owns `status`.

## Dependency boundary

**The integration app is a user-facing client; other Agentplane services must not depend on it.**
This applies to APIs, private tables, implementation imports, browser/app-issued identity, background
attachments, and app-only provisioning or prompt/bootstrap state, including in v1. See the accepted
[service dependency rule](../docs/service_boundaries.md).

Backend responsibilities needed by another service move to an independent owner, not a temporary
app endpoint. EnvironmentService on the Environment Controller owns inventory reads, watches and management;
the app calls its authenticated gRPC API. The app retains Thread and policy composition. The [Session Dispatcher](../controlplane/session_dispatcher/dispatcher/README.md)
owns logical Session records and durable command delivery; [Environments](../controlplane/environments/README.md)
owns Runtime transport and the EnvironmentService diagnostics API; the
[History Service](../history_service/README.md) owns the Session Event archive and its Session view fold.
The app is a client of each service for its distinct operation. The browser's pure History reads
use binary Connect under `/upstream/history/`. The app forwards them to
History over gRPC using its App service SVID. History grants that exact SVID its configured read
scope, while browser-session authorization stays at the App boundary. These reads do not require an
app Session metadata row. The app's Session metadata routes have their own checks. History streams end when the
app drains and, for a browser session, when it logs out.
GitHub Observer depends on the Dispatcher, not this app. The app's own state is browser
sessions and the operator-assigned names keyed by Session ID in its `session_metadata` table.
Like other App state, these are candidates to move into a dedicated
service ([principles](../docs/principles.md#composable-services-not-a-platform-you-sign-up-for-whole)).

The current bridge's session-scoped runner attachment is implementation state, not
the desired product model. [Sessions, authored Threads and execution](../docs/session_layering.md) is
the authoritative design for Dispatcher submission receipts, runner admission, native effects,
authored Thread messages, and folded/Raw Session views.

```sh
bbr test //agentplane/app/...
```

### While the History Service is down or rolling

Session membership and App metadata stay available. History summaries, Session views, and retained-event
reads report the History Service error.
The Dispatcher Connect facade remains available: it validates the Session and current Environment
UID independently of History. A selected Session with a live Dispatcher workset can verify retained
originals and release their browser copies while History is unavailable. Running marks and the
archive guard read Dispatcher activity independently of History. Environment lifecycle and Action review
keep working. Browser History watches reconnect and refresh summaries when the service recovers.

## Implementation and testing

- `internal/server/`: route registration, the HTTP server and service composition.
- `cmd/`: process signal handling, CLI selection and the `agentplane-app` executable.
- `internal/drafts/` and `internal/httpapi/drafts/`: shared storage and App routes for Session and authored Thread drafts.
- `internal/metadata/`: operator-owned Session metadata. Generated Dispatcher HTTP routes own command submissions.
  History owns event storage, folding and evidence.
- `internal/upstream/`: streaming HTTP and in-process facade forwarding to backend services.
  App forwards Connect RPCs over native gRPC with request-bound credentials.
- `internal/auth/` and `internal/federation/`: PostgreSQL browser sessions, signed OIDC login and operator token
  exchange. Logout, expiry and replica notifications end browser streams.
- `migrations/` and `internal/server/runtime.go`: embedded Goose schema and service startup.
  The server uses the shared `agentplane/postgres/migrate` lifecycle before opening the API.
- `config.proto`: the settings file schema. cdk8s writes it through `config_pb2`; `internal/settings` reads it.
- `oidc.py`: session cookie names and the OIDC Secret inputs, for Python test fixtures.
- `agentplane/controlplane/environments/runtimeconfig`: shared deployment-published model and harness offers read by
  the app and existing-environment discovery.
- `testing/`: Go process fixtures, real service peers and test-only HTTP DTOs. Browser tests use
  Chromium, PostgreSQL and History with the Go API process. k3s tests deploy the packaged Go image.
- [`agentplane/frontend/`](../frontend/): the React SPA and its visual scenarios, on the repository's TypeScript
  toolchain, bundled by Vite.

## Live views

### Replica-safe command delivery

The browser sends `SubmitInput`, `ChangeModel`, `ChangeReasoningEffort`, and `InterruptTurn` through
the Dispatcher Connect endpoint under `/upstream/dispatcher/`. Each request carries a
stable command ID and addresses its Session. The Dispatcher checks Session authority and resolves its
placement. Each command returns its stored `Dispatch`, including an exact-turn interrupt. If a
response is lost, the browser keeps the authored command and reads its Dispatch by the original ID on
reload, reconnect, or Retry. A matching stored command confirms the receipt. A missing live receipt
permits a Session-addressed retry with the same command ID and payload under Dispatcher's immutable
Session placement and deleted-Environment fence. An unreadable or conflicting receipt leaves the original
saved. Older commands with uncertain or Environment-addressed destinations support read-only status checks.

An operator can acknowledge a Dispatcher delivery receipt or a History execution failure. Each
acknowledgement identifies the Session, command ID and either the exact positive receipt version or
the exact positive outcome cursor. The two are independent even when their numbers match. A later
revision can request attention again, including a changed UNKNOWN outcome.

The App keys acknowledgements by verified OIDC issuer and subject. They follow the operator across
logins, username changes, App replicas and upgrades. A repeated acknowledgement preserves the
original timestamp. Dispatcher and History retain authority over outcomes and effects. If the
evidence expires or changes, the acknowledgement still refers to the original revision.

Operators record acknowledgements with `AppService.AcknowledgeCommandNotice`.
`ListCommandNoticeAcknowledgements` lists receipt acknowledgements newest first (default 25,
maximum 100). Use `executionFailures=true` for the separate execution history.
`BatchGetCommandNoticeAcknowledgements` checks up to 100 revisions of either kind in one request.
All three operations verify the retained Session before reading or writing operator preferences. During rollout, clients receiving
a failure from an older App replica must keep the notice visible.

The browser follows the Dispatcher's later state of the commands it still holds as queued or delivering
with `WatchDispatches`. The stream sends current Dispatch rows, then `CaughtUp`, followed by changed
rows and recurring checkpoints. The browser persists the opaque `resumeToken` after completing a fresh snapshot, then after applying
each incremental frame, and sends it on reconnects with the same effective filter.
Only the first `CaughtUp` of a fresh snapshot reconciles missing commands; incremental checkpoints leave
unchanged commands alone. A cursor below the retained legacy floor returns `OUT_OF_RANGE`; the browser
clears it and takes a fresh snapshot, retaining a visible warning that earlier Dispatcher changes may be unavailable.
A runner admission proves the command reached the runner journal. History supplies evidence of its effect.

While the selected Session has a live Dispatcher workset, the browser checks attempted commands with
`BatchGetDispatches`. A current receipt can release the persisted browser copy when the Session,
command ID, operation and payload match and the receipt agrees with any saved Environment name and UID.
A missing receipt, an unreadable response, or a workset disconnect during the
lookup leaves the copy in place. This check only reads receipts. After reload, the conversation
shows a bounded set of outstanding commands. Delivery history pages through older retained originals.

The `/upstream/dispatcher/…` BFF routes expose generated Dispatcher HTTP reads and writes to a browser
operator session. Agents and Agentplane services call the Dispatcher over native gRPC, not through the app.
The BFF routes call generated gRPC methods with the app's service SVID and send no bearer metadata.
Delivery history uses `ListSessionDispatches`. The
[routing test](../../cluster/cdk8s/agentplane/test_frontend.py) checks the static path exceptions
and the one-hour request timeout. Dispatcher watches end when the operator
session ends, the app drains or the browser disconnects. Reads carry no Session check, so an operator can read
the Dispatches of any Session id. Command writes do not check the app's History feed state or model
catalog before reaching the Dispatcher. The frontend model picker remains catalog-backed; the backend
and executor report command failures after submission.

The Environment page lists Sessions from the Dispatcher's retained inventory, including Sessions that
History has not recorded. Materialization and required Environment state come from Dispatcher;
a row's running/idle mark comes from Dispatcher activity and is Unknown while its watch is disconnected.
The Status tab shows the Environment's state and lets an operator change its wake-on-message and idle-suspend
settings, as the list does; the Kubernetes conditions and containers below start open only where one is
unmet. It reads
`EnvironmentService.GetRuntimeDiagnostics`
through the EnvironmentService Connect facade for current runner process and Session diagnostics; it does not
wake a suspended Environment. A missing or unavailable runner is
shown as unavailable, while suspended Environments show that diagnostics are unavailable until resumed.
Archiving closes Session admission, while the host process may remain live. The UI disables archive
for observable active turns, setup, pending commands, harness startup or unknown activity. Dispatcher
enforces the close even if another client submits work concurrently.
The browser calls `AppService.CreateSession` and `AppService.GetSystemStatus` over Connect. System status
returns a `components` list using the generated component-state enum, optional error detail, and
a `checkedAt` timestamp. It uses the same authenticated caller boundary and refreshes every
15 seconds in the browser.
It is an interface for the app's human frontend, not an API for in-cluster services. Backend callers
use the [Session Dispatcher](../controlplane/session_dispatcher/dispatcher/README.md) directly with a complete
`SessionSpec` and do not depend on app orchestration. The app interface resolves the Environment's
configured preset, applies the caller's overrides, validates the current Environment UID, expands the
Session ID in `cwd`, and creates app-owned Session metadata before submitting the resolved spec to
the Dispatcher with `CreateSession`. Dispatcher owns the durable logical Session, delivery and
materialization status. Session reads use `SessionDispatcherService.GetSession`, which
the app exposes only to an authenticated operator browser session and forwards with the app's
service SVID.
The partial `spec` is a `Struct` validated as strict `SessionSpec` ProtoJSON: absent keys retain
preset defaults, while explicit empty, zero and null values clear them. An omitted `setup_script`
uses the preset; null clears it; a string (including empty) replaces it. Request envelopes and
response codecs are generated from the proto; the nested override map intentionally preserves JSON
presence rather than duplicating the `SessionSpec` scalar schema.
The resolved preset carries the placement: native presets use `environment_hosted` with the exact
current Environment identity and harness, while the central-sampler offer uses `central_sampler_v1`
with that same fixed executor environment. Before writing Session metadata, the app checks that
the merged placement targets the requested Environment UID. Missing, cleared or mismatched
targets return `invalid_argument`. After dispatch, a missing Session or a reply with the wrong Session ID
or Environment target leaves the outcome uncertain. Reconcile using the original Session ID.
The Connect handlers run the app-owned service in process after operator-cookie-or-OIDC-ID-token
admission and cookie CSRF checks. Operator ID-token admission also supports scripts and integration
tests; it does not make this a backend service API. The app calls the Dispatcher over gRPC.

The returned minimal `Session` contains its ID, placement, timestamps and nested `SessionStatus`; it
does not expose the immutable spec or instructions. Its materialization state is placement-owner
progress, not harness state ([Dispatcher contract](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-resource)).
The browser retains only its caller-minted Session ID after an uncertain response and
reconciles with `GetSession`, without replaying creation or setup. The app's `CreateSession` response
contains a `session` field.

The catalog's `HARNESS_CENTRAL_SAMPLER` model list adds **Central sampler** to the launch form alongside the
native harness offerings. The Dispatcher selects the sampler service from deployment configuration;
the app catalog and session-creation requests contain no service name or URL. Setup scripts run once on the bound Environment executor before sampling begins. For an existing
central Session, a suspended or unready execution Environment leaves conversation history and central
controls available while the bound Environment object remains in the current inventory.

Session names are set, changed, or cleared explicitly by operators in the Session view.

The app ConfigMap groups browser-safe links under one optional `frontend_config` key. The
`AppService.GetFrontendConfig` response contains only the explicitly whitelisted settings below
under `frontendConfig`. The browser maps absent settings to `null` in its view model.

`frontend_config.trace_search` is null unless the app configures a Grafana base URL, Tempo datasource
UID, and deployment environment. When configured, Environment and Session ellipsis menus
link to Grafana Explore with a Tempo TraceQL search scoped to
`resource.deployment.environment.name`. Environment links match the Environment's UID as unscoped
`.environment.uid`, so a same-name replacement's traces stay out: the Environment Runtime sets it as a
resource attribute; the browser, Session Dispatcher and Environments set it on their spans. Session links
match `span.session.id`.

`frontend_config.langfuse_search` is null unless the app configures a Langfuse base URL, project ID,
and metadata keys for the Environment namespace and ServiceAccount. When configured, Environment and active
Session ellipsis menus link to the project's last-24-hour traces. Native Session and Environment links
filter by those two metadata values; they can include other Sessions and older same-name Environment
instances. Central Session links instead filter by the public Session ID, using `session_metadata_key`
(default `attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id`). That attribution
requires an explicitly trusted sampler, LLM ingress and LiteLLM metadata promotion. The configured
keys must match the producer's exported attributes; links alone do not create trace attribution.

`frontend_config.headlamp` is null unless the app configures a Headlamp base URL and the cluster's
Headlamp name. When configured, the Environment page links its Kubernetes objects into Headlamp; the
links work for operators who can log in to Headlamp.

The app copies no runner events and folds none. Each runner pushes its Sessions' events to the
History Service's ingress, and the History Service folds them under per-Session leases
([History Service](../history_service/README.md)); the app reads both through the History Service.

App metadata rows are created on first title write, independently of History recording.
Opening a Session does not restart its harness.
A composer may submit
input to an eligible dormant Session; the Dispatcher wakes and admits the Session as needed. A
suspended Environment still follows its `wake_on_send` policy. Exact-turn interruption remains available
while that turn is active.

After interruption/resume, runner `ConversationReconciled` events give each affected item a
`recovery` disposition and `recovery_reason`. The fold retains absent/unknown observations;
revised continuation content gets a new payload revision without changing the observed tool
execution result. Original observations remain in the archive. The app does not infer recovery
behavior from the harness type.

The Session UI badges revised and unknown continuation state; retained content, the ordinary
outcome, and a succeeded tool call carry no badge. Absent content is collapsed under "not retained
in model context" and remains expandable. Revised tool content is labeled "Continuation output";
the execution outcome stays separate (a failure is badged, a success is not). Tool runs summarize
their badges even while collapsed, and interrupted items do not become streaming again when
a later turn starts.

The History facade reads archived events through the History Service on whichever app replica
receives its request. Archive readers capture History's `committed_cursor`, independently of the
lagging folded Session view. The History Service's fold-commit notices and the app's transactional
`NOTIFY` wake Session and inventory readers; both are hints, and durable reads remain authoritative.

`/#/sessions/{id}` combines app-owned Session metadata from `AppService.GetSessionMetadata` with the
result of `HistoryService.GetSessionSummary`, using generated protobuf
TypeScript schemas, and loads the Session's tail independently of runner discovery. The
browser lists the Session's newest turns, follows its Events from History and folds them into rows;
it reads the page before the oldest entry it holds whenever the top of what it holds is in view, and
the commands this browser sent by ID, so an outcome stays visible however far the Session has moved
on. Text and tool arguments arrive within their byte budgets, while the rest of a long body, tool
output and associated debug frames are read on demand. Local authored intent, unsent drafts and
viewport/disclosure state remain separate from the synchronized rows. The Session history
coalesces consecutive setup observations into one disclosure: its summary shows the latest
bounded stdout/stderr progress lines (carriage-return updates replace the current line), then
the exit/interruption outcome. Expanding retains the original ordered, unmodified setup events;
reconnect rebuilds the same preview from archived events rather than a separate progress feed. See
[the sync design](../docs/session_view_sync.md) for query, revision and memory contracts and the
remaining acceptance gates.

Sidebar entries remain navigable after Environment deletion. Availability comes from the separate
live inventory snapshot; suspended/deleted Environments disable runner controls. Unfinished
retained items are labelled incomplete rather than actively streaming. Environments
owns Runtime attachment; loading a Session never rebuilds its history.

`browser/test_session_browser.py` loads the built SPA in hermetic Chromium against real application
processes, PostgreSQL and History through a real HTTP/2 ingress. Only the runner source,
Kubernetes and authentication boundaries are controlled. Its cases are split across Bazel
shards. Traces and screenshots are test artifacts; inspect the images as well as results.

Coverage includes older-item streaming, selective bodies/debug, archived Sessions,
reload/offline/reconnect, admission responses ahead of projection, lost HTTP replies, exact
same-ID retries, and failed/noop outcomes after history eviction and explicit dismissal.
Fault injection holds History's streams while ingestion continues. A suffix the fold
cannot apply preserves verified history, reports the verified cursor, and disables controls.
Scrolling checks cover live growth, reader anchors, desktop/phone layouts, and returning to the
bottom before a queued scroll event. The remaining server-memory and open-cost gates are listed in
[the acceptance record](../debug/conversation_acceptance.md).

Staging runs two app replicas on separate nodes with `RollingUpdate` (`maxUnavailable: 0`,
`maxSurge: 1`) and a PodDisruptionBudget of one available; testing stays at one replica.

### Composer draft retention

The composer identifies each draft target as a Session or an authored Thread. Their storage,
replay and watch keys remain distinct even if both IDs match. An authored Thread can have
drafts before it has any Session. Its composer retires a draft after publication succeeds.

For a Session, the composer uses the revision UUID as the Dispatcher command ID. On Send, the browser keeps the
draft until a live receipt matches the Session, command and original text. It checks saved drafts
when the Session opens, including after the browser relinquishes its outbox copy. Missing receipts
and lookup failures leave the draft available. A closed browser can defer retirement until reopen.

[Draft compaction](migrations/00019_baseline.sql) retires a UUIDv8 revision when a
successor replaces it, the operator discards it, or the browser confirms submission. The database
retains exact ranges of retired counters and fork decisions per operator, draft target and random composer
writer. Holes allow out-of-order edits. A fresh composer always starts a new writer, even when
restoring another tab's queued edits. Retired ranges keep retries idempotent across reloads.

The browser persists every change with its own ID, including while offline. During sync it sends
one request for each contiguous parent-to-child run from one writer, with only the final text.
PostgreSQL stores that tip and records the skipped IDs directly as a retired range. A tab pinned
to any skipped ID can still fork. If the first edit forks, only its ID records that decision.

The `draft_writer_lock` trigger serializes inserts from
the same composer across replicas. An overlap with an earlier write or a lost response makes the
browser retry the original revisions individually. Older replicas reject a sequence because it
omits the single revision ID, triggering the same fallback. The browser keeps pending operations
until acknowledgement. This reduces requests and database writes during normal sync. Offline
storage still grows with each input until sync succeeds.

Migration 13 requires UUIDv8 for new text-bearing draft revisions. Existing drafts
remain visible and can be edited or discarded. Empty discard requests can still use
a random revision ID because only their base is retired. Old UUIDv4 saves cannot be
distinguished from delayed replays and are rejected; recover any unsynced text from
the original device before upgrading an old browser.

Migration 14 removes the packed UUIDv4 replay groups, lookup and guard. Deploy it
only after all App replicas and rollback images use the migration 13 queries.

[Migration 15](https://github.com/agentydragon/ducktape/blob/fbc1585eddd42eaf2d14a9fdd8cd5b6fa6818a09/agentplane/app/migrations/00015_compact_all_draft_retirements.sql) extends
compaction to all retired revisions in `draft_replay`, including
rows retired after migration 11 that still have a null body. The 12-byte writer key
and 4-byte ordinal preserve the entire ID even for an older random revision.
Visible drafts keep their IDs for pending edits and submission receipts. Once
retired, they follow the same compaction path as new drafts.

[Migration 18](https://github.com/agentydragon/ducktape/blob/fbc1585eddd42eaf2d14a9fdd8cd5b6fa6818a09/agentplane/app/migrations/00018_draft_targets.sql) renames the shared tables to
`draft_revision` and `draft_replay`. Their `target_id` identifies a Session or
authored Thread in the operator namespace. Older replicas can still insert,
retire and replay revisions through updatable views over the same rows.

### Inventory snapshots

The Volumes page and Environment form use binary Connect for `ListStoragePools`, `WatchVolumes`, `ListVolumes`, `CreateVolume` and
`DeleteVolume` under `/upstream/environments/agentplane.environments.v1.EnvironmentService/`.
The App requires an operator browser session for these procedures.

The shared Environment inventory uses the generated EnvironmentService watch `WatchEnvironments`.
The opening upserts replace the inventory
at `caught_up`; subsequent upserts and UID-fenced removals update individual Environments. The
Action Service watch separately streams the execution account's effective Action policy.
The Environment page filters the Dispatcher Session inventory by the exact Environment UID, then joins
App titles and History summaries; archive state comes from Dispatcher. Harness and turn fields remain last-observed
History values. Sessions without History appear with their materialization state; removing a runner
Pod does not remove a Session. Archived Sessions stay hidden unless the operator chooses **Show archived**.
The archived count uses the same Dispatcher membership and Environment UID filter.

The Egress log follows `EgressAdminService.WatchDecisions` over Connect.
The browser follows the exact Environment target and filters by its Identity, clearing the displayed
window when either observation becomes stale. An Environment without an Identity has no egress log. An
initial Egress snapshot and subsequent additions and removals maintain the recent window for that
Identity. The window is the Identity's, not the Environment's: it includes every Environment using that
Identity and its earlier incarnations; the tab says so. The app's Egress system-status
probe uses gRPC health on the same admin endpoint. Runner availability affects operations that need a live Session and
whether the page can open a new one; it does not determine whether a retained Dispatcher Session appears
in the table. Session creation displays progress and prevents duplicate clicks while the request
runs.

A reconnect starts with a fresh snapshot instead of a replay cursor. The browser reports a watch
as unavailable while it reconnects rather than treating its old data as current.

## Authentication and authorization

Every API route needs a caller; only `/healthz`, `/readyz` and the `/auth/*` endpoints answer without
one. The separate frontend serves public static files, including `/sw.js`. There are two credentials,
and all are cryptographic:

- **An operator's OIDC session.** The mounted `app-config` YAML's `oidc` section supplies the issuer,
  public base URL, and session timing; the Deployment supplies the client ID, client secret, and
  session signing secret through explicit Secret-backed inputs. `/auth/login` starts an
  authorization-code flow with PKCE and stores the
  `iss`, stable `sub`, and display `preferred_username` in PostgreSQL behind an opaque signed `__Host-` cookie. Unsafe methods additionally have to be
  same-origin, which is the CSRF defence `SameSite=lax` leaves open. The deployed app requires these
  settings; an app the tests build without them has no login at all.
- **An operator's OIDC ID token.** A bearer whose `iss` is the configured issuer is checked as a
  login's ID token is: the issuer's signature, the client ID as its only audience, expiry, and a
  `sub` and `preferred_username`. It makes the same operator caller as a session, with no session
  row, so routes that need the login's federation tokens or logout lifetime still require the
  cookie, and no same-origin check applies, since browsers never send it on their own. The keys come
  from the issuer's discovery document; `oidc.static_ed25519_keys` pins keys instead, which the
  settings allow only for an issuer under the reserved `.test` domain. The k3s system tests use that.
  ```sh
  curl -H "Authorization: Bearer $AGENTPLANE_SYSTEM_TEST_TOKEN" \
    -H 'Connect-Protocol-Version: 1' --json '{"limit":1}' \
    https://agentplane-staging.allegedly.works/upstream/environments/agentplane.environments.v1.EnvironmentService/ListEnvironments
  ```

Kubernetes ServiceAccount tokens are rejected; the app does not call TokenReview.

Nothing is inferred from a request header, and nothing in front of the app authenticates for it:
the gateway routes straight to the Service. A header set by an authenticating proxy, such as an
Authentik forward-auth outpost's `x-authentik-username`, cannot be trusted: the API server's service
proxy also reaches the Service and forwards caller-supplied headers, so anyone with `services/proxy`
on it could grant themselves egress. The outpost would also stall every SSE stream for 15 seconds,
since its response writer implements no `Flush()`.

Session titles are created in the App metadata table on first write, even before History records the
Session. Dispatcher owns the archive flag and enforces archived Sessions being closed.

## Sidebar inventory updates

The browser follows `SessionDispatcherService.WatchSessions` over Connect. The App checks its
operator-only caller policy and current browser OIDC login; request cancellation, logout, expiry
and drain end the stream and its upstream native gRPC call. Dispatcher authenticates the App as
`spiffe://agentplane/app` under the existing service caller grant. Each browser stream has one
upstream watch. The App holds no Session inventory cache and performs no joins for the browser.

An empty token supplies a snapshot through `CaughtUp`, with no `ListSessions` bootstrap. The browser
retains the latest applied resume token in memory and resumes on reconnect. `INVALID_ARGUMENT`
clears the token and rebuilds the inventory from a new snapshot; reloading the page also starts
empty. Disconnection keeps the previous view with stale health. Tokens advance after applying frames.

Dispatcher records alone determine list membership, newest-first order and Environment grouping.
The browser joins paged App metadata for titles and History summaries for visible rows; archive
state comes from Dispatcher. History-only metadata cannot add a Session to the list. Search, archive counts
and pagination apply to Dispatcher members; the open Session stays pinned outside the visible page.
A missing History summary yields a row showing Dispatcher materialization, with no invented
running/idle state. App metadata watch frames reload metadata; summary frames and inventory
upserts reselect the window. There is no list polling loop. Session content comes from each Session's
own History reads. The App metadata list and watch expose only App-held titles, keyed by
Session ID; metadata creation time orders metadata pages. They do not read
History, filter by Environment, synthesize membership, or relay History notifications. Browsers get
summary updates from `HistoryService.WatchSessionSummaries` over Connect.

The shell shares its EnvironmentService inventory watch across its Environment views. Session connection
health combines the inventory, History and App metadata watches and PostgreSQL listener state.

The landing route (`/`) is the same Session list as a whole page, with each Session's harness, model
and last activity, so a phone opens on its Environments and Sessions rather than behind the drawer. The
sidebar and the landing page share one browser listing and its search.

The retained snapshot stays navigable during an outage, and the browser connection, stale
Kubernetes watch, and disconnected database listener all show in the topbar's one connection
indicator rather than as page banners. A Session's status dot follows Dispatcher activity; History
contributes only how the Session's last completed turn ended (`last_turn_status`), so the sidebar and
open-Session composer can use the same status-dot component. These are operational snapshots, not
replacements for a Session's runner Event prefix.

Every status indicator is drawn from one table, [`frontend/ui/status_mark.ts`](../frontend/ui/status_mark.ts), which gives each Session
and Environment status its icon component (a Tabler icon, or one of `custom_mark_icons.tsx`) and color,
and each Session status also its favicon shape and tab-title glyph. The in-page glyph (`mark_glyph.tsx`)
and the browser-tab favicon (`session_favicon.ts`, which hand-draws its own SVG) only render what it
says. A Session shows two green chevrons moving left to right in the page while a turn runs, a steady
light blue dot when its harness is live and waiting, a red warning triangle instead of that dot while
the last turn to complete failed, was lost or ended without a status (an interrupt does not count; the
next turn to complete without an error brings the dot back), a gray power icon when its harness is
down, a red dot when its runner feed failed, and a gray dot when nothing else is live. An amber
question mark means activity is unknown; an amber dot means pending work or setup. An Environment shows a light blue
play icon when its Pod is ready, a yellow clock while it comes up, a gray pause when suspended, a red
cross when failed, and a gray cross once deleted or ended.

The favicon draws the same marks but never moves, and the tab title leads with a plain text glyph for
the Session's status (`»` running, `●` idle, `!` last turn errored, `⏻` harness down, `○` not live, `×` failed). A favicon is only seen in a
background tab, where browsers throttle timers, so both change on status events rather than on a clock.

The Session composer shows an approximate age of this Session's latest model-originated activity
beside its send controls on wider screens, or at the scrollable Session history tail on narrow screens.
The fold records it on the Session's summary in the same transaction as the events it folds, using
assistant/reasoning output and generated tool calls/arguments; it ignores tool
output, user input, harness bookkeeping and turn completion. The timestamp is a **proxy** for
LLM-request recency: model output can arrive well after
an upstream request, and a request with no model output may not be represented. The UI does
not report a provider request time or a cache hit. The value remains meaningful during a
long-running tool or an active turn, and is unknown when no qualifying event was observed.
There is no ingress-side measurement: ingress can authenticate an Environment, but not distinguish its
co-resident Sessions.

The composer also shows the Environment Controller's next autosuspend deadline, counting down on the
browser's clock. Runner busy reasons take precedence over a retained deadline. When a sibling
Session keeps the Environment busy, the hint links directly to that Session. Opening the details lists
every reason and links to the responsible Session, including a Session outside
the current Session listing. The reasons describe active turns, pending commands,
setup, activation and command admission; terminals and background processes do not count.
During startup, including message-triggered wake, the hint identifies the Environment as starting;
the countdown waits for readiness. Stale inventory shows timing as unavailable. These facts use the
existing heartbeat, Lease and Environment watches; browser countdown ticks send no requests.

## Server timeouts

The mounted App YAML accepts `system_status_timeout` (default `5s`) for status probes and
`http_read_header_timeout` (default `10s`) for reading an incoming request's headers.
Both accept durations from `1s` through `60s`. The header deadline does not limit the length
of a streaming response. Deploy an App image that accepts the keys before adding them to
a ConfigMap; old images reject unknown settings.

## Shutdown

SIGTERM or SIGINT begins the Go server's drain. `/readyz` answers 503 while `/healthz` remains a
liveness check. The server stops accepting new connections; long-lived SSE and upstream stream
handlers that watch the drain signal end promptly. `http.Server.Shutdown` waits up to
`shutdown_drain_timeout` from the mounted YAML (`5s` by default) for active requests. When that wait ends, the runtime
cancels the app context before closing the database and clients.
The Deployment keeps its 60-second termination grace period for this sequence; no preStop delay
consumes that budget.

An unexpected HTTP server failure starts the same drain, then exits with that error so
Kubernetes restarts the replica.

## Shape

```text
browser (OIDC session)
   |  Connect + console SSE, through the cluster gateway
integration app
   |-- EnvironmentService: inventory, management, GetRuntimeDiagnostics --> Environments
   |-- gRPC Dispatcher --> Session Dispatcher -- privileged Runtime proxy --> Environments
                                                                            | mTLS Runtime gRPC
                                                               Environment Runtime, state PVC
                                                               Claude / Codex child per Session
                                                               model traffic through egress
```

Environments owns Environment inventory and reconciles workloads in Kubernetes. An Environment carries its
preset label; the app resolves Session defaults from its configured catalog at launch. History
retains the event archive and Session view projection after an Environment is deleted.

## External-client consent

The [MCP edge](../mcp_edge/README.md#authority)'s OAuth server sends a validated authorization request to
`/#/connection-enrollments/{handle}`. The hash route survives the app's existing operator
login. The page shows the client-supplied name, client ID, and validated redirect as text,
asks for a new Connection name or existing Connection and a labeled caller ServiceAccount, and
offers Authorize/Deny. Existing selection shows its UUID, reviewed version and grant history, and
requires explicit authority-replacement confirmation. Changing the ServiceAccount clears that
confirmation. A fresh authorization can reconnect to the same ServiceAccount or choose another; no
policy editing is offered.

The page calls `PreviewConnectionEnrollment` and `DecideConnectionEnrollment` over Connect.
The app calls the Connection Service's generated gRPC API, which authorizes each request and keeps
consent state. The decision carries the
version the preview returned. The service pins the enrollment to the authenticated operator of the
first preview, in whichever browser session, owns expiry, and records one decision: it refuses
any decision after that, even a repeat after a lost response, so a lost answer means a fresh
OAuth authorization from the MCP client. An existing Connection's reviewed version is part of the
decision; a 409 never silently refreshes it. Consent does not revoke old authority: token
exchange's version-checked reservation does, before replacement activation. Failed issuance does
not restore old grants or rewrite Action provenance; deliberate operator Connection rebinding
(below) is separate from consent and can change the account an existing credential acts as.

The frontend keeps the generated enrollment response, caller ServiceAccounts and Connections
together as a consent-page projection; the server-held continuation is not returned to the browser.

Authorize follows only the server-held continuation returned by the authenticated Connection
Service; no client or browser-provided URL is accepted. Deny grants nothing and leaves a
terminal page. Completing consent alone does not activate a grant: the MCP edge's OAuth server still
verifies the same upstream operator and completes issuance. Operator credentials never
reach the external client. An external-client Action is auto-approved only by a
PolicyBinding naming its Identity, otherwise by the operator; clients sharing an
Identity share receipts while submitted Actions preserve exact connection provenance.

## Action review

`/#/actions` renders Action Service receipts through the app's authenticated BFF. The browser
lists and reads receipts, submits decisions and watches pending requests under
`/upstream/actions/`. The BFF validates each route and calls the generated
Action Service gRPC APIs with the current operator session's federated bearer; browser cookies and
credentials are not sent upstream. The
frontend converts generated messages into local presentation types while preserving caller
arguments and execution results as their original JSON. A receipt names its caller ServiceAccount,
whether a Pod or a Connection acting as it submitted it.
The service owns persistence, authorization, Decisions, dispatch, and recovery. Workload
submission and owner-scoped reads use the native `ActionService` gRPC API directly.

Staging configures federation in the same mounted `app-config` YAML as the rest of the app's
non-secret settings. The `action_federation` section is generated by
`cluster/cdk8s/agentplane/staging_config.py`, and the app's network
policies admit Authentik by TLS SNI, the Action Service on 8080, and the MCP edge's Connection
Service on 8080. The app composes a request-bound
JWT-bearer exchanger; the service independently validates the exchanged operator JWT. No static BFF
bearer or workload-token promotion is used. Missing configuration is specifically
`503 detail.code=operator_federation_not_configured`; token callers get 403.

See [`../docs/operator_federation.md`](../docs/operator_federation.md) for exact settings, PostgreSQL
session storage, opaque session lifecycle/CSRF/invalidation, failure codes, and signed
multi-replica/two-operator test targets. Existing browser sessions must log in again after rollout.
There is no app-owned Action/Decision/Execution authority.

## Settings

The sidebar footer's gear button opens a modal with OAuth clients/MCP servers/Notifications tabs; it
has no dedicated route of its own. The one exception is `/#/mcp-servers`, the MCP-linkage OAuth
callback's redirect target (see below): landing there opens the modal pre-selected to that tab
instead of showing the Sessions landing view as if the linkage completed silently.

The OAuth clients tab lists the MCP edge's Connections, each row showing its most recent grant's
OAuth client ID and its current bound ServiceAccount; superseded grants stay in the MCP edge's
history but are not listed here. The operator can select an eligible
ServiceAccount and explicitly confirm rebinding: the existing client token remains usable, but
future Actions act as the new account. The version-checked update never silently retries a stale
choice. Unlink instead revokes active/pending authority without deleting history or stopping
already claimed executions. An ineligible current account is flagged separately from the grant's
lifecycle status. A Connection's name is edited in place, like a Session's name: Enter or moving
away commits, Escape restores, and a blank name keeps the stored one.

Each current account has a **View grants** disclosure, reusing the Environment bindings list and Action-policy
renderer. It watches PolicyBindings for the account and PolicySets through the app's
PolicyService Connect facade. The disclosure is read-only and does not calculate arbitrary Kubernetes RBAC.
Egress credential descriptions and target methods come from the EgressAdminService credential watch through
the App Connect facade. The watch exposes presentation metadata, never credential sources or values.

The browser reads and updates Connections through the app's authenticated BFF under
`/upstream/connections/`. The app calls the Connection Service gRPC API.
`WatchConnections` replaces the snapshot after reconnect and applies
upserts by Connection ID. Generated protobuf messages stay in browser state, with int64 versions as
`bigint`, including `expectedVersion`. An `ABORTED` response refreshes the inventory and asks for review,
never automatically retrying a destructive operation. The app owns no Connection state. Reconnect
requires fresh OAuth authorization from the external client; the management rebind is a separate
operator-authorized retarget of an existing token. Policy editing and deployment are outside this
surface.

The app connects to the Connection Service through the separately configured `connection_service_url`
and to the Action Service gRPC APIs through `action_federation.service_url`. The public MCP-linkage
OAuth callback terminates at the app and calls `LinkageService.CompleteCallback` over gRPC. Staging points
`connection_service_url` at the MCP edge and `action_federation.service_url` at the Action Service.
Each service has its own gRPC health probe.

The MCP servers tab lists the Action Service's OAuth-linked MCP server groups and links or
disconnects each one. It follows independent gRPC `WatchMcpServers` and `WatchActionGroups` streams
through the app's Connect handlers under `/upstream/actions/`. Both replay a bounded snapshot before upserts; the tab
joins their latest states by group key/server ID without coupling their change rates. Link and
disconnect call the Operator Action Service through App with the request-bound
operator bearer. The provider's
registered redirect remains the app's public `GET /mcp-linkage/callback`; the app forwards the
one-shot state capability and authorization code to Action Service and returns the browser to
`/#/mcp-servers` with HTTP 303. Missing `state` or `code` returns 400; failures return a
scrubbed plain-text message while retaining the backend failure status distinctions. No
operator bearer is sent with this callback. What a link authorizes and when a linked
group becomes available is the Action Service's contract
([its README](../action_service/README.md#action-catalog)).

`listen_address` selects the HTTP listener: a TCP address such as `127.0.0.1:8080`, or
`fd:N` to consume an inherited, already-listening TCP socket. It follows the shared
[`agentplane/net/listener`](../net/listener/README.md) contract. App subprocess fixtures hold
`util.net.listen_tcp()` across startup and put `fd:N` in configuration, including while
constructing OIDC callback URLs, so there is no released-port allocation window.

## Launch presets

The browser reads configured models, Environment presets and browser-safe search settings through the
generated `AppService` methods `ListModels`, `ListEnvironmentPresets` and `GetFrontendConfig`.
These in-process handlers share the app's caller authentication boundary.
`EnvironmentService.CreateEnvironment` stores the selected preset
label alongside the concrete Environment choices; it does not
store per-Environment Session defaults. When creating a new Session, the app resolves the defaults from its
configured preset catalog using that Environment label, then overlays fields explicitly supplied for
the Session. `policy_sets` are the Environment's grants beside the deployment's defaults, and a set name
the namespace does not hold is refused with 422 before the Environment exists.
The form records the picked preset in the URL (`/#/?preset=<name>`) so a launch form can be linked
to.

The models response includes ordered picker sections in `grouping.groups` when configured.
Each group lists its member route IDs. Harness offers control eligibility and defaults.

An Environment takes `policy_sets` alone. The shared inventory validates the app's configured default sets
with the submitted policy sets; Action policy sets and Kubernetes grants are not create inputs.
`AppService.GetEnvironmentForm` returns a sorted snapshot of the PolicySet names visible to the app and
the app-level `new_environment_defaults`; it does not expose policy rules. A preset names `PolicySet`s
only. The wake-on-message and idle-suspend values are the form's initial values regardless of the
preset; the EnvironmentService create request stores only what the caller sends, so an API caller
that omits them gets neither. A preset's `inbox_tags` likewise prefill the form, and the create request writes the submitted
ones as the Environment's initial `spec.inboxTags`: editing a preset changes only later launches.

The selected Environment preset determines the complete default `SessionSpec` even though the Environment stores only its preset label. An explicit
request can override those defaults, including with empty strings. The app composes the Session's preset and task instructions. The Runner composes those with the
deployment-wide platform instructions before starting the harness, including for direct
`SessionSpec` API launches ([Runtime session protocol](../env/runtime/docs/session_protocol.md)). The shared block teaches agents
the platform's egress and Actions Service protocol and how to query their effective Kubernetes
permissions; a preset and the per-turn task remain the place for workload-specific constraints and
the requested outcome.

Session defaults may also include a one-time setup script. The app includes the resolved cwd and
setup source in `CreateSession`; the placement owner records setup stdout, stderr and completion in
Session History, then starts the harness only after setup succeeds. A setup failure is
recorded against the Session and setup cannot be replayed under the same Session ID. The Environment page
uses the configured cwd template instead of replacing it with a hardcoded workspace path.

The browser mints a public Session ID and `CreateSession` preserves it;
`{session_id}` in a cwd resolves server-side. The browser sends a fresh Session ID with the original
overrides once and keeps only that ID in `sessionStorage`, never the spec or setup script. An uncertain
result is reconciled by `GetSession` with the same ID; creation and setup are not replayed. **Check
Session status** reads the minimal Dispatcher `Session` resource by its globally unique Session ID
through the operator-authenticated facade, then checks app metadata and the independent History
summary for the projected Session. `Session.status.materialization` distinguishes waiting, in-progress,
accepted, failed and unknown owner materialization; accepted does not prove native-harness readiness
or History projection. The page keeps status and reason visible while the Session view projection catches
up.

## Policy bindings

The Environment page's Identity tab lists the bindings of the Identity it acts as. The Identity's
Bindings tab manages grants, which apply to all clients and workloads using that Identity. Grant
policy sets creates an Identity-owned binding with an optional expiry. Identity-owned grants can be
revoked there. Flux-managed bindings are not revoked from the UI. Binding rows
show provenance, expiry, sets, and catalog diagnostics. A binding with issues can still grant
access through its valid sets; verify actual access through the proxy in use.

## Decisions

- **Model credentials:** staging's LLM ingress holds the dedicated Agentplane LiteLLM key;
  direct experiment calls use the isolated `cheap-experiments` key. Environment Pods hold no
  provider key: see [LLM ingress](../llm_ingress/README.md) and the
  [egress design](../egress/docs/adr_environment_proxy_gateway.md).
- The browser reads Session titles from `AppService.WatchSessionMetadata`, over binary Connect under
  `/upstream/app`. Each connection opens with every Session and then `caught_up`; the sidebar keeps
  the last titles through a reconnect until the new opening completes.
- **Deletion takes only a suspended Environment:** it removes the Pod and the volume with everything on
  it, and nothing brings that back. The rule lives in the API rather than in the browser, so it also
  binds the agent driving staging with a token; the two clicks it costs an operator are suspend and
  then delete. `DeleteEnvironment` refuses a running Environment and asks the operator to suspend it.
- **Resume is owned by EnvironmentService:** the browser calls
  `EnvironmentService.ResumeEnvironment` over Connect with the current Environment UID. The app
  forwards the RPC with its App service SVID. The
  service rechecks target state and operator authority before changing desired state; the app does
  not patch `running` or `wakeGeneration`. A response confirms acceptance only, not readiness.
  `wake_on_send` remains a separate setting for automatic wake caused by queued work.
- **Raw is additive:** both modes use the same chronological Session blocks and disclosure
  state. Compact Event summaries sit between those blocks; expanded details retain the full generated
  envelope, native payload, and causal references. JSON wraps instead of forcing horizontal scrolling.
  Cards are labelled as current aggregates, not historical snapshots at their first cursor. The
  [projection contract](../docs/session_layering.md#timeline-pending-queue-and-operational-state) separates
  this evidence from the pending-command queue and operational snapshot.
- **Failed model turns:** normal and Raw views show the terminal failure and its plain-text
  diagnostic at the completion position, retaining any partial output. A confirmed input remains
  confirmed; a failed turn neither creates a delivery retry nor resends that input. Later input can
  be submitted to an eligible dormant Session, which the Dispatcher wakes as needed.
- **Interrupted or lost turns:** the fold keeps streamed text, tool arguments, and any tool output
  the harness reported. An item without a terminal native result stays incomplete; an unfinished
  tool result is unknown and is never retried automatically. Resume continues the same native
  session, whose history recovery can differ from the app's folded evidence.

## Action live updates and browser notifications

`/#/actions` follows `ActionService.WatchActionRequests` over Connect. Watches open
with one upsert per item and `caughtUp`, then send upserts; reconnecting opens a new watch, which opens with the
whole set again.
An unavailable watch is shown as disconnected rather than silently presenting stale state as live.
Each stream is tied to the operator session and a fresh federated bearer. The browser reconnects
after an upstream stream ends, so the next request exchanges a fresh token. Logout or session
expiry closes the response, and the browser cannot supply an upstream bearer or cookie.

While the navigation sidebar is closed (phone width by default) and the route is not under
`/actions`, a strip under the top bar shows the first two pending Actions as the sidebar's compact
cards, decision buttons included, so a pending decision is visible over an open Session. A longer
queue adds "Show N more", which expands the rest in place and stays expanded across a visit to an
Action's details page, such as approving there and being sent back (`ActionsAttentionBar`). The
sidebar's own Actions section is left out on `/actions`, whose page is the queue; details pages keep it.

The Settings modal's Notifications tab (`/#/notifications`, see [Settings](#settings)) registers the
current browser, lists registered browsers, identifies this one, and forgets registrations. Forgetting the current browser also unsubscribes locally. The stable
`/sw.js` service worker receives background Web Push, offers Approve/Deny, and opens the Actions
page on a body tap or failed decision. Buttons use the existing operator session and an expected
Action version, never authority supplied by the push message. A resolved notification has no
approval buttons. Supported browser notification actions vary; the Actions page remains available
when a platform cannot show buttons. Background subscriptions/sending belong to the Action Service;
the app has no process-local subscription authority.

Deployment must configure the Action Service's VAPID identity and exact push-service hostnames
before enrollment can work. Browser permission is requested only from an explicit registration
click. Real browser/OS push-service delivery still needs operator acceptance; transport and
service-worker tests do not establish that production experience.

### Lazy Session evidence

The browser reads History evidence over Connect with
`HistoryService.ReadEntityEvidence`. The request carries the exact
`projection_epoch` and entity key; the response returns observation cursors and whether native
links exist, without reading frame bodies. `after_cursor` is exclusive; the optional
`next_after_cursor` is absent on the last page.

`HistoryService.ReadNativeFrames` expands one association under the
same scope and entity. It pages native links by exclusive `after_sequence`, returning whole raw
entries. Missing captured frames have no retained entry; an association with no native links
returns an empty page. The browser decodes cursors and sequences as 64-bit integers. Both reads default to
30 records and allow up to 200; the History Service reports stale projection references.

`HistoryService.ReadSessionObservations` reads the original archive,
including semantic observations, unlinked native frames, stderr, and debug checkpoints. The
generated response includes the History watermark and settled ranges, so the browser can page in
either direction while preserving 64-bit cursors. The limit is a record count (1–200), with no
body truncation. Reads seek through the archive primary key and retain only the selected page.
Raw source/sequence identities do not depend on the current projection epoch. This read is
intended for explicit debug inspection.

Command evidence stays attached to the stable admission position when a later observation
settles it, including shared input confirmations and lifecycle effects.

## Notification diagnostics

The Notifications drawer follows the Session Dispatcher's generated Session-addressed inbox,
entry-summary and subscription watches for the loaded Sessions. The app authenticates the browser
operator and proxies each generated gRPC/HTTP route with the app's service SVID. The
browser consumes generated protobuf types. Summaries include the first 100 retained unacknowledged
entry identities and safe lifecycle fields, never provider payloads; inspection changes nothing.

Session badges follow each listed Session's inbox watch and distinguish entries awaiting a notice
from those delivered but not acknowledged. A disconnected watch dims the last known badge.
