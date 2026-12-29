# Finish the Environment UID rename

[Rename scope](../TODO.md) · Preserve field numbers and types, reserved names
and tags. Inventory both `sandbox_uid` and `sandboxUid` in retained JSON and
external clients before changing a spelling. A binary-compatible rename still
changes generated accessors.

## Runtime status detail

- **[EnvironmentIncarnationChanged](../env/api/executor.proto), tag 1.**
  [Runtime](../env/runtime/internal/coordinator/forward.go) and
  [Runtime Gateway](../controlplane/environments/runtimeproxy/forwarding/executor.go) attach this status
  detail. The [sampler](../sampler/internal/executor/transport/incarnation_fence.go)
  checks the destination UID before rebinding. Retain its reader for the old
  `SandboxIncarnationChanged` type URL until no running Runtime sends it.

## Check independently before changing names

- **Runtime and app.** Keep the [watch UID tags](../env/api/environment_runtime.proto)
  and [direct-call metadata](../env/runtime/control/server.go) separate.
  The proxy sends `agentplane-environment-uid` and `agentplane-sandbox-uid` until older
  Runtimes drain. Each supplied header must contain the same single nonempty UID.
  [App `CreateSessionRequest.environment_uid`](../app/api/app_service.proto)
  is binary tag 3 (`environmentUid` in JSON), outside the nested SessionSpec Struct.
- **CLI and Actions.** [Session creation](../cli/internal/session_dispatcher/session_dispatcher.go)
  accepts `--environment` and `--environment-uid` and checks the spec's placement. Preserve
  those flags for scripts when adding alternatives. JSON output serializes the
  Dispatcher Session, not the app create request. [Environment Actions](../controlplane/environments/api/environment_service.proto)
  use `environment_uid`. Session creation uses `target.uid` with optional `target.name`. [Session attachment](../action_service/session_dispatcher/contract/inputs.go)
  uses `environment_uid`. [MCP](../mcp_edge/internal/mcpserver/direct.go) advertises
  Action schemas. Before changing target
  shapes, check retained arguments and replay old requests against new readers.
- **Persistence.** The sampler records `execution_scope.environment_uid` in
  [executor intent](../sampler/internal/executor/transport/session.go) and
  `environment_uid` in [recovery evidence](../sampler/internal/sessionstore/recovery.go).
  Older evidence can still contain `sandbox_uid`. Check both spellings when inspecting retained rows.
- **Workload labels.** The [controller label](../controlplane/environments/client/reference/environment.go)
  `agentplane.allegedly.works/sandbox-uid` is read by the
  [launcher relay](../../cluster/cdk8s/agentplane/launcher_relay.py) and
  [app console](../app/internal/environments/console.go). Existing workloads can outlive
  a rollout. The [Langfuse settings](../frontend/observability/langfuse_search.ts)
  instead select the acting Identity UID.
- **Database.** The [Dispatcher baseline](../controlplane/session_dispatcher/migrations/00056_baseline.sql)
  stores `sandbox_uid` in `session`, `dispatch`,
  `wake_attempt` and `service_wake_attempt`. Migrations 68 and 69 moved deletion and
  activity tracking to `deleted_environment.environment_uid` and
  `session_activity_watch.environment_uid`. Migration 71 moved sender attribution to
  `mailbox_delivery.sender_environment_uid` and the `mailbox_item` view. Migrations 74 and 75 moved
  wake reservations, Sessions and dispatches to `environment_uid` on `identity_wake_reservation`,
  `service_wake_reservation`, `session_record` and `dispatch_record`. Older replicas write through
  views under the previous table names.
  Environment migration 43 uses `environment_uid` on [environment_child_create](../controlplane/environments/internal/sqlcdb/children.sql).
  Migration 44 exposes `environment_uid` through the writable [environment_volume_attachment](../controlplane/environments/internal/sqlcdb/volumes.sql) view.
  Migration 45 renames the record table to `environment_record`. Keep the old view until Dispatcher inventory reads the new table.
  Use new migrations that allow mixed replicas. Preserve wake uniqueness and
  teardown checks throughout the transition.
