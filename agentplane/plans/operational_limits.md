# Agentplane operational limits

## Burndown

**17 of 17 capacity and timeout groups have settings on `devel`** (previously 7).
Four of six API, storage and client groups have settings on `devel`. Count each checklist row once,
even if it covers multiple fields. A check means the settings merged. Track rollout
and remaining fixed constraints separately.

| Milestone                                                                      | Groups added | Capacity groups remaining |
| ------------------------------------------------------------------------------ | -----------: | ------------------------: |
| Executor connections, ingress, wake, calls, pools, workers and decision queues |            7 |                        10 |
| Controller, upstream pools, credential refresh and Runtime startup             |            4 |                         6 |
| Executor transport, egress database, gateway, sampler, MCP and watches         |            6 |                         0 |

**Rollout check (2026-12-28):** Staging images and ConfigMaps included the six service
watch deadlines, History follow budgets, and egress, gateway, sampler, MCP and operator
settings. Both Sessions and the frontend ran images with configurable dispatcher worksets.
Check the running image revision against each merge and verify the mounted settings
before retiring compatibility defaults. For example, [#28640](https://github.com/agentydragon/ducktape/pull/28640) removed the earlier ingress,
database pool, wake, worker and decision queue fallbacks after their rollout.

Runtime is a separate rollout. The optional transport and deadline blocks stay absent
until both current and rollback images can read them. Verify a fresh Pod and VM before
enabling overrides. See the [settings guidance](../AGENTS.md#settings).

[Executor metrics](https://github.com/agentydragon/ducktape/pull/28675) cover active slots,
capacity and rejected opens for native and Codex. Runtime metric export is opt-in.

## Capacity and timeouts

Start with limits that queue or reject requests. For example, a full HTTP forwarding pool can
return a 502 even when the model provider has spare capacity.

- [x] [Runtime executor connections](../env/config.proto): [#28609](https://github.com/agentydragon/ducktape/pull/28609) added `environment.executor.max_open_connections` for both adapters and raised the default from 8 to 32. The call budget below applies separately to each connection.
- [x] [HTTP forwarding](../llm_ingress/config.proto): [#28612](https://github.com/agentydragon/ducktape/pull/28612) added `forwarding`. Staging uses 100 HTTP slots, a 5 s wait shared with WebSocket admission, 5 s dial and TLS timeouts, 60 s blocked writes and 100 idle connections (20 per host).
- [x] [Dispatcher wake](../controlplane/session_dispatcher/config.proto): [#28625](https://github.com/agentydragon/ducktape/pull/28625) added `wake_budget`. Staging allows 10 distinct wake generations per caller per minute across replicas, with a 10 min deadline.
- [x] [Executor calls](../env/config.proto): [#28626](https://github.com/agentydragon/ducktape/pull/28626) added `environment.executor.max_outstanding_calls_per_connection` for native and Codex (default 64).
- [x] [Database pools](../proto/database_pool.proto): [#28616](https://github.com/agentydragon/ducktape/pull/28616) added `max_open` and `max_idle` for nine serving pools, including separate read, fold and ingress pools in History.
- [x] [Action worker](../action_service/config.proto): [#28627](https://github.com/agentydragon/ducktape/pull/28627) added `worker_timing` for the lease, sweep, heartbeat, health timeout, drain and stop windows.
- [x] [Egress decisions](../egress/config.proto): [#28628](https://github.com/agentydragon/ducktape/pull/28628) added `decision_watch_queues` for the listener (2,048), subject subscriber (16) and watch subscriber (16).
- [x] [Executor transport](../env/config.proto): [#28652](https://github.com/agentydragon/ducktape/pull/28652) added `environment.executor.transport`. Native and Codex sends default to 10 s, Codex dial to 20 s and its notification queue to 4.
- [x] [Egress database](../egress/config.proto): [#28655](https://github.com/agentydragon/ducktape/pull/28655) added `database_operation_timeout` (2 s, including pool waits) and `pgcancel_worker_limit` (32, with 8 workers configured).
- [x] [Egress upstreams](../egress/config.proto): [#28637](https://github.com/agentydragon/ducktape/pull/28637) added `upstream_pools` (256 pools, 4 idle connections each, 90 s idle expiry, 10 s handshake). Evicts idle pools rather than rejecting the 257th upstream.
- [x] [Runtime startup and supervision](../env/config.proto): [#28639](https://github.com/agentydragon/ducktape/pull/28639) added `environment.deadlines`. Defaults: session startup 90 s, command startup 30 s, command message 5 s, fencing 90 s.
- [x] [Environment controller](../controlplane/environments/config.proto): [#28636](https://github.com/agentydragon/ducktape/pull/28636) added `runtime_watch_heartbeat_timeout` and `quiesce_timeout` (30 s each).
- [x] [Action linkage](../action_service/config.proto): [#28638](https://github.com/agentydragon/ducktape/pull/28638) added `linkage_timing` for the refresh claim and sweep (30 s), retry range (30 s–15 min), discovery (10 s) and token request (15 s).
- [x] [Watch writes](../controlplane/session_dispatcher/config.proto): [#28661](https://github.com/agentydragon/ducktape/pull/28661) added `watch_write_timeout` (5 s) to dispatcher, environments, Actions, egress admin, MCP connections and policy. Runtime uses `deadlines.session_watch_write_timeout` (10 s).
- [x] [Runtime gateway](../controlplane/environments/config.proto): [#28656](https://github.com/agentydragon/ducktape/pull/28656) added `http_read_header_timeout` (10 s), `shutdown_timeout` (5 s) and `environments_min_connect_timeout` (20 s).
- [x] [MCP fetches](../mcp_edge/config.proto): [#28658](https://github.com/agentydragon/ducktape/pull/28658) added `client_metadata_timeout`, `upstream_timeout` and [operator](../identity/operator/config.proto) `jwks_timeout` (10 s each).
- [x] [Sampler](../sampler/config.proto): [#28657](https://github.com/agentydragon/ducktape/pull/28657) added `buffer_limits` for the Code Mode journal queue (256 events) and content working set (1 MiB / 1,024 entries).

### Remaining fixed constraints

- [Runtime](../env/runtime/supervision/command_socket.go): 1 MiB each for Codex frames and command start messages.
- [Egress notifications](../egress/internal/history/changes.go): 7,000 bytes to stay under PostgreSQL’s limit.
- [Environment controller](../controlplane/environments/lifecycle/policy.go): 5 lifecycle patch attempts, host resource batches of 100 and 4 MiB Prometheus replies.
- [Action discovery](../action_service/internal/linkage/refresh.go): 1 MiB metadata. [MCP client documents](../mcp_edge/internal/authserver/clients.go): 5 KiB.
- [Sampler](../sampler/internal/codemode/session.go): 64 MiB Code Mode frames and store batches of 256.

## API, storage and client constraints

Check readers and writers together before changing these bounds. A page size may be safe to tune
independently, while a stored block size can affect whether older readers can load new data.

- [x] [Dispatcher workset](../controlplane/session_dispatcher/internal/store/dispatch_workset.go): [#28676](https://github.com/agentydragon/ducktape/pull/28676) added `dispatch_limits` for 1,024 active commands, 20 per recent category and 1,000 IDs per filter. Upgrade clients before lowering the filter limit.
- [x] [History follow](../history_service/internal/storage/follow.go): [#28674](https://github.com/agentydragon/ducktape/pull/28674) added `follow_limits` (128 entries, 128 settlements and 1 MiB). One oversized entry can advance the cursor. Other fixed limits: body read 4 MiB, view body budget ceiling 256 KiB, evidence, summary and thread entity pages 200 each.
- [ ] [Journal blocks](../journal/eventblock/block.go): [#28699](https://github.com/agentydragon/ducktape/pull/28699) proposes separate `read_limits` and `write_limits` within 8 MiB decoded and 256 entries. Lower writes first and verify retained blocks fit before restricting reads.
- [x] [Sampler tools](../sampler/internal/executor/unified_exec.go): [#28686](https://github.com/agentydragon/ducktape/pull/28686) added `tool_budgets` for foreground waits (30 s), empty polls (300 s), [raw image files](../sampler/internal/executor/view_image.go) (32 MiB) and [encoded prompt images](../sampler/internal/promptimage/image_preparation.go) (1 GiB).
- [x] [App](../app/internal/httpapi/sessions/spec.go): [#28685](https://github.com/agentydragon/ducktape/pull/28685) added `thread_page_size` (200 per watch fetch) and `notice_page_size` (100 per response). Fixed limits: setup script 65,536 characters, trace payload 1 MiB.
- [ ] [Frontend](../frontend/sessions/commands/dispatch_workset.ts): Initial workset and catch-up 60 s, receipt lookup 15 s. Dispatch batch 16, 128 local commands retained, 1,000 IDs per initial watch filter; sandbox console 200,000 characters.
