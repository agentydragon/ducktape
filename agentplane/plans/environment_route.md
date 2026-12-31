# Route Runtime calls by a request field

Proxies route a call to an Environment's Runtime by a field in the request, named by a method
option. Callers send no routing headers. Same pattern as Google's
[`google.api.routing`](https://github.com/googleapis/googleapis/blob/master/google/api/routing.proto)
and [AIP-4222](https://google.aip.dev/client-libraries/4222): the request holds the whole address and
routers read it. Design accepted by the operator, 2026-12-31 UTC. Status and order:
[`ENVIRONMENT_ROUTE_FIELD`](task_dag.md#environment_route_field--route-runtime-calls-by-a-request-field).

Next, agents call the Executor in their own Environment by that same field:
[Executor by Environment UID](executor_by_environment.md).

## Today

| Service                                   | Routed by                                                       | Read in                                                                                                                                                                           |
| ----------------------------------------- | --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| HarnessHost                               | the field                                                       | [`ResolveRoute`](../controlplane/environments/runtimeproxy/forwarding/proxy.go)                                                                                                   |
| EnvironmentRuntime `GetStatus`, `Quiesce` | same                                                            | [`runtimeproxy/proxy.go`](../controlplane/environments/runtimeproxy/proxy.go)                                                                                                     |
| Executor                                  | `ExecutionScope.destination`, which the field fills when absent | [`forwarding/executor.go`](../controlplane/environments/runtimeproxy/forwarding/executor.go), [`runtimeproxy/executor.go`](../controlplane/environments/runtimeproxy/executor.go) |

Every routed method already names its field with the option below. The Runtime and the Central
Sampler refuse a set field that names another Environment
([`environmentroute`](../grpc/environmentroute/environmentroute.go)). The proxies route by the field
and refuse an Executor field that disagrees with `scope.destination`.
HarnessHost requests carry `guard.environment_uid` on `CreateSession`, `FenceSession`, `SubmitInput`,
`ChangeModel`, `ChangeReasoningEffort` and `InterruptTurn`; `destination_environment_uid` on
`InspectHandoff`; `handoff.destination_environment_uid` on `RestoreHandoff`; and `environment_uid` on
`ListSessions` and `WatchSessions`. The Sampler still sends `scope.destination` beside the Executor
field. Python Executor tests send only `scope.destination`, which keeps that path covered until step 5.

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
  through the method descriptor. One helper, [`environmentroute`](../grpc/environmentroute/), reads
  it for the Runtime, the Central Sampler, the [Runtime Gateway](../runtime_gateway/SPEC.md) and
  Environments.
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

4. **Incarnation header out.** Only Python test clients still send `x-agentplane-incarnation-uid`
   ([`client.py`](../controlplane/session_dispatcher/client.py)). Move their fence into the request,
   then delete the last [header key](../controlplane/environments/environmentruntimeclient/proxy.go).
5. **Scope destination out.** Runtimes accept a scope without `destination` and check a set one.
   Next, the Sampler and the Python Executor tests stop sending it; the proxies fill it for older
   Runtimes. Reserve field 1 and drop that fill
   ([`forwarding/executor.go`](../controlplane/environments/runtimeproxy/forwarding/executor.go)) only
   when no running or stopped Environment keeps a Runtime image that requires it. Restarting
   Environments onto a new image, with the operator's OK, ends that wait sooner.

When the last step lands, move the contract into the
[Runtime proxy SPEC](../controlplane/environments/runtimeproxy/SPEC.md#destination-and-deadline) and
delete this plan.
