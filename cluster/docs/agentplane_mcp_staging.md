# Agentplane staging MCP deployment

The public MCP origin is `https://agentplane-actions-staging.allegedly.works`; the standalone MCP
edge serves `/mcp` and external OAuth there. The integration app at
`https://agentplane-staging.allegedly.works` owns operator login, Connection management, consent,
and Action review. The edge owns external Connections, grants, OAuth tokens, and ConnectionService.
Consent and rebind bind a Connection to a live policy-namespace Identity by name and exact Kubernetes
UID. The edge resolves each external bearer against its active grant and current Connection binding,
then presents its own projected Action-audience bearer with typed Connection, grant, and effective
Identity provenance. Action Service authenticates the configured `mcp-edge` actor, records the
effective Identity on the request, and retains upstream MCP linkage and CIMD.

## Ownership and boundaries

- `tf/gitops/sso-providers/provider_agentplane_mcp.tf` owns the separate Authentik OAuth client,
  Rai-only access binding, managed-user UUID mapping, persistent token-signing and OAuth-storage
  encryption keys, provider-derived OAuth settings, and the reflected `agentplane-mcp-oauth` Secret.
  Its client secret and provider settings are mounted by the edge; staging carries only the path to
  the provider settings file, so Terraform remains the authority for managed-user UUID/UID bindings.
  App login and Action operator federation keep their existing clients and credentials. The provider callback is exactly
  `https://agentplane-actions-staging.allegedly.works/auth/callback`, not the app login callback or
  an external client's DCR redirect URI.
- The edge OAuth adapter checks the upstream issuer and UUID subject, then maps that identity to
  the same UUID under the existing Action operator issuer. It does not authorize by username,
  browser-supplied identity, or arbitrary upstream login.
- Terraform creates the Secret in `authentik`; Reflector copies it only to `agentplane-staging`.
  The MCP edge reads its complete static settings from its typed ConfigMap and reads the
  provider-owned OAuth settings file plus client secret from the reflected Secret read-only. It
  validates the settings file once during startup. The Action Service has no external OAuth
  configuration or credential mount. Reloader restarts the edge when the Secret changes.
- External Connection, grant, enrollment, and OAuth state belong only to the MCP edge database;
  Actions retains upstream MCP server linkage and OAuth token state. The edge stores local opaque
  tokens only as hashes; recoverable upstream refresh tokens remain plaintext in PostgreSQL, which
  the operator accepts for this rollout.
- The Gateway exposes only exact OAuth/MCP paths publicly. REST, operator methods, health, and API
  docs remain off the public route. Cilium admits the Gateway's `ingress` identity to the edge;
  it does not admit arbitrary in-cluster clients. For Action calls, the edge presents its projected
  Action-audience bearer and delegates the effective Identity with typed Connection/grant provenance.
  The edge checks the live grant, binding, and exact Identity UID before dispatch; Action Service
  authenticates the configured `mcp-edge` actor and validates the effective Identity through its
  method-scoped delegation rule.
- Authentik discovery/JWKS/token traffic uses the existing TLS-SNI-bounded egress to
  `auth.allegedly.works`. No forward-auth outpost is inserted into MCP streaming. The public
  hostname uses the existing wildcard DNS record and Gateway wildcard certificate.
- Hosted Environments call native Action gRPC through the credential-holding sidecar. The sidecar
  presents the Environment runner SVID to Action Service through an opaque CONNECT tunnel, and the
  service resolves it against live Environment state. This route uses no HTTP facade, bearer-token
  substitution or proxy caller assertion. A workload does not authenticate to `/mcp` and receives
  no operator or OAuth-management authority. See the [Action Service caller
  contract](../../agentplane/action_service/SPEC.md#caller-admission-and-connection-authority).

The upstream provider includes `offline_access`, which Authentik requires alongside the requested
scope to issue refresh tokens ([provider documentation](https://docs.goauthentik.io/add-secure-apps/providers/oauth2/)).
The Fernet key uses 32 cryptographically random bytes from Terraform's `random_id`, encoded as
padded URL-safe base64 ([resource documentation](https://registry.terraform.io/providers/hashicorp/random/latest/docs/resources/id)).

## Acceptance after deployment

Use these deployment acceptance checks after the image and route changes reconcile:

1. Check Terraform/Reflector delivery, Flux readiness, the intended app, Actions and edge serving
   image revisions, successful startup migrations and Secret references without printing Secret contents. Confirm
   the public route resolves to the edge and private REST/operator paths are not routed publicly.
2. Add the MCP URL in Claude.ai. Complete DCR, log into the integration app, name the Connection,
   select the intended live Identity, and authorize. Confirm upstream login returns through the
   edge's `/auth/callback` and then to the client's registered callback. Denial creates no active
   grant.
3. Submit a harmless Action from the external client. Inspect its effective Identity in the
   integration app and verify its UID matches the Connection's current bound Identity; independently
   verify an active grant belongs to that Connection in ConnectionService. A rebind can make the
   grant's original consent Identity differ from the current binding. Allow the request and recover
   the same safe result. Confirm exactly one Execution. The edge sends typed Connection/grant
   provenance with each Action RPC; the request records the effective Identity. Deny another request
   and confirm no execution.
4. Test token refresh, edge restart with the retained database, same-key submission replay, and
   recovery of existing receipts. Unbind the Connection and confirm old access/refresh credentials
   no longer authorize new work; immutable history remains and already-claimed execution is not
   killed.
5. From a hosted Environment, run the CLI catalog and harmless submission/receipt flow over native
   Action gRPC through the credential-holding sidecar. Confirm Action Service admits the runner
   SVID, while central egress carries service TLS opaquely through CONNECT without bearer-token
   substitution or a proxy caller assertion. This requires no DCR and must not acquire operator
   authority.

The app supports explicit Connection rebind and confirmed reconnect during consent. Policy editing,
upstream credentialed tool migration, and Haku retirement remain outside this deployment check.
