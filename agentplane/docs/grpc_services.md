# gRPC services

How Agentplane services define, serve, call and secure gRPC APIs: one way per concern. New code
follows it; code that differs converges on it.

## Schema and generated code

- One `<name>.proto` per API, in the directory of the service that serves it
  (`agentplane/history_service/api/history/history_service.proto`). A messages-only proto that two or more
  services import stays in `agentplane/proto/`.
- Name a new API's package after the service that serves it, `agentplane.<service>`, with no
  version suffix and no `v1/` directory (`agentplane/history_service/` → `agentplane.history_service`).
  Existing `.v1` packages keep their names until package alignment. Top-level names, including enum values, must be unique across
  the entire proto package. Check the declaration even across directories. For example,
  [History reads](../history_service/api/history/history_service.proto) and
  [journal ingress](../history_service/api/ingress/session_ingress.proto) share
  `agentplane.history_service`.
- Preserve existing packages when moving sources. Renaming one changes gRPC method paths and
  `Any` type URLs. [Package alignment](../plans/task_dag.md#proto_package_alignment--align-protobuf-packages-with-their-directories)
  tracks the separate compatibility decision.
- Messages build with `py_proto_library_with_mypy_stubs`; the service with `py_grpc_service_library`
  (`<name>_pb2_grpc`, typed by its generated `.pyi`).
- RPC `X` takes `XRequest` and returns `XResponse`, each its own message even when it wraps a single
  field, so either side can grow without a new method. The exception is a stream whose messages are
  frames of a protocol rather than one call's arguments, like `SessionJournalIngress.Push`'s
  `PushRequest`/`Acknowledgement`.

## Servicers

- Implement and register generated server types. Python subclasses `<Service>Servicer`,
  annotates RPC methods with `@override` (also satisfies Ruff `N802`), and registers with
  `add_<Service>Servicer_to_server`. Go embeds `Unimplemented<Service>Server` and uses
  `Register<Service>Server`. Use a generic handler for an opaque pass-through such as the
  [Environments Runtime proxy](../controlplane/environments/runtimeproxy/proxy.go).
- Inject concrete clients or components. Group several Python collaborators in a frozen
  `Resources` dataclass.
- A test fake implements one generated service and overrides only the exercised RPCs. The
  inherited methods answer `UNIMPLEMENTED`. A peer serving two fakes registers both on one server
  and can share their state. Python uses concrete generated stubs
  ([`generate_concrete_servicer_stubs`](../../devinfra/python/grpc.bzl)).

## Authentication

- Follow [workload authentication](workload_authentication.md) and the
  [service and workload admission rules](../identity/auth/README.md). First-party backend calls
  use verified service mTLS. App OIDC and external MCP OAuth authenticate their own edge callers.
- Each Go service exports its `auth.Methods` policy and installs `Methods.ServerOptions`. Test it
  against the generated `ServiceDesc` with [`grpcmethods`](../testing/grpcmethods/).
  Handlers use `auth.Admitted` for resource checks. When a handler needs additional proof,
  admit it in the method rule and consume it from the typed admission.
- [Delegated authorization](delegated_authorization.md) gives an exact service actor permission
  to present a typed effective Identity and provenance for an explicit method. Handlers apply
  the effective Identity's usual resource grants. Direct service grants are independent.

## Errors

- **Server:** a service maps each RPC's error to a status code in one place (`failure` in
  `history_service/internal/rpc/service.go`). Give callers specific, actionable causes. An
  unexpected failure names the failed operation and carries its cause;
  [`rpcerror.Fail`](../grpc/rpcerror/rpcerror.go) also logs it. Withhold a cause only when its text
  can hold a credential, bearer data, a message body or attacker-controlled text: return a fixed
  message instead, as the [MCP token exchange refusal](../action_service/internal/linkage/rpc.go)
  does. Service APIs also serve workload and external identities; do not assume every caller has
  operator authority. Preserve additional diagnostics for the authenticated operator through an
  appropriately authorized path.
  See [error visibility](principles.md#keep-the-information-make-dropping-it-a-decision).
- Go services use [GRPCClientOptions](../observability/tracing.go) for tracing and
  [deadline labels](../grpc/rpcdeadline/client.go). The CLI uses just the labels. Deadline errors name the RPC
  method, including stream setup, send, receive and close. Other errors pass through.
- [Python calls](../grpc/calls.py) log RPC failures and preserve the status code in `ServiceError`.
  Deadline expiry raises `TimeoutError`. For unary calls, `FAILED_PRECONDITION` raises `RefusedError`.

## Deadlines

- Set unary deadlines from client settings. In Go, chain [`rpcdeadline.UnaryTimeout`](../grpc/rpcdeadline/client.go)
  before any interceptor that needs the bounded context. It preserves earlier caller deadlines.
  Bound server-side backend work too (use `asyncio.timeout` in Python).
- Long-lived streams carry no overall deadline. Bound the handshake and each write separately
  with Python's `asyncio.timeout` or a Go context. [`streaming.SendWithin`](../grpc/streaming/send.go)
  bounds a Go server's write under transport backpressure.
  After a write timeout or cancellation, return from the handler to release any outstanding
  send. Leased watches that define a reconnect frame can send it when the lease ends or the
  server drains while idle.

## Clients

- Keep one domain client per service beside the servicer. First-party backend callers use
  generated native stubs. In Python annotate the stub `<Service>AsyncStub`.
- The composition root opens and closes the channel and passes it to the client. Python
  fixtures yield inside an `async with` on the loop that uses the channel, including test apps
  served on another loop. Share a channel for services on the same test server.
  [`SandboxControlClient`](../controlplane/session_dispatcher/client.py) dials the Environments proxy per RPC.
- [Python `dial`](../grpc/calls.py) sets the large-event receive limit and a local subchannel
  pool. The local pool prevents a fresh per-RPC channel from inheriting the closed channel's
  replica connection. Keep transport retries disabled for calls requiring caller reconciliation.
- For Go service SVIDs use [`peertls.ClientTLS`](../net/peertls/client_tls.go) with the exact role
  URI and server URI; the [direct](../grpc/svidclient/svidclient.go) and
  [delegated](../identity/auth/grpc/client.go) dialers require one. Partial settings fail validation.
  Certificate and trust files reload on replacement, and gRPC connections close at either
  certificate's expiry.
- Runtime model config uses the local sidecar or VM relay, which verifies the LLM ingress SVID
  through CONNECT. See [model configuration](../llm_ingress/README.md#per-model-client-configuration).
  The separate [telemetry route](system_overview.md#telemetry) sends plaintext OTLP to Alloy.
  [Runtime journal delivery](../history_service/README.md#runner-ingress) uses workload
  mTLS. The [ingress supervisor](../env/runtime/ingress/supervisor.go) retains a legacy plaintext
  bearer branch that the current History listener refuses. Runtime tests use a plaintext peer.
- See [Runtime test transport](runner_control.md#authentication-and-incarnation-binding),
  [Sampler's loopback-only test executor](../sampler/README.md#running) and
  [CLI endpoint configuration](agent_cli.md#configuration-and-credentials) for their explicit
  transport choices. The executor companion uses a [Unix socket](../env/runtime/execution/companion/control/control.go).
  Firecracker management uses [vsock](../firecracker/SPEC.md).

## Server lifecycle

- Go servers use [`graceful.Stop`](../grpc/graceful/stop.go) for gRPC alone and
  `graceful.StopAfterHTTP` to drain HTTP before gRPC under one deadline. LLM ingress
  uses `ServeHTTP` on its shared TLS HTTP/2 listener alongside provider-native inference HTTP,
  with separate application authentication for each protocol. Other HTTP routes use a separate
  listener and Service port. In-flight facade calls can finish their RPCs during the HTTP drain.
- Python uses [`serving`](../grpc/serving.py) to bind, start, and stop registered servicers.
  Tests bind `127.0.0.1:0` and use zero grace. Use five seconds of grace on service shutdown.
- Use standard gRPC Health. Native Kubernetes probes call plaintext health listeners, and
  [`healthprobe`](../grpc/healthprobe/main.go) verifies the server SVID for TLS listeners.
  Separate health-only listeners expose no application methods. HTTP application listeners own
  their own health routes, such as [LLM ingress's public `/healthz`](../llm_ingress/README.md).

## HTTP/JSON facades

[Service boundaries](service_boundaries.md#http-and-grpc-boundaries) define which APIs need a
direct HTTP endpoint. The [app's Connect registrations](../app/internal/server/facades.go)
connect browser routes to native gRPC backends. An HTTP annotation alone exposes no listener.

- **Direct HTTP endpoints.** Put the `google.api.http` rule on the RPC. Use `GET /v1/<plural>/{id}` for reads
  and `:watch` for streams. Bind resource IDs in the path, filters
  in the query (`filter.sessionId=...`, repeated fields use repeated keys), and mutation
  payloads in the body. See [Connection updates](../mcp_edge/api/connection/connection_service.proto)
  for `body: "*"`. For direct REST endpoints, add `//devinfra/go:grpc_gateway` to the proto's `go_proto_library` compilers.
- **In-process service routes.** MCP Edge registers the generated Connection API routes against
  its in-process service in [`connectionhttp.NewHandler`](../mcp_edge/internal/connectionhttp/handler.go).
  The handler applies the same admission gate to HTTP requests as native gRPC calls; requests do not
  make a loopback RPC. The app uses native gRPC for `WatchConnections`: the generated in-process
  HTTP handler returns `501 Not Implemented` for that server stream.
- **App-owned calls.** Register typed Connect-Go handlers in process, as in the
  [Thread routes](../app/internal/httpapi/threads/routes.go). Authenticate and enforce cookie
  CSRF in HTTP middleware. Preserve request cancellation for both unary and streaming calls.
- **Wire form.** gRPC-Gateway returns camelCase ProtoJSON with named enum values and
  unpopulated fields. A stream emits one `{"result": <message>}` per line. A gRPC failure
  maps to an HTTP status with a code and message. To reject unknown request fields during a
  cutover, see the Notifications registration's `RejectUnknownJSONFields` option.
- **Exposure.** Full-duplex `SessionJournalIngress.Push` and private `EnvironmentRuntime` use
  native gRPC. Separate operator and workload audiences into distinct services, as in
  `OperatorActionService` and `ActionService`.
- **Browser.** App registers Connect-Go handlers for methods whose [`browser_access`](../proto/browser_access.proto)
  option grants caller or operator access. Omit the option for native-only RPCs.
  The `google.api.http` option controls REST bindings independently.
  Use [`binaryClient` and `followConnect`](../app/frontend/transport/connect.ts) with generated
  protobuf-es service descriptors. The [App transport guide](../app/README.md#browser-rpc-transport)
  covers authentication, Connect procedures and deployment.
- **Not RPCs, so hand-written HTTP:** OIDC login, callback and logout; `GET /sw.js`; the Sandbox console's WebSocket bridge; the MCP endpoint, OAuth metadata and MCP linkage
  callback; the signed GitHub webhook; LLM ingress; Prometheus metrics.
- **Reference:** where a direct service HTTP API exists, its OpenAPI document can be generated by
  `proto_openapi` ([`//devinfra/go:proto_openapi.bzl`](../../devinfra/go/proto_openapi.bzl)) from the proto.
  The browser reads mailboxes through Dispatcher Connect methods. The Notifications CLI uses native gRPC
  and reads the agent guides from the shared guide service.
