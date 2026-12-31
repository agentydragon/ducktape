# Call the Executor by Environment UID

After [routing by field](../controlplane/environments/runtimeproxy/SPEC.md#destination-and-deadline), agents and central Sessions reach an Environment's
Executor by naming it in the request's `environment_uid`. Status:
[`AGENT_EXECUTOR_GRPC`](task_dag.md#agent_executor_grpc--agents-call-their-environments-executor-over-grpc),
[`UNARY_EXECUTOR_API_DESIGN`](task_dag.md#unary_executor_api_design--unary-forms-of-the-streaming-executor-rpcs)
and [`MCP_PROCESS_ACTIONS`](task_dag.md#mcp-pod-milestone).

## Operator direction, 2026-12-31 UTC

- "let agents grpc into things like executor or harness host or such with routing by letting them
  send a normal grpc field with the env ID. One thing to try to get to work will be letting that be
  a path agents can call executors in their environments"
- "this will I expect eventually become the way central sampler sessions will talk to environments,
  and we might be able to just delete their concept if session-env attachment for central sessions,
  just let them exec whatever wherever the env is bound to their identity"
- "Bytes should only block _json_, not stuff that travels via proto"
- "we will need to migrate some stuff to unary rpcs too"
- 11:06: "For central sampler we were planning on getting rid of attachment anyway but we would also
  need to get rid of session setup scripts."
- 11:07: "note the plans for attachment removal from sampler placement once we have executor
  reachable for sessions via grpc / actions working"
- 11:18, an option: "move session init scripts to be an option only for sessions attached to an
  environment-ran harness. If I didn't want to fully commit to dropping it yet."

## Two paths

| Path        | Callers                                                                                                                           | `bytes`                                      | Streams             |
| ----------- | --------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------- | ------------------- |
| JSON tools  | MCP Edge and Sampler direct tools, Code Mode tool calls and Action Service gRPC groups, all through [`rpctool`](../grpc/rpctool/) | refused today; ProtoJSON base64 carries them | refused: unary only |
| Native gRPC | A client in the Environment through its sidecar's platform route; service callers such as the Sampler                             | as is                                        | as is               |

An agent's call on either path ends at Environments' [Identity Executor route](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization),
which checks that the caller is the Environment's bound Identity.

## Steps

1. **Routing by field (done).** Proxies route Executor calls by `environment_uid`.
2. **Native gRPC** (`AGENT_EXECUTOR_GRPC`). Enable `identity_executor` in staging; no deployment
   renders it today. Add Executor to the [exposed services](../../cluster/cdk8s/agentplane/exposed_services.py)
   with a platform route, so a client in the Environment reaches it. Verify that another Identity is
   refused, and that process input and output keep their bytes.
3. **Unary forms** (`UNARY_EXECUTOR_API_DESIGN`). Tools can't hold `OpenSession`, and later calls
   need the incarnation it returns. Proposed:
   - Remove `OpenSession`, `OpenFile` and `CloseFile`. Add `GetExecutor`, `ListProcesses` and
     `ReleaseProcess`.
   - The caller's attribution owns its processes. `StartProcess` requires an idle timeout.
     `ReadFile` reads by path.
   - Open: one opaque executor token or two fences; where VM placement's executor generation comes
     from; whether an Identity sees its Sessions' processes.
   - The unary forms target the [native executor](../env/runtime/execution/README.md).
4. **Tools** (`MCP_PROCESS_ACTIONS`). `action` annotations on the unary methods. `rpctool` accepts
   `bytes` as ProtoJSON base64, or text fields carry text. Approval and limits follow
   [process Actions](unified_environment_api.md#first-milestone-run-a-command-from-mcp-in-agentplane-staging).
5. **Central Sessions drop the attachment** (planned by the operator, once Sessions reach
   Executors over gRPC or Actions: step 2 or 4). The Sampler names the Environment on each call and
   executes in any Environment bound to the Session's Identity. `central_sampler_v1` stops fixing
   `executor_environment_uid`, and Session setup scripts go with it: today one runs on the attached
   executor before the first turn ([Sampler SPEC](../sampler/SPEC.md)). The option above keeps them
   for Sessions whose harness runs in an Environment. Either way, central Sessions that need a
   checkout need another way to get one; the ducktape presets' setup script clones it today. What replaces the attachment's other jobs is
   [`SESSION_ATTACHMENT_CONTRACT`](task_dag.md#session_attachment_contract--session-to-environment-relationships);
   setup is [`SESSION_ENVIRONMENT_SETUP_DESIGN`](task_dag.md#session_environment_setup_design--choose-where-setup-belongs).
   - Open until then (operator: "Tbd"): a central Session created before its Environment is Ready
     fails setup, which blocks the Session and is never retried. The operator leans towards not
     admitting that placement rather than retrying setup.

HarnessHost stays behind the Dispatcher. Its calls carry the Dispatcher's placement guard and skip
its queue, so agents use the Dispatcher's Session RPCs.
