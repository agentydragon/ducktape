# Remote MCP authorization

[HTTP authorization, MCP 2025-11-25](https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization)
defines the flow below. [Kubernetes and Authentik](../cluster/docs/mcp_oauth_authentik_notes.md)
records the integration and its failure modes.

## Discovery

1. Start with the full MCP URL. On `401`, use the Bearer challenge's
   `resource_metadata` URL. Otherwise try RFC 9728 metadata with the endpoint
   path, then at the origin root. For `/public/mcp`, try
   `/.well-known/oauth-protected-resource/public/mcp` before
   `/.well-known/oauth-protected-resource`.
2. Select an issuer from `authorization_servers`. For an issuer path `/tenant`,
   try `/.well-known/oauth-authorization-server/tenant` (RFC 8414),
   `/.well-known/openid-configuration/tenant`, then
   `/tenant/.well-known/openid-configuration`. For a root issuer use the
   first two without the suffix. Use the advertised endpoints.
3. Verify PKCE support in `code_challenge_methods_supported`. Stop if absent.

## Client identity

For clients supporting all three mechanisms, the specification recommends this order.

1. Reuse an existing registration for this server. Configure its client ID and,
   for confidential clients using secret authentication, the client secret.
2. If `client_id_metadata_document_supported` is true, the client can identify
   itself by its HTTPS Client ID Metadata Document (CIMD) URL.
3. If advertised, `registration_endpoint` offers dynamic client registration
   (DCR, RFC 7591).

[Agentplane linkage](../agentplane/action_service/README.md#mcp-discovery-and-execution)
configures a fixed ID or shared CIMD per upstream. [Link start](../agentplane/action_service/internal/linkage/flow.go)
rejects missing CIMD support when configured for it. The
[inbound OAuth server](../agentplane/action_service/README.md#external-oauth)
has its own registration policy.

## Authorization code and scopes

- Use HTTPS endpoints and a registered HTTPS or localhost redirect. Validate
  the exact redirect and check callback state. Use PKCE even for confidential
  clients, with `S256` where supported. Send the challenge at authorization
  and the verifier with the returned code at token exchange.
- Supply the MCP resource URI in both requests (RFC 8707). Send the access
  token as `Authorization: Bearer …` on MCP requests. Keep tokens out of URLs
  and logs. The server validates audience. Use separate credentials for
  downstream services.
- For `403 insufficient_scope`, read the challenge, request the additional
  permissions needed for the action and bound retries after consent.

Separate extensions cover [machine credentials](https://modelcontextprotocol.io/extensions/auth/oauth-client-credentials)
(secret or signed assertion) and [enterprise-managed authorization](https://modelcontextprotocol.io/extensions/auth/enterprise-managed-authorization)
through an organization’s identity provider.
