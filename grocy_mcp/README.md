# Grocy MCP

One server per household (`sf`, `vallejo`). Connect to
`https://grocy-mcp-<household>.allegedly.works/mcp`.
[Operations](docs/operations.md) · [Eval CLI](eval/cli.py) (fresh Grocy per case) ·
[Backlog](TODO.md) · [Alternatives](docs/grocy_alternatives_2026_04.md)

## Auth

Keep the MCP endpoint outside forward auth. FastMCP `OIDCProxy` handles
claude.ai dynamic registration, PKCE and the Authentik callback.

Per invocation, [token exchange](../mcp_infra/authentik_auth/token_exchange.py)
uses the upstream JWT from `CurrentAccessToken` as the `client_credentials`
assertion (RFC 7523). Never forward the wire bearer or cache across calls.
The resulting [client](server.py) calls `https://grocy-<household>.allegedly.works/api/…`
with a household proxy token. The embedded outpost injects `X-Authentik-*`.

Request **`openid email profile ak_proxy`** and attach those mappings to the
proxy provider. Missing `ak_proxy` can yield success with empty identity headers.

## Tool surface

Use tools for claude.ai (resources invisible to the model in April 2026).

- [Generated routes](fix_openapi_spec.py) require [`TOOL_OVERRIDES`](tool_metadata.py)
  entries for name, description additions and enablement. FastMCP binds a
  client to each tool. [Invocation-local copies](request_scoped_openapi.py)
  preserve route metadata and isolate credentials. Grocy response schemas
  drift, so strip them and check [e2e behavior](test_e2e.py).
- [Batch tools](batch_tools.py) run items concurrently. Check every
  `kind: "error"`. Successful stock operations return a `transaction_id`
  for `transaction_undo`. There is no batch rollback. Follow the
  [retry policy](batch_context.py) when a mutation may already have applied.
