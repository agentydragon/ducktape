# Public Coder credential proxy decision

[Parked deployment](../../cluster/parked/public-coder-agent/README.md) ·
[Agentplane egress contract](../../agentplane/egress/SPEC.md) ·
[Migration #5140](https://github.com/agentydragon/ducktape/issues/5140) ·
[Console investigation #5306](https://github.com/agentydragon/ducktape/issues/5306)

## Why intercept HTTPS

Keep provider credentials outside the agent while preserving Git remotes
and `gh` defaults. A reverse proxy sufficed for configurable endpoints
(e.g. LiteLLM virtual keys). On two Envoy listeners, reverse injection
worked (200) but the forward listener saw only opaque `CONNECT` traffic
(GitHub 401). The trial needed TLS termination with a workload-trusted CA.

## Iron contract

[F7 and F10](findings/credentials.md) · [F15 and F16](findings/egress_and_tls.md)

- `replace` swapped `GH_PAT=proxy-github-placeholder` only on scoped hosts.
  This let the agent discover the credential interface. With `inject`
  a client seeing no token could stop before trying. Without a placeholder
  the client could still send an unauthenticated request.
- In explicit proxy mode, `require: true` on `secrets` rejected headerless
  `CONNECT` with 403. Method/path allowlists needed a paired
  `methods: ["CONNECT"]` rule.
- Iron decoded, substituted and re-encoded Git's Basic authentication.
  A 3.9 MB push passed despite the 1 MiB `max_request_body_bytes` default.
  Our mitmproxy addon covered only Bearer. Iron added a young Go dependency
  but expressed host, method and path policy declaratively.
- Missing `secretKeyRef` source or key blocked startup with
  `CreateContainerConfigError`. An empty value could surface as a 401.
- Enforce fork scope at GitHub. Sanitize client auth headers and audit
  persisted checkout credentials in `.git/config`. Clearing
  `credential.helper` alone leaves explicit auth headers intact.

## Other candidates

[Original comparison](https://github.com/agentydragon/ducktape/blob/89df2e334db6d054bc43d271373603cfc4806b84/plans/personal_agents/credential_proxy_options.md).

- **kloak** substituted at `SSL_write`. A missed hook left the placeholder.
  Node exported that symbol, but stripped runtimes needed version- and
  architecture-specific offsets plus a privileged eBPF DaemonSet per node.
  Splitting possession from proxy policy remained untested.
- **Infisical/agent-vault** required UI and Postgres policy state outside Git.
  **onecli** offered per-agent scope at the cost of a gateway, dashboard and store.
- **Squid** trial initially blocked on a GnuTLS build. The later
  [7.6 spike](../../cluster/archive/2026_09_squid_egress_spike/k8s/README.md#findings)
  tested destination-scoped Bearer and Basic substitution on bumped requests.
- **OpenShell supervisor** could scope use to individual binaries like
  `/usr/bin/git` and `/usr/bin/gh`, but required the
  [whole harness inside the sandbox](verdicts.md#isolation-and-sandboxing).
- **`gh-aw-firewall`** covered LLM credentials and left the GitHub token in
  the runner. **Secretless** expected plain HTTP. **Arcade, Composio and
  Nango** replaced the Git interface with hosted tools.
