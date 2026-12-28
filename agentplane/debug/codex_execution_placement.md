# Codex execution placement

[Upstream `rust-v0.162.1`][tag] (`092d3acd`) · static review, 2026-10-27.
Could a central harness sample, select memory and own conversation state
while tools run in the Sandbox? [Placement decision](../docs/design.md#central-upstream-codex-app-server-rejected)
and spike limits. Today’s [test pin](../../devinfra/bazel/artifacts.MODULE.bazel),
[runner image](../env/images/image.nix) and [central sampler](../sampler/README.md)
can differ from the inspected version.

## Codex supports the split upstream

- Experimental [`environment/add`][env-add] registers `environmentId`,
  `execServerUrl`, optional bearer, timeout and required skills.
  [`thread/start.environments`][thread-env] sets sticky IDs, working
  directories and workspace roots. [`turn/start.environments`][turn-env]
  overrides them for this and later turns. [Sub-agents inherit][spawn-env].
  [`CODEX_EXEC_SERVER_URL`][no-local] removes the local option.
- WebSocket bearer requires `wss://` or loopback. Reverse registration
  uses [Noise relay or AWS SigV4][es-readme]. Proposed per-Sandbox
  WebSocket bearer → new byte tunnel over the existing
  [mTLS connection](../docs/runner_control.md) → loopback exec-server.
  The deployed connection has no such tunnel.
- October isolated Pods used upstream exec-server in the companion.
  [Backend configuration](../env/runtime/execution/README.md#backend-configuration)
  also covers the native executor. [Process and store ownership](../docs/runner_delivery_and_harness_design.md#harness-process-store-and-session-identity).

| Operation                                                                              | Execution site                                                                                                           |
| -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| [`exec_command`, `write_stdin`][ue-remote]                                             | Remote `process/*`. [Shell policy][env-policy] carries thread `set`. Network credential broker disabled for remote exec. |
| [`apply_patch`][patch-fs], [`view_image`][image-fs], [project instructions][agents-fs] | Environment filesystem                                                                                                   |
| [stdio MCP][mcp-env]                                                                   | Server `environment_id`, default `local`                                                                                 |
| [Command hooks][hooks-spawn]                                                           | App-server [environment][hooks-env]                                                                                      |
| [Git metadata for request headers][git-meta]                                           | Host-side `git`, misses a remote-only cwd                                                                                |
| Model client, rollouts, state DB and [memories][mem-home]                              | Harness host. [Phase 2][mem-readme] pools eligible threads under `CODEX_HOME`.                                           |

A shared host would need isolated homes per owner or disabled memories.
One app-server exit interrupts all hosted turns. A Pod per Sandbox
preserves the smaller failure domain and Pod attribution. Per-thread
`model_providers.*.http_headers` or `experimental_bearer_token` via
`thread/start.config` remained untested.

## Code mode

GPT-6 in the inspected `models-manager/models.json` used
`tool_mode: code_mode_only` and `use_responses_lite`. The model emits
`exec` and `wait`. A [default-on][cm-feature] [`codex-code-mode-host` child][cm-local]
or [remote gRPC host][cm-grpc] runs cell JavaScript. Nested `tools.*`
calls [return to the app-server router][cm-delegate].
[Scripted Luna case](../env/e2e/test_codex_code_mode.py).

A single sample can drive many operations. Only leaf process and file
calls need the remote executor. Each adds a cluster round trip and
could be metered at the tunnel. The app-server lacked a [cell item](../plans/task_dag.md#codex_code_mode_cells--codex-code-mode-cells-as-runner-items).
[Driver tools](../env/native/docs/driver_tools.md) via `thread/start.dynamicTools`
could let a cell retrieve memory directly. [Deferral flag][cm-dyn]
`code_mode_only_strict_third_party_tools` indicated support. Untested.

## Which instructions reach a turn?

[User message][agents-msg] headed `# AGENTS.md instructions for <cwd>`,
with [two sources][agents-doc] inside `<INSTRUCTIONS>`.

1. [Host][agents-global] · `$CODEX_HOME/AGENTS.override.md`, else
   `AGENTS.md`. Runtime supplies Session instructions separately in
   `developerInstructions`.
2. After `--- project-doc ---`, [environment][agents-fs] · nearest
   `.git` or `project_root_markers` down to the turn cwd, root first.
   At each directory take `AGENTS.override.md`, else `AGENTS.md`, else
   a `project_doc_fallback_filenames` entry. Remote `fs/getMetadata`
   and `fs/readFile` resolve Sandbox paths. Up to 256 concurrent probes.
   [`projects.<path>.trust_level = "untrusted"`][agents-trust] skips this chain.
   Agentplane set no trust level in the reviewed setup.
3. [One chain per environment][agents-label], labelled with environment
   and root. [Shared `project_doc_max_bytes`][agents-cap] (32 KiB default)
   truncates the crossing file and drops the rest.

**Scope.** The client sets cwd on [thread start, resume or fork][cwd-thread],
[turn start][cwd-turn] (also per environment), or [settings update][cwd-settings].
A shell `cd`, patch path or cell read leaves it unchanged. The
[adapter](../env/runtime/internal/harnesses/codex/adapter.go) supplies the
[Session cwd](../env/runtime/docs/session_protocol.md) at thread start.
[Before sampling][agents-step] Codex rereads the global file but
[reuses project text][agents-cache] until selection, roots, cwd or trust
changes. A [new fragment][agents-diff] replaces previous instructions.
Editing a nested file alone does not refresh them.

**Nested reads.** The [base prompt][agents-spec] and GPT-5.1/5.2 prompts
ask the model to check applicable files. The passage was absent from the
inspected `models.json` entries, including GPT-6. A [`PostToolUse` hook][hook-ctx]
could attach instructions for patch paths or command directories. A
central hook would need remote file access. Firing inside cells unverified.
Compare [Claude’s read triggers](claude_execution_placement.md#does-this-retain-claudemd-behavior).

**Trust.** [Auto-review][agents-guardian] can treat instructions as
authorization. [Review][agents-review] applies files scoped to each
change. The Sandbox can still write repository instructions even when
the harness runs elsewhere.

## Memory, access and recovery

- [Ingress](../llm_ingress/README.md) holds the LiteLLM key. A process
  with sidecar access can still sample over the exact-origin route if
  the Runtime SVID is authorized. Moving sampling out permits withdrawing
  that grant. Verify actual egress denial separately.
- [`turn/start.additionalContext`][add-ctx] accepts [keyed entries][add-ctx-cap]
  (≤1,000 tokens each, `untrusted` or `application`). Also available
  via `turn/steer`. The client can inject developer instructions or offer
  memory tools in either placement. A central host can keep retrieved
  content, hook configuration and rollouts outside tool reach only if
  its client and journal stay outside too.
- After [executor loss](../env/runtime/execution/docs/codex_executor.md#scope-in-codex-01621),
  an unobserved exit leaves effects uncertain. A central upstream
  app-server would retain both its native store and the Agentplane
  journal. The existing app-server was already headless.

### Custom loop comparison

[PostgreSQL prototype](../sampler/docs/initial_validation.md#postgres-codex-prototype)
measured implementation, crash recovery, fencing and continuation.
No equivalent measurement for a persistence-only Codex fork.

| Boundary      | What a replacement must account for                                                                                                                                                                                                                                                 |
| ------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Model         | Catalog prompts, patch grammar, unified exec yield/stdin, cell broker, limits, wait and interruption                                                                                                                                                                                |
| Context       | Instruction diffs, token budget, compaction, encrypted reasoning, stable cache prefix, Responses WebSocket                                                                                                                                                                          |
| Extensions    | Multi-agent, approvals and review, skills, plugins, hooks, MCP OAuth and exec policy                                                                                                                                                                                                |
| Durable state | Native [resume, fork and item evidence](../env/runtime/docs/retained_state.md#native-continuation-evidence) or committed continuation. Preserve intent receipts, replay acknowledgements, fencing, seal-before-delete and uncertain outcomes.                                       |
| Services      | [Authorities](../docs/session_layering.md#authorities-and-representations), [delivery and routing](../controlplane/session_dispatcher/README.md), [History](../history_service/README.md) archive and Thread projections. Central persistence alone grants no cross-service writes. |

[Staging preservation](../docs/staging_data_preservation.md) applies to
retained Sessions, identities, History and native state. [Remaining
attachment questions](../plans/session_environment_model.md#partial-remote-support-is-not-a-placement-contract)
include detach, rebind and operation without an executor.

[tag]: https://github.com/openai/codex/tree/rust-v0.162.1/codex-rs
[env-add]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/environment.rs#L38-L53
[thread-env]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/thread.rs#L136-L144
[turn-env]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/turn.rs#L211-L218
[no-local]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/exec-server/src/environment_provider.rs#L92-L104
[spawn-env]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/agent/control/spawn.rs#L479-L500
[ue-remote]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/tools/runtimes/unified_exec.rs#L293-L303
[env-policy]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/unified_exec/process_manager.rs#L194-L219
[patch-fs]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/tools/handlers/apply_patch.rs#L339
[image-fs]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/tools/handlers/view_image.rs#L158
[agents-fs]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/agents_md.rs#L58-L82
[mcp-env]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/config/src/mcp_types.rs#L24
[hooks-env]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/hooks/src/registry.rs#L79
[hooks-spawn]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/hooks/src/engine/command_runner.rs#L26
[mem-home]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/ext/memories/src/extension.rs#L45-L53
[git-meta]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/turn_metadata.rs#L573-L585
[es-readme]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/exec-server/README.md#remote-connections
[cm-feature]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/features/src/lib.rs#L1140-L1145
[cm-local]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/thread_manager.rs#L570-L577
[cm-grpc]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server/src/lib.rs#L602-L618
[cm-delegate]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/tools/code_mode/delegate.rs#L36-L42
[cm-dyn]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/features/src/lib.rs#L142-L144
[agents-doc]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/agents_md.rs#L1-L18
[agents-msg]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/context/user_instructions.rs#L23-L34
[agents-global]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/codex-home/src/instructions/mod.rs#L40-L60
[agents-label]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/agents_md.rs#L445-L455
[agents-cap]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/agents_md.rs#L150-L166
[agents-trust]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/agents_md.rs#L64-L66
[cwd-thread]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/thread.rs#L81
[cwd-turn]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/turn.rs#L219-L221
[cwd-settings]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/thread.rs#L242-L244
[agents-guardian]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/prompts/templates/guardian/policy_template.md#L6
[agents-review]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/prompts/templates/review/rubric.md#L48
[agents-cache]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/agents_md_manager.rs#L86-L93
[agents-step]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/session/mod.rs#L3766-L3775
[agents-diff]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/context/world_state/agents_md.rs#L11-L13
[agents-spec]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/protocol/src/prompts/base_instructions/default.md#L17-L27
[hook-ctx]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/hooks/src/events/post_tool_use.rs#L43-L50
[add-ctx]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/app-server-protocol/src/protocol/v2/turn.rs#L207-L210
[add-ctx-cap]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/context-fragments/src/additional_context.rs#L6
[mem-readme]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/memories/README.md#phase-2-global-consolidation
