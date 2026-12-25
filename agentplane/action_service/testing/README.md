# Action Service test fixtures

[`executortest`](executortest/) checks execution outcomes and decodes typed Action results.
[`serviceexec`](serviceexec/) provides recording peers for Environment, Dispatcher and History executor tests.

## MCP fixture selection

| Boundary under test                                       | Fixture                                                                                                                                                                                                                          |
| --------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Action Service startup, upstream MCP recovery and linkage | `//agentplane/action_service/cmd:integration_test`, including its local upstream MCP peer in [main_test.go](../cmd/main_test.go)                                                                                                 |
| The OAuth linkage flow, token refresh and discovery       | `//agentplane/action_service/internal/linkage:integration_test`, against the local [`oauthprovider`](oauthprovider/)                                                                                                             |
| A linked server's tools as an OAuth group's Actions       | `//agentplane/action_service/internal/mcpexec:integration_test`                                                                                                                                                                  |
| The App's linkage callback                                | `//agentplane/app/internal/httpapi/operator:routes_test`                                                                                                                                                                         |
| External MCP/OAuth serving and edge composition           | `//agentplane/mcp_edge:runtime_test`, `//agentplane/mcp_edge/internal/authserver:integration_test`, `//agentplane/mcp_edge/internal/connections:integration_test`, and `//agentplane/mcp_edge/internal/mcpserver:mcpserver_test` |

No test links against a third-party authorization server. A test that needs one can run Dex as a
process beside the [host gateway stack](../../env/e2e/testing/gateway.py).
