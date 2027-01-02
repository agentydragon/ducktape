# Agentplane integration app

The human-facing API is a Go service built from `//agentplane/app/cmd:agentplane-app` and packaged as
`//agentplane/app:image`. It proxies Environment management through the Environment Controller
`EnvironmentService`, creates Sessions and submits commands through the Session Dispatcher, and
serves History reads to the browser. The App enforces operator authority at its browser boundary
and uses its App SVID on backend connections. Runtime diagnostics are tied to the exact Environment,
workload incarnation and boot identity; missing evidence never means idle. Dispatcher owns Session
membership, activity and archive admission; History owns the Event archive and view fold. The
[frontend contract](../frontend/SPEC.md) owns browser behavior and presentation. The staging
instance lives in `cluster/cdk8s/agentplane/`.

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

Deploy the App server and browser bundle together. During a rolling update, an old tab or
mismatched replica can return a 404. Refresh open tabs once both deployments converge.
Reconcile an interrupted mutation before submitting it again.

## Environments health

`AppService.GetSystemStatus` returns component states, optional error details and a `checkedAt`
timestamp. The Environment health probe uses the same `environment_service` peer as lifecycle calls;
the browser's polling and display contract is in the [frontend SPEC](../frontend/SPEC.md#system-status).

## Environment lifecycle ownership

The Environment Controller serves `EnvironmentService` on every replica for Environment creation, templates, suspend, delete, wake
policy, idle suspend policy, and stopped-Environment identity changes. The app authenticates the operator and forwards Connect requests over native
gRPC with its App service SVID, verifying the exact Environment Controller server SVID. The service applies configured default policy
sets and fences mutations on Environment UID and resourceVersion. Identity changes additionally use
Dispatcher's per-Environment Session admission lock and retained-Session check. The app still reads Environment inventory
through its existing read routes and watch. The Environment Controller reconciles the requested `spec`
and owns `status`. Delete requires a current `Suspended` observation; running or unknown modes are
refused.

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

The `browser/test_session_*_browser.py` suites run the built SPA in hermetic Chromium against the Go
App, PostgreSQL and History through a real HTTP/2 ingress; runner source, Kubernetes and authentication
are controlled. Traces and screenshots are test artifacts. The [frontend scrolling verification](../frontend/sessions/scrolling_verification.md)
lists browser targets, and the [acceptance record](../debug/conversation_acceptance.md) tracks the
remaining server-memory and open-cost gates. Staging uses two App replicas with `maxUnavailable: 0`,
`maxSurge: 1` and a one-available PodDisruptionBudget; tests stay at one replica.

## Live views

### Replica-safe command delivery

The browser sends `SubmitInput`, `ChangeModel`, `ChangeReasoningEffort` and `InterruptTurn` to the
Dispatcher Connect endpoint under `/upstream/dispatcher/`, with a stable command ID and Session ID.
Dispatcher checks Session authority, resolves placement and returns its stored `Dispatch`. The App's
BFF calls generated gRPC methods with its service SVID and no bearer metadata; these writes do not
wait for History or check the model catalog. Backend callers use native Dispatcher gRPC directly.
Opening a Session does not restart its harness. Command admission can wake an eligible dormant
Session; a suspended Environment still follows its `wake_on_send` policy.

The browser reconciles a lost reply through the original command ID and reuses it only when the live
receipt is missing. A runner admission proves journal receipt; History supplies evidence of effect.
The browser's persistence, retry and visible command-state contract is in the
[frontend SPEC](../frontend/SPEC.md#session-command-outcomes).

The App stores operator acknowledgements for either an exact Dispatcher receipt version or an exact
History outcome cursor, keyed by verified OIDC issuer and subject. `AcknowledgeCommandNotice` writes
one; `ListCommandNoticeAcknowledgements` reads receipt acknowledgements newest first (default 25,
maximum 100,
with `executionFailures=true` for the separate outcome history); and
`BatchGetCommandNoticeAcknowledgements` checks up to 100 revisions. Each verifies that the Session
is retained. Receipt versions and outcome cursors are separate revision domains. Repeating an
acknowledgement preserves its timestamp; it remains tied to that original revision if evidence later
expires or changes. A later revision can request attention again.

The browser follows queued and delivering commands with `WatchDispatches` and checks attempted
commands with `BatchGetDispatches`; delivery history uses `ListSessionDispatches`. The generated BFF
exposes these operator-authorized reads and writes. Watches end on browser disconnect, logout, expiry
or App drain. Read and reconnect behavior is specified in the
[frontend contract](../frontend/SPEC.md#command-delivery-updates).

### Session creation

`AppService.CreateSession` is an operator-facing API, not a backend service API. It resolves the
Environment's configured preset, applies caller overrides, checks the exact current Environment UID,
expands `{session_id}` in `cwd`, and submits the resolved Session to Dispatcher. The partial `spec` is
strict `SessionSpec` ProtoJSON: omitted fields keep preset values, while explicit empty, zero or null
values clear nullable values; an omitted `setup_script` uses the preset, null clears it, and a string
replaces it. The preset supplies native or central-sampler placement; the sampler service itself is
selected by deployment configuration and is absent from the request.

Before storing App metadata, the app verifies that merged placement targets the requested Environment
UID. A missing, cleared or mismatched target is `invalid_argument`. The App then records Session
metadata and calls Dispatcher `CreateSession`. A missing Session or a reply with the wrong ID or
Environment target leaves creation uncertain. The browser retains the caller-minted Session ID and
reconciles with operator-authorized `GetSession`, never replaying creation or setup. The returned
resource exposes placement and materialization progress, not the immutable spec or native harness
state. See the [frontend contract](../frontend/SPEC.md#session-creation) for the form and
uncertain-create behavior, and the [preset contract](docs/launch_presets.md) for setup lifecycle.

The resolved native placement carries the current Environment UID and harness; a central-sampler
placement uses that same fixed executor Environment. A suspended or unready executor leaves central
Session history and controls available while the Environment remains in inventory. Dispatcher selects
the sampler service from deployment configuration; the app catalog and create request contain no
service name or URL.

### Composer draft persistence

Browser draft editing and picker behavior are in the [frontend SPEC](../frontend/SPEC.md#composer-drafts).
PostgreSQL keeps Session and authored-Thread targets distinct in the verified operator namespace;
`draft_revision` and `draft_replay` identify each by `target_id`. Text-bearing revisions require
UUIDv8. Draft compaction retires revisions after replacement, discard or confirmed submission and
stores exact retired counter ranges and fork decisions per operator, target and random composer
writer. A writer-lock trigger serializes inserts from one composer across replicas. The sync path
stores the final tip and skipped-ID range for a contiguous run; an overlap or lost response retries
original revisions individually. Offline local storage can grow until sync succeeds.

### Inventory snapshots

The Volumes page and Environment form use binary Connect for `ListStoragePools`, `WatchVolumes`,
`ListVolumes`, `CreateVolume` and `DeleteVolume` under
`/upstream/environments/agentplane.environments.v1.EnvironmentService/`; these procedures require an
operator browser session. The shared Environment inventory uses `WatchEnvironments`, replacing its
snapshot at `caught_up` and then applying UID-fenced upserts and removals. Dispatcher determines
Session membership and archive state; the browser joins App-owned titles and History summaries. See
the [frontend inventory contract](../frontend/SPEC.md#session-inventory) for list behavior.

The Egress log follows `EgressAdminService.WatchDecisions` for the Environment's Identity. Its
snapshot becomes unavailable when the Environment or Identity observation goes stale; an Identity's
window includes its other Environments and earlier incarnations. The Egress system-status probe uses
gRPC health on the same admin endpoint. See the [frontend contract](../frontend/SPEC.md#environment-egress-log)
for presentation and reconnect behavior.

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
multi-replica/two-operator test targets.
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

The browser reads configured models, Environment presets and browser-safe links through the
authenticated in-process `AppService` methods `ListModels`, `ListEnvironmentPresets` and
`GetFrontendConfig`. The model catalog supplies ordered picker groups when configured. The current
Environment selector and Session form behavior are specified in the
[frontend contract](../frontend/SPEC.md#session-creation); preset ownership, live resolution and
setup semantics are in the [preset contract](docs/launch_presets.md). The Environment form gets a
sorted list of visible PolicySet names; an unknown set is refused with HTTP 422 before creation.

`EnvironmentService.CreateEnvironment` stores the selected preset label with concrete Environment
choices, not per-Environment Session defaults. On each Session creation, the app resolves the current
catalog entry for that label and overlays explicitly supplied Session fields. The app composes preset
and task instructions; the Runner adds deployment-wide platform instructions before starting the
harness ([Runtime session protocol](../env/runtime/docs/session_protocol.md)).

An Environment accepts `policy_sets` as grant inputs alongside deployment defaults; Action policy
sets and Kubernetes grants are not create inputs. The shared inventory validates configured defaults
with submitted sets.
`GetEnvironmentForm` returns sorted visible PolicySet names and app-level `new_environment_defaults`,
not policy rules. Wake-on-message and idle-suspend values are form starting values independent of the
preset; API callers that omit them do not receive those values from EnvironmentService.

## Policy bindings

PolicyService owns Identity grants and PolicyBinding watches. The App can revoke Identity-owned
bindings; Flux-managed bindings stay read-only. A binding with catalog issues can still grant access
through its valid sets, so verify effective access through the proxy in use. The
[frontend contract](../frontend/SPEC.md#policy-binding-status) specifies policy-row presentation.

## Action live updates and browser notifications

`/#/actions` follows `ActionService.WatchActionRequests` over Connect. Each operator-bound stream
opens with a snapshot and `caughtUp`, then sends changes; reconnect starts a fresh snapshot and
exchanges a fresh federated bearer. Logout, expiry and App drain end the stream. Responsive queue and
decision presentation is in the [frontend contract](../frontend/SPEC.md#action-previews).

The Settings modal registers and forgets browser push subscriptions. The stable `/sw.js` worker
receives Action Service Web Push; decisions use the current operator session and expected Action
version, never authority from the push message. The Action Service owns subscriptions and sending.
Deployment must configure its VAPID identity and exact push-service hostnames. Browser permission is
requested only after an explicit registration click; real browser/OS delivery still needs operator
acceptance.

### Lazy Session evidence

The browser reads linked native evidence with `ReadEntityEvidence` and `ReadNativeFrames`, and
pages the original Event archive with `ReadSessionObservations`. See the History Service's
[Session read contract](../history_service/README.md#read-and-follow-one-session) and
[view-fold contract](../history_service/README.md#session-view-fold) for cursor, scope and page
semantics. Archive reads capture History's `committed_cursor` independently of the lagging folded
view. History commit notices and App metadata notifications wake Session and inventory readers as
hints; durable reads remain authoritative.

## Notification diagnostics

The App proxies the Dispatcher’s generated Session-addressed inbox, entry-summary and subscription
methods for the authenticated browser, using its service SVID. Summaries expose up to 100 retained
unacknowledged entry identities and safe lifecycle fields, never provider payloads; inspection is
read-only. The [frontend contract](../frontend/SPEC.md#notification-diagnostics) owns badge and drawer
behavior.
