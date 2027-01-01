# Agentplane system overview

## System overview

Service boundaries and traffic, independent of environment or replica layout. API arrows point
caller to callee; labels such as `response` show data on that edge; dashed arrows are
runner-initiated platform routes. Per-path diagrams (session delivery, runner control,
history and browser sync, notifications, actions and egress) and direct API definition links:
[focused diagrams below](#focused-diagrams).

Sessions serves Dispatcher and gRPC health at `controlplane:8080`. The App, Actions and GitHub Observer
use service SVIDs. The App reads Session activity through `WatchSessions`; Dispatcher atomically
closes admission when it archives a Session. Sessions uses
PostgreSQL leases for delivery and `spiffe://agentplane/sessions` for outbound HarnessHost calls.

Environments serves EnvironmentService and the [lifecycle proxy](#environment-control-and-native-sessions)
at `controlplane:8080`. Each Environment Controller replica watches Runtime lifecycle facts for the Environments it owns.
PostgreSQL records the controller and expiry on each Environment. EnvironmentService answers Get, List and Watch from the `environment_records`
schema's Environment rows, woken by PostgreSQL notifications. Its mutations and the ownership checks
behind them use uncached Kubernetes reads. The Runtime proxy routes from the same rows, with Pods and
VMs from its own informers. EnvironmentService applies exact service roles. It always resolves caller workload credentials
through PolicyService using the Environment Controller SVID scoped to its own namespace. Native
registration reads still serve Environment provisioning and the Environment identity-record RPC.
Actions retains typed delegation. The App-only `GetRuntimeDiagnostics` reads through the
replica-local Runtime transport with incarnation and boot fences and never wakes an environment.

The standalone [Runtime Gateway](../runtime_gateway/SPEC.md) serves HarnessHost
for Sessions at `runtime-gateway:8082`. Each replica watches
assignments from Environments and authenticates the assigned Runtime boots locally.

Managed Environment CLIs list `environments` and `executor` in `AGENTPLANE_RPC_SERVICES` at the local platform listener.
Both routes present the Environment SVID through central CONNECT to `controlplane:8080`.
In staging, [Executor](../controlplane/environments/runtimeproxy/SPEC.md#executor-routing) admits the
target Environment's bound Identity. Managed Session calls use the separately listed
`sessions` entry through central CONNECT to `controlplane:8080`.

Clients verify `spiffe://agentplane/session-dispatcher` for both services. In OpenTelemetry, look for
Session and Environments RPCs under `controlplane` and standalone Gateway RPCs under `runtime-gateway`. The
`environments-metrics:8084` Service exposes controller metrics from the control plane Pods.

```mermaid
flowchart LR
    browser([Browser])
    liveTests([Manual live system tests])
    httpsGateway[HTTPS Gateway]
    frontend[Static frontend]
    app[Integration API]
    subgraph services[Agentplane services]
        direction TB
        gw["Sessions TLS RPC :8080<br/>Dispatcher"]
        environmentService["Environments via controlplane:8080<br/>EnvironmentService, lifecycle and Identity Executor"]
        runtimeGateway["Runtime Gateway TLS RPC :8082<br/>HarnessHost and lifecycle"]
        policy[Policy Controller]
        hs[History SVID-only TLS RPC :8080: readers and JournalIngress]
        threads[Authored Threads · staging]
        threads -->|Identity and workload checks| policy
        threads -->|Optional notification provider gRPC| gw
        threads --> threaddb[(Threads PostgreSQL)]
        notif[GitHub Observer TLS RPC :8080; signed webhook HTTP :8081]
        actions[Action TLS RPC :8080]
        docsserver[Static docs server: HTTP 8080 and TLS 8443]
        edge["MCP edge<br/>mTLS gRPC 8443 + HTTP 8081"]
        egress[Egress proxy]
        egressRules[Rules and EgressAdminService TLS gRPC :8081]
        llm[LLM inference HTTP and ModelConfig RPC over TLS :8080]
        sampler[Central sampler TLS gRPC :8083]
        samplerdb[(Sampler PostgreSQL)]
        policydb[(Policy Controller PostgreSQL)]
        environmentsdb[(Environments PostgreSQL)]
    end
    subgraph runtimes[Environment environments]
      direction LR
      subgraph Environment[Environment Pod]
        subgraph pod_runtime[Environment Runtime process: PID1]
          runtime[Environment lifecycle]
          runner[Runtime Session components + native drivers]
          execution[Execution API]
        end
        runtime -->|direct lifecycle and Session calls| runner
        runtime -->|lifecycle, Executor and ProcessBackendService RPCs| execution
        execution -->|companion ownership: gRPC over Unix socket| podexec
        agent[Managed agent process and CLI]
        podexec[Executor companion container]
        execution -->|loopback gRPC or Codex WebSocket| podexec
        sidecar[Egress sidecar]
      end
      subgraph vm_guest[VM guest]
        subgraph vm_runtime[Environment Runtime process]
          vmruntime[Environment lifecycle]
          guest[Runtime Session components + native drivers]
          vmexecution[Execution API]
        end
        vmruntime -->|direct lifecycle and Session calls| guest
        vmruntime -->|lifecycle, Executor and ProcessBackendService RPCs| vmexecution
        guest_agent[Managed agent process and CLI]
        manager[systemd manager]
        vmexec[Execution backend service]
        vmruntime -->|process lifetime| manager
        guest -->|native supervision| manager
        vmexecution -->|executor supervision| manager
        manager -->|service lifetime and cgroup| vmexec
        vmexecution -->|loopback gRPC or Codex WebSocket| vmexec
      end
      subgraph vm_launcher[VM launcher Pod]
        relay[Egress relay]
      end
    end
    k8s[Kubernetes API]
    xprovider[crossplane-provider-agentplane]
    subgraph independent[Independent service]
      direction LR
        index[Git index]
    end
    alloy[Alloy OTLP receiver]
    sdk_services[[Instrumented Agentplane services]]
    responses[Responses API providers]
    externalPostgres[(External PostgreSQL)]

    liveTests -->|HTTPS: operator OIDC ID token only| app
    browser -->|HTTPS, one origin| httpsGateway
    httpsGateway -->|HTML, assets and service worker| frontend
    httpsGateway -->|API, auth and streams| app
    app -->|App SVID mTLS: health and aggregate journal storage measurement| sampler
    app -->|App SVID mTLS via controlplane:8080: Dispatcher commands, WatchSessions and archive mutations| gw
    app -->|App SVID mTLS via controlplane:8080: EnvironmentService, diagnostics and health| environmentService
    app -->|App SVID: operator posts and reads| threads
    actions -->|Actions SVID: delegated Identity| threads
    app -->|service SVID mTLS: History reads| hs
    app -->|mTLS plus operator authority: Action and MCP Linkage RPCs| actions
    app -->|mTLS peer plus operator OIDC: ConnectionService and health| edge
    app -->|PolicyService gRPC :8083: service SVID only| policy
    edge -->|static guide HTTP| docsserver
    edge -->|ActionService gRPC: edge SVID + typed Connection delegation| actions
    edge -->|agent tools, reflection and annotated unary RPCs: edge SVID + typed Connection delegation| threads & policy & egressRules & hs
    edge -->|agent tools via controlplane:8080: edge SVID + typed Connection delegation| gw & environmentService
    edge -->|public MCP client metadata: gRPC| actions
    notif -->|GitHub watches and events: mTLS| gw
    actions -->|Repository visibility and refresh hints: mTLS| notif
    actions -->|controlplane:8080; Actions SVID mTLS: Session commands; typed envelope for delegation| gw
    actions -->|controlplane:8080; EnvironmentService: Actions SVID mTLS for service-profile Actions; typed delegation for list/get/resume| environmentService
    actions -->|Actions SVID mTLS: Session reads; typed envelope for delegation| hs
    actions -->|Actions SVID mTLS: QueryActionRequests as itself or with Action provenance| actions
    app -->|service SVID mTLS: admin reads| egress
    actions -->|Actions SVID mTLS: egress Action reads; typed envelope for delegation| egress
    app --> k8s
    sdk_services -->|OTLP/gRPC| alloy
    app -->|browser trace relay: OTLP/HTTP| alloy

    gw -->|central HarnessHost creation, commands + WatchSessions: Sessions SVID mTLS| sampler
    sampler -->|continuation, commands and ownership leases| samplerdb
    samplerdb -->|NOTIFY: central_sampler_work| sampler
    samplerdb -->|NOTIFY: central_sampler_outbox| sampler
    sampler -.->|optional Action and agent tools: service mTLS and Session delegation, gRPC| actions
    sampler -.->|optional agent tools, reflection and annotated unary RPCs: sampler SVID + typed Session delegation| threads & policy & egressRules & hs
    sampler -.->|optional agent tools via controlplane:8080: sampler SVID + typed Session delegation| gw & environmentService
    sampler -->|Executor, delegated Session Identity| environmentService
    sampler -->|mTLS sampler SVID + typed Session delegation: journal push| hs
    cleanup[Manual Sampler journal Job] -->|sampler SVID mTLS for prefix protection on apply| hs
    cleanup -->|monitor reads replication and archive statistics| primary[(PostgreSQL primary)]
    cleanup -->|monitor queries disk capacity over HTTP| mimir[Mimir gateway]
    sampler -->|Responses HTTPS or WebSocket: sampler SVID mTLS + typed Identity/Session delegation| llm -->|model API| responses
    actions -->|Action Pods| k8s
    actions -->|policy watches, workload credential resolution, policy-group writes: Actions SVID mTLS; policy-group reads: typed envelope for delegation| policy
    egress -->|policy watches and workload credential resolution: Egress Proxy SVID mTLS| policy
    llm -->|Identity and route-grant watches, workload credential resolution: LLM ingress SVID mTLS| policy
    hs -->|History SVID mTLS: check native journal exporter| dispatcher
    hs -->|Identity watches and workload credential resolution: History SVID mTLS| policy
    gw -->|workload resolution, policy watches, mailbox and environment readiness: Sessions SVID mTLS| policy
    environmentService -->|policy watches, EnvironmentReady and workload resolution: Environment Controller SVID mTLS| policy
    policy -->|workload Certificates, native account resources and RBAC reconciliation| k8s
    policy -->|EnvironmentService GetEnvironment for Environment grants and registrations: Policy Controller SVID mTLS via controlplane:8080| environmentService
    policy -->|policy, Identities, claims and workload registrations| policydb
    k8s -->|declared Identities, policy records and StoragePools| xprovider
    xprovider -->|PolicyService declarations: provider SVID mTLS| policy
    xprovider -->|EnvironmentService storage pool RPCs: provider SVID mTLS via controlplane:8080| environmentService
    environmentService -->|optional Prometheus instant queries for Environment resources| resource_metrics[Prometheus-compatible metrics endpoint]
    environmentService --> k8s
    environmentService -->|Environment records: EnvironmentService writes them, the controller writes status, all read them, woken by NOTIFY| environmentsdb
    environmentService -->|Quiesce and suspend admission: service SVID mTLS to every-replica proxy| environmentService
    gw -->|EnvironmentService inventory and WakeEnvironment| environmentService
    gw -->|native HarnessHost| runtimeGateway
    environmentService -->|lifecycle and diagnostics| runtime
    environmentService -->|lifecycle and diagnostics| vmruntime
    environmentService -.->|Identity Executor| runtime & vmruntime
    runtimeGateway -->|WatchRuntimeAssignments| environmentService
    runtimeGateway -->|authenticated watch and fenced calls| runtime
    runtimeGateway -->|authenticated watch and fenced calls| vmruntime
    environmentService -->|passive WatchState binds workload UID and observes facts: mTLS gRPC| runtime
    environmentService -->|passive WatchState binds workload UID and observes facts: mTLS gRPC| vmruntime
    runner -->|local Codex JSON-RPC over WebSocket, isolated mode| podexec
    runner -->|starts| agent
    podexec --> sidecar
    guest -->|local Codex JSON-RPC over WebSocket, isolated mode| vmexec
    guest -->|starts| guest_agent
    vmexec --> relay
    runner -->|local HTTP CONNECT| sidecar
    agent -.->|optional PostgreSQL TLS :15432| sidecar
    sidecar -->|mTLS Runtime SVID :8888| egress
    guest -->|HTTP CONNECT through launcher relay| relay
    guest_agent -.->|optional PostgreSQL TLS :15432| relay
    relay -->|mTLS Runtime SVID :8888| egress
    egress -.->|verified TLS and substituted database login| externalPostgres
    egress -.->|staging reader grant, verified TLS and substituted login| apReplica[(Agentplane PostgreSQL replica)]
    agent -.->|local Rules, egress decisions, PolicyService, EnvironmentService and Executor gRPC :3130| sidecar
    sidecar -.->|service SVID TLS through CONNECT| egress
    guest_agent -.->|local Rules, egress decisions, PolicyService, EnvironmentService and Executor gRPC :3130| relay
    relay -.->|service SVID TLS through CONNECT| egress
    agent -.->|guide HTTP via sidecar| sidecar
    guest_agent -.->|guide HTTP via relay| relay
    egress -.->|opaque guide TLS| docsserver
    egress -.->|opaque Action gRPC TLS, verified by the service| actions
    egress -.->|opaque Environment SVID TLS: EnvironmentService and Executor via controlplane:8080| environmentService
    runner -.->|OTLP/gRPC telemetry route| sidecar
    sidecar -->|OTLP/gRPC| alloy
    guest -.->|OTLP/gRPC telemetry route| relay
    relay -->|OTLP/gRPC| alloy
    runner -.->|History mTLS through CONNECT| sidecar
    sidecar -.->|opaque History TLS| egress
    egress -.->|opaque SessionJournalIngress.Push TLS| hs
    agent -.->|managed CLI History gRPC :3130| sidecar
    sidecar -.->|Environment SVID TLS through CONNECT; verifies History SVID| egress
    agent -.->|Session gRPC through HTTPS_PROXY/CONNECT; EnvironmentService gRPC :3130| sidecar
    guest -.->|History mTLS through CONNECT| relay
    relay -.->|opaque History TLS| egress
    guest_agent -.->|managed CLI History gRPC :3130| relay
    relay -.->|Environment SVID TLS through CONNECT; verifies History SVID| egress
    guest_agent -.->|Session gRPC through HTTPS_PROXY/CONNECT; EnvironmentService gRPC :3130| relay
    egress -.->|opaque Environment SVID TLS via controlplane:8080| gw

    egress -.->|opaque TLS; Rules and EgressAdminService verify SVID :8081| egressRules
    egress -.->|opaque Environment SVID TLS: PolicyService reads as the Identity| policy
    runner -.->|local model configuration gRPC :3130| sidecar
    guest -.->|local model configuration gRPC :3130| relay
    sidecar -.->|model configuration SVID TLS through CONNECT| egress
    relay -.->|model configuration SVID TLS through CONNECT| egress
    egress -.->|opaque model configuration TLS| llm


    click app href "../app/internal/server/server.go" "Integration app API server"
    click gw href "../controlplane/session_dispatcher/dispatcher/SPEC.md" "Session Dispatcher"
    click hs href "../history_service/api/history_service.proto" "History Service API"
    click notif href "../github_observer/README.md" "GitHub Observer"
    click actions href "../action_service/api/action_service.proto" "Action Service API"
    click edge href "../mcp_edge/api/connection_service.proto" "Connection API"
    click policy href "../policy/README.md" "Policy Controller"
    click environmentService href "../controlplane/environments/internal/controller/controller.go" "Environment Controller"
    click runtimeGateway href "../runtime_gateway/SPEC.md" "Runtime Gateway"
    click egress href "../egress/internal/proxy/proxy.go" "Egress proxy"
    click llm href "../llm_ingress/internal/server/server.go" "LLM ingress"
    click index href "../x/indexing/app.py" "Git index API"
```

First-party backend calls use mounted service SVIDs and the workload trust bundle. Their Pods
do not project destination-audience ServiceAccount tokens and have no TokenReview RBAC grants.
Kubernetes API credentials remain separate.

Each runner incarnation has one Secret, issued by the Policy Controller for the Environment's
workload registration. The Environment Controller projects it to Environment Runtime and the egress
sidecar only; workload containers have no mount. The KubeVirt launcher relay gets that same Secret
through Kyverno injection after checking the VM and VMI against the controller's accepted-credential
annotations. Staging uses the SVID hop; TLS mode never falls back to token mode.

Sessions uses its caller SVID (`spiffe://agentplane/sessions`) to reach the Runtime Gateway
and sampler. Environments uses `spiffe://agentplane/runtime-proxy` for outbound Runtime control,
independent of the Controller's binding observer. The Sessions-to-Environments hop has its own
network and method grants.

A VM guest runs Environment Runtime with Session components and Execution; its relay is in the separate KubeVirt launcher Pod. The Git index is
standalone, with no dependency on the backend services or the app: it polls a configured Git remote,
embeds files through an embedding endpoint and owns its own PostgreSQL database
([indexing README](../x/indexing/README.md)).

- **Session activity** enters History through runner export. The browser renders the
  [Session view](session_view_sync.md) from History events. [Authored Threads](#authored-threads)
  store explicit posts and revisions independently of Sessions.
- **Runner control uses native gRPC.** Every Environments proxy replica independently dials each current
  Runtime's private server using mTLS and opens a state watch. Its calls carry the live
  Environment UID, accepted workload Pod UID and observed Runtime boot ID. The Environment Controller's
  direct mTLS `observe_only` watch binds the workload UID before the first facts snapshot; the
  Controller keeps those facts in memory per Environment, incarnation and boot. Proxy watches cannot
  select or replace that binding. Gateway replicas verify assigned endpoints independently. Each proxy replica owns its
  Runtime calls through the live incarnation and boot fences.
  Loss of one observation does not revoke another proxy replica's calls or Runtime-owned admitted
  work. History push and ordinary Environment egress retain
  their sidecar or VM relay paths; History terminates and verifies the Runtime SVID itself.
- **Telemetry uses Alloy as its collector.** SDK-instrumented services export OTLP/gRPC to Alloy.
  Browser spans post to the same-origin App relay, which forwards OTLP/HTTP to Alloy. Runner spans use
  the sidecar's local telemetry route; VM guest spans use the launcher relay's guest gateway route.

### Database inventory

Each service owns a database on one shared CNPG cluster: `app`, `sandbox_service`
(Session history, owned by the History Service), `actions`, `egress`, `notifications` and
`session_dispatcher` (including the Sessions queue), `policy` (Identity, PolicySet, PolicyBinding
and claim records) and `environments` (Environment, Volume and storage pool records). The optional central sampler owns its separate continuation database and uses
PostgreSQL notifications for resident Session work and History export wakeups.

### Environment lifecycle and runner control

The App sends Environment management requests to EnvironmentService. Every Environments replica
can write Environment desired state. The elected Controller reconciles it, owns `Environment.status` and
waits for Runtime to seal its Sessions before deleting the Environment. Sessions reads Environment
inventory and requests automatic wake through EnvironmentService. Sessions admits and delivers Dispatcher commands. The App
reads live Runtime diagnostics through Environments, which verifies the current Environment,
incarnation and boot. Runtime starts and resumes its local harnesses.

## Focused diagrams

Per-path detail for the [system overview above](#system-overview), using the same conventions:
API arrows point caller to callee, labels like `response` or `replication` show data on that edge,
dashed arrows are runner-initiated platform routes.

The optional central sampler runs as its own Deployment and Service in staging and the
[k3s acceptance scenarios](../system_tests/README.md#central-sampler), using the shared cdk8s
construct and its own image. Responses models call LLM ingress with the sampler service SVID over
mTLS and typed execution Identity/Session delegation.

## Session delivery

```mermaid
flowchart LR
    app[Integration app]
    actions[Action Service]
    history[History Service]
    subgraph unified[Sessions]
        dispatcher[Dispatcher API and durable delivery]
        rpc[Shared TLS RPC listener :8080<br/>service and workload Identity SVID auth]
    end
    pod[Managed Pod agent process and CLI]
    sidecar[Egress sidecar]
    guest[Managed VM agent process and CLI]
    relay[VM launcher relay]
    egress[Egress proxy]
    central[Sampler]
    environmentService[Environments :8082: EnvironmentService and lifecycle proxy]
    k8s[Kubernetes API]
    app -->|Session creation + commands| dispatcher
    app -->|plain browser proxy: Dispatch, Session watches and archive mutations: gRPC| dispatcher
    app -->|EnvironmentService exact reader/manager/operator roles: App SVID mTLS| environmentService
    actions -->|controlplane:8080; caller-delegated EnvironmentService list/get/resume; service-profile Actions: Actions SVID mTLS| environmentService
    actions -->|controlplane:8080; Actions SVID mTLS: Session commands; typed envelope for delegation| dispatcher
    actions -->|Actions SVID mTLS: Session reads; typed envelope for delegation| history
    app -->|EnvironmentService: inventory + on-demand diagnostics| environmentService
    dispatcher -->|EnvironmentService inventory and WakeEnvironment| environmentService
    dispatcher -->|native HarnessHost| gateway[Runtime Gateway :8082]
    gateway -->|WatchRuntimeAssignments| environmentService
    gateway -->|fenced HarnessHost calls| runtime
    dispatcher -->|central HarnessHost creation, commands + WatchSessions: Sessions SVID mTLS :8083| central
    environmentService -->|every-replica inventory and guarded desired-state writes| k8s
    environmentService -->|Controller SVID mTLS: Quiesce via every-replica proxy| environmentService
    environmentService -->|lifecycle and diagnostics| runtime
    environmentService -->|passive WatchState binds workload UID and observes facts: mTLS gRPC| runtime
    dispatcher -->|resolve workload credential, environment-policy watches: Sessions SVID mTLS| policy[PolicyService]
    environmentService -->|workload resolution: Environment Controller SVID mTLS| policy
    pod -.->|Session gRPC over HTTPS_PROXY/CONNECT; EnvironmentService gRPC :3130| sidecar
    guest -.->|Session gRPC over HTTPS_PROXY/CONNECT; EnvironmentService gRPC :3130| relay
    sidecar -.->|mTLS proxy hop and CONNECT| egress
    relay -.->|mTLS proxy hop and CONNECT| egress
    egress -.->|Opaque Runner SVID TLS to controlplane:8080| rpc
    egress -.->|Environment SVID TLS to controlplane:8080| environmentService
    rpc -->|Method-authorized Session calls| dispatcher
```

Managed Pod and guest callers list `sessions` in `AGENTPLANE_RPC_SERVICES` at
`controlplane.<namespace>.svc.cluster.local:8080`. The egress sidecar or launcher relay maps that
origin through central CONNECT and presents its Runner SVID to the Sessions listener. The central
proxy carries the destination TLS bytes opaquely. In staging, Sessions uses its outbound service SVID
to resolve the live workload credential through PolicyService in `agentplane-staging`, which holds the
registration in its own database. EnvironmentService resolves the workload credential via
its own Environment Controller service SVID, with the same staging namespace scope. The receiver still
checks the exact Environment UID and current ownership through EnvironmentService. The Dispatcher checks the exact
Identity UID before applying the Session method rules. No Dispatcher audience token is projected
into Environment Pods. Backend checks of the Environment identity and object UID remain authoritative;
network reachability grants no Session authority. The Action Service
presents its service SVID on Dispatcher, History and EnvironmentService calls, including the opted-in
`EnvironmentService` list/get methods and its separately configured
`EnvironmentService.ResumeEnvironment` method. The receiver applies the caller identity from the
shared delegation envelope, then checks the current Environment and explicit Identity resume grant.
Environments builds its policy index from PolicyService watches of PolicySets, PolicyBindings and
Identities. A failed policy watch refuses explicit Identity resume while implied self-reads remain available.
Dispatcher constructs its own environment-policy index and watches for native Identity `CreateSession`
with `bind_session`; it records the placed Environment's exact live Identity as the Session principal,
and retains the effective creator and actor separately. These consumers share an evaluator library,
not an in-process index. The integration app uses its own Pod-bound
token as a distinct operator broker; it does not forward browser identity. Resume acceptance is not
readiness, and no resume path replays Session input or creates a grant.
Explicit resume is internal to Environments and accepts no wake budget. Dispatcher owns automatic
wake execution and PostgreSQL budgeting, preserving row attribution: it reserves the requester's
attempt, then calls `WakeEnvironment` at the generation it observed. Environments applies
`wakeOnSend` plus the retained caller's policy or its service-broker grant, through the same
`environments/lifecycle` authorization and guarded writes as explicit resume. An Action-attributed
row requests as the Actions service actor while retaining its effective Identity. Environments does
not call Sessions. Conflicts reread and reauthorize, while an uncertain patch outcome is never replayed.
The opt-in Session tools also forward the effective caller to Dispatcher commands and retained
History reads. Those receivers enforce their own same-principal checks.

Managed Pod and VM CLIs also list `history`, at the shared local
platform gRPC listener `http://<local gateway>:3130`. Its History method route connects to
`history-service.<namespace>.svc.cluster.local:8080` with TLS. The sidecar presents the Environment
Workload SVID and verifies `HISTORY_SERVICE_URI`; the central proxy carries that TLS connection
opaquely. History authorizes the read against the exact Identity name and UID in the SVID. This path
uses no History bearer credential or projected audience token and adds no `reader_service_callers` grant.

### Sessions and Environments admission

Sessions admits exact service SVIDs for Dispatcher component calls. Runtime Gateway grants native
HarnessHost to Sessions and lifecycle operations to the Environment controller. It does not serve Executor.
Environments admits Central Sampler as a delegate of the Session Identity for Executor and checks
that Identity against the Environment binding on every call.
Dispatcher also admits live workload Identity SVIDs and configured service delegation.
EnvironmentService has its own receiver with per-RPC service grants and separate lifecycle policy.
App and GitHub Observer have exact service-SVID automatic wake-broker grants, separately from
explicit operator resume. Actions is also a service wake broker for rows carrying its Action proof.
Environments holds these grants in `wake_service_callers` and admits Sessions to `WakeEnvironment`
through `service_caller_methods`. Notification wake remains conditional on the target's wake-on-send policy.
The exact `spiffe://agentplane/actions` SVID has Dispatcher component authority, to deliver subscribed Action
events. It receives the EnvironmentService reader grant and a place on History's exact reader SVID list when
an `action_service` profile calls them; session delegation alone enables neither. The Dispatcher role remains
separate from operator authority. Actions presents that SVID for both `action_service` and caller-delegated
Dispatcher/History requests. Delegated calls retain their typed Action/Identity envelope and the receiver checks the effective caller's authority. Sessions and Environments use
SVID admission without service-token projections or TokenReview RBAC. History's read and journal
paths admit workload or exact service SVIDs only.

```mermaid
flowchart LR
    app[App service] -->|service mTLS: read, manage and direct create grants| environments[EnvironmentService]
    actions[Action service] -->|controlplane:8080; direct service mTLS: subscribed Action events and service-profile Actions| dispatcher[Dispatcher / Sessions role]
    actions -->|controlplane:8080; service mTLS + typed Identity envelope: session delegation| dispatcher
    actions -->|service mTLS: service-profile reads or typed Identity envelope| history[History]
    actions -->|controlplane:8080; direct service mTLS: service-profile Actions| environments
    actions -->|controlplane:8080; service mTLS + typed Identity envelope: session delegation| environments
    dispatcher -->|HarnessHost| gateway[Runtime Gateway]
    controller[Environment Controller service] -->|controller methods| proxy[Environments runtime proxy]
    sampler[Central sampler service] -->|Executor with Session delegation| proxy
    gateway -->|fenced mTLS| runtime[Native Runtime]
    proxy -->|fenced mTLS| runtime
```

## Central code-mode sampling (opt in)

```mermaid
flowchart LR
    dispatcher[Sessions Dispatcher]
    sampler[Central sampler and shared Codex host]
    db[(Sampler PostgreSQL)]
    proxy[Environments on controlplane:8080]
    runtime[Environment Runtime]
    execution[Execution Service]
    executor[Execution backend]
    history[History ingress and Session view fold]
    llm[LLM ingress]
    responses[Responses API providers]
    dispatcher -->|HarnessHost gRPC :8083; Sessions service SVID mTLS| sampler
    sampler -->|continuation, commands and ownership leases| db
    db -->|NOTIFY: central_sampler_work| sampler
    db -->|NOTIFY: central_sampler_outbox| sampler
    sampler -->|Executor RPCs: mTLS, delegated Session Identity| proxy
    proxy -->|mTLS Executor gRPC| runtime
    runtime -->|direct Executor calls| execution
    execution -->|loopback gRPC or Codex WebSocket| executor
    sampler -->|mTLS sampler SVID + typed Session delegation: acknowledged journal outbox| history
    cleanup[Manual Sampler journal Job] -->|sampler SVID mTLS for prefix protection on apply| history
    cleanup -->|monitor reads replication and archive statistics| primary[(PostgreSQL primary)]
    cleanup -->|monitor queries disk capacity over HTTP| mimir[Mimir gateway]
    sampler -->|Responses HTTPS or WebSocket: sampler SVID mTLS + typed Identity/Session delegation| llm -->|model API| responses
```

The [journal Job](../journal/maintenance/README.md) runs only on operator request.
Preview reads History through a read-only SQL connection. Staging journal deletion is on hold.
Its monitor uses a separate database login. The serving processes do not query Mimir.

The App measures Sampler and History journal storage every five minutes. The System page reads
the last successful measurement for each store from the App cache.

Staging leaves the central sampler's direct Anthropic API routes off (`CENTRAL_SAMPLER_DIRECT_ANTHROPIC` in
[`model_selections.py`](../../cluster/cdk8s/agentplane/model_selections.py)): they would call `api.anthropic.com`
with a mounted key, outside LLM ingress and its route grants. The organization Haiku canary sends native
`/v1/messages` through LLM ingress to LiteLLM, which uses the organization API. The route grant is scoped
to the `public-coder` Identity in staging. Thinking, caching, continuation and compaction stay in the
Sampler. See the [canary checks](../sampler/docs/anthropic_haiku_canary.md).
Responses calls use the LLM ingress HTTPS endpoint with
the sampler's service SVID over mTLS and typed Identity/Session delegation. A route with the WebSocket transport
keeps one Responses WebSocket per resident Session through the same endpoint; the ingress relays it to LiteLLM. The ingress authorizes
the recorded effective Identity; the sampler certificate supplies only the actor proof.

The sampler lazily starts one shared Codex host process when code-mode work needs it and multiplexes
logical Sessions through it. The host retains per-Session `store()` / `load()` values across cells
and idle turns; each code-mode cell runs in a fresh V8 isolate with no shared JavaScript globals.
Provider continuation stays in the sampler. A resident replica keeps the Session's database
ownership lease and a lightweight driver/heartbeat while idle; this does not consume a
`max_live_sessions` active-execution slot. Any replica may admit commands, and a transactional,
payloadless `central_sampler_work` notification wakes local lease holders to query pending work.
The separate `central_sampler_outbox` notification wakes History export. Notifications carry no
Session or Pod routing, and startup scans, listener reconnect catch-up and periodic reconciliation
cover missed signals.
The Pod has aggregate CPU/memory limits, with no per-Session or per-cell kernel boundary today.
Environments proxies the Environment-owned [Executor service](../env/api/executor.proto) through Environment Runtime to Execution Service,
whose adapter uses typed gRPC with the native backend or JSON-RPC over WebSocket with Codex
`exec-server`. A held `OpenSession` stream owns the backend session. Process and file operations use
unary RPCs. The Codex adapter also returns native frames for the sampler's journal. No new persistence or operation receipts are introduced, and a lost
reply can still leave an operation outcome unknown. Dispatcher is absent from that tool path. Environment UID and incarnation fence the executor binding; v1 does
not replace an executor. An unavailable executor does not remove the sampler's persisted history
or prevent its control RPCs. Existing Dispatcher routing still requires the bound Environment object.

History retains source evidence and derives the Session view. Its entries are not a
provider continuation format: the sampler owns that state in its database. Wrapped native
harnesses keep their current local sampling, execution and persistence paths. See the
[standalone API and recovery contract](../sampler/SPEC.md).

### Sampler service admission

Dispatcher uses the same HarnessHost client for native and central delivery. For a central
Session it connects directly to the sampler, verifies the server SVID and presents
`spiffe://agentplane/sessions`. The sampler stores this service owner separately from legacy
ServiceAccount UIDs. Before changing the caller for retained Sessions, follow the
[ownership Job procedure](../sampler/README.md#service-certificate-admission).
Rolling back to a bearer-only caller requires the reviewed reverse ownership Job.

The TLS listener trusts the workload bundle. HarnessHost and SamplerAdminService have independent
service grants. Only the App SVID can [measure journal storage](../journal/stats/service.go).
Bearer tokens grant no access and the sampler performs no TokenReview. Port 8081 serves
health checks only.

```mermaid
flowchart LR
    sessions[Sessions service SVID] -->|mTLS: HarnessHost| sampler[Sampler]
    app[App service SVID] -->|mTLS: JournalStatsService| sampler
    sampler -->|service SPIFFE ID ownership| db[(Sampler PostgreSQL)]
```

### LLM ingress certificate admission

Exact service SVID allowlists cover ModelConfig reads and the Central Sampler's typed inference
calls. A sampler actor must also prove the effective live Identity and Session in the delegation
envelope. Workload calls resolve the live credential's Identity; inference and ModelConfig never
admit Kubernetes bearers. A failed certificate cannot fall back to a token.

```mermaid
flowchart LR
    workload[Workload Identity SVID] -->|mTLS: live credential verification| llm[LLM ingress]
    readers[Configured service SVID readers] -->|mTLS: ModelConfig read methods| llm
    sampler[Sampler service SVID] -->|mTLS plus typed Identity and Session delegation| llm
    llm -->|LLM routes granted to the effective Identity| provider[Model provider]
```

## Environment control and native Sessions

The [method grants](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization)
separate lifecycle operations and Identity Executor on Environments from HarnessHost
on Runtime Gateway. The gateway watches assignments; the controller binds the workload.

```mermaid
flowchart LR
    app[App service SVID] -->|EnvironmentService.GetRuntimeDiagnostics| environmentService
    dispatcher[Sessions service SVID] -->|HarnessHost creation, commands and watches| runtimeGateway
    controller[Environment Controller SVID] -->|lifecycle operations| environmentService
    sampler[Central sampler SVID] -->|Executor with Session delegation| environmentService
    sidecar[Environment sidecar or VM relay] -.->|Executor: workload SVID via CONNECT| environmentService
    environmentService -.->|Executor: bound Identity| runtime
    subgraph environment_runtime[Environment Runtime process]
      runtime[Runtime admission and lifecycle]
      sessions[Session manager, adapters and journals]
      execution[Execution API]
      delivery[History delivery worker]
      runtime -->|construct and own| sessions & execution & delivery
      sessions -->|journal inventory| delivery
    end
    history[History ingress]
    environmentService -->|lifecycle and diagnostics| runtime
    runtimeGateway[Runtime Gateway :8082]
    runtimeGateway -->|RuntimeProxy SVID: WatchRuntimeAssignments| environmentService
    runtimeGateway -->|authenticated WatchState and fenced calls| runtime
    policy_api[PolicyService]
    environmentService -->|watch PolicySets, PolicyBindings and Identities and report EnvironmentReady: service SVID mTLS| policy_api
    environmentService[Environments via controlplane:8080: EnvironmentService and Runtime proxy]
    controller -->|direct passive WatchState binds workload UID: mTLS gRPC| runtime
    delivery -.->|durable journal push and ACK| history
```

Runtime owns the components and one desired lifecycle revision. Native Session admission rechecks
that accepted revision and the fenced caller identity before durable work. Component observations
prove native cleanup; Execution fencing precedes journal sealing, and exact durable History ACKs
precede delivery/journal closure and owner release. Calls use the immutable Controller-bound
Environment and incarnation identity plus the Runtime boot ID. Central sampler remains
a separate control-plane process.

## Codex execution inside an Environment

```mermaid
flowchart LR
    subgraph pod[Environment Pod]
        subgraph pod_runtime[Environment Runtime process: PID1]
          runtime[Environment lifecycle]
          host[Session and harness components]
          execution[Execution API]
        end
        exec[Companion container and execution backend]
        runtime -->|construct and own| host
        runtime -->|component lifecycle| execution
        execution -->|ownership gRPC over Unix socket| exec
        execution -->|loopback gRPC or Codex WebSocket| exec
        host -->|shared app-server WebSocket tools| exec
    end
    subgraph vm[VM guest]
        subgraph vm_runtime[Environment Runtime service]
          vmruntime[Environment lifecycle]
          vmhost[Session and harness components]
          vmexecution[Execution API]
        end
        manager[systemd manager]
        harness[Codex app-server: workload slice]
        vmexec[Execution backend: executor slice]
        vmruntime -->|service lifetime| manager
        vmhost -->|native launch / fence| manager
        vmexecution -->|executor launch / fence| manager
        manager -->|service lifetime and cgroup| vmexec
        vmexecution -->|loopback gRPC or Codex WebSocket| vmexec
        manager -->|service lifetime and cgroup| harness
        harness -->|loopback WebSocket tools| vmexec
    end
```

The Pod executor has a private PID namespace and Kubernetes resource limits. VM native processes use
separate service scopes and slice budgets. Both share Environment identity and filesystem paths with the
harness. Runtime aggregates process fence proof; Host cannot restart or fence Execution. An abnormal
Runtime exit requires the outer container fence before replacement. Local tools remain a deployment
mode. See [executor isolation](../env/runtime/execution/docs/codex_executor.md).

## Telemetry

The App reads current Environment resource diagnostics through EnvironmentService. When configured,
EnvironmentService queries a Prometheus-compatible endpoint for cAdvisor and kubelet samples;
it does not require the metrics endpoint for lifecycle operations.

```mermaid
flowchart LR
    browser([Browser])
    app[Integration App and OTLP relay]
    services[[Instrumented Agentplane services]]
    alloy[Alloy OTLP receiver]
    subgraph Environment[Environment Pod]
        runner[Runner]
        sidecar[Egress sidecar]
    end
    subgraph vm_guest[VM guest]
        guest[Guest runner]
    end
    subgraph vm_pod[VM launcher Pod]
        relay[Egress relay]
    end

    browser -->|same-origin POST /telemetry/v1/traces| app
    app -->|OTLP/HTTP :4318| alloy
    services -->|OTLP/gRPC :4317| alloy
    runner -.->|OTLP/gRPC 127.0.0.1:3130| sidecar
    sidecar -->|OTLP/gRPC :4317| alloy
    guest -.->|OTLP/gRPC 10.0.2.1:3130| relay
    relay -->|OTLP/gRPC :4317| alloy
```

The browser exports protobuf traces to the same-origin App endpoint. The App fixes the upstream
receiver from its server-side configuration and forwards the bounded request to Alloy over OTLP/HTTP;
the browser cannot choose a destination. Instrumented backend services export OTLP/gRPC directly to
Alloy. Runners use an unauthenticated local gRPC route in their egress sidecar; VM guests use the
launcher relay at the guest gateway. Both relays forward to Alloy, and the sidecar and relay export
their own traces directly there as well.

## Authored Threads

[Staging](../../cluster/cdk8s/agentplane/staging.py) enables the [Thread service](../thread_service/README.md).
The [messenger](../frontend/threads/message_sync.ts) connects through the app at
`/upstream/threads`. [Session subscriptions](../controlplane/session_dispatcher/README.md#subscription-management)
carry change notices. Messages stay in Threads.

```mermaid
flowchart LR
    operator[App SVID] -->|gRPC| threads[ThreadService]
    agent[Workload SVID] -->|gRPC| threads
    delegated[Actions SVID] -->|gRPC with effective Identity| threads
    threads -->|gRPC| policy[PolicyService]
    threads -->|Provider watch and deliveries| sessions[Dispatcher]
    threads --> db[(Threads PostgreSQL)]
```

## History and browser sync

```mermaid
flowchart LR
    browser([Browser])
    frontend[Static frontend]
    app[Integration app]
    history[History Service]
    dispatcher[Session Dispatcher]
    probe[Opt-in packing probe]
    policy[Policy Controller]
    history_db[(History PostgreSQL)]
    subgraph pod[Environment Pod]
        runner[Runner]
        sidecar[Egress sidecar]
    end
    subgraph vm_guest[VM guest]
        guest[Guest runner]
    end
    subgraph vm_pod[VM launcher Pod]
        relay[Egress relay]
    end

    browser -->|HTML, assets and service worker| frontend
    browser -->|operator OIDC cookie: API, same origin| app
    browser -->|Connect History listings, follows, pages, bodies and summary watch: protobuf-es| app
    browser -->|Dispatcher Session inventory JSON facade: protobuf-es| app
    app -->|App SVID mTLS: WatchSessions per browser stream| dispatcher
    app -->|gRPC reads and watch| history
    app -->|API, SSE and History frames| browser
    runner -.->|opens SessionJournalIngress.Push| sidecar
    sidecar -.->|outbound platform route| history
    guest -.->|opens SessionJournalIngress.Push| relay
    relay -.->|outbound platform route| history
    probe -->|sampler SVID journal push + reader service SVID reads: mTLS| history
    history -->|live workload credential resolution: History SVID mTLS| policy
    history -->|archive and fold reads / writes| history_db
```

The App authorizes the Session inventory stream at its operator-only browser login boundary and
ends it on logout or expiry. The proxied Dispatcher watch supplies membership and materialization;
App metadata supplies titles, Dispatcher supplies archive state, and History supplies conversation and existing activity
observations. No browser connects directly to Dispatcher; there is no ListSessions bootstrap.

Connect procedures under the app's `/upstream/history/` prefix let the browser list a Session's
turns, follow and page its Events, read the rest of cut bodies, and watch summaries; the app forwards
them over gRPC with its service SVID over mTLS. The browser folds the Events into the Session view. The browser joins these with Dispatcher inventory and App-owned titles;
there is no App History relay or membership cache.
The HTTPS Gateway routes static files directly to the frontend Service and all API, login and stream
requests to the app Service. The frontend has no backend credentials and makes no outbound service
calls; its History reads use the app's same-origin facade.

## Notifications

```mermaid
flowchart LR
    agent[Agent CLI] -->|subscriptions and mailbox| dispatcher[Session Dispatcher]
    app[App] -->|watch subscriptions and notices| dispatcher
    github[GitHub] -->|signed webhook| observer[GitHub Observer]
    observer -->|GitHub App REST| github
    observer -->|watch assignments and publish GitHub events| dispatcher
    actions[Actions] -->|watch assignments and publish request events| dispatcher
    dispatcher -->|watch Session grants| policy[PolicyService]
    threads[Threads · optional] -->|Watch assignments and publish authored changes| dispatcher
```

Dispatcher owns [subscriptions](../subscriptions/docs/api.md), mailbox delivery and
cross-Identity message authorization. [GitHub Observer](../github_observer/README.md)
reconciles GitHub watches and reports their status to Dispatcher.

## Actions and egress

```mermaid
flowchart LR
    mcp_client([MCP client])
    github([GitHub / web-push])
    app[Integration app]
    actions[Action Service]
    edge["MCP edge<br/>mTLS gRPC 8443 + HTTP 8081"]
    k8s[Kubernetes API]
    subgraph box[Action box Pod]
        workload[Box workload]
        box_sidecar[Egress sidecar]
    end
    subgraph Environment[Environment Pod]
        runner[Runner]
        sidecar[Egress sidecar]
    end
    subgraph vm_guest[VM guest]
        guest[Guest runner]
    end
    subgraph vm_pod[VM launcher Pod]
        relay[Egress relay]
    end
    egress[Egress proxy]
    llm[LLM ingress]
    litellm[LiteLLM]
    other((Other endpoints))
    externalPostgres[(External PostgreSQL)]
    mcp_servers((MCP servers))

    mcp_client -->|MCP over OAuth| edge
    app -->|Action RPCs: service SVID mTLS + operator OIDC; MCP OAuth callback: HTTP| actions
    app -->|ConnectionService RPCs and health: mTLS gRPC :8443| edge
    edge -->|mTLS: edge SVID + typed Connection delegation| actions
    edge -->|public MCP client metadata: gRPC| actions
    actions -->|manage box Pods| k8s
    actions -->|exec via Kubernetes API| workload
    workload --> box_sidecar
    runner --> sidecar -->|mTLS Runtime SVID :8888| egress
    guest --> relay -->|mTLS Runtime SVID :8888| egress
    runner -.->|optional PostgreSQL TLS :15432| sidecar
    guest -.->|optional PostgreSQL TLS :15432| relay
    egress -.->|verified TLS and substituted database login| externalPostgres
    egress -.->|staging reader grant, verified TLS and substituted login| apReplica[(Agentplane PostgreSQL replica)]
    actionBoxes[Action boxes] -->|mTLS box SVID :8888| egress
    standing[Haku UI and Anki sidecars] -->|mTLS standing SVID :8888| egress
    app -->|EgressAdminService mTLS gRPC :8081; App SVID| egress
    actions -->|Rules and EgressAdminService Actions mTLS gRPC :8081; Actions SVID; typed envelope for delegation| egress
    actions -->|policy watches, workload credential resolution, policy-group writes: Actions SVID mTLS; policy-group reads: typed envelope for delegation| policy[PolicyService]
    egress -->|policy watches and workload credential resolution: Egress Proxy SVID mTLS| policy
    policy -->|issue workload Certificates and reconcile native grants| k8s
    egress -->|credential Secret watches and impersonated API requests| k8s
    egress -->|policy-approved requests| other
    egress -.->|opaque TLS; Rules and EgressAdminService verify SVID :8081| rules[Rules and EgressAdminService TLS gRPC :8081]
    egress -.->|opaque Environment SVID TLS: PolicyService reads as the Identity| policy
    egress -.->|opaque TLS to shared SVID RPC listener :8080| llm
    sampler -->|HTTPS or WebSocket mTLS :8080; sampler SVID + typed Identity/Session delegation| llm
    llm -->|model API or WebSocket relay + server-held key| litellm
    actions -->|MCP calls| mcp_servers
    actions -->|REST + web push| github
```

The required mTLS hop resolves the SVID's live registration before using its subject
Identity as the policy subject; no bearer authenticates it. Rules, EgressAdminService and PolicyService use
that same authentication policy
and terminate TLS through an opaque central tunnel;
the proxy never asserts the caller. History, Sessions and Actions apply their
own method authorization. LLM ingress authenticates
workload and service SVIDs on its primary TLS listener, with no bearer admission. With `service_callers` configured, the central sampler's TLS listener
presents its service SVID and admits exact service peers. Its History exporter presents the
sampler SVID with typed Session delegation for the effective Identity. Only LLM ingress holds the LiteLLM key.
The Qwen4 Chat Completions route posts to `/v1/chat/completions` over this hop, and LiteLLM forwards
it to Basalt.
The proxy uses its own Kubernetes credential to impersonate the explicitly granted ServiceAccount
for Kubernetes API requests; runners do not project a destination-scoped token.
Rules, EgressAdminService, ModelConfig, History, Environments, PolicyService and telemetry share the local gRPC
listener on port 3130; exact
service prefixes select independent upstream connections and authentication.

EgressAdminService admits the exact configured service identities over mTLS, and Environment workloads for their own
Identity's decisions and the proxy's health. The App presents
`spiffe://agentplane/app`; bearer credentials cannot authenticate its admin reads. The Action Service presents
`spiffe://agentplane/actions` for the egress Actions: as itself under its own profile, or with a typed delegation
envelope on the Action methods.

Action command/build boxes present their own registration's SVID, subject their caller's
Identity; Haku UI/Anki present their standing records' SVIDs, subject `haku-ui`. Their
sidecars alone hold credentials. The later shared
identity and SVID lifecycle is independent of Environments; no Identity/account cutover is included
here. Existing Environment processes need recreation to read the new mode/route configuration; image
updates alone do not replace running Pods.
The app has independent `action_federation.service_url` and `connection_service_url` settings.
Both tiers send operator Connection calls and gRPC health probes to the [MCP edge](../mcp_edge/README.md).
Staging's external MCP/OAuth routes terminate there too, preserving the public issuer/resource URLs.
Actions retains upstream MCP linkage and its public client metadata. The edge verifies operator OIDC separately from
external MCP bearers, then calls Actions with its exact service SVID and typed Connection/grant provenance. It sends no
Action audience bearer and has no bearer fallback. Its gRPC listener on port 8443 checks the App
service SVID against the workload CA; operator OIDC remains required for App's operator methods and
is separate from the edge's Connection delegation. The App uses that TLS listener.

## Agent tool calls

MCP Edge and the Central Sampler call each offered service's annotated unary RPCs as the agent, with no Action
([agent RPC authority](agent_rpc_authority.md)). Each host reads reflection with its own service SVID and calls with
typed delegation: Connection provenance from Edge, Session provenance from the Sampler. Receivers admit both hosts on
those methods through `service_delegation.tool_hosts`. Executor has a discovery entry but no
annotated methods, tool-host delegation or Action Service grant.

```mermaid
flowchart LR
    subgraph peers[Offered services]
        actions[ActionService]
        controlplane[SessionDispatcherService and EnvironmentService via controlplane:8080]
        history[HistoryService]
        threads[ThreadService]
        policy[PolicyService]
        egress[EgressRulesService and EgressAdminService :8081]
    end
    mcp_client([MCP client]) -->|MCP over OAuth| edge[MCP edge]
    edge -->|reflection; annotated unary RPCs: edge SVID + typed Connection delegation| peers
    sampler[Central sampler: Code Mode] -->|reflection; annotated unary RPCs: sampler SVID + typed Session delegation| peers
```

## Action Service certificate callers

The Actions receiver accepts exact App service SVID grants and live workload
Identity SVIDs. In staging, Actions presents its service SVID to PolicyService to resolve live
workload credentials in `agentplane-staging` and `haku-sandbox`. Actions retains Kubernetes access
for box Pods, and ensures and revokes their registrations through PolicyService.
Kubernetes TokenReview bearers grant no admission. App operator calls also require
independently verified operator OIDC. MCP edge
presents its exact service SVID with typed Connection delegation, and Session delegation likewise
requires its configured service actor. Delegation keeps the service actor separate from the effective
Identity, whose grants and live UID govern the call. Public OAuth and client metadata endpoints retain
their method-specific authentication exceptions.

```mermaid
flowchart LR
    app[App service SVID] -->|mTLS plus operator OIDC| actions[Action Service]
    actions -->|mTLS: repository visibility and refresh hints| observer[GitHub Observer]
    mcp[MCP edge service SVID] -->|mTLS + typed Connection delegation| actions
    session[Configured Session service actor] -->|mTLS + typed Session delegation| actions
    workload[Live workload Identity SVID] -->|mTLS: Identity grants| actions
    actions -->|resolve workload credential; watch Identity and policy: Actions SVID mTLS| policy[PolicyService]
```

## Service definitions

- gRPC: [Actions](../action_service/api/action_service.proto), [operator Actions](../action_service/api/operator_action_service.proto), [Connections](../mcp_edge/api/connection_service.proto), [Web Push](../action_service/api/web_push_service.proto), [Environment Service](../controlplane/environments/api/environment_service.proto), [Environment Runtime](../env/api/environment_runtime.proto), [HarnessHost](../harness_host/harness_host.proto), [Executor](../env/api/executor.proto), [SessionJournalIngress](../history_service/api/session_ingress.proto), [Session Dispatcher](../controlplane/session_dispatcher/api/session_dispatcher.proto), [History Service](../history_service/api/history_service.proto), and the [shared notifications](../subscriptions/api/notifications.proto) API (the browser calls Dispatcher over Connect and workloads use native gRPC). Sessions serves Dispatcher and standard gRPC health, and Environments serves EnvironmentRuntime and Executor. Runtime Gateway forwards HarnessHost and lifecycle calls over mTLS.
- HTTP and streaming APIs: [Integration app](../app/) (Bazel target: `//agentplane/app/cmd:agentplane-app`), [Action Service generated facade](../action_service/api/action_service.proto), [LLM ingress](../llm_ingress/internal/server/server.go), and [Git index](../x/indexing/app.py).
- Controllers and egress: [Environment Controller](../controlplane/environments/internal/controller/controller.go), [Policy Controller](../policy/cmd/main.go), [central egress proxy](../egress/internal/proxy/proxy.go), [Go sidecar](../egress/sidecar/cmd/main.go), and [sidecar settings schema](../egress/sidecar/config.proto).

## Policy and Egress Admin certificate admission

The Policy TLS listener verifies client SVIDs against the workload CA and grants the exact App SVID
separate reader and writer authority. App→Policy presents the App SVID over verified mTLS.
PolicyService accepts only service SVIDs; bearers, workload SVIDs and delegation envelopes are refused.
Egress Admin admits only configured service SVIDs, and the App uses its SVID over mTLS. Its Action methods also
admit the Action Service carrying a typed delegation envelope. The forward proxy continues
to authenticate workload Identities independently of its admin API.

```mermaid
flowchart LR
    app[App service] -->|App SVID only: reader and writer grants| policy[Policy Service]
    app -->|App SVID mTLS only: admin read methods| admin[Egress Admin]
    actions[Action Service] -->|Actions SVID mTLS, as itself or with typed delegation: Action methods| admin
    workload[Workload Identity SVID] -.->|existing workload authentication| proxy[Egress forward proxy]
```

## Dispatcher and EnvironmentService service grants

The Sessions listener admits the exact App and GitHub Observer service SVIDs to the
Dispatcher, and Actions, which delivers subscribed Action events. Its live workload
Identity SVID path and typed service delegation remain; Kubernetes
bearers grant no admission. The App SVID separately has EnvironmentService
inventory and management grants. Staging explicitly grants the App SVID resume and automatic
wake authority; these grants are independent of delegation and direct Dispatcher admission.
Actions has its own automatic-wake broker grant for Action-attributed rows. Actions service grants and delegated
Resume require their own reviewed configuration.

```mermaid
flowchart LR
    app[App SVID] -->|service SVID only: component grant| dispatcher[Dispatcher]
    notifications[GitHub Observer SVID] -->|service SVID only: component grant| dispatcher
    app -->|separate inventory, management, resume grants| environments[EnvironmentService]
```

## Actions service delegation to explicit environment resume

The EnvironmentService receiver can admit an explicitly configured Actions service SVID with
the typed Action delegation envelope for `ResumeEnvironment`, in addition to its four delegated
read methods. The effective Identity's current environment resume grant remains the authority;
the actor certificate never grants operator authority or waives `resume_token`. Dispatcher
Action-attributed rows use the separate Actions service wake-broker grant. This receiver capability requires
a pinned image before configuration grants it to Actions; caller activation follows separately.

```mermaid
flowchart LR
    actions[Actions] -->|controlplane:8080; service SVID plus typed Action delegation| env[EnvironmentService]
    env -->|effective Identity resume grant and token| lifecycle[Guarded lifecycle update]
```
