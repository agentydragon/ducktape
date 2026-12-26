# Kubernetes MCP and Authentik

## Configured access

[`kubectl-passthrough-mcp`](../cdk8s/kubectl_passthrough_mcp.py) runs with
**the caller's Kubernetes permissions**. The scoped sandbox endpoint and its
provider were retired. [Machine MCP is parked](decisions.md#parked-application-manifests).

- [Server config](../cdk8s/kubectl-passthrough-mcp.toml) sets `require_oauth`,
  the external issuer and audience. `cluster_auth_mode = "passthrough"`
  forwards the caller JWT to kube-apiserver. The Pod service account has no
  Kubernetes grants. This shared-audience integration differs from the
  [general MCP flow](../../docs/mcp_remote_auth.md).
- [API server authentication](../terraform/main/infrastructure.tf) trusts
  that issuer for `kubectl-passthrough-mcp` and prefixes groups with
  `oidc-ksbx-groups:`. The prefix alone confers no sandbox restriction.
- [Authentik provider](../../tf/gitops/agent-machine-access/kubectl-common.tf)
  is public with PKCE. Use client ID `kubectl-passthrough-mcp` without a
  secret. Allowed redirects cover the localhost CLI callback, the server's
  browser callback and [Agentplane staging](../cdk8s/agentplane/staging.py).
  The former hosted Claude callback `https://claude.ai/api/mcp/auth_callback`
  is absent from this allowlist.

## Retired sandbox design

The April 2026 deployment fixed the token's `groups` at issue time. Its
`groups` scope mapping ran after `profile` and returned
`{"groups": ["kubectl-sandbox-users"]}` even for admins. RoleBindings matched
`oidc-ksbx-groups:kubectl-sandbox-users`. No exchange client or extra Secret
was needed. That fixed mapping does **not** describe the remaining endpoint.

### Hairpin + CiliumNetworkPolicy

A Pod could reach the same node's host-network Gateway via
`auth.allegedly.works`, but Cilium rejected the source namespace at the
Authentik Pod. Keep the public issuer reachable from browsers. The trial
Service URL exposed cluster-only discovery endpoints. The fix allowed the
client namespace in Authentik's ingress policy. [Current rules](../cdk8s/authentik/app.py).
A [later conntrack failure](lessons_learned/2026_09_25_own_node_gateway_ct_invalid.md)
stalled the handshake before it reached the listener.

### Discovery and registration failures

- `kubernetes-mcp-server` v0.0.60 decoded Authentik's HTML 404 for
  `/.well-known/oauth-authorization-server` as JSON and returned 500.
  The deployment moved to v0.0.63 for the fix. Authentik served OIDC metadata.
- The April discovery response lacked `registration_endpoint`
  ([upstream issue](https://github.com/goauthentik/authentik/issues/8751)).
  Claude Code reported `Incompatible auth server: does not support dynamic client registration`.
  Supplying `--client-id` and, when needed, `--callback-port` used the
  pre-registration. A shared client secret would have required distribution
  and coordinated rotation across installations.

### Exchange failure

The server's `token_exchange_strategy = "rfc8693"` failed at tool-call time
with `unsupported_grant_type`. Authentik advertised authorization code,
refresh, implicit, client credentials, password and device code grants.

[Grocy](../../grocy_mcp/README.md#auth) uses a different mechanism.
[OIDCProxy](../../mcp_infra/authentik_auth/provider.py) handles MCP clients.
The [request-scoped exchanger](../../mcp_infra/authentik_auth/token_exchange.py)
uses `client_credentials` with the user's JWT as the RFC 7523 client assertion.
Request and attach every mapped scope, including `ak_proxy`. Otherwise the
outpost can accept the token and supply empty identity headers.
