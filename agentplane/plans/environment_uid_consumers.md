# Consumers of Sandbox UIDs

Start with the two Runtime watch fields. They already carry the Environment UID.
Changing their source names does not require changing the Runtime incarnation UID,
the workload Identity UID or the meaning of a destination. Keep those checks distinct.

## Protobuf fields

These are the five active `sandbox_uid` fields in Agentplane. Keep the field numbers
and types. A binary peer sees the same field; a generated caller needs the new
accessor. Check consumers of both `sandbox_uid` and `sandboxUid` before changing a
JSON contract. Leave reserved names and numbers reserved.

1. **Runtime watch, tag 1 on both messages.** Rename
   [WatchStateRequest and WatchStateResponse](../env/runtime/control/environment_runtime.proto)
   together. The [Runtime server](../env/runtime/control/server.go) checks direct and
   passive requests and emits the UID. The [controller](../environments/internal/controller/runtime_states.go),
   [lifecycle observer](../environments/internal/runtimecontrol/observer.go),
   [Runtime observer](../environments/runtimeproxy/runtime_observer.go) and
   [assignment observer](../environments/runtimeproxy/assignment_observer.go) send or
   check it. These paths use binary gRPC. Preserve tag 2 for the incarnation and
   the separate `agentplane-sandbox-uid` metadata key. Check old/new peers in both
   directions, including rejection of a foreign UID and a replaced incarnation.
2. **[SandboxIncarnationChanged](../env/runtime/execution/executor.proto), tag 1.**
   [Runtime](../env/runtime/internal/coordinator/forward.go) and
   [Runtime Gateway](../environments/runtimeproxy/executor.go) attach this status
   detail. The [sampler](../sampler/internal/executor/transport/incarnation_fence.go)
   compares it with the destination UID before rebinding. Keep the message's full
   name: changing it also changes the type URL inside the gRPC status.
3. **[App CreateSessionRequest](../app/app_service.proto), tag 3.** The
   [browser](../app/frontend/sessions/session_client.ts) uses
   [binary Connect](../app/frontend/transport/app_service_client.ts). The nested
   `spec` is ProtoJSON; the target UID is a sibling field. Update the
   [handler](../app/internal/httpapi/sessions/handler.go) and [Python client](../app/testing/client.py).
   The Python [Connect helper](../app/testing/connect.py) uses `MessageToDict`,
   so its request sends `sandboxUid`. Keep that spelling readable while clients
   roll and test the old request against a new server. The
   [live thread snapshot](../app/frontend/sessions/live.tsx) also has a local
   `sandbox_uid` read by the [page](../app/frontend/sandboxes/sandbox_page.tsx).
4. **[Firecracker settings](../firecracker/config.proto), tag 2.** The
   [controller](../environments/internal/controller/firecracker.go) supplies
   `SANDBOX_UID` to the [host](../firecracker/host/config.go). The
   [chart](../../cluster/cdk8s/agentplane/environment_firecracker.py) names the setting.
   The [checkpoint reader](../firecracker/host/storage.go) rejects unknown fields
   in `manifest.json` and checks `sandbox_uid` against the config. Keep the manifest
   key stable until every restore and rollback reader can handle the new format.
   Even writing both keys would break an old strict reader.

## Independent contracts

- **CLI and Actions.** [Session creation](../cli/internal/session_dispatcher/session_dispatcher.go)
  accepts `--sandbox` and `--sandbox-uid` and checks the spec's placement. Preserve
  those flags for scripts when adding alternatives. JSON output serializes the
  Dispatcher Session, not the app create request. [Environment Actions](../action_service/environments/contract/inputs.go)
  and Session creation use `target.{name,uid}`; [Session attachment](../action_service/session_dispatcher/contract/inputs.go)
  uses `environment_uid`. [MCP](../mcp_edge/internal/mcpserver/direct.go) advertises
  Action schemas. A watch rename needs no Action rewrite. Before changing target
  shapes, check retained arguments and replay old requests against new readers.
- **Persistence.** The sampler records `execution_scope.sandbox_uid` in
  [executor intent](../sampler/internal/executor/transport/session.go) and
  `sandbox_uid` in [recovery evidence](../sampler/internal/sessionstore/recovery.go).
  A generated accessor rename leaves these literal keys intact.
- **Workload labels.** The [controller label](../environments/reference/sandbox.go)
  `agentplane.allegedly.works/sandbox-uid` is read by the
  [launcher relay](../../cluster/cdk8s/agentplane/launcher_relay.py) and
  [app console](../app/internal/sandboxes/console.go). Existing workloads can outlive
  a rollout. The [Langfuse settings](../app/frontend/observability/langfuse_search.ts)
  instead select the acting Identity UID.
- **Database.** The [Dispatcher baseline](../session_dispatcher/migrations/dispatcher/00056_baseline.sql)
  stores `sandbox_uid` in `session`, `dispatch`, `deleted_sandbox`, `sandbox_activity_watch`,
  `wake_attempt` and `service_wake_attempt`. The `mailbox_entry` view exposes
  `mailbox_delivery.sender_sandbox_uid`; include its insert trigger. Environment
  records also use the column on [environment_volume](../environments/internal/sqlcdb/volumes.sql)
  and [sandbox_child_create](../environments/internal/sqlcdb/children.sql).
  Use new migrations that allow mixed replicas. Preserve wake uniqueness and
  teardown checks throughout the transition.

This inventory covers checked-in consumers. It cannot establish which spellings
external clients still send or which historical payloads are retained.
