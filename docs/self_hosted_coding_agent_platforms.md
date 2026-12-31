# Self-hosted coding agents · 2026 survey

May 7–8 evaluation with later retirement notes. Product behavior, prices,
licensing and issue states below reflect that research. Check current versions
before reuse. [Agentplane](../agentplane/README.md) documents the deployed
architecture. [Personal agent requirements](personal_agents/requirements.md)
and [trial decisions](personal_agents/verdicts.md) track the broader comparison.

The target was a long-lived agent with browser diff/PR review, persistent
storage and execution isolated from controller credentials. Also wanted
Telegram and ideally Matrix, Anthropic/OpenAI/local Ollama, OAuth MCP, Claude
skills, scheduling, webhooks and agent-installed automations.

## Workspace ownership

- **CloudCLI** (AGPL-3.0) offered the shortest path to mobile browser chat,
  terminal and Git browsing with shared `~/.claude` skills and MCP. Claude
  Code, Codex, Cursor or Gemini CLI run on the host or in an optional Docker
  sandbox. One Pod and PVC alone leave agents sharing that Pod.
- **agent-sandbox + agentapi** separated workspace lifecycle from chat.
  The Apache-2.0 `Sandbox` CRD supplies a stateful Pod, storage and stable
  identity. Templates, claims and warm pools add provisioning options.
  gVisor/Kata isolation depends on the runtime. Standalone Apache-2.0
  `coder/agentapi` wraps one CLI per process, with `:3284/chat`,
  `/messages`, `/message`, `/status` and `/events`. Multi-agent dispatch,
  listing and review UI still need an owner.
- **Coder** offered workspace-backed chat, diffs, queues, image attachments
  and parallel agents. The Tasks deprecation notice named 2026-06-02 and
  removal in v2.37 (2026-09-01), with 12-month Premium ESR. The announced
  Agents replacement sat behind `enterprise/aibridged/` and
  `codersdk.FeatureAIBridge`. The beta offer did not establish continued
  availability under the core AGPL license.
- **Netclode** (MIT) paired k3s, Kata and JuiceFS with optional GitHub writes
  and Claude Code, Codex, OpenCode or Copilot. SwiftUI client only.
  **vibe-kanban** (Apache-2.0) paired per-task worktrees and PR/commit sync
  with a self-hosted board. Worktrees alone provide no process isolation.

## Cluster findings

### OpenHands

On 2026-05-07 the [installation](https://github.com/agentydragon/ducktape/tree/d37d07b64c/cluster/parked/openhands)
ran `ghcr.io/all-hands-ai/openhands:main`. Sandbox creation failed with
`docker.errors.DockerException` on absent `/var/run/docker.sock`.

- Upstream `e86067c15` and `bc4706524` removed the legacy Kubernetes runtime.
  The [TOML Kubernetes settings](https://github.com/agentydragon/ducktape/blob/d37d07b64c/cluster/parked/openhands/app/configmap-toml.yaml)
  were ignored. `openhands/app_server/config.py:158` selected Docker unless
  `RUNTIME` requested remote or local/process. The MIT SDK offered Apptainer,
  cloud, Docker and remote API workspaces.
- `RemoteSandboxService` expected `runtime-api` endpoints `/start`,
  `/sessions/{id}`, `/sessions/batch`, `/resume`, `/pause`, `/stop` and
  `/destroy`. The GHCR image returned 401 anonymously. The org search found
  no public implementation. The cloud chart used PolyForm Free Trial 1.0.0.
- Retaining the built-in PR UI with Pod isolation would require a Kubernetes
  adapter (see [sandbox RBAC](https://github.com/agentydragon/ducktape/tree/d37d07b64c/cluster/parked/openhands/sandboxes)),
  a commercial deployment or hosted runtime.

### kagent

[Retired July 2026](../cluster/archive/2026_07_kagent/README.md). The archive
points to the manifests and the per-agent VNC sketch. Review upstream changes
before considering revival.

- Each `Agent` CRD reconciled into a Deployment, Service, Secret and
  ServiceAccount. `POST /sessions` with `user_id` and `agent_ref` created
  controller DB history via `KAgentSessionService`. New chats shared that
  Agent’s Pod, filesystem and tools. `SandboxAgent` changed the workload
  backend and network restrictions but kept one Pod per Agent.
- A fixed Agent pool separated concurrent tasks but reused state sequentially.
  Fresh workspaces would require one CRD per task or a `SandboxClaim` backed
  by a warm pool. The Next.js UI covered chat, MCP tools and model config.
  PR review and skills needed separate support.

### OpenClaw

[Parked public coder](../cluster/parked/public-coder-agent/README.md) used
`agentydragon-agent` and GitHub for PR review. After OpenShell delegation
retirement, `sandbox.mode: "off"` left commands in the harness container
behind NetworkPolicy and an intercepting egress proxy.

## Tool-output robustness

Check both a single huge result and accumulated output **within one turn**.
A wrapper normally inherits the underlying CLI’s bounds. Values below record
the surveyed implementations.

- **kagent** retained verbatim events. On 2026-05-08 several noisy tool calls
  triggered Z.ai `1261 - Prompt exceeds max length`. Turn-boundary compaction
  could not rescue the in-progress turn.
- **OpenClaw** intercepted each `toolResult` in
  `src/agents/session-tool-result-guard.ts`. `tool-result-truncation.ts`
  kept the head plus an important tail where detected. Default 16,000 chars,
  32K/64K at ≥100K/≥200K context. [#113701](https://github.com/openclaw/openclaw/issues/113701)
  tracked aggregate overflow.
- **Claude Code** used middle truncation at 30,000 Bash characters
  (`BASH_MAX_OUTPUT_LENGTH`). MCP `anthropic/maxResultSizeChars` capped
  at 500,000. **Codex** used head/tail clipping (256 lines or 10 KiB)
  and configurable `tool_output_token_limit` (12,000 default).
  **Goose** bounded output unless `GOOSE_SHOW_FULL_OUTPUT=1`.
- **OpenHands** `_maybe_truncate` dropped the middle of
  `CmdOutputObservation` after 30,000 characters (`MAX_CHARS_MESSAGES`).
  File offload was proposed in #12353. Coder Agents handling remained
  unverified. For custom LangGraph loops verify the author’s limits.

## Other candidates

- **Sweep** handled GitHub issue → PR review through comments.
  **open-swe** offered async Docker work with LangSmith. **Tabby**
  focused on completion. **Devika** appeared dormant.
- **Dify** exposed workflows and RAG with a shared libseccomp sidecar,
  lacking isolated coding sessions and Git review. Check additional license
  terms before hosting. **Open WebUI** offered MCP with browser Pyodide,
  a shared per-user Docker terminal or bare host access. **LibreChat** offered
  per-user MCP connections including remote OAuth but relied on hosted
  `api.librechat.ai` for execution. Both chat UIs needed an external
  workspace manager.
- **Sculptor**, **cmux**, **coder/mux** and **Conductor.build** targeted
  desktop use. **Goose** offered a local CLI/desktop harness with MCP.
  None supplied the sought cluster-hosted browser workflow in this survey.

## Sources

- [siteboon/claudecodeui (CloudCLI)](https://github.com/siteboon/claudecodeui)
- [BloopAI/vibe-kanban](https://github.com/BloopAI/vibe-kanban) · [self-hosting docs](https://vibekanban.com/docs/self-hosting/deploy-docker)
- [manaflow-ai/cmux](https://github.com/manaflow-ai/cmux) · [coder/mux](https://github.com/coder/mux)
- [kubernetes-sigs/agent-sandbox](https://github.com/kubernetes-sigs/agent-sandbox) · [docs](https://agent-sandbox.sigs.k8s.io/) · [Kubernetes blog announcement](https://kubernetes.io/blog/2026/03/20/running-agents-on-kubernetes-with-agent-sandbox/)
- [Stanislas Polu — Building a self-hosted cloud coding agent](https://stanislas.blog/2026/02/netclode-self-hosted-cloud-coding-agent/) · [angristan/netclode](https://github.com/angristan/netclode)
- [coder/coder](https://github.com/coder/coder) · [Coder Tasks docs (deprecation notice)](https://coder.com/docs/ai-coder/tasks) · [Coder Agents docs](https://coder.com/docs/ai-coder/agents) · [Coder Agents launch announcement](https://coder.com/blog/self-hosted-ai-model-agnostic-coder-agents) · [coder/agentapi](https://github.com/coder/agentapi)
- [imbue-ai/sculptor](https://github.com/imbue-ai/sculptor)
- [Upsonic/sweep](https://github.com/Upsonic/sweep)
- [langchain-ai/open-swe](https://github.com/langchain-ai/open-swe)
- [TabbyML/tabby](https://github.com/TabbyML/tabby)
- [stitionai/devika](https://github.com/stitionai/devika)
- [All-Hands-AI/OpenHands-Cloud (PolyForm Free Trial)](https://github.com/All-Hands-AI/OpenHands-Cloud)
- [OpenHands Remote Runtime SaaS landing](https://runtime.all-hands.dev/)
- [Anthropic Bash tool docs (output truncation)](https://docs.claude.com/en/docs/agents-and-tools/tool-use/bash-tool) · [claude-code issue #19901 documenting the 30K cap](https://github.com/anthropics/claude-code/issues/19901)
- [openai/codex issue #6426 — replace line-based truncation with token budget](https://github.com/openai/codex/issues/6426)
- [Goose — Adjusting Tool Output Verbosity](https://block.github.io/goose/docs/guides/managing-tools/adjust-tool-output/)
- [OpenHands feature request #12353 — context offloading for large tool outputs](https://github.com/OpenHands/OpenHands/issues/12353)
- [kagent issue #1173 — interval-based context compaction proposal](https://github.com/kagent-dev/kagent/issues/1173)
- [langgenius/dify](https://github.com/langgenius/dify) · [dify-sandbox](https://github.com/langgenius/dify-sandbox)
- [open-webui/open-webui](https://github.com/open-webui/open-webui)
- [danny-avila/LibreChat](https://github.com/danny-avila/LibreChat)
