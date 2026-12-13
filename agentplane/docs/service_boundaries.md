# Agentplane service boundaries

The integration app is a client of the backend services. Each service owns the records and decisions behind its API.

## The integration app is a client

Other Agentplane services must not depend on the app. The dependency direction is app to services
and shared infrastructure, never services to the app.

```mermaid
flowchart LR
    App[Integration app] --> Environments
    Actions[Action Service] --> Environments
    Environments -->|reconcile workloads and volumes| Kubernetes
    App --> Policy[Policy Controller]
    App --> Dispatcher[Session Dispatcher]
    App --> History[History Service]
    App --> Notifications[Notification service]
    App --> Actions
    Notifications -->|append to Session mailbox| Dispatcher
    Notifications -->|watch Actions| Actions
    Dispatcher -->|inventory, wake and native delivery| Environments
    Dispatcher -->|central delivery| Sampler
    Environments -->|Runtime proxy| Runtime
```

The graph shows ownership direction, not every infrastructure dependency.

For backend operations, this forbids:

- Calling the app's Thread, runner, provisioning, or private identity endpoints as a service API.
- Reading app-owned tables or importing `agentplane.app` implementation modules from another backend.
- Depending on the app's process/attachment, a browser session, or an app-issued ticket merely to act
  as a service. Shared authentication and independently owned operator authority are different things.
- Making the app the only source of session instructions, provider configuration, or destination IDs
  needed to create or manage sessions independently.
- A temporary app API or proxy that becomes a prerequisite for notification delivery.

A shared helper belongs in an independently owned package. Backend records belong to their backend
owner; a shared database server does not make private tables a supported API. The app can retain
presentation state and projections, but those must not become hidden sources of backend authority.
The Sandbox and SandboxTemplate Go API types and scheme live in [`sandboxes/api`](../sandboxes/api/types.go),
while [Environments](../environments/README.md) stores Sandbox records in PostgreSQL.

## HTTP and gRPC boundaries

Translate at the client boundary. Agentplane services call backend RPCs over native gRPC, including
when both processes expose HTTP listeners. A backend's HTTP/JSON facade is not an internal transport.

The integration app owns the browser's HTTP/JSON and streaming boundary. It calls each backend's
generated gRPC client with the credential that backend expects, and returns the generated message's
ProtoJSON form or a UI-specific composition. Thread detail is composed in the browser from the app's
generated ThreadMetadata API and the History Service's generated Session summary API. The app never
forwards browser cookies or browser-supplied upstream credentials. Backend authentication and
authorization still run on every RPC; the app neither replaces that authority nor turns a browser
session into a backend dependency.

A service does not acquire an HTTP facade merely because it serves gRPC. A facade needs an explicit
direct HTTP-client contract independent of the browser app. The Notifications workload API uses gRPC;
its proto HTTP annotations generate the App browser facade, while `agentplane notifications` calls gRPC.
Actions and Connections retain their direct HTTP APIs. Agents and automation can use the Notifications CLI
while the app is unavailable; the app remains a separate browser boundary and does not become a dependency
for workload access.

Use generated gateway handlers and protobuf messages instead of a handwritten HTTP-to-RPC
transcoder or duplicate wire models. A language without a generated gateway may use small typed
browser adapters over generated stubs. Each adapter preserves deadlines, cancellation, streaming
status and the backend's authorization, with no automatic mutation retries. See the
[gRPC implementation pattern](grpc_services.md#httpjson-facades).

OAuth endpoints and callbacks, webhooks, MCP, Electric shapes, model APIs and telemetry protocols
remain HTTP at their owning components. They are protocol endpoints, not alternate RPC transports.

## Ownership

- **Integration app:** owns browser sessions and Thread metadata. It calls EnvironmentService for
  lifecycle requests and Runtime diagnostics, Dispatcher for Sessions and commands, and History for
  retained events and projections.
- **[Environments](../environments/README.md):** owns Sandbox records, reconciles workloads and
  volumes, observes the current Runtime, and serves the [Runtime proxy](../environments/runtimeproxy/SPEC.md).
  The controller owns suspension and deletion; the [Firecracker backend](firecracker_sandboxes.md)
  preserves live processes during RAM suspension.
- **[Session Dispatcher](../session_dispatcher/README.md):** owns Session records, command admission,
  delivery leases and automatic wake budgets. It requests wake through EnvironmentService and calls
  HarnessHost through Environments for native delivery or on the sampler for central delivery.
- **Policy Controller:** owns Identity and grant decisions and reconciles the resulting Kubernetes grants.
- **History Service:** the Session Event archive, the ingress runners push their journals to, the
  Thread fold of each Session, and the read API over both. It retains the existing `sandbox_service`
  PostgreSQL database and its authored history.
- **Runner:** native harness scheduling and execution, durable command journal, canonical execution
  Events and causal receipts.
- **Notification service:** providers, subscriptions and delivery checkpoints. The Dispatcher owns the
  [Session mailbox](../notification_service/README.md) where the service delivers notices.
- **Action Service:** Action authorization and Decisions, execution lifecycle, and canonical Action
  history.

`app/internal/threads/` owns only the app's Thread metadata and its browser-facing API. The browser combines
that metadata with History Service summaries; it does not own Sandbox reconciliation or connect
directly to runners. Thread identities do not travel in Runner control-stream metadata.

## Invariants

- **One durable event log outside the runner:** the History Service's, written only through its ingress.
  The Dispatcher's command records are receipts of admission and delivery, not a second log.
- **One Thread projection:** the History Service fold. No other service derives Thread state from Session
  events, Electric serves only that fold, and the `app` database holds no raw Events or fold tables. Any fold
  table can be dropped and rebuilt from the raw log.
- **One role per service, and a schema or database of its own.** No service reads another's tables;
  Electric's logical replication of the history fold is the one exception. **Deviation:** services that
  need foreign keys or multi-record transactions across their records may share one database, each in its
  own schema with its own role; the owner of a referenced table grants only `REFERENCES` on the key (decision
  and order: `RECORD_COLOCATION_DESIGN` in [the task DAG](../plans/task_dag.md)). Only the referencing
  direction crosses a schema.
- **Environment management and Session admission have separate owners.** EnvironmentService accepts
  Sandbox lifecycle changes. Dispatcher accepts commands and tracks their delivery.
- **The History Service never routes to, reads or manages Sandboxes.** It records which Sandbox wrote each
  Session.
- **One Session ID everywhere:** the same UUID identifies a Session in Dispatcher, its host, History
  and the app.
- **Runtime control is private.** App diagnostics use EnvironmentService. The proxy authenticates
  the caller and checks the current workload binding before forwarding a Runtime call.
- **Coordination follows the state it guards.** Environments elects a controller leader; Dispatcher
  holds per-Session delivery leases in PostgreSQL.

## Session access without the app

Dispatcher can accept a command and deliver it without a browser session or app process.
Notifications can append to its mailbox while the Session is offline. An append, a wake request,
command admission and harness execution are separate outcomes. Keep one owner for each.
Runtime journals reach History independently of the app; the archive outlives the Runtime volume.

## Existing staging data

Backend independence is not a reason to discard the current staging instance. When state moves
between services, preserve existing data and identities, with an inventory, tested migration/restore
path, and controlled ownership handoff. One-time migration of app-owned records is distinct from a
steady-state dependency on app tables. See [staging data preservation](staging_data_preservation.md).
Any necessary loss/reset must be described and explicitly approved before execution; the general
staging-disposability rule in [`../AGENTS.md`](../AGENTS.md) is not permission to bypass this
requirement.

## Review and acceptance gates

- Reject reverse imports, app API clients, app-table reads, or app-only bootstrap dependencies in
  backend code. Make this rule visible to coding agents in [`../AGENTS.md`](../AGENTS.md).
- Give each record, queue, lifecycle operation, and authorization decision one owner. Avoid
  overlapping command authorities or implicit persistence semantics.
- Exercise notification ingestion/subscription, payload read/ack, command delivery, and receipt replay
  with the app unavailable. Sandbox desired state is an operator request; reconciliation and runner
  sealing remain owned by the Environments controller.
- Verify restart/recovery does not depend on the app process after desired state has been accepted.
- Test authorization failures and preserve the distinction between accepted intent, runner admission,
  and harness effect. Human decision requirements stay in their backend authority even if the UI is down.

## Session launch defaults

Thread launch defaults live in the app's configured preset catalog and are selected by the preset
label on a Sandbox. The shared Sandbox creation request has no per-Sandbox Session defaults. The
shared Sandbox read model carries the Sandbox's bootstrap script but no launch defaults. The app
resolves a complete Session spec from the preset before creating the Session through the Dispatcher.
