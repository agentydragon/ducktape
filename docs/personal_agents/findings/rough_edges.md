# OpenClaw trial results and limits

[Stand-up tests](../success_criteria.md) · [Finding index](README.md)

## What ran

- `oc-plain` passed S1–S4 together on a plain Deployment. It also confined
  the whole Pod, the property sought by S5. With `sandbox.mode: "off"`
  the shell shared the harness container. Verify effective UID and access
  to harness state before considering personal data.
- `openclaw agent` reported `"transport":"embedded","fallbackFrom":"gateway"`.
  `openclaw gateway status` against `ws://127.0.0.1:18789` returned
  `device identity required`. Same PVC and NetworkPolicy, but channel
  traffic through the gateway remains unverified.
- Explicit `MEMORY.md` content was recalled verbatim in a new session.
  The file survived a Deployment rollout. At 8h+ uptime one command and
  fresh-session recall still worked. Multi-day stability unknown.
- Fast clones survived multiple turns in mirror mode. A yielding clone
  also survived in the lab. The production loss mechanism remains unresolved.
  [Worker alternative](../verdicts.md#workerprovider) untried.

## OpenShell and operator hazards

- **Never `kubectl exec` into an OpenShell sandbox Pod.** This reproduced
  persistent SSH relay failure (`ECONNREFUSED`). Recreation restored it.
  Rebinding `/run/openshell/ssh.sock` under `--mode=process` fits the
  evidence. Direct observation required unavailable root access.
  The production trigger remains unknown. Investigate probes, sidecars
  and second gateways before unattended use. [F1–F3](openshell.md).
- Sandbox egress depended on process launch. The OpenClaw operator
  allowed unrestricted HTTPS. The tested `agents.x-k8s.io` `Sandbox`
  lacked a network policy field. [F4](egress_and_tls.md) used a separate
  network boundary.
- Distinct `OpenClawInstance` objects sharing an agent ID derived the same
  sandbox name. The lab attached to production. Use distinct IDs.

## Probe checks

- Inspect `openclaw config schema` and run `openclaw config validate`.
  Kubernetes validation missed bad fields. YAML `off` became boolean
  `false`. Quote `"off"`. Other modes were `non-main` and `all`.
  `bind` rejected `all`. Accepted values were `auto`, `lan`, `loopback`,
  `custom` and `tailnet`.
- Without `tools.sandbox.tools.allow`, `DEFAULT_TOOL_ALLOW` stripped
  `memory_get` and `memory_search` despite `tools.allow`. Gateway logs
  showed only `exec`, `process` and `session_status`.
- `kubectl auth can-i` said yes where `pods/log` and `pods/exec` returned 403. WebSocket exec needed `get` alongside `create`.
- Use a non-secret positive control. A `/proc` search missed a renamed
  variable. Shell default expansion (`${VAR:-NO}`) printed a [token prefix](../../../plans/personal_agents/TODO.md#verify-github-token-rotation-first).
  [Filler density](tooling.md#context-probe-cost) inflated a nominal 360k prompt.
- Allow a bootstrap turn for new IDs and a confirmation turn for
  destructive commands.
