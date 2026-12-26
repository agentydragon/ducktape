# Personal-data agent

[H1–H4, W2](../../docs/personal_agents/requirements.md). Test self-hosting,
inspectable traces, network isolation and durable memory together. Prefer
separate execution only if recall survives the split.
[Public Coder](../../cluster/parked/public-coder-agent/README.md) is parked.
Its [measurements](../../docs/personal_agents/findings/README.md) cover the
tested versions only.

## Runtime and execution boundary

- Compare the current Agentplane execution and egress paths with the parked OpenClaw design before
  choosing a runtime. Specify which component owns session recovery, durable memory, commands and
  their output, and verify the selected boundary end to end.
- Enforce deny-by-default outbound access for command execution, including when proxy environment
  variables are absent. Prove intended destinations work and unauthorized routes fail. Distinguish
  direct egress from writes through allowed destinations; personal data in agent context can leak
  through either path.
- Verify traces include the intended model turns and tool interactions, access to them is scoped,
  and retention is appropriate for personal data. A model gateway alone does not prove all of these.
- Investigate execution outside the harness as W2, without assuming it keeps tool output away from
  the model: the agent may legitimately receive that output. Preserve workspace data and define
  reconciliation for interrupted commands before adopting a split. The `WorkerProvider` evaluation
  and OpenShell prerequisites are [conditional](TODO.md#conditional-experiments).

## Credentials and data access

- Keep access and refresh tokens outside command execution. Match upstream
  grants to each surface. Review [Airlock grants](TODO.md#personal-data),
  consent and expiry. Check network policy for both commands and MCP servers.
- Compare server-held MCP credentials with proxy substitution. For every
  write, identify and test the policy and approval owner. The [Console](../../haku/console/README.md)
  approval queue is retired.

### If evaluating Iron again

[Iron](../../docs/personal_agents/credential_proxy.md) is retired.
Its `oauth_token` example leaves these tests open in an isolated lab.

1. Exercise `grant: refresh_token` with one Google client and one read-only
   Gmail scope. Expect an authorized read from `gmail.googleapis.com` with
   no provider credentials in the caller.
2. Check missing-token failure and `require: true` on `CONNECT` separately.
   [F15](../../docs/personal_agents/findings/egress_and_tls.md) measured the
   `secrets` transform. Verify the advertised per-entry `502` behavior for OAuth.
3. On `www.googleapis.com`, verify path separation between Calendar and
   Drive, including whether the allowlist needs a paired `CONNECT` rule.
4. Check concurrent Airlock and broker refresh, token replacement, stale
   environment copies and restart ordering before sharing a refresh token.

## Acceptance

1. A representative personal-data workflow runs on the chosen self-hosted runtime; after restart it
   recovers authorized memory and does not silently replay an uncertain external effect.
2. An operator can inspect the required trace and tool activity under the chosen access and retention
   policy, including after a restart.
3. The command environment cannot reach an unapproved public destination, even with proxy settings
   removed; separately test allowed services and credential substitutions.
4. The agent cannot read refresh or access tokens from its environment, and denied operations fail at
   the relevant upstream credential, policy or approval boundary.
5. Test exfiltration through allowed write destinations as well as direct networking. Describe the
   residual risk of data already present in model context.
