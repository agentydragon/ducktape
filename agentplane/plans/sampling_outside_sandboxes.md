# Sampling outside Sandboxes

**Research record (operator request, 2026-10-27).** Could Agentplane run the agent loop
(model sampling, prompt assembly, the native conversation store) outside Sandboxes, with a Sandbox only
running the agent's processes and file operations? Rai: "could we run LLM sampling and talking to ai
APIs outside of the sandboxes, just executing processes inside them? Iiuc, codex code mode has synergy
with that direction. And if we have a mode where we run sampling in agentplane outside sandboxes, that
would allow us to e.g. better control things like memory retrieval."

Codex evidence is read from [`openai/codex` at `rust-v0.162.1`][tag] (commit `092d3acd`), the
`agentplane_codex_cli_linux_x64` scripted-test pin. Claude evidence includes static inspection of
the 2.1.252 test pin and this session's installed 2.1.296, plus existing scripted-test source
([versioned evidence](../debug/claude_execution_placement.md)). The runner image uses independently
pinned nixpkgs harnesses. No new inference or execution-placement probe was run for this research.

The operator chose an Agentplane-owned loop, now the opt-in [central sampler](../sampler/README.md),
whose README records the placement and coexistence rulings. Central upstream Codex is
[superseded](../docs/design.md#superseded-central-codex-app-server); its costs and the upstream
facts that outlive it are recorded there. What stays open here: the Claude alternatives [below](#claude).

The operator, 2026-11-16 06:58 UTC: Codex in containers "is not super important", since OpenAI lets
our own code call Codex's backend API and the central sampler can do that; Claude officially expects
its CLI for subscription quotas. In-Sandbox harness work therefore matters mainly for Claude
([native harness interfaces](native_harness_interfaces.md#which-harnesses-run-in-a-sandbox)).

## A Postgres-backed Codex fork or custom harness

Rai: "Or generally any things that codex does that would be hard to replicate if we run it or an
analogous harness we write ourselves outside the sandbox where its executed commands run". Run outside,
Codex has the host-side placement limits [recorded](../docs/design.md#superseded-central-codex-app-server). A custom
harness needs to account for each feature it retains, beyond where it runs:

- **The model's tool contract.** GPT-6 entries are code mode only on Responses Lite; the model expects
  `exec` and `wait`, the `tools.*` API, `apply_patch`'s grammar, unified exec's yield and stdin
  semantics, and the catalog's `model_messages`. Departing from what the model was trained against costs
  quality.
- **The code-mode runtime**: the V8 host; cell yield, wait and interrupt; limits; the nested-call broker
  ([delegate.rs][cm-delegate]).
- **Context management**: instructions as world-state sections re-sent as diffs, automatic and
  provider-side compaction, token budgets, encrypted reasoning items, cache-stable request order, the
  Responses WebSocket transport.
- **Multi-agent v2, auto-review, skills and plugins, the MCP client with OAuth, hooks, approvals and
  exec policy.**
- **Rollouts, resume, fork and `thread/items/list`**, which the Runner's recovery reconciliation reads
  ([retained-state contract](../env/runtime/docs/retained_state.md#native-continuation-evidence)).

Central placement and persistence ownership are independent choices. Upstream Codex centrally
retains its native store plus Agentplane's command/Event journal. A fork or custom sampler could
make Postgres authoritative for the model conversation, prompt/context state, turns, tool intents,
results and recovery checkpoints. This could remove several layers whose purpose is observing a
remote, independently persistent harness. Removing CLI rendering alone does not measure that saving:
the current headless app-server already avoids an interactive terminal UI.

| Current responsibility                                                    | Candidate in a central Postgres-backed mode                                                                                                  |
| ------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| Native rollout files and state DB, plus Runner SQLite journal             | One service-owned durable conversation store; preserve the native/provider facts needed for continuation                                     |
| Runner journal push, exact-replay acknowledgements and seal-before-delete | Central commits protect conversation state independently of executor storage; executor effects still need receipts and fencing               |
| Native transcript versus Runner-event recovery reconciliation             | Recover the sampler from committed state; retain uncertainty about unobserved model responses and tool effects                               |
| History raw archive and derived Thread fold                               | Keep retained history and frontend projections; evaluate serving them from the same authoritative log without a second ingestion copy        |
| Dispatcher command delivery and Runner Gateway proxy                      | Central input admission may become local to the sampler; retain authenticated executor dial-out, routing, cancellation and lifecycle control |

These are proposed responsibility changes, not permission for multiple services to write each
other's tables or a decision to delete services. The [current authorities](../docs/thread_layering.md#authorities-and-representations),
[Gateway](../session_dispatcher/README.md) and [History](../history_service/README.md) still provide those
contracts. Central sampling alone does not replace them. Any extraction must preserve retained
Sessions, identities, history and native state under the staging data-preservation procedure.

### Bounded spike

The [Postgres sampler prototype](../sampler/docs/initial_validation.md#postgres-codex-prototype)
records the measured implementation cost and the crash, fencing and continuation evidence
for the custom-loop approach. The persistence-focused Codex fork has no measured baseline.

## Claude

[Collected evidence](../debug/claude_execution_placement.md) distinguishes built-in local tools,
driver-hosted MCP, native remote-tool serving, Remote Control/RemoteIO and provider wire cloaking.
Subscription use alone does not establish that the CLI must execute tools locally. Technical wire compatibility, live provider acceptance and supported account use
are separate questions.

The 2.1.252 test build compiles the remote-tool entry gate off. Installed 2.1.296 instead has a local
`CLAUDE_CODE_REMOTE_TOOLS_FORWARD` switch plus account flags and bridge requirements. Its native
serving path uses per-caller read state and the tool pipeline, but full nested `CLAUDE.md` propagation
to the remote model request is unverified. Enabling the local predicate does not prove a self-hostable
backend. A shell proxy alone leaves filesystem tools, instruction loading and related state local.

Alternatives to compare:

- **Claude native remote tools.** Characterize the newer binary's gate, transport and built-in
  semantics with a scripted peer before committing to integration.
- **Central Claude CLI plus custom tools.** Disable built-ins with `--tools ""`, supply remote tools
  through the tested driver MCP seam, and explicitly reproduce wanted behavior such as nested
  instructions and read-before-edit state. Existing MCP tests do not establish full parity.
- **Custom sampler through CLIProxyAPI.** Send model API requests using its translation/cloaking or
  a required CLI/SDK-shaped identity. The pinned proxy implements those mechanisms, but no live
  compatibility was tested here. Agentplane owns the tool/context loop and persistence; presenting
  a Claude identity does not supply Claude's built-in tool behavior.

The gated Claude native remote-tools investigation and a custom Claude subscription sampler remain
independent branches. CLIProxyAPI translation/cloaking alone does not supply native tool,
instruction, cache or continuation semantics or prove live provider/account support.

## Accepted central sampler v1

Operator agreement, 2026-10-27, implemented as the [central sampler](../sampler/README.md):
an independent code-mode sampler with its own database, reaching the Sandbox only through the
Runner's Executor API. Its README records the placement and coexistence rulings; its
[SPEC](../sampler/SPEC.md) owns the contract, including the direct Anthropic adapter.

[tag]: https://github.com/openai/codex/tree/rust-v0.162.1/codex-rs
[cm-delegate]: https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/core/src/tools/code_mode/delegate.rs#L36-L42
