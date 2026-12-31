# Agentplane test helpers

Shared fakes, fixtures and launchers for Agentplane tests. Which tier a test belongs in (unit, component, harness,
system, live): [test tiers](../docs/test_tiers.md). Repo-wide helpers (PostgreSQL container, OIDC mock, ASGI,
browser): [`//testing`](../../testing/README.md).

Check this index before writing a new fake or launcher; add a line when you add a shared helper. Shared helpers live
here or in the owning service's `testing/`.

## Naming

- **Python launcher of a built binary:** `<binary>_process.py` defining `<Binary>Process` (`dispatcher_process.py` → `DispatcherProcess`). Shared base: `go_process.py`.
- **Python pytest fixture module:** `fixtures.py` when it holds the package's fixtures, `<topic>_fixtures.py` beside other topics.
- **Go helper library:** `<pkg>test` for helpers serving one package's consumers, as `net/http` → `httptest` (`servicetest`, `configtest`); otherwise a plain noun for what it provides (`postgres`, `grpcserver`). Never a `fixture` suffix: `testing/` already says test.
- **Go helper binary** (`package main`): snake_case directory named for its role (`serving_fixture`, `runtime_probe`).

## Python (`agentplane/testing/*.py`)

- [`retry.py`](retry.py) provides fixed-interval polling for failed assertions or any exception. Callers choose the timeout and interval.
- [`connect_proxy.py`](connect_proxy.py) accepts one exact CONNECT authority and forwards to a fixed loopback port. The proxy listener can require TLS.
- [`cli_services.py`](cli_services.py): `rpc_services_env` lists services in `AGENTPLANE_RPC_SERVICES` for tests that run the `agentplane` CLI.
- [`postgres_url.py`](postgres_url.py) renders a SQLAlchemy test database URL for Go clients of the local PostgreSQL container.
- [`go_process.py`](go_process.py) waits for gRPC `SERVING` or HTTP readiness. Shutdown expects exit 0 after
  `TERM` and dumps goroutines with `SIGQUIT` on overrun. For outages use `paused()` to resume the same process,
  `kill()` for an expected `SIGKILL`, or `restartable_grpc_service` to run a callback between processes
  on one inherited listener. `supervised_go_process` replaces a process whenever it exits, as its Deployment
  would; the Policy Controller runs this way because a stalled API server costs it its Lease and ends the process.
  Each generation gets its own numbered log under the same service and run ID.
- [`kubernetes_apiserver.py`](kubernetes_apiserver.py): real kube-apiserver + etcd (envtest, no scheduler/kubelet).
  `control_plane()` loop-free, session-shareable; `kubernetes_api()` per-loop client;
  `kubernetes_apiserver()` a control plane of one test's own. `KubernetesApiServer.pod_token` mints Pod-bound SA
  tokens; `dry_run_admitted`/`wait_until_refused` for admission policy.
- [`kubernetes_apiserver_fixtures.py`](kubernetes_apiserver_fixtures.py): `kubeconfig` (session) + `api_server`
  (per test) fixtures over the above; import both by name into a conftest only where the tests beneath use them,
  else register per module ([STYLE.md § Testing](../../STYLE.md#testing)).
- [`certificate_crd.py`](certificate_crd.py) installs the cert-manager Certificate CRD for workload credential tests.
- [`kubernetes.py`](kubernetes.py): `CustomObjectsClient` Protocol, typed cast of the dynamic custom-object API (adds
  `_content_type` for JSON Patch).
- [`environment_fixtures.py`](environment_fixtures.py) exposes [`environment_cluster`](../controlplane/environments/testing/environmentcluster/kubernetes.py) as
  `environment`. The Environment lives in PostgreSQL, its execution Identity in PolicyService and its runner Pod on `api_server`.
- [`native_gateway_fixtures.py`](native_gateway_fixtures.py): real Dispatcher + Environments (`gateway_service`),
  envtest, Environment and PostgreSQL fixtures for app and native contracts (`dispatcher`, `runtime_client`, `control`).
- [`runtime_fixtures.py`](runtime_fixtures.py): production Go Runtime for app and Session Dispatcher tests.
- [`native_service_fixtures.py`](native_service_fixtures.py): production service composition without the app or an
  in-test cluster: above + Go History Service, History ingress, `start_runtime` (Runtime in a pid1 container).
- [`scripted_model.py`](scripted_model.py): harness-neutral loopback model; tests script `Text`/`Reasoning`/`ShellCall`
  and read `ModelRequest`, so one test body runs against both harnesses.
  - [`claude_model.py`](claude_model.py): `ClaudeModel`, Anthropic Messages dialect.
  - [`codex_model.py`](codex_model.py): `CodexModel`, OpenAI Responses dialect.
- [`codex_fixtures.py`](codex_fixtures.py): pinned `codex` / `codex-code-mode-host` runfiles paths,
  `codex exec-server` executor process, temporary-database `database_url`.
- [`tls.py`](tls.py): throwaway CAs (`make_ca`), server leaves (`issue_leaf`), workload mTLS leaves with URI + DNS SANs
  (`issue_workload_leaf`, `workload_uri`), SSL contexts.

## Go (`agentplane/testing/<pkg>`)

- [`kubeapiserver`](kubeapiserver/): Go counterpart of `kubernetes_apiserver.py`; `Run` (TestMain), `StartForTest`,
  `WithCRDs`/`WithAPIServerFlag`, Pod-bound SA tokens.
- [`envtest`](envtest/): the `server` binary `kubernetes_apiserver.py` launches (envtest assets + CRDs → kubeconfig).
- [`postgres`](postgres/) runs a real PostgreSQL container. Use `RunIntegrationTests` with the service migration or
  `NoMigrations` for schema tests. `Clone(t)` snapshots the source on first use and needs it idle then.
  If tests also connect to the source, use `RunIntegrationTestsWithCloneTemplate` to snapshot before tests start.
  `DumpClone(t, db)` takes a logical backup inside the fixture container and returns a function to restore that clone.
  See `Open`, `Exec`, `Count`, `RejectWrite`, `BackendPID` and `WaitForBlocker`.
- [`kubefault`](kubefault/) intercepts selected Kubernetes `Get`, `List` or `Watch` calls. Writes pass through.
- [`policy/testing/policyservice`](../policy/testing/policyservice/): production PolicyService
  over PostgreSQL. Wrap the package's `TestMain` in `policyservice.RunTests` and tag its Bazel test
  `requires_docker`. Each fixture clones that database for its Identities, PolicySets and PolicyBindings.
  Use `SeedDatabasePolicySet` and `SeedDatabasePolicyBinding` to create policies through the manager RPCs.
  Keep Kubernetes clients with the tests that manage live resources. Use
  `ReadEnvironmentsFrom` to supply Environment checks; workload registrations live in PolicyService.
  `ForTest` shares one fixture for the same test, namespace, and caller URI.
  Identity write helpers wait for all tracked views. Replacing an Identity deletes its current incarnation
  and creates another with a different UID, so a stream may see the name absent between the two writes.
- [`wakeups`](wakeups/): `NewHub` owns a PostgreSQL listener for the test. `ListenWakeups` subscribes to individual channels. `Observe` and `ObserveKeys` check which channels or keys a committed step woke.
- [`listenertest`](listenertest/): `Loopback` opens a local TCP listener and closes it at cleanup.
  `InheritedTCP` hands a service an independently owned `fd:` address.
  Use `RefusingAddress` when a dial must fail. It holds a bound port without listening until cleanup, so
  another process cannot claim the port between setup and the dial.
- [`grpcserver`](grpcserver/): `ServeRegistered` and `ConnectInMemory` for test peers. `NewClient` closes
  the connection at test cleanup and leaves dial options to the caller. Use `StartService` for a
  component’s own server loop. `WaitServing` probes health over the test client connection.
  `RegisterHealthProbe` and `HealthCalls` exercise unary Check and streaming Watch through real interceptors.
  `Wait` observes an independent exit and `Stop` requests cancellation first.
- [`grpcstream`](grpcstream/): read a watch's opening upserts through `caught_up`, check the next
  upsert or frame, and require a clean end or a specific gRPC status. `Gateway` checks HTTP status and reads
  one protobuf result per line through the HTTP facade.
- [`grpcmethods`](grpcmethods/): call every RPC of a `grpc.ServiceDesc` by name to check `auth.Methods` caller
  policy. `ServeTLS` issues client certs by URI. Use `AsCaller` for a fixed client or `Caller` to select
  per call. `Connections` routes by the same selector for custom servers, with `""` for anonymous TLS.
  `WithActionDelegation` adds the delegation envelope.
- [`executor`](executor/): fake generated `executorpb` client with scripted streams (completed, failed, late, gated).
- [`eventually`](eventually/): polling assertions `Eventually`, `Within`, `PathExists`.
- [`channeltest`](channeltest/): channel assertions `Receive`/`Closed`, with context or bounded waits.
- [`httptransport`](httptransport/): `RoundTripperFunc`; `WatchStreams` to close selected watch response bodies.
- [`configtest`](configtest/) isolates environment variables by prefix in `Load`. Use `WriteSettings` for a temporary
  settings file, `FileLoader` for per-case overrides and `WithoutKubernetes` to disable cluster discovery.
- [`metrics`](metrics/) collects OpenTelemetry measurements with a manual reader. Use `New` for injected meters and `Global` for process-wide instruments.
- [`jsonassert`](jsonassert/): `RequireEqual` preserves number spelling. `SameValue` compares numeric values exactly.
  Use `SameMarshaledValue` for Go values and `Decode` to reshape fixtures without rounding large IDs.
- [`yamltest`](yamltest/): `JSONInput`, normalize JSON so yaml.v3 sees code points, not surrogate pairs.

## Per-service helpers used across services

- `history_service/testing/`
  - [`go_service.py`](../history_service/testing/go_service.py): run the built Go History Service
    (`go_history_service`), `migrated_history_template`, `wait_for_history_session`/`…_snapshot`.
  - [`fixtures.py`](../history_service/testing/fixtures.py): pytest fixtures over it (`history_service`,
    `service_history_db_url`).
  - [`history.py`](../history_service/testing/history.py): `scripted_history`, write a Session's entries as a runner
    would, read back folded rows.
  - [`browser_postgres.py`](../history_service/testing/browser_postgres.py): a shard-local PostgreSQL server with a
    migrated History template, for browser tests.
  - [`session_events.py`](../history_service/testing/session_events.py),
    [`unstored_ranges.py`](../history_service/testing/unstored_ranges.py),
    [`protojson.py`](../history_service/testing/protojson.py): correction-aware event paging, unstored ranges,
    SessionViewEntity ProtoJSON.
- `policy/testing/`
  - [`fixtures.py`](../policy/testing/fixtures.py) shares a
    [Policy Controller process](../policy/testing/policy_controller_process.py) per policy namespace.
    The process uses PostgreSQL and optionally a Kubernetes API server.
  - [`PolicyClient`](../policy/testing/policy_client.py) operates over the launcher's PolicyService channel.
    [Workload registration helpers](../policy/testing/workload_registrations.py) request credentials
    through PolicyService and play cert-manager using a throwaway CA.
- [Environments fixtures](../controlplane/environments/testing/README.md) cover production Python-launched peers, Runtime proxy
  readiness, Environment record writes, watch inventories and Go clients with Actions or Dispatcher permissions.
  [`testscheme`](../controlplane/environments/testing/README.md#go-clients) is private to Environments.
- [`sidecar_process`](../egress/testing/sidecar_process.py) launches the Go egress sidecar with HTTP readiness.
- `session_dispatcher/testing/`
  - [`dispatcher_process.py`](../controlplane/session_dispatcher/testing/dispatcher_process.py): Sessions + its Environments peer against
    a supplied API server and PostgreSQL (`run_dispatcher_with_environment`).
  - [`runner_server.py`](../controlplane/session_dispatcher/testing/runner_server.py): scripted Runtime served to the Environments
    proxy over mTLS.
  - [`delegation.Start`](../controlplane/session_dispatcher/testing/delegation/) serves creation and lookup against the real
    Dispatcher store and a supplied inventory, without a delivery worker.
- `environments/testing/environmentcluster/`
  - [`environment_cluster`](../controlplane/environments/testing/environmentcluster/kubernetes.py) creates the records behind the `environment` fixture.
    Tests supply status and can replace the runner Pod.
  - [`environment_namespace.py`](../controlplane/environments/testing/environmentcluster/environment_namespace.py): one test's namespace and the objects Environment
    readers find there.
  - [`identity.py`](../controlplane/environments/testing/environmentcluster/identity.py): `EnvironmentIdentity` (namespace, name, UID).
- [Runner fixtures](../env/e2e/README.md#test-infrastructure) cover direct control, Go History ingress,
  scripted models, restart and failure evidence. For tests of the Runtime proxy, use the
  [Environments path](../env/e2e/README.md#tests-through-environments).
- [`env/runtime/execution/testing/executor_companion.py`](../env/runtime/execution/testing/executor_companion.py):
  execution backends of the Runtime companion container.
- [`env/runtime/execution/testing/directexecutor`](../env/runtime/execution/testing/directexecutor/directexecutor.go):
  the native executor behind the production typed proxy, served in process on a loopback listener for Go tests.
- `env/native/testing/`, `env/native/{claude,codex}/testing/`: [`model_endpoint.py`](../env/native/testing/model_endpoint.py)
  (typed loopback model endpoint), per-harness wire endpoints (`messages.py`, `responses.py`), SSE builders
  (`anthropic_sse.py`, `responses_sse.py`), request models (`requests.py`), test model names (`model.py`), Codex
  `frames.py` and `model_catalog.py`. Wrapped by `scripted_model.py` above.
- `app/testing/`: [`client.py`](../app/testing/client.py) (Go app HTTP client, used by system tests),
  [`models.py`](../app/testing/models.py), [`history_reads.py`](../app/testing/history_reads.py),
  [`environment_history_fixtures.py`](../app/testing/environment_history_fixtures.py) (History with one Environment writer),
  [`browser_frontend_fixtures.py`](../app/testing/browser_frontend_fixtures.py) (shard-local static frontend) and
  [`http2_proxy.py`](../app/testing/http2_proxy.py) (per-test TLS ingress).
- [Action Service fixtures](../action_service/testing/README.md) cover execution results, recording peers and
  choosing the MCP server for linkage, harness or OAuth tests.
- Go:
  - [`net/peertls/testing`](../net/peertls/testing/): use `CA.Connect` for a gRPC connection,
    `CA.IssueClientTLS` for service client settings, or `ClientTLS` to reuse an existing certificate.
  - [`identity/auth/testing`](../identity/auth/testing/): live Environment workload credentials on an envtest API server.
  - [`identity/credentials/testing`](../identity/credentials/testing/): plays the workload-identity issuer and
    cert-manager for requesters' tests.
  - [`sampler/testing/exporttest`](../sampler/testing/exporttest/): TESTONLY view of the sampler sessionstore
    outbox for History integration tests.
  - [`app/internal/auth/authtest`](../app/internal/auth/authtest/): a signed OIDC provider for App browser logins,
    with chosen identities, ID token defects and token endpoint refusals.
