# Grocy MCP operations

## Deploy

[SF](../../tf/gitops/agent-machine-access/grocy-sf.tf) and
[Vallejo](../../tf/gitops/agent-machine-access/grocy-vallejo.tf) each federate
the MCP OAuth2 login provider into the household Grocy proxy. Reflector copies
`authentik/grocy-mcp-oidc-<household>` into the household namespace
(`client_id`, `client_secret`, `grocy_proxy_client_id`).

[cdk8s](../../cluster/cdk8s/grocy/mcp.py) supplies settings and OAuth state.
When set, `GROCY_MCP_CONFIG_FILE` must point to a regular YAML file or startup fails.

## End-to-end verification

After reconciliation, unauthenticated `GET /mcp` should return 401 with
`WWW-Authenticate: Bearer resource_metadata=…`. Connect over HTTP and list
`locations` with `entities_list`. Expect that user’s household records.
For empty results check [exchange scopes and identity headers](../README.md#auth),
then record permissions.

## Refresh the OpenAPI spec

Update the Grocy release URL and SHA-256 for
[`@grocy_openapi_spec`](../../devinfra/bazel/artifacts.MODULE.bazel).
Run `bbr test //grocy_mcp:test_server //grocy_mcp:test_e2e` to check FastMCP
registration (e.g. empty enums) and responses against the container.
