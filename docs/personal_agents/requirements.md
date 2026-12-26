# Personal agent requirements

[Stand-up tests](success_criteria.md) · [Trial decisions](verdicts.md) ·
[Open work](../../plans/personal_agents/README.md)

## Cross-cutting

- **C1.** Usable remotely from a phone or browser.
- **C2.** Run in the homelab Kubernetes cluster.
- **C3.** Support Codex subscription auth alongside Claude and other
  providers. Prefer LiteLLM. Allow another multi-provider path.
- **C4.** Prefer Langfuse for observability.
- **C5.** Personal data requires outbound restrictions on commands.
  Minimum domain allowlist, target default deny.
- **C6.** Personal-data users need direct access to LLM rollouts,
  including full requests, responses and available API details.
  A tool ledger alone falls short.
- **C7.** Validate declarative provisioning with actual Kubernetes manifests
  for the shortlisted topology.
- **C8.** Establish where state persists and how it survives recovery.
  For separate command execution, prove synchronization across hosts.
  A sandbox shared by harness and shell is an acceptable fallback.
- **C9.** Bound tool output before model input, both per result and across
  a turn. Truncate, paginate or link to a file. [Kagent failure](../../cluster/archive/2026_07_kagent/README.md)
  · [Platform comparison](../self_hosted_coding_agent_platforms.md).

## Preferences

- **W1.** Prefer [credential substitution](credential_proxy.md).
  The proxy holds the secret, the agent a placeholder. C5 still applies.
- **W2.** Prefer a separate execution Pod if durable recall (H4) survives.

## Public coder

- **P1.** Public repositories only. No personal data. May waive shell
  isolation and network restrictions for that scope.
- **P2.** Use a dedicated GitHub bot identity such as `agentydragon-agent`
  for PRs and review replies.
- **P3.** Plain OpenClaw is a candidate. Alternatives remain open.

## Personal-data agents

[Acceptance](../../plans/personal_agents/personal_data_agent.md#acceptance)
covers H1–H4 together.

- **H1.** Self-host the runtime independently of Claude Code Web.
- **H2.** Expose full traces (C6).
- **H3.** Isolate command execution from unrestricted networks (C5).
- **H4.** Save an explicit instruction and recall it in a later session.
  Any durable store qualifies.

### Deployment questions from the trials

- **B1. Sandbox names.** The [retired setup](../../cluster/archive/2026_08_openclaw_namespace_retirement.md)
  used a CLI shim for short names. Check legacy lookup or migration before
  adopting a new naming scheme. Otherwise remote sandboxes may be orphaned.
  The shim was `openshell-cli-compat.yaml`.
  [Original survey](https://github.com/agentydragon/ducktape/blob/89df2e334db6d054bc43d271373603cfc4806b84/plans/personal_agents/survey/cross_cutting.md#L536-L547)
  · [OpenClaw #114177](https://github.com/openclaw/openclaw/pull/114177)
  · [#115057](https://github.com/openclaw/openclaw/issues/115057).
- **B2. Whole-harness isolation.** [NemoClaw](verdicts.md#isolation-and-sandboxing)
  could keep inference and channel credentials inside the sandbox.
  Check whether commands can reach the harness process in that boundary.
- **B3. Split execution.** A clone vanished on 2026-07-28. Mirror sync
  on yield could capture partial writes. The [lab](findings/rough_edges.md)
  did **not** reproduce that loss. Check gateway file tools (#3556),
  interrupted sync and the independent [SSH failure](findings/openshell.md).
- **B4. Provisioning.** The [Lens operator](openshell_revival.md)
  delegated runtime Pods to `kubernetes-sigs/agent-sandbox`.
  [NVIDIA discussion](https://github.com/NVIDIA/OpenShell/issues/1719)
  · [Kagent control plane comparison](verdicts.md#control-planes).

## Knowledge garden

Tasks, plans, finances and general notes. [Tool survey](knowledge_garden.md).

- **K1.** Plain files in Git, with ordinary diffs and history.
- **K2.** Adopt existing garden software.
- **K3.** Agents can edit notes and live embedded components through files,
  including the data or definition of a Plaid spending chart.
- **K4.** Self-host a remotely usable web UI. Prefer backlinks, graph and tags.
- **K5.** Open question — which definitions, memory and workspace state
  belong outside the garden? Consider whether the harness can use Git directly.
