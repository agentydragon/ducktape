# Runbook: driving Codex worker agents from a Claude Code orchestrator

[August trials](README.md) used Codex CLI 0.150.1. See the
[worker skill](../../../skills/claude_codex_workers/references/app_server_and_steering.md)
for app-server steering and monitoring.

## Worker state and authority

- The [turn helper](scripts/codex_turn.sh) writes `config.toml` only if
  missing. Its defaults include `approval_policy = "never"` and
  `sandbox_mode = "danger-full-access"`. Use an authorized, isolated
  environment with a scoped LiteLLM key. The helper accepts
  `LITELLM_API_KEY` or `LITELLM_KEY_FILE`.
- Keep the same worktree and `CODEX_FLEET_HOME` across turns. Use a
  home outside `/tmp` for PATH helpers. When reusing a home, check its
  model before launch. The GPT-5.6 routes used in August are retired.
  The script's GPT-6 Luna default was outside that trial.
- A replacement web VM can lose files, processes and in-memory handles.
  Checkpoint authorized work to durable storage with its branch, thread
  ID and result. Resume also needs the worker's on-disk history. A monitor
  gives progress notifications without guaranteeing VM lifetime.

## Recipe A — turn-based back-and-forth (`scripts/codex_turn.sh`)

```bash
# turn 1 (new session) — prints "THREAD=<uuid>" then the worker's reply
scripts/codex_turn.sh /path/to/workdir new 'Write calc.py with add(a,b). Print T1_OK.'
# turn 2 (resume) — worker remembers turn 1's files
scripts/codex_turn.sh /path/to/workdir <THREAD-from-turn-1> 'Add multiply() to the SAME calc.py. Print RESULT=<add(2,3)>'
```

The second turn appended to the file and printed `RESULT=5`. The script
puts exec flags before `resume` and redirects stdin from `/dev/null` to
prevent a noninteractive hang. It suppresses the CLI exit status and
prints the last message it finds. Verify the artifact independently.
`THREAD=None` or `(no final message)` indicates missing output.

## Running the fleet as cluster pods

Historical transport review, 2026-08-29. The local resume test ran live.
The Pod comparison used source and manifests at the time.

### Which codex interface survives a pod boundary

| Codex 0.150.1     | Transport and recovery                                                                                              |
| ----------------- | ------------------------------------------------------------------------------------------------------------------- |
| `exec` / `resume` | One shot per turn, disk resume verified. No mid-turn steering.                                                      |
| `app-server`      | WebSocket or stdio. Supports `turn/steer` and `turn/interrupt`. Disk recovery with `thread/resume` unverified here. |
| `mcp-server`      | Deprecated, stdio only. `codex-reply` used an in-memory thread map.                                                 |

In `rust-v0.150.1`, see `codex-rs/cli/src/main.rs` and
`mcp-server/src/lib.rs` for transports. The MCP `codex` tool required
`prompt` and accepted optional `cwd`, `model`, `approval-policy`
(`on-request` or `never`), `sandbox` and a `config` map for
`model_reasoning_effort`. For `codex-reply` (`threadId`, `prompt`),
see `mcp-server/src/message_processor.rs` and `core/src/thread_manager.rs`.

### Retired Haku transports

- `haku/runner` launched `codex app-server --listen stdio://` in
  `haku-runtime-sandbox` and relayed NDJSON over an outbound WebSocket
  with replay on reconnect. [#5992](https://github.com/agentydragon/ducktape/pull/5992)
  removed that chat runtime.
- The separate Console Sandbox MCP provisioned a state Pod, ran Bash and
  disposed it. The Pod lacked the CLI tools and model credentials. It could
  reach LiteLLM (401) and GitHub (200), while public OpenAI CONNECT failed
  (502). [Buffered exec](https://github.com/agentydragon/ducktape/blob/ca7333002/haku/x/sandbox_mcp/kubernetes_client.py)
  had no stdin and a five-minute / 100 KB cap. It could not sustain a live
  stdio channel.
- [#8620](https://github.com/agentydragon/ducktape/pull/8620) and
  [#8621](https://github.com/agentydragon/ducktape/pull/8621) retired the
  MCP path. The proposed worker key, template and warm pool went with it.
  For current access semantics see [Agentplane grants](../../../agentplane/policy/SPEC.md#grants).
