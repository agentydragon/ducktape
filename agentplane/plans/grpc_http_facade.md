# Generated HTTP facades: what is left

The facade contract and the browser path through the app's upstream proxy are in
[gRPC services](../docs/grpc_services.md#httpjson-facades), the approved direction and rejected
alternatives in [API transports](../docs/runner_delivery_and_harness_design.md#api-transports-and-agent-workflows).
The per-service tracks are in the [task DAG](task_dag.md#service-api-transport-tracks). This plan
holds what is still open.

Thread command writes already use the generated Dispatcher facade
([app README](../app/README.md#replica-safe-command-delivery)). The app serves the human frontend;
agent and service callers use native gRPC at the owning backend.

## Open

- **Remaining app contracts.** `APP_API_GRPC_FACADE` in the
  [task DAG](task_dag.md#app_api_grpc_facade--uniform-app-grpc-apis-with-generated-http-facades)
  covers the remaining app views, mutations and streams. Logical Session creation uses the app-owned
  generated `AppService` facade, retaining preset composition and Thread metadata creation before
  Dispatcher `CreateSession` admission. Inventory the remaining wrappers at their owning
  boundaries. The App's typed Thread metadata watch uses an HTTP adapter because in-process
  grpc-gateway registration only supports unary calls; the Sandbox console has its own stream.
- **Typed Session overrides.** Replace `AppService.CreateSession`'s `Struct` spec and
  `Value` setup script with a typed contract, such as an override message or field mask with an
  explicit setup-clear operation. Preserve preset inheritance, explicit zero/empty/null behavior,
  strict validation and the caller-minted ID; plan the HTTP, cached-client and rollback migration.
- **Session-create browser route binding.** The server uses the generated grpc-gateway handler.
  The [browser client](../app/frontend/sessions/session_client.ts) uses generated codecs and
  constructs the URL itself. Use a generated client route when available, preserving JSON presence
  semantics and reconciliation by Session ID for uncertain responses.
- **Attribution.** Dispatcher charges automatic wakes to the
  [requester's budget](../controlplane/session_dispatcher/dispatcher/wake/budget.go). Requests made as
  the App service share its SPIFFE ID. Per-operator attribution needs an explicit identity
  and authorization design.
- **Git index.** Its `/search` gets a facade with its Go port, if an agent needs it.

## Direct browser access, later

The operator chose the app first (2026-10-19) for one origin, login and CSRF boundary.
Revisit direct access if the proxy hop has a measurable cost (streams per tab, upstream
configuration) or per-operator attribution is needed. Keep the same protobuf and HTTP contracts.

- **Browser credential.** [Operator federation](../docs/operator_federation.md#why-the-browser-holds-a-handle-and-not-a-token)
  describes a possible short-lived RPC bearer obtained through a cookie-authenticated call.
  This needs a separate credential design. Keep the login token and the Action exchange on
  the server. Never issue an app-signed token. Account for script access to the bearer and
  revocation bounded by its lifetime. Keep CSRF protection on cookie-authenticated routes.
- **Admission.** Each target must [verify the operator](../identity/operator/README.md) and
  authorize the requested operation independently of service grants. Direct History reads
  need an operator read policy. Decide between per-service Authentik providers, applications
  and policies under `tf/gitops/sso-providers` and the wider access of a shared audience.
- **Routing.** One hostname with paths per facade avoids CORS. Keep operator routes off the
  public MCP/OAuth origin.
- **Stream lifetime.** End streams at token expiry. Reconnect with a fresh token on
  `reconnect_required`, as supported by [History](../history_service/api/history/history_service.proto).
  Browser logout alone would no longer end a bearer-authenticated stream.
