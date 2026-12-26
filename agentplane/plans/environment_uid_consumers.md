# Finish the Environment UID rename

[Rename scope](../TODO.md) · Preserve field numbers and types, reserved names
and tags. Inventory both `sandbox_uid` and `sandboxUid` in retained JSON and
external clients before changing a spelling. A binary-compatible rename still
changes generated accessors.

## Remaining protobuf fields

1. **[SandboxIncarnationChanged](../env/runtime/execution/executor.proto), tag 1.**
   [Runtime](../env/runtime/internal/coordinator/forward.go) and
   [Runtime Gateway](../controlplane/environments/runtimeproxy/executor.go) attach this status
   detail. The [sampler](../sampler/internal/executor/transport/incarnation_fence.go)
   compares it with the destination UID before rebinding. Keep the message's full
   name: changing it also changes the type URL inside the gRPC status.
2. **[Firecracker settings](../firecracker/config.proto), tag 2.** The
   [controller](../controlplane/environments/internal/controller/firecracker.go) supplies
   `SANDBOX_UID` to the [host](../firecracker/host/config.go). The
   [chart](../../cluster/cdk8s/agentplane/environment_firecracker.py) names the setting.
   The [checkpoint reader](../firecracker/host/storage.go) rejects unknown fields
   in `manifest.json` and checks `sandbox_uid` against the config. Keep the manifest
   key stable until every active restore reader can handle the new format.
   Even writing both keys would break an old strict reader.

## Check independently before changing names

- **Runtime and app.** Keep the [watch UID tags](../env/runtime/control/environment_runtime.proto)
  and [direct-call metadata](../env/runtime/control/server.go) separate.
  `agentplane-sandbox-uid` is a literal header. [App `CreateSessionRequest.environment_uid`](../app/app_service.proto)
  is binary tag 3 (`environmentUid` in JSON), outside the nested SessionSpec Struct.
- **CLI and Actions.** [Session creation](../cli/internal/session_dispatcher/session_dispatcher.go)
  accepts `--sandbox` and `--sandbox-uid` and checks the spec's placement. Preserve
  those flags for scripts when adding alternatives. JSON output serializes the
  Dispatcher Session, not the app create request. [Environment Actions](../action_service/environments/contract/inputs.go)
  and Session creation use `target.uid` with optional `target.name`. [Session attachment](../action_service/session_dispatcher/contract/inputs.go)
  uses `environment_uid`. [MCP](../mcp_edge/internal/mcpserver/direct.go) advertises
  Action schemas. Before changing target
  shapes, check retained arguments and replay old requests against new readers.
- **Persistence.** The sampler records `execution_scope.sandbox_uid` in
  [executor intent](../sampler/internal/executor/transport/session.go) and
  `sandbox_uid` in [recovery evidence](../sampler/internal/sessionstore/recovery.go).
  A generated accessor rename leaves these literal keys intact.
- **Workload labels.** The [controller label](../controlplane/environments/reference/sandbox.go)
  `agentplane.allegedly.works/sandbox-uid` is read by the
  [launcher relay](../../cluster/cdk8s/agentplane/launcher_relay.py) and
  [app console](../app/internal/sandboxes/console.go). Existing workloads can outlive
  a rollout. The [Langfuse settings](../app/frontend/observability/langfuse_search.ts)
  instead select the acting Identity UID.
- **Database.** The [Dispatcher baseline](../controlplane/session_dispatcher/migrations/dispatcher/00056_baseline.sql)
  stores `sandbox_uid` in `session`, `dispatch`, `deleted_sandbox`, `sandbox_activity_watch`,
  `wake_attempt` and `service_wake_attempt`. The `mailbox_entry` view exposes
  `mailbox_delivery.sender_sandbox_uid`; include its insert trigger. Environment
  records also use the column on [environment_volume](../controlplane/environments/internal/sqlcdb/volumes.sql)
  and [sandbox_child_create](../controlplane/environments/internal/sqlcdb/children.sql).
  Use new migrations that allow mixed replicas. Preserve wake uniqueness and
  teardown checks throughout the transition.
