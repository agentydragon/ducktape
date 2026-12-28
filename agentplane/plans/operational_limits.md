# Agentplane operational limits

Use this checklist to review settings that require a rebuild to change. The values below are a
snapshot of enforcement sites, including hard ceilings on otherwise configurable settings.
When closing an item, link the deployed setting or record why the value should stay fixed.
Check the [settings guidance](../AGENTS.md#settings) for validation and rollout requirements.

## Capacity and timeouts

Start with limits that queue or reject requests. For example, a full HTTP forwarding pool can
return a 502 even when the model provider has spare capacity.

- [x] [Runtime executor connections](../env/config.proto): [#28609](https://github.com/agentydragon/ducktape/pull/28609) added `environment.executor.max_open_connections` for both adapters and raised the default from 8 to 32. The call budget below applies separately to each connection.
- [ ] [HTTP forwarding](../llm_ingress/internal/server/server.go): 100 HTTP slots. After 5 s waiting for a slot, ingress returns **502**. WebSocket capacity has its own setting; the wait is shared. Dial/TLS 5 s, blocked write 60 s, idle connections 100 total / 20 per host.
- [ ] [Dispatcher wake](../controlplane/session_dispatcher/internal/store/store.go): 10 distinct wake generations per authenticated caller per minute across replicas. Further attempts wait. Same-generation retries are free. Wake deadline 10 min.
- [ ] [Native](../env/runtime/execution/typedproxy/proxy.go) and [Codex](../env/runtime/execution/adapter/sessions.go): 64 outstanding calls **per connection**. Call 65 gets `ResourceExhausted`. Stream send timeout 10 s. Codex also has a 20 s dial, 4 queued notifications and 1 MiB frames.
- [ ] [Database pools](../controlplane/process.go) (open / idle): Control plane 8/4, [Actions](../action_service/cmd/main.go) 6/4, [MCP edge](../mcp_edge/cmd/main.go) 6/4, [app](../app/internal/server/runtime.go) 16/8. [Egress](../egress/internal/database/database.go) 2 open, 2 s operation timeout.
- [ ] [Action worker](../action_service/internal/worker/worker.go): Lease 30 s, sweep 5 s, heartbeat 10 s, unhealthy after 45 s, drain 20 s, stop 5 s. Production passes `DefaultTiming()`. Tune together to avoid premature lease expiry.
- [ ] [Egress decisions](../egress/internal/history/changes.go): Queue 2,048 notifications, 16 per subscriber. Overflow ends the stream and requires a fresh snapshot. 7,000-byte notification ceiling accounts for PostgreSQL’s payload limit.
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
