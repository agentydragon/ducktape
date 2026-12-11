# External-client dynamic registration

`//agentplane/mcp_edge/internal/authserver:sdk_dcr_test` starts the production Go MCP and OAuth handlers
with real PostgreSQL and runs the MCP Python SDK `ClientSession` over Streamable HTTP.
The [wire helper](../mcp_edge/internal/authserver/dcr.py) checks the 401 Bearer challenge, same-origin
protected-resource and authorization-server metadata, JSON content types, RFC 7591 status 201,
one registration per client, persisted public-client metadata, and the generated authorization URL
with PKCE and state. It checks both loopback and hosted-style HTTPS redirect URIs and stops at the
SDK redirect callback before authorization or token exchange. The auth-server fixture supplies
upstream OIDC discovery.

`//agentplane/app:test_external_mcp` runs the production App, Edge, Actions and Policy Controller
with PostgreSQL and a signed OIDC fixture. It signs into the App, grants the client a Connection
through the operator API, then denies an externally submitted Action through that API. It reads
the retained denial back with the caller's exact Identity UID and Connection grant provenance.

`//agentplane/system_tests/suites/mcp:test_delegation` opens a fresh SDK connection against the
deployed Edge image and generated configuration through the k3s Service and port-forward
([deployment guide](deployment/README.md)). Setup checks that the unauthenticated challenge
advertises discovery on the configured loopback Edge URL, then registers, completes operator
consent and OAuth through Dex with the fixture CA, and initializes the authenticated MCP session.
The case exercises the granted Identity and Action boundaries with the App scaled to zero.
