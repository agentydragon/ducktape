# Personal agents — decisions from the OpenClaw trials

[Findings F1–F20](findings/README.md) record measurements.
[Survey and sources](https://github.com/agentydragon/ducktape/tree/89df2e334db6d054bc43d271373603cfc4806b84/plans/personal_agents/survey)
cover OpenClaw `v2026.7.1` and `@openclaw/openshell-sandbox@2026.7.1`.
When they disagree, prefer measurements for the tested setup.
[Public Coder](../../cluster/parked/public-coder-agent/README.md) is parked.

## Harnesses

Choose for tool-output limits, trace capture and workspace persistence.
Evaluate isolation separately. None of the shortlisted harnesses supplied
all required Kubernetes wiring.

- **OpenClaw** met the single oversized result case (C9), with per-turn
  transcripts and LiteLLM tracing. Aggregate output per turn remains a
  separate risk.
- **Hermes** supported non-root deployment with one volume. Only SSH, Modal and Daytona
  looked pod-compatible among six backends. Docker needed the host socket,
  Singularity targeted HPC, no first-party Kubernetes integration.
- **QwenPaw** eliminated on sandboxing alone. Harness merits unevaluated.
- **OpenHarness/Ohmo, Letta, RustFox, Moltworker** lacked a Kubernetes path
  (C2). Moltworker required cloud hosting.
- [Kagent retirement](../../cluster/archive/2026_07_kagent/README.md) —
  noisy tool results exceeded prompt limits in `Agent`/`SandboxAgent`.
  This finding concerns the runtime, independent of `AgentHarness`.

## Isolation and sandboxing

- **Public Coder** used a Deployment with NetworkPolicy and intercepting
  proxy. The OpenClaw operator's `OpenClawInstance` allowed unrestricted
  TCP/443. Another NetworkPolicy cannot subtract that grant (F3).
- **NemoClaw** put harness and shell inside one Landlock, seccomp and
  network namespace boundary. Credential redaction alone cannot satisfy W2.
  Single-host systemd/Docker installer, degraded remote driver. The community
  Kubernetes wrapper required a privileged Pod and Docker socket.
- **QwenPaw** fell back from Bubblewrap to Landlock in an unprivileged Pod.
  Its denylist omitted its own credentials, `network_allow=["*"]` left
  outbound traffic open and processes shared PIDs and `/proc`. Landlock's
  network controls require kernel 6.7+ and scope ports, inadequate for FQDNs.
- **OpenShell operator** discarded the image entrypoint, reserved
  `OPENSHELL_*` environment keys and offered no suitable ingress (F11).
  A custom image alone cannot fix this. F13 reached startup locally with
  the Docker driver.
- **OpenShell execution** wedged permanently. F1 reproduced it with a
  second supervisor invocation. The production trigger remains unknown.
  F2 found per-process enforcement that missed processes from `kubectl exec`.
  Three sandboxes aged 39h–2d11h with zero restarts and only gateway config
  polling left service health unverified. [Removed in #3607](https://github.com/agentydragon/ducktape/pull/3607).
  [Revival gates](openshell_revival.md).

## Control planes

- **Kagent `AgentHarness`** fit the desired API (OpenShell, OpenClaw or
  NemoClaw backends, `network.allowedDomains`, channel bindings, gateway
  startup and config). Reinstating a pre-1.0 control plane was too costly.
  [Retirement state](../../cluster/archive/2026_07_kagent/README.md#retirement-state).
- **Kagent `Agent` BYO** needed an A2A adapter (JSON-RPC/SSE,
  `.well-known/agent.json`) for a CLI. Isolation depended on separate
  agentgateway or Agent Substrate tooling.
- **`OpenClawInstance` + `OpenShellSandbox`/`OpenShellPolicy`** still
  inherited unrestricted HTTPS (F3).

## Credentials

- [Iron proxy decision](credential_proxy.md) — placeholder substitution
  covered Git HTTPS and API calls (F15–F16). The exec tool stripped
  `GITHUB_TOKEN` (F7). Reading a token from disk also risks persisting it in
  session memory (F10).
- The Iron `oauth_token` example suggested a Gmail refresh flow.
  [Lab checks](../../plans/personal_agents/personal_data_agent.md#if-evaluating-iron-again)
  remain open. Avoid building a broker merely to duplicate token refresh.
  Response policy belongs at the authorization boundary.
- Keep provider tokens outside agent-readable namespaces.
  [Airlock](../../cluster/cdk8s/airlock/app.py) mirrors Google reads to staging
  egress and writes to Google MCP.

## Egress and TLS

[F4, F8, F17–F18](findings/egress_and_tls.md) cover the tested images.

- NetworkPolicy forced traffic through the proxy even without `HTTP_PROXY`.
- Mitmproxy CA regeneration broke trust after restart. The client silently
  disabled verification. The trial moved to a stable cert-manager CA
  and the system trust store.
- OpenClaw stripped `GIT_SSL_CAINFO`. GnuTLS-backed Git ignored
  `SSL_CERT_FILE` and `CURL_CA_BUNDLE`. Node silently ignored a missing
  `NODE_EXTRA_CA_CERTS` file and reported `SELF_SIGNED_CERT_IN_CHAIN`.

## Model routing

The trial chose CLIProxyAPI's `anthropic/` interface for Codex subscriptions.
LiteLLM's native `chatgpt/` path required streaming
([#25429](https://github.com/BerriAI/litellm/issues/25429)), encountered
Cloudflare 403s ([#27175](https://github.com/BerriAI/litellm/issues/27175))
and lost [Responses traces](../../cluster/cdk8s/litellm/docs/langfuse_tracing.md).
Both paths refreshed independently. LiteLLM required a single writer
on its OAuth PVC. Headless `codex exec` remained the fallback.

## Knowledge garden (K1–K5)

[Tool comparison and ranking](knowledge_garden.md). K5 still needs a
decision on separating harness state and garden content.

## WorkerProvider

[Source review](https://github.com/agentydragon/ducktape/blob/89df2e334db6d054bc43d271373603cfc4806b84/plans/personal_agents/survey/cross_cutting.md#L599-L637)
only. Public Coder ran with `sandbox.mode: "off"`. No Kubernetes
worker trial established W2.

- OpenClaw shipped a pinned shallow Git pack. Results staged under
  `refs/openclaw/worker-results/` survived gateway failure. A three-way
  merge against the dispatch manifest preserved local changes on conflict
  and named the staged ref. The OpenShell mirror replaced a whole tree
  on yield without a merge base.
- Workers authored history without standing model, forge or cloud
  credentials. The gateway adopted commits and owned pushes and PRs.
- `registerWorkerProvider` exposed the provider interface. Bundled
  `crabbox` leased cloud VMs. [Pod feasibility checks](../../plans/personal_agents/TODO.md#conditional-experiments).
