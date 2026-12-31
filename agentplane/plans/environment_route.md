# Route Runtime calls by a request field

Proxies route a call to an Environment's Runtime by a field in the request, named by a method
option. Callers send no routing headers. Same pattern as Google's
[`google.api.routing`](https://github.com/googleapis/googleapis/blob/master/google/api/routing.proto)
and [AIP-4222](https://google.aip.dev/client-libraries/4222): the request holds the whole address and
routers read it. Design accepted by the operator, 2026-12-31 UTC. Status and order:
[`ENVIRONMENT_ROUTE_FIELD`](task_dag.md#environment_route_field--route-runtime-calls-by-a-request-field).

Next, agents call the Executor in their own Environment over gRPC, naming it with that same field
(operator, 2026-12-31). That work is [process Actions](unified_environment_api.md#first-milestone-run-a-command-from-mcp-in-agentplane-staging).

## Today

| Service                                   | Routed by                             | Read in                                                                                                                                                                           |
| ----------------------------------------- | ------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| HarnessHost                               | `x-agentplane-environment-uid` header | [`RoutingHeaders`](../controlplane/environments/runtimeproxy/forwarding/proxy.go)                                                                                                 |
| EnvironmentRuntime `GetStatus`, `Quiesce` | same header                           | [`runtimeproxy/proxy.go`](../controlplane/environments/runtimeproxy/proxy.go)                                                                                                     |
| Executor                                  | `ExecutionScope.destination`          | [`forwarding/executor.go`](../controlplane/environments/runtimeproxy/forwarding/executor.go), [`runtimeproxy/executor.go`](../controlplane/environments/runtimeproxy/executor.go) |

Eight of ten HarnessHost requests already carry the UID, and the Runtime checks it
([`session_admission.go`](../env/runtime/internal/coordinator/session_admission.go)):
`guard.environment_uid` on `CreateSession`, `FenceSession`, `SubmitInput`, `ChangeModel`,
`ChangeReasoningEffort` and `InterruptTurn`; `destination_environment_uid` on `InspectHandoff`;
`handoff.destination_environment_uid` on `RestoreHandoff`. The header duplicates it.

## Contract

- `agentplane/proto/routing.proto` defines the option:

  ```proto
  message EnvironmentRoute {
    // Dot-separated path from the request message to a string field, e.g. "guard.environment_uid".
    string field = 1;
  }
  extend google.protobuf.MethodOptions {
    EnvironmentRoute environment_route = 51006;
  }
  ```

- Every routed method names its field. New fields: `environment_uid` on `ListSessionsRequest`,
  `WatchSessionsRequest`, `GetStatusRequest`, `QuiesceRequest` and each Executor request (`= 30`).
  `ExecutionScope.destination` becomes reserved.
- Every routed method takes a single request message. Proxies decode it, so they read the field
  through the method descriptor. One helper in
  [`forwarding`](../controlplane/environments/runtimeproxy/forwarding/) serves the
  [Runtime Gateway](../runtime_gateway/SPEC.md) and Environments.
- **Runtime:** a set field must name its own Environment. **Central Sampler:** the field must be
  empty. The Dispatcher still picks the Runtime Gateway or the Central Sampler from the Session's
  placement record.
- The last-hop `agentplane-{environment-uid,incarnation-uid,environment-runtime-boot-id}` headers
  ([`connection.go`](../controlplane/environments/runtimeproxy/forwarding/connection.go)) stay. The
  proxy writes them about the verified connection; callers never send them.
- `x-agentplane-incarnation-uid` goes with the header path. Only Python test clients send it
  ([`client.py`](../controlplane/session_dispatcher/client.py)). If a test needs the fence, it moves
  into the request.
- Actions need nothing new: the Environment UID is an ordinary request argument.

## Rollout

Expand, migrate, contract. One PR per step.

1. **Protos and Runtime.** Add the option, fields and annotations, and the Runtime and Central
   Sampler checks. Both still accept an empty field.
2. **Proxies.** Route by the field when set. Otherwise fall back to the header or
   `scope.destination`. Refuse a field that disagrees with either.
3. **Callers.** The Dispatcher ([`runtime_client.go`](../controlplane/session_dispatcher/dispatcher/runtime_client.go))
   sets the List and Watch fields. The Sampler sets Executor's. EnvironmentRuntime callers
   (`runtime_proxy.readers`, `controller_callers`) set theirs. Python test clients follow.
4. **Headers out.** Once caller images are pinned, proxies require the field. Delete
   `RoutingHeaders` and the [header keys](../controlplane/environments/environmentruntimeclient/proxy.go).
5. **Scope destination out.** Runtimes still require `scope.destination`
   ([`forward.go`](../env/runtime/internal/coordinator/forward.go),
   [`service.go`](../env/runtime/execution/service/service.go)). Stop sending it and reserve field 1
   only when no running or stopped Environment keeps an older Runtime image. Restarting
   Environments onto the new image, with the operator's OK, ends that wait sooner.

When the last step lands, move the contract into the
[Runtime proxy SPEC](../controlplane/environments/runtimeproxy/SPEC.md#destination-and-deadline) and
delete this plan.
