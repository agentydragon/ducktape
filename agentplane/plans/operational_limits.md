# Agentplane operational limits

Use this checklist to review settings that require a rebuild to change. The values below are a
snapshot of enforcement sites, including hard ceilings on otherwise configurable settings.
When closing an item, link the deployed setting or record why the value should stay fixed.
Check the [settings guidance](../AGENTS.md#settings) for validation and rollout requirements.

## Capacity and timeouts

Start with limits that queue or reject requests. For example, a full HTTP forwarding pool can
return a 502 even when the model provider has spare capacity.

- [x] [Runtime executor connections](../env/config.proto): [#28609](https://github.com/agentydragon/ducktape/pull/28609) added `environment.executor.max_open_connections` for both adapters and raised the default from 8 to 32. The call budget below applies separately to each connection.
- [x] [HTTP forwarding](../llm_ingress/config.proto): [#28612](https://github.com/agentydragon/ducktape/pull/28612) added `forwarding`. Staging uses 100 HTTP slots, a 5 s wait shared with WebSocket admission, 5 s dial and TLS timeouts, 60 s blocked writes and 100 idle connections (20 per host).
- [x] [Dispatcher wake](../controlplane/session_dispatcher/config.proto): [#28625](https://github.com/agentydragon/ducktape/pull/28625) added `wake_budget`. Staging allows 10 distinct wake generations per caller per minute across replicas, with a 10 min deadline.
- [x] [Executor calls](../env/config.proto): [#28626](https://github.com/agentydragon/ducktape/pull/28626) added `environment.executor.max_outstanding_calls_per_connection` for native and Codex (default 64).
- [x] [Database pools](https://github.com/agentydragon/ducktape/blob/4f8cd6feb8e6d6147563a459e28cf9abdc4889f3/agentplane/proto/database_pool.proto): [#28616](https://github.com/agentydragon/ducktape/pull/28616) added `max_open` and `max_idle` for nine serving pools, including separate read, fold and ingress pools in History.
- [x] [Action worker](../action_service/config.proto): [#28627](https://github.com/agentydragon/ducktape/pull/28627) added `worker_timing` for the lease, sweep, heartbeat, health timeout, drain and stop windows.
- [x] [Egress decisions](../egress/config.proto): [#28628](https://github.com/agentydragon/ducktape/pull/28628) added `decision_watch_queues` for the listener (2,048), subject subscriber (16) and watch subscriber (16).
- [ ] [Native](../env/runtime/execution/typedproxy/proxy.go) and [Codex](../env/runtime/execution/adapter/sessions.go): Stream send timeout 10 s. Codex also has a 20 s dial, 4 queued notifications and 1 MiB frames.
- [ ] [Egress database](../egress/internal/database/database.go): 2 s operation timeout. [Decision notifications](../egress/internal/history/changes.go) cap payloads at 7,000 bytes to stay below PostgreSQL’s limit.
- [ ] [Egress upstreams](../egress/internal/proxy/upstreams.go): 256 cached upstream pools, 4 idle connections each, 90 s idle expiry, 10 s handshake. Evicts idle pools rather than rejecting the 257th upstream. [Cancel workers](../egress/internal/pgcancel/bus.go) capped at 32.
- [ ] [Runtime startup](../env/runtime/internal/coordinator/serve.go) and [supervision](../env/runtime/supervision/command_socket.go): Session startup 90 s, command startup 30 s, command message 5 s, start message 1 MiB, command fencing 90 s.
- [ ] [Environment controller](../controlplane/environments/internal/runtimecontrol/observer.go): Runtime watch heartbeat 30 s; [quiesce](../controlplane/environments/internal/runtimecontrol/quiescer.go) 30 s; [lifecycle patch](../controlplane/environments/lifecycle/policy.go) 5 attempts. Host resource batch 100, Prometheus reply 4 MiB.
- [ ] [Action linkage](../action_service/internal/linkage/refresh.go): Refresh claim and sweep 30 s, exponential retry 30 s–15 min. Discovery 10 s / 1 MiB metadata, token request 15 s.
- [ ] [Watch writes](../controlplane/session_dispatcher/dispatcher/watch.go): 5 s in dispatcher, environments, Actions, egress admin, MCP connections and policy; 10 s in Runtime session watch.
- [ ] [Runtime gateway](../runtime_gateway/server.go): Probe/metrics header read 10 s, shutdown 5 s, gRPC minimum connect timeout 20 s.
- [ ] [MCP client documents](../mcp_edge/internal/authserver/clients.go): 5 KiB and 10 s; upstream timeout 10 s. [Identity verifier](../identity/operator/verifier.go) key fetch 10 s.
- [ ] [Sampler Code Mode](../sampler/internal/codemode/session.go): Frame 64 MiB, journal channel 256 events. [Content working set](../sampler/internal/sessionstore/internal/contentdb/working_set.go) 1 MiB / 1,024 entries, store batches 256.

## API, storage and client constraints

Check readers and writers together before changing these bounds. A page size may be safe to tune
independently, while a stored block size can affect whether older readers can load new data.

- [ ] [Dispatcher workset](../controlplane/session_dispatcher/internal/store/dispatch_workset.go): Reports 1,024 active and 20 per recent category, with more-available flags. Watch filter 1,000 commands. These bound visibility, not execution.
- [ ] [History](../history_service/internal/storage/follow.go): Follow batches 128 entries / 128 settlements, 1 MiB with a single oversized entry allowed. Body read 4 MiB, view body budget ceiling 256 KiB. Evidence, summaries and thread entity pages 200 each.
- [ ] [Journal blocks](../journal/eventblock/block.go): 8 MiB / 256 entries.
- [ ] [Sampler tools](../sampler/internal/executor/unified_exec.go): Yield ceilings 30 s foreground / 300 s background. [View image](../sampler/internal/executor/view_image.go) 32 MiB, [prompt image input](../sampler/internal/promptimage/image_preparation.go) 1 GiB.
- [ ] [App](../app/internal/httpapi/sessions/spec.go): Setup script 65,536 characters, thread page 200, notice page 100, trace payload 1 MiB.
- [ ] [Frontend](../frontend/sessions/dispatch_workset.ts): Initial workset and catch-up 60 s, receipt lookup 15 s. Dispatch batch 16, 128 local commands retained, 1,000 commands watched; sandbox console 200,000 characters.
