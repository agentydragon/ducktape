# Replacing `agent_core` with Microsoft Agent Framework (MAF)

> **Archived — carried out.** props agents run on MAF: `props/agents/af/` holds the
> client, outer loop (`loop.py`), middleware and tools. `agent_core` survives in props only as
> a test-mock library (`//agent_core/testing:responses`) and under `x/`. Kept for the
> control-behavior → middleware mapping and the alternatives considered. Written 2026-06-07,
> before the migration.

## Why it worked

props' bespoke control logic lived in `agent_core` handlers (`on_before_sample` →
`NoAction` / `InjectItems` / `Abort` / `Compact`). MAF 1.0 has three middleware layers
(agent / function / chat); **chat middleware runs once per model call inside the tool-calling
loop**, which matches the handler hook. No behavior was a hard blocker.

| `agent_core` behavior                                       | MAF idiom                                                                                   |
| ----------------------------------------------------------- | ------------------------------------------------------------------------------------------- |
| reminder-on-text (`RedirectOnTextMessageHandler`)           | plain outer `while` loop re-invoking `agent.run(reminder, thread=…)` on a persistent thread |
| terminate-on-tool (`AbortIf` + `submit` / `report_failure`) | function middleware raising `MiddlewareTermination` _after_ the terminal tool returns       |
| dynamic `ToolPolicy` per turn                               | chat middleware mutating `context.options.tool_choice`                                      |
| `InjectItems` (reminders, async `pg_notify` batches)        | chat middleware mutating `context.messages`                                                 |
| bound model (chat-completions + proxy + budget)             | `OpenAIChatClient(base_url=…)` plus a thin chat middleware for budget/proxy                 |
| strict-schema, tool-result size cap, sanitization           | function middleware, or a cap at the tool                                                   |
| `CompactionHandler` (threshold + keep-N)                    | `agent_framework._compaction` — experimental, semantics differ from ours                    |
| `LoggingHandler`, `MaxTurnsHandler`                         | any middleware layer plus built-in OpenTelemetry; iteration cap                             |

MAF's tool loop ends when the model returns no tool calls, so reminder-on-text is not kept
inside one `run()`: the continue/stop decision is ordinary control flow in props, over a thread
that persists history across `run()` calls. Terminate after the terminal tool returns so
history stays consistent.

## Alternatives considered

- **OpenAI Agents SDK** — tools, handoffs, guardrails; loop also framework-owned.
- **Pydantic AI** — strong typed-tool ergonomics; lighter control-loop hooks.
- **Raw OpenAI/Anthropic SDK loop** — least magic, but is `agent_core` minus its abstractions:
  lowest dependency, highest in-house maintenance.

MAF won on fit: per-model-call chat middleware plus function-middleware termination line up with
`on_before_sample` / `AbortIf`. Its chat-client ecosystem also eases the Anthropic-shaped z.ai
path (<../../../openai_utils/zai/README.md>), which `agent_core` only had OpenAI adapters for.
