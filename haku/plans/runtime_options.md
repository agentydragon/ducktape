# Haku runtime choice

Compare candidates with both the [web routine](../runtime/claude_web_env/README.md)
and [Agentplane staging preset](../../cluster/cdk8s/agentplane/staging_config.py).
Keep the web routine as the reference for scheduled work until a replacement
shows enough benefit to cover operation and recovery.

| Path                                                                                   | Who runs the loop                     | Where tools run                                       | Decision                                                                             |
| -------------------------------------------------------------------------------------- | ------------------------------------- | ----------------------------------------------------- | ------------------------------------------------------------------------------------ |
| A · Claude Code web                                                                    | Anthropic                             | Web container, cluster via `kubeapi`                  | Keep hosted scheduling, harness and session UI if one provider suffices              |
| [Agentplane](../../cluster/cdk8s/agentplane/haku_session_setup.sh)                     | Central sampler for new Haku Sessions | Environment with per-Session checkouts                | Check source and trigger coverage before building another loop                       |
| [Agent SDK](../docs/agent_sdk_runtime.md) · retired                                    | Local Claude CLI                      | Worker                                                | Revisit for local control if Claude request semantics and credential isolation fit   |
| [B · Managed Agents](managed_agents.md) · parked                                       | Anthropic                             | Self-hosted worker, vault-backed MCP on provider side | Weigh hosted sessions and vaults against fleet cost, pricing and provider dependence |
| [C · neutral framework](#runtime-c--provider-agnostic-self-hosted-loop) · experimental | Operator                              | Worker                                                | Prefer if model choice and trace attribution justify running the loop                |

## Compare on one representative wake

- Use the same `haku-state:memory/procedures/run.md` in each runtime
  ([web entry point](../runtime/claude_web_env/run.md)). Compare
  scheduled, webhook and manual triggers, startup latency, tool success,
  reviewed writes, cost and operator interventions. Check checkout freshness
  and [CLI availability](haku_tooling_delivery.md).
- Test fresh orientation from `haku-state`, interruption after a write,
  duplicate delivery and recovery with lost session history. Compare warm
  reuse only after a fresh run can reconcile uncertain effects.
- For Agentplane, check the [new-Thread model](../../cluster/cdk8s/agentplane/test_central_sampler.py)
  and [launch grants](../../cluster/cdk8s/agentplane/test_preset_policy_sets.py).
  Existing Threads retain their harness. Check the launched Sandbox and
  `haku-agent` [separately](../TODO.md#permissions).
- For the SDK, check direct and proxy routing (`ANTHROPIC_BASE_URL`,
  `ANTHROPIC_AUTH_TOKEN`). Test the Claude CLI’s Anthropic-specific request
  fields and tool calls through the selected endpoint.
- For B, distinguish the [parked worker](../runtime/x/managed_agent/self_hosted/README.md)
  from the [warm supervisor proposal](managed_agents.md#warm-session-design).
  [Reactivation](../runtime/x/managed_agent/self_hosted/deploy/README.md)
  requires a separate decision.

## Runtime C — provider-agnostic self-hosted loop

Compare the [Microsoft Agent Framework prototype](../runtime/x/agent_framework/README.md)
with Pydantic AI (preferred for typed Python, FastAPI, MCP and tracing).
If durable Kubernetes wakeups dominate, evaluate Dapr Agents and verify
provider components. Include LangGraph checkpoints or a DBOS/Temporal
workflow only where restart tests justify another service.

- Verify model routing, MCP lifecycle and trace APIs against the chosen pins.
  Price the loop, persistence and on-call work. Use the
  [deployment checks](../runtime/x/agent_framework/PLAN.md) for source
  replacement, image split, wake admission and recovery.
- Inventory actual shell and MCP calls. Probe any dependency on provider
  tools, Files, Batches, token counting, `cache_control`, beta fields,
  compaction and fallbacks before switching models. A LiteLLM route alone
  establishes neither feature parity nor portable prompt caching.

## Billing and credential decision

- Verify terms, billing and revocation per provider and credential.
  Recheck [Anthropic policy](https://code.claude.com/docs/en/legal-and-compliance)
  before any [SDK retry](../docs/agent_sdk_runtime.md#credential).
  The July trial established technical feasibility only. Confirm intended
  use with the provider where needed. Keep privileged credentials outside
  agent-controlled namespaces.
- Check the [perimeter](../docs/security.md), provider access to each
  [corpus](information_trust_tiers.md), model budgets, trace contents,
  attribution, access and retention. Compare [web telemetry](../../cluster/docs/lessons_learned/2026_07_31_claude_code_otel_delta_temporality.md),
  provider traces and [LiteLLM spans](../../cluster/cdk8s/litellm/docs/langfuse_tracing.md)
  with the [transcript requirements](../TODO.md#memory-and-replay).
  Verify tool coverage independently of inference traces.
