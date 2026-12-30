# Personal agents — open work

## Verify GitHub token rotation first

On 2026-07-29 a presence check printed the first 20 characters of the
`agentydragon-agent` PAT into a Claude Code transcript. Confirm revocation
of that PAT with the owner. If still valid, rotate and revoke it. Close
only on confirmation. Never print the value or a prefix.

[#5294](https://github.com/agentydragon/ducktape/pull/5294) centralized
the [encrypted source](../../cluster/cdk8s/external_creds/app.py)
`github-agentydragon-agent`. Moving it gives no evidence of rotation.
Check consumers including [staging egress](../../cluster/cdk8s/agentplane/egress_staging_credentials.py)
and [GitHub exporter](../../cluster/cdk8s/github_exporter/app.py).
Verify refresh and continued access without disclosing credentials.

Separately, cost a repository-scoped GitHub App installation token or
fine-grained PAT. Preserve fork pushes and PR creation. Check write scope
at GitHub independently of proxy policy and review all shared uses
([private repository pilot](../../agentplane/plans/gaffer_private_push.md)).

## Personal data

Apply the [acceptance tests](personal_data_agent.md#acceptance) to each candidate.

- **Google access.** Review [Airlock](../../cluster/cdk8s/airlock/app.py)
  `google` scope sharing per consumer. Compare separate clients and grants for
  independent consent, expiry and rotation. Include Drive Activity. Keep
  read credentials in staging egress and the separate `google-write` grant in
  [Google MCP](../../cluster/cdk8s/google_mcp.py).
- **TLS verification.** Investigate signals for clients disabling verification
  after trust failures ([F8](../../docs/personal_agents/findings/egress_and_tls.md)).
  Compare available command history with handshake failures on
  [Agentplane egress](../../haku/docs/security.md). Account for uncaptured
  commands and legitimate exceptions. A successful handshake alone says
  nothing about client verification.
- **Trace attribution.** Before agents share a model, verify each caller in
  Langfuse using two known requests. [LiteLLM](../../cluster/cdk8s/litellm/config.py)
  [tests](../../cluster/cdk8s/litellm/test_config.py) cover supplied
  `user_api_key_alias` and Agentplane Identity metadata through baggage
  promotion. Verify actual keys, searchable fields and viewer isolation.
  Consider separate projects for distinct retention or access needs.
- **Trace reads.** Reassess [web tier limits](../../cluster/cdk8s/langfuse.py)
  and client pagination with representative payloads in isolation.
  [F20](../../docs/personal_agents/findings/tooling.md#f20-trace-attribution-and-read-cost)
  gives the failure cases and low-volume workaround.

## Conditional experiments

- **Separate execution (W2).** If OpenClaw remains a candidate, cost a
  Kubernetes [`WorkerProvider`](../../docs/personal_agents/verdicts.md#workerprovider).
  Recheck VM assumptions, Pod setup, lease expiry, isolation (H3),
  interrupted sync and durable recall (H4).
- **Whole-harness sandbox (S5).** Revisit the OpenShell operator only with
  both custom startup and authenticated ingress. If S5 warrants a second
  gateway and privileged Docker-in-Docker, check admission and operating cost
  first. [F11 and F13](../../docs/personal_agents/findings/openshell.md)
  cover operator blockers and local startup. [F12](../../docs/personal_agents/findings/tooling.md)
  leaves cluster admission untested. [Revival guide](../../docs/personal_agents/openshell_revival.md).
- **Model limits.** On revival, probe only the chosen routes and measure
  input and output separately. Calibrate first. For a declared size, add a
  single candidate check to the [probe](../../openai_utils/probe_context_window.py).
  Reserve bisection for a required boundary. Use cheap models for shell,
  bootstrap, placeholder and memory checks.
  [GLM evidence](../../docs/personal_agents/findings/tooling.md#context-probe-cost).
