# Runbook: driving Codex worker agents from a Claude Code orchestrator

Paved 2026-08-28 against `codex-cli 0.150.1`, workers on `chatgpt/oai-responses/gpt-5.6-luna` via
the cluster LiteLLM gateway. Every command and shape here was executed, not read from docs. The
orchestration basics (the constraint every pattern follows from, app-server steering, effort,
gotchas, helper scripts) live in the `claude_codex_workers` skill:
`skills/claude_codex_workers/references/app_server_and_steering.md`.

Current helper scripts default to `chatgpt-sub/oai-responses/gpt-6-luna`; the GPT-5.6
routes used for the historical observations below are no longer served. Existing
`CODEX_FLEET_HOME/config.toml` files are not rewritten by the helpers: update the
model there or use a fresh home before running them. GPT-6 behavior has not been
revalidated by this route-removal change.

## Container liveness — don't lose workers to the idle reaper

The orchestrator here is a Claude Code **web** session, and its VM is reclaimed on inactivity:
per the docs, "Cloud sessions stop after a period of inactivity and the session's VM is reclaimed …
Reopen … to provision a **fresh VM** with your conversation history restored." No exact idle timeout
is published. The consequences are load-bearing for a fleet:

- **Survives for sure:** git-pushed commits and the conversation history (restored on reopen).
- **Dies for sure:** every running process — a long-lived `codex app-server` broker, backgrounded
  `codex exec` workers, and the in-memory thread/turn ids they hold. A fresh VM has no live
  processes, full stop.
- **Observed wiped:** filesystem state (uncommitted files, a scratchpad). Operator-reported
  2026-08-29: another cloud agent's environment was wiped after a container restart — consistent with
  the docs' "fresh VM" (disk re-cloned from git). So treat in-container files as **lost** across a
  restart/reclaim; **push anything that matters to git**. (This was earlier hedged as "maybe some
  paths persist"; the observation says don't count on it.)

Two ways to cope, and a fleet usually needs both:

1. **Stay active so the reaper never fires** (keep-alive within a window):
   - A **foreground** tool call keeps the turn active for its whole duration — inherently reap-proof
     while it runs. Safe for a bounded worker turn.
   - An armed **`Monitor`** (or a `run_in_background` Bash task) is tracked work that re-invokes the
     session on each event, so the session keeps working rather than sitting idle. This is the
     practical keep-alive for a live worker stream — **but** `Monitor` is capped at ≤1 h per arm, and
     "an armed Monitor prevents reclamation" is a reasoned expectation from the tool semantics, **not
     a documented guarantee**. Don't bet unrecoverable state on it; re-arm before the cap.
2. **Make the work survive a reclaim** (durability + recovery), which matters the moment a fleet runs
   longer than one active window:
   - **Checkpoint to durable storage, not container memory** — push worker branches/results to git,
     or keep task state in a store the next VM can re-read. Never hold the only copy of a thread id
     or a result in the orchestrator's RAM.
   - **Re-provisioning wakes** (`send_later` / a routine / a subscribed PR event) bring the session
     back as a _fresh_ VM — they are the recovery path, not a keep-alive. On wake, reconnect from the
     checkpoint.
   - **Run the workers outside the container.** In-container `codex app-server`/`exec` workers are the
     most exposed: a reclaim kills them and every unpersisted thread. The robust substrate is the
     cluster — provision workers as `SandboxClaim` pods (or run `codex app-server` on a pod) so they
     keep running across an orchestrator reclaim, and reconnect to them on the next wake. See
     `README.md` → "Launching workers" and its next-steps.

Liveness profile of each pattern below: foreground `exec` — safe while it runs. Background `exec` /
`Monitor` — safe while armed (bounded), checkpoint + re-arm for longer. In-container `app-server`
broker — **least durable**; keep it inside one active window or move it to a pod.

## Recipe A — turn-based back-and-forth (`scripts/codex_turn.sh`)

```bash
# turn 1 (new session) — prints "THREAD=<uuid>" then the worker's reply
scripts/codex_turn.sh /path/to/workdir new 'Write calc.py with add(a,b). Print T1_OK.'
# turn 2 (resume) — worker remembers turn 1's files
scripts/codex_turn.sh /path/to/workdir <THREAD-from-turn-1> 'Add multiply() to the SAME calc.py. Print RESULT=<add(2,3)>'
```

Verified: turn 2 appended to the same file and printed `RESULT=5`; independent check passed. The
script hides two gotchas (`</dev/null`, `resume` flag order; see the skill reference's Gotchas). For async, wrap the same call in a background Bash job and act on
the exit notification; for live progress, see the skill's Monitoring section.

## Running the fleet as cluster pods (design, dug 2026-08-29)

The container-liveness section's durable answer is "run workers as pods." Two investigations (cluster
wiring; codex source at tag `rust-v0.150.1`) pin down what that takes. **Read from source / manifests,
not run live** — treat as design, not a paved procedure.

### Which codex interface survives a pod boundary

| Interface               | Transport                          | Mid-turn steer                          | Durable across a process restart                                 | Current Haku access                                           |
| ----------------------- | ---------------------------------- | --------------------------------------- | ---------------------------------------------------------------- | ------------------------------------------------------------- |
| `codex exec` / `resume` | one-shot                           | no                                      | **yes** — resumes from `CODEX_HOME` on disk (Recipe A, verified) | former Haku MCP path retired; Agentplane Actions are separate |
| `codex app-server`      | websocket, or `stdio://`           | **yes** (`turn/steer`,`turn/interrupt`) | `thread/resume` exists (disk-resume not re-verified)             | no current Haku runner; needs a network path                  |
| `codex mcp-server`      | **stdio only, deprecated 0.150.1** | no                                      | **no** — `codex-reply` resolves the thread from an in-memory map | dead end                                                      |

codex source (`rust-v0.150.1`): mcp-server is stdio-only and prints a deprecation warning
(`codex-rs/cli/src/main.rs`, `mcp-server/src/lib.rs`); the network `--listen` transport lives in the
separate `app-server` crate; `codex-reply`'s in-memory-only resolve is
`mcp-server/src/message_processor.rs` → `core/src/thread_manager.rs`. Its two tools: **`codex`** (`prompt`
required; optional `cwd`, `model`, `approval-policy` ∈ {`on-request`,`never`}, `sandbox`, and a generic
`config` map — reasoning effort rides there as `config:{model_reasoning_effort}`, no dedicated field) and
**`codex-reply`** (continue by `threadId` + `prompt`). **Net: mcp-server is out; `app-server` is the
live/mid-turn path; `exec`/`resume` is the genuinely-durable turn-based path.**

### The cluster ran codex app-server in a pod (removed in #5992)

`haku/runner`'s codex harness (`haku-runtime-sandbox` ns) spawned `codex app-server --listen stdio://`,
held the NDJSON stdio channel, and bridged each frame outbound over a WebSocket to haku-console with
replay across reconnects (`haku/runner/{harness,transport,backend}.py`). `approvalPolicy:never`,
`danger-full-access`, warm pool `replicas:0` (on-demand). So the durable-stdio-app-server-in-a-pod pattern
was **proven** as a Console chat runtime — and then removed with the whole hosted-agent stack (#5992), so
Tier-2 below is "rebuild it," with that code in git history as the reference.

### Three sandbox systems — don't conflate them

- **Former Haku Console `sandbox__*` MCP tools (retired)** → `haku-sandbox` namespace and the
  `haku-sandbox-image` (**no codex/node/claude**). `exec_sandbox` was **one-shot `pods/exec` with
  `stdin=False`, buffered output, 5-min / 100 KB cap**
  (`haku/x/sandbox_mcp/kubernetes_client.py` at commit `ca7333002`) — it could not hold a live stdio
  JSON-RPC channel. The source is deleted; this is not a current web-session launch path.
- **`haku/runner` runtimes** (`codex_app_server`) → the pod pattern above; gone since #5992.
- **legacy `agent-workspaces`** → image `agent-workspace` bakes claude+codex+node
  (`cluster/images/agent-workspace/Dockerfile`), region-pinned OVH.

### Former Haku sandbox egress and placement (historical)

The former Haku claim workload's egress was **namespace-fixed** by a Cilium policy: it reached **in-cluster LiteLLM**
(`litellm.litellm.svc:4000`) and GitHub through a fenced proxy, **blocked from `api.openai.com`** (workers
hit LiteLLM in-cluster; no public OpenAI egress; a worker cannot widen it). Pods schedule on any always-on
node (roaming laptops excluded by taint). The Haku-specific pool, template, and janitor have since
been removed. The namespace egress policy remains relevant to other admitted workloads. Full Haku
migration through Agentplane is gated on the identity and grant design in
[issue #8596](https://github.com/agentydragon/ducktape/issues/8596).

### Retired two-tier proposal

The proposal to reuse the Haku `exec_sandbox` tool for one-shot workers and add a worker-flavored
template is superseded: that Console MCP path is retired, and the Haku warm pool will not be ported.
This document does not define a successor launch path. Keep the Codex transport findings above as
historical research; resolve full Haku runner permissions separately under issue #8596.

## Not yet paved / limitations

- `codex mcp-server` and the former Haku Console pod path are characterized from source / manifests
  (§ Running the fleet as cluster pods); the Haku Console Sandbox MCP is no longer deployed.
