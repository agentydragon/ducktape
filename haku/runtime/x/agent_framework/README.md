# Haku · Microsoft Agent Framework prototype

[Runtime C](../../../plans/runtime_options.md#runtime-c--provider-agnostic-self-hosted-loop)
· [Deployment decisions](PLAN.md) · [Current web home](../../claude_web_env/README.md)

[Targets](BUILD.bazel) and [settings](config.py) (`HAKU_*`).
No worker image or cluster deployment here.

- [`:scan`](main.py) runs once. [`:serve`](supervisor.py) bootstraps once
  per process and serializes wakes on one warm `AgentSession`. The timer
  coalesces ticks (`HAKU_WAKE_INTERVAL_SECONDS=0` disables it).
  `GET /healthz` checks liveness. **`POST /wake` has no handler authentication**,
  returns the scan text and logs up to 500 characters.
- [Bootstrap](bootstrap.py) uses `pygit2` and optional `~/.netrc`.
  Omit a repo URL only for a preseeded checkout. **Refresh resets existing
  clones to origin.** Use disposable checkouts. Ducktape supplies context.
  `haku-state` holds instructions, memory and `memory/procedures/run.md`.
- [`run_command`](agent.py) runs locally in the state checkout and returns
  the last 20,000 characters of combined output. Leave `HAKU_CONSOLE_TOKEN`
  unset. It selects the [retired Console MCP endpoint](../../../docs/security.md#retired-console-sandbox-mcp).
  The prototype passes bearer headers via the transport’s `http_client`.
- LiteLLM routes `HAKU_MODEL`. Summaries use `HAKU_SUMMARIZE_MODEL` if set.
  `SummarizationStrategy` keeps the instruction prefix and summarizes old
  groups past `HAKU_SUMMARIZE_TARGET_COUNT` + `HAKU_SUMMARIZE_THRESHOLD`.
- With `HAKU_REDIS_URL`, `RedisHistoryProvider` uses legacy lists keyed by
  `HAKU_SESSION_ID`, bounded by `HAKU_REDIS_MAX_MESSAGES`. Otherwise history
  stays in process. Durable memory belongs in `haku-state`.

```bash
bbr test //haku/runtime/x/agent_framework:{test_agent,test_bootstrap}
```
