# Haku design decisions

[Current contract](SPEC.md) · [Work list](TODO.md) · [Security invariants](docs/security.md#invariants--preserve-these-when-changing-anything)

## Sources and delegation

- Choose the narrowest read boundary per source. Prefer an upstream read-only credential
  for read-only accounts. For mixed tools, expose an Agentplane ActionGroup and
  auto-approve only reviewed reads. Keep mutations, paid calls and destructive operations
  behind operator approval. If neither works, keep the credential
  on the [facade](../x/mcp_oauth_facade/README.md) and explicitly set
  [`tools.allow`](../x/mcp_oauth_facade/tool_filter.py). Without filtering
  the [default](../x/mcp_oauth_facade/config.py) exposes every tool.
- Consider a service → facade URL → Secret name registry if discovery warrants it.
- Revisit [trust tiers](plans/information_trust_tiers.md) for delegating diagnostics,
  public code and kitchen tasks (operator, 2026-08-15). Choose the runtime and map
  each corpus to permitted providers before routing work. Start with capabilities
  that need no private corpus. A classifier must itself be allowed to see its input.
- Compare [runtime options](plans/runtime_options.md) with the web home and
  [Agentplane preset](../cluster/cdk8s/agentplane/staging_config.py) before changing
  defaults. [Managed Agents](runtime/x/managed_agent/README.md) require a reactivation
  decision. [Agent Framework](runtime/x/agent_framework/PLAN.md) needs replacements
  for the retired Console MCP sources.

## Scoped actions

If handoffs prove too slow, design limited elevation (operator, 2026-06-26).

- Distinguish drafting from sending. Start with Drafts-only writes for one account
  or time-limited, contained research browsing. Define who issues, stores, presents
  and revokes each grant, how it expires and how it composes with existing RBAC.
- Enforce each limit at the credential or service boundary. Show the operator
  each action, grant and reason. Keep operator sources read-only by default.
- Decide separately whether [mail to the operator](../cluster/cdk8s/haku/mailbox/README.md#future)
  warrants standing submission rights. Require a server-enforced recipient allowlist.
  Review [SPF and DMARC](../cluster/cdk8s/external_dns.py), gateway rDNS and inbox
  delivery before enabling submission.

## Operator interaction

- Check whether Agentplane Threads cover quick dispatch, follow-ups and separate
  topics (operator, 2026-07-06). For inline actions, keep confirmation in trusted
  chrome. Never hand a deciding credential to a chat or notification service.
- Check Haku’s UI against the [shared bridge](console/docs/containment.md#the-agent-ui-bridge-protocol-postmessage)
  and migrate remaining message definitions to `@haku/console-bridge`.
- Try a curator score (0–100) plus deadline before adding a utility model.
  If query load warrants it, index Git read-only. Keep Git authoritative and
  address concurrent writers separately.
