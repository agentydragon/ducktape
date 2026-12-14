# gRPC services

How Agentplane services define, serve, call and secure gRPC APIs: one way per concern. New code
follows it; code that differs converges on it.

## Schema and generated code

- One `<name>.proto` per API, in the directory of the service that serves it
  (`agentplane/history_service/api/history/history_service.proto`). A messages-only proto that two or more
  services import stays in `agentplane/proto/`.
- For new APIs, follow the directory-based package convention (`agentplane/environments/v1` →
  `agentplane.environments.v1`). Top-level names, including enum values, must be unique across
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
  `PushFrame`/`Acknowledgement`.

## Servicers

- Implement and register generated server types. Python subclasses `<Service>Servicer`,
  annotates RPC methods with `@override` (also satisfies Ruff `N802`), and registers with
  `add_<Service>Servicer_to_server`. Go embeds `Unimplemented<Service>Server` and uses
  `Register<Service>Server`. Use a generic handler for an opaque pass-through such as the
  [Environments Runtime proxy](../environments/runtimeproxy/proxy.go).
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
  `history_service/internal/rpc/service.go`). Give callers specific, actionable causes without
  exposing credentials or bearer data. Service APIs also serve workload and external identities;
  do not assume every caller has operator authority. Preserve additional diagnostics for the
  authenticated operator through an appropriately authorized path. An unexpected failure that
  cannot safely carry its cause logs the detail and identifies the failed operation to the caller.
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
  [`SandboxControlClient`](../session_dispatcher/client.py) dials the Environments proxy per RPC.
- [Python `dial`](../grpc/calls.py) sets the large-event receive limit and a local subchannel
  pool. The local pool prevents a fresh per-RPC channel from inheriting the closed channel's
  replica connection. Keep transport retries disabled for calls requiring caller reconciliation.
- For Go service SVIDs use [`peertls.ClientTLS`](../net/peertls/client_tls.go) with the exact role
  URI and server URI. The [direct](../grpc/bearer/bearer.go) and
  [delegated](../identity/auth/grpc/client.go) dialers take an empty token path in this mode.
  Partial or mixed settings fail validation. Certificate and trust files reload on replacement,
  and gRPC connections close at either certificate's expiry.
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
direct HTTP endpoint. The [app's gateway registrations](../app/internal/server/facades.go)
connect browser routes to native gRPC backends. An HTTP annotation alone exposes no listener.

- **Schema.** Put the `google.api.http` rule on the RPC. Use `GET /v1/<plural>/{id}` for reads
  and `:watch` for streams. Bind resource IDs in the path, filters
  in the query (`filter.sessionId=...`, repeated fields use repeated keys), and mutation
  payloads in the body. See [Dispatcher commands](../session_dispatcher/dispatcher/api/session/session_dispatcher.proto)
  and [App Session creation](../app/app_service.proto) for `body: "*"` and `response_body`.
  Add `//devinfra/go:grpc_gateway` to the proto's `go_proto_library` compilers.
- **Remote calls.** Pass the generated `Register<Service>HandlerFromEndpoint` to
  [the facade](../grpc/facade/facade.go). Direct facades target their own loopback listener.
  The app supplies its service SVID or the approved request-bound credential.
  The gateway passes `Authorization`
  as `authorization` metadata and the backend authenticates every RPC. Transport retries
  are disabled because calls include mutations. Set a unary timeout or leave it at zero for the service's own
  bound. Streams follow the HTTP request lifetime.
- **App-owned calls.** In-process `Register<Service>HandlerServer` bypasses gRPC interceptors.
  Authenticate and enforce cookie CSRF in HTTP middleware. Preserve request cancellation.
  Use the [Thread routes](../app/internal/httpapi/threads/routes.go) as a reference for
  generated unary handlers and a typed streaming adapter. In-process registration only
  supports unary calls.
- **Wire form.** gRPC-Gateway returns camelCase ProtoJSON with named enum values and
  unpopulated fields. A stream emits one `{"result": <message>}` per line. A gRPC failure
  maps to an HTTP status with a code and message. To reject unknown request fields during a
  cutover, see the Notifications registration's `RejectUnknownJSONFields` option.
- **Exposure.** Full-duplex `SessionJournalIngress.Push` and private `EnvironmentRuntime` use
  native gRPC. Separate operator and workload audiences into distinct services, as in
  `OperatorActionService` and `ActionService`.
- **Browser.** For `/upstream/<service>/v1/` routes, use generated gateway handlers or typed
  adapters over generated stubs.
  The browser decodes ProtoJSON into protobuf-es messages from `ts_proto_library`, which for an
  annotated proto needs the root [`//google/api`](../../google/api/BUILD.bazel) package, and follows a
  stream with [`followWatch`](../app/frontend/transport/watch_stream.ts).
- **Not RPCs, so hand-written HTTP:** OIDC login, callback and logout; `GET /sw.js`; the Electric shape
  proxy; the Sandbox console's WebSocket bridge; the MCP endpoint, OAuth metadata and MCP linkage
  callback; the signed GitHub webhook; LLM ingress; Prometheus metrics.
- **Reference:** where a direct service HTTP API exists, its OpenAPI document can be generated by
  `proto_openapi` ([`//devinfra/go:proto_openapi.bzl`](../../devinfra/go/proto_openapi.bzl)) from the proto.
  The Notification Service keeps its HTTP annotations for the App browser gateway but has no direct
  HTTP workload API, service-local OpenAPI document or `/docs/agents/` routes. Its CLI reads the agent guides from the shared guide service.
