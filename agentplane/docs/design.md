# Agentplane design decisions

Choices a competent author would reopen, with the constraint that decided each.

## Superseded: central Codex app-server

Idea: run upstream `codex app-server` in the control plane, with only `codex exec-server` in each
Sandbox (`environment/add`, `thread/start.environments`). The operator accepted the
[central sampler](../sampler/README.md) instead (2026-10-27).

**Why superseded.** Running the harness from our own code gives freedom to choose how things work
(metrics, failure semantics, attribution, and the like) instead of adapting to upstream `codex app-server`.
On 2026-11-16 Codex in containers was "not super important": our own code can call Codex's backend API.
The Codex harness itself runs only inside Sandboxes. The sampler hosts only Codex's pinned code-mode
JavaScript host, never the app-server.

What the sampler gains over any harness in the Sandbox: no sampling authority there (no LLM ingress
grant), conversation state out of the agent's reach, memory retrieval and policy chosen by Agentplane
(for Codex, `turn/start.additionalContext`, hooks and approvals on the harness host).

**Costs of the upstream route** (never built; the spike was a subprocess exec-server with a recording
WebSocket relay, passing on RBE 2026-10-27, deleted in #13426, recover from `582a2e3eb3`):

- **No registration path.** The exec-server registers through a Noise relay to OpenAI's environment
  registry or, in direct mode, AWS SigV4 ([README][es-readme]). Neither fits runners' private mTLS
  gRPC servers. It needs a new per-Sandbox byte tunnel and bearer (Gateway WebSocket endpoint over a
  new runner RPC to the loopback exec-server); the current connection supplies none.
- **No home for the harness.** One shared app-server: one exit fails every hosted Session's turn, and
  owners share `CODEX_HOME`, configuration and memories (Phase 2 consolidates every eligible thread
  into one workspace, [README][mem-readme]). One harness Pod per Sandbox: today's failure scope,
  nothing shared. Keeping the journal in an in-Sandbox Runner sends conversation content through the
  Sandbox again.
- **Executor loss is not a failure signal.** An exec-server restart loses running processes and Codex
  does not replay them. A yielded `exec_command` returns buffered output and a non-null `session_id`,
  and its `commandExecution` item can say `completed` with no observed exit, so a non-zero-exit
  check is not loss evidence. The spike needed a host policy: on `environment/status=disconnected`,
  write an `effects=unknown` receipt outside the executor and `turn/interrupt`. Exactly-once shell
  effects cannot be inferred from a missing receipt.
- **Latency and attribution.** Every nested call and filesystem probe is a cluster round trip.
  Ingress attributes spend to the calling Pod, which would be the harness; a per-Session token through
  a per-thread model provider (`model_providers.*.http_headers`, `thread/start.config`) was unverified.
- **Host-side features to place.** stdio MCP servers need an explicit `environment_id`; per-turn git
  metadata is lost; Codex memories read `CODEX_HOME`, so a shared app-server must turn them off.

Not measured: separate Pod/VM failure domains, a real executor fence, authenticated Gateway routing,
executor LLM egress denial, nested-call latency.

**Upstream facts that outlive the decision** (`rust-v0.162.1`, the scripted-test pin):

- `environment/add`, `thread/start.environments` (sticky) and `turn/start.environments` (overrides
  that turn and later) are experimental API ([environment.rs][env-add], [thread.rs][thread-env],
  [turn.rs][turn-env]). With `CODEX_EXEC_SERVER_URL` set, as the Runner sets it in isolated mode,
  the local environment is not offered ([environment_provider.rs][no-local]); sub-agents inherit
  their parent's environments. This does not establish arbitrary detach/rebind or environment-free
  operation; the [Session runtime model](../plans/session_runtime_model.md) uses it as input.
- Shell, `apply_patch`, `view_image` and the project AGENTS.md chain go to the selected environment
  through exec-server RPCs (`process/*`, `fs/*`). Per-turn git metadata runs on the host.
- Current GPT-6 catalog entries are `code_mode_only`: the model sees `exec` and `wait`, and a cell's
  control flow runs in the app-server's code-mode host, with each nested `tools.*` call returning to
  its tool router. Moving the harness would not close `CODEX_CODE_MODE_CELLS`: no app-server item
  exists for a cell.
- **AGENTS.md:** Codex loads `$CODEX_HOME/AGENTS.md` from the host, then the chain from the project
  root down to the turn's cwd through the environment filesystem ([agents_md.rs][agents-fs]), under one
  32 KiB budget. It does not follow where the agent reads. The cwd is a thread setting only the client
  changes ([thread.rs][cwd-thread]); the Runner sends the Session spec's cwd once at `thread/start`
  and a spec never changes. The chain is re-read only when environment selection or project trust
  changes, so a mid-thread AGENTS.md edit is not picked up. Claude Code instead attaches nested
  `CLAUDE.md` files when the Read tool opens a file. A Codex `PostToolUse` hook could attach nested
  AGENTS.md files; whether it fires for calls nested in a cell is unverified.

[es-readme]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/exec-server/README.md#remote-connections
[mem-readme]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/memories/README.md#phase-2-global-consolidation
[env-add]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/environment.rs#L38-L53
[thread-env]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/thread.rs#L136-L144
[turn-env]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/turn.rs#L211-L218
[no-local]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/exec-server/src/environment_provider.rs#L92-L104
[agents-fs]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/agents_md.rs#L58-L82
[cwd-thread]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/thread.rs#L81
