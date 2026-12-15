# Codex worker reference: interfaces, app-server steering, effort, gotchas

Paved 2026-08-28 against `codex-cli 0.150.1`. Every command and shape here was executed, not read
from docs, except where marked. Helper scripts live in `scripts/` in the skill directory (commands below run from there). They configure workers for the
cluster LiteLLM gateway (`LITELLM_API_KEY`, `CODEX_FLEET_HOME`) and default to
`chatgpt-sub/oai-responses/gpt-6-luna`; GPT-6 behavior has not been revalidated, and existing
`CODEX_FLEET_HOME/config.toml` files are not rewritten (update the model or use a fresh home).
The skill's own `codex exec` recipe uses the owner's login and needs none of that.

## The one constraint everything follows from

A Codex worker is a subprocess. **It cannot push a message into the orchestrator's (Claude Code's)
process.** The orchestrator only regains control on one of: a user message, a **background Bash task
exiting**, a **`Monitor` stdout line**, a scheduled trigger, or a PR webhook. So every "hear from the
worker" below is a background-task exit or a `Monitor` line. "Send to the worker" is a
launch prompt, a `resume`, or (app-server) a `turn/start` / `turn/steer`.

| Need                                         | Send to worker                                            | Hear back                                          |
| -------------------------------------------- | --------------------------------------------------------- | -------------------------------------------------- |
| One task, wait for the answer                | `codex exec` (blocking Bash)                              | tool returns when it exits                         |
| Multi-turn with memory                       | `codex exec` then `codex exec resume <id>`                | blocking, per turn                                 |
| Long task, don't block                       | `codex exec` under **Bash `run_in_background`**           | one task-notification on exit                      |
| Live progress / mid-run events               | `codex exec --json` piped to a filter under **`Monitor`** | one notification per milestone                     |
| Mid-turn back-and-forth, abort, many threads | **`codex app-server`** JSON-RPC                           | notifications via the driver's stdout (Monitor it) |

## Three interfaces, when to reach for each

1. **`codex exec` / `codex exec resume`** — turn-based, synchronous, has session memory. The default.
   Simple and robust; the orchestrator drives every turn. Cannot steer or abort mid-turn.
2. **`codex app-server`** — one long-lived process serving **multiple threads**, with **`turn/steer`**
   (inject mid-turn), **`turn/interrupt`** (abort), and **server→client approval requests**. The only
   interface with true mid-turn back-and-forth; heaviest to drive. Transport is `--listen <url>`:
   `stdio://` (what we drove, and what the since-removed `haku/runner` used) **or a network websocket URL** — the latter
   is the one that survives a pod boundary (Ducktape `devinfra/debug/agent_fleet/codex_orchestration_runbook.md` § Running the fleet as cluster pods).
3. **`codex mcp-server`** — Codex exposed as MCP tools (`codex`, `codex-reply`). **A dead end for a
   durable fleet**, read from source at `rust-v0.150.1` (not run): it is **stdio-only, deprecated at
   0.150.1**, and its `codex-reply` resolves the thread from an **in-memory map** — a server restart
   loses the session even though the rollout is on disk. Use `app-server` (mid-turn) or `exec`/`resume`
   (durable) instead. Details + tool schemas in Ducktape `devinfra/debug/agent_fleet/codex_orchestration_runbook.md` § Running the fleet as cluster pods.

## App-server bidirectional loop (`scripts/codex_appserver.py`)

`AppServer` (in that file) is a reusable driver: spawns `codex app-server`, does the handshake, and
exposes `request()`, `notify()`, auto-answers approval requests, and streams notifications. Modes:

```bash
python3 scripts/codex_appserver.py basic      # init → thread/start → turn/start → turn/completed
python3 scripts/codex_appserver.py steer      # inject a new requirement mid-turn
python3 scripts/codex_appserver.py interrupt  # abort a running turn
python3 scripts/codex_appserver.py multi      # two independent threads on one connection
python3 scripts/codex_appserver.py effort     # change reasoning effort mid-session (see below)
```

All four verified live:

- **basic**: streamed `thread/started → turn/started → item/completed(userMessage, reasoning,
fileChange, <final text>) → turn/completed`; the file was created.
- **steer**: sent `turn/steer` (with `expectedTurnId` = the active turn) ~1.5 s into a 3-file task;
  the worker's own reasoning mid-turn said "…I'll now create STEERED.txt with the requested word" and
  `STEERED.txt` = `QUACK`. Real mid-turn back-and-forth.
- **interrupt**: `turn/interrupt {threadId,turnId}` → the turn ended `status=interrupted`, the slow
  work never finished.
- **multi**: two `thread/start`s on one connection, each turn writing in its own cwd; both files
  landed. (Run sequentially here; the connection also supports interleaving turns across threads.)

### Protocol facts for 0.150.1 (from `codex app-server generate-json-schema --out DIR`)

- **Framing**: newline-delimited JSON objects, one per line. No `Content-Length` headers, and the
  `jsonrpc` field is omitted.
- **Handshake**: `initialize {clientInfo:{name,version}, capabilities:{}}` → result
  `{userAgent, codexHome, …}`; then the `initialized` notification (no params).
- **Client→server** (the useful ones): `thread/start`, `thread/resume`, `thread/fork`, `thread/list`,
  `turn/start`, `turn/steer`, `turn/interrupt`, `thread/compact/start`, `review/start`.
- **Server→client requests** (must be answered or the turn blocks): `execCommandApproval` (reply
  `{decision:"approved"}`), `item/commandExecution/requestApproval` (`{decision:"accept"}`),
  `applyPatchApproval` / `item/fileChange/requestApproval`. Setting `approvalPolicy:"never"` +
  `sandbox:"danger-full-access"` at `thread/start` means they never fire (unattended workers).
- **Notifications**: `thread/started`, `turn/started`, `turn/completed` (carries
  `status: completed|interrupted`), `turn/failed`, `item/started`, `item/completed`, and delta
  streams (`item/agentMessage/delta`, `item/reasoning/textDelta`, `item/commandExecution/outputDelta`).
- **ID nesting (bit us twice)**: the thread id is `result.thread.id`, the turn id is
  `result.turn.id` — **not** `result.threadId` / `result.turnId`. `turn/steer` and `turn/interrupt`
  take `threadId` + the turn id at top level.
- `input` is an array of `{"type":"text","text":"…"}`.

## Live progress via Monitor (`scripts/codex_stream_filter.py`)

Pipe a worker's `--json` through the filter under the orchestrator's `Monitor` tool; each milestone
line becomes a notification. The filter matches success **and** failure signatures (turn.failed,
item error) so a crash can't hide as silence.

```text
Monitor(command: 'codex exec --json ... </dev/null 2>/dev/null | python3 scripts/codex_stream_filter.py',
        persistent: false, timeout_ms: 180000)
```

## Reasoning effort (and changing it mid-session)

`reasoning_effort` (`low` | `medium` | `high` | `xhigh`) trades latency/cost for how hard the worker
thinks. Cheap fleet workers default to `low`; raise it for a hard subtask. Three places to set it,
verified against 0.150.1:

- **Per worker (static)** — `model_reasoning_effort = "high"` in `config.toml` (valid under
  `--strict-config`). The scripts read `CODEX_WORKER_EFFORT` (default `low`) into this.
- **Per `exec` invocation** — `codex exec -c model_reasoning_effort=high …` overrides the config for
  that run (and `codex exec -c model_reasoning_effort=high resume <sid> …` for a resumed session).
- **Per turn / mid-session (app-server)** — `turn/start` takes an `effort` field that "overrides the
  reasoning effort for this turn and subsequent turns." So effort is changeable **mid-session**: on
  one thread, turn 1 with `effort:"high"` and turn 2 with `effort:"low"` both complete (see
  `codex_appserver.py effort`). Observed: the per-turn override is accepted and turns complete; a
  visible change in reasoning depth was **not** measured on a trivial task (both emitted one
  reasoning item) — raise-and-measure on a real hard task before assuming a depth change.

## Gotchas (all found by paving, not by reading docs)

- **`codex exec` hangs on stdin** when stdin is not a TTY (it waits to append a `<stdin>` block).
  Always redirect `</dev/null` in a non-interactive driver.
- **`codex exec resume` flag order**: exec options (`--json`, `-C`, `--skip-git-repo-check`) must come
  **before** the `resume` subcommand: `codex exec --json -C DIR resume <SID> 'PROMPT'`. Putting `-C`
  after the session id fails with `error: unexpected argument '-C' found`.
- **`CODEX_HOME` must exist before `codex app-server` starts** — it exits with "CODEX_HOME points to
  …, but that path does not exist" otherwise. The driver `mkdir -p`s it and writes `config.toml`.
- **`CODEX_HOME` under `/tmp`** makes codex refuse to create PATH-alias helper binaries (a warning
  only; `exec`/`app-server` still work). Put it elsewhere for a real deployment.
- **Config keys**: `model_context_window` and `model_reasoning_effort` are **valid** codex config
  keys (pass `--strict-config`); **`model_max_output_tokens` is NOT** — `--strict-config` rejects it
  as an unknown field (non-strict codex silently ignores unknown keys, which is why a worker still
  runs with it set). Also: the `[model_providers.<x>]` block **requires a `name`** or strict-config
  errors "provider name must not be empty".
- **Model metadata warning**: workers on a gateway slug print "Model metadata not found → fallback".
  It **still fires with `model_context_window = 372000` set** (observed), so that key does not
  silence it and whether it changes codex's accounting is unverified. The warning is non-blocking:
  workers completed correctly throughout.

## Coordination patterns (higher level)

- **Fan-out**: N workers = N app-server threads (or N `codex exec` in N clones; not git worktrees, see
  `SKILL.md` § Launch). Keep one clone per worker so file edits don't collide (~8–10 concurrent is the practical ceiling).
- **Architect/worker**: orchestrator (Fable) writes a spec, worker (Luna) implements, orchestrator
  reviews the diff and either resumes with fixes or accepts. The single-writer rule: workers propose,
  one integrator commits.
- **Async mailbox** (when you want the _worker_ to initiate): worker writes messages to an outbox
  file; the orchestrator `Monitor`s that file (`tail -F outbox`), so each worker message wakes it; it
  replies by `resume`-ing the worker or (app-server) `turn/steer`. The mid-turn version of this is
  just `turn/steer` — already demonstrated.

## Not yet paved

- Concurrent (interleaved) turns across app-server threads were not stress-tested; threads were
  driven one at a time.
- The file-mailbox worker-initiated loop is sketched, not executed end-to-end (app-server `steer`
  covers the mid-turn case, which is the harder one).
