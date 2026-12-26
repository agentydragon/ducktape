# Action Service follow-ups

## Refuse requests the caller can perform directly

An Action that asks an operator credential to do something the caller's own credentials already allow should direct the caller to that direct path. Over 2026-12-11..16, eight `kubernetes_admin/pods_log` requests in `agentplane-staging` were approved by hand even though the `shared-diagnostics` account held by each Sandbox Identity already grants those reads. The earlier follow-up recorded this in [PR #25293](https://github.com/agentydragon/ducktape/pull/25293); [PR #27773](https://github.com/agentydragon/ducktape/pull/27773) extended the question to GitHub Actions.

This is a caller-side check, not a deny rule in a shared PolicySet. The [policy design](../../docs/action_policies.md#rejected) keeps caller-specific refusal out of PolicySets, whose grants are shared by every subject bound to them.

- For Kubernetes, evaluate a `SubjectAccessReview` as each `k8s-account-*` use set the caller's Identity holds. The egress proxy impersonates those accounts; the Identity itself is not a Kubernetes principal. Begin with `pods_log`, `resources_get`, and `resources_list`, which map directly to Kubernetes verbs and resources. Keep unmappable calls and inconclusive reviews on the existing operator path. See [agent RBAC](../../../cluster/docs/agent_rbac.md#kubernetes-accounts).
- For GitHub, check both the caller's effective egress grant and the GitHub account's permission for the requested operation on the exact target. A public repository alone proves neither write access nor access to CI logs. If either check is absent or inconclusive, keep the existing policy and operator path.
- A refusal should name the direct interface the caller can use. It must not be based on the broader Action Service credential or an approximate permission check.

## Deferred options

### Stable provider metadata in historical views

Historical Action views can look up provider names or other display values after they have changed. The receipt retains original IDs, while provider metadata may differ later ([Action Service contract](../SPEC.md#caller-admission-and-connection-authority)). Decide whether history should render only recorded arguments and results or snapshot display metadata when a request is decided. Automatic decisions and missing metadata need an explicit rule before any snapshot is promised.

### More MCP OAuth server compatibility

MCP linkage currently uses an operator-registered client ID, a projected client ID, or the shared Client ID Metadata Document; it does not register clients dynamically. A configured client secret is sent in the token request body (`client_secret_post`), not HTTP Basic. These are compatible with the current configuration and linkage implementation ([settings](../config.proto), [token exchange](../internal/linkage/flow.go)). Revisit dynamic registration only for a provider that requires it, and Basic authentication only for a provider that rejects the current method.

### Report partially skipped MCP tools

Discovery can offer a group while omitting individual tools whose metadata or schema cannot be used. The skipped names and reasons are logged, but a successful partial catalog clears `McpHealth.detail`; an operator cannot inspect the skipped tools through `ListActionGroups`. This differs from a wholly invalid catalog, which withdraws the group and reports an operator-only detail. A previous Tana failure was diagnosable only when the group was withdrawn. If partial catalogs make operator diagnosis difficult, expose the per-tool reason to operators and, if useful, a coarse count to workloads. Keep backend addresses and credential-bearing details out of workload views.

### Auto-approve selected Home Assistant service calls

The `home_assistant_entity_control` policy kind exists, but no factory or staging binding uses it. The current binding is the reviewed read-only Action subset; service calls stay on the human path. If an owner wants selected `ha_call_service` calls auto-approved, first compare the policy's reviewed argument keys with the pinned `ha-mcp` schema, then define allowed entities and services per caller. The factory belongs in `cluster/cdk8s/providers/agentplane/policy_set.py`; a corresponding binding belongs in `cluster/cdk8s/agentplane/actions_staging_policies.py`.

### One result shape for executors

The MCP edge and sampler share an [Action result formatter](../client/actionresult/results.go), which preserves an upstream MCP `CallToolResult` and wraps the JSON results of Sandbox and service executors. The shared [task DAG](../../plans/task_dag.md#decisions-and-tracks) owns the cross-service question: remove per-executor formatting only if every executor stores and returns an MCP `CallToolResult` without losing typed service results or error behavior.

### Select direct tools per Connection

Each external Connection currently draws from the same configured `direct_tools` list, narrowed by the bound caller's policy. If a concrete client needs a different list, or a workload needs direct tools, decide whether selection belongs to the ServiceAccount or Connection. Until then, the configured list plus caller policy remains the only selection mechanism.

### MCP Tasks interoperability

The shared [task-freezer plan](../../plans/task_freezer.md#harness_mcp_tasks_eval--compare-with-action-receipts) owns the adoption decision. The pinned evidence behind the deferral is Codex app-server 0.157.0 and Claude Code 2.1.252: Codex CLI has no MCP Tasks support, and Claude Code's active v2 `tools/call` path does not wire the task/input-request scaffolding. Verify pinned binaries again when reconsidering; release notes alone do not establish end-to-end harness support. The Anthropic CLI account feature flag is account-specific evidence, not a CLI capability claim. [PR #9673](https://github.com/agentydragon/ducktape/pull/9673) implemented the server-side `start_action_task` and `tasks/get` experiment and passed CI, but did not establish client support.

### Runtime catalog membership changes

`WatchActionGroups` reports group updates and `WatchExecutionProfiles` opens with a complete snapshot because profile configuration is static per replica. If group or profile membership becomes mutable at runtime, add removal frames and profile upserts, then test filtered membership changes and reconnects. Do not add these frames for today's roll-scoped configuration.
