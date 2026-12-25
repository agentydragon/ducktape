# TODO — Agentplane Action Service

Gaps to close if a workflow needs them; none is committed.

## Provider metadata in historical Action views

Decide what point in time a historical Action should represent. Live provider lookups can return
names or values that changed after submission. Compare rendering only the recorded arguments and
result with snapshotting display metadata before the Action enters history, for example when it is
approved or denied. Decide how to handle automatically decided Actions and missing metadata.

## Dynamic Client Registration for MCP OAuth linkage

`linkage.Server` requires either a registered `client_id` or the shared Client ID Metadata
Document, so linkage cannot register a client at link time via RFC 7591.

## `client_secret_basic` token-endpoint authentication

`internal/linkage/flow.go` configures `oauth2.AuthStyleInParams`, sending a confidential client's secret in
the form body (`client_secret_post`), so an authorization server requiring HTTP Basic client
authentication cannot be linked.

## Per-group Agent tool denylist

An MCP binding offers every upstream tool as an Action. A group could name tools to hide from
discovery and refuse at admission, such as GitHub's Copilot delegation tools.

## Expose half-broken group states and their reasons

A group is `available` while it silently lacks tools: `mirror` leaves out each tool the catalog cannot hold
(an input schema that is not a JSON object, a pattern whose evaluation cannot be settled, an over-long description,
a duplicate name) and only logs `MCP tools skipped`. Nothing in
`ListActionGroups` says a tool is missing or why, so a group that looks healthy is not told apart from a complete
one, and the Tana outage's cause was readable only in `McpHealth.detail` and the executor logs. Add the skipped
tools with their reasons to `McpHealth` (for example a repeated `{tool, reason}`), present for operators only like
`detail` since a reason can name backend details, with a coarse count a workload may see. Consider the same for the
other partial states: a session that is up but whose last refresh failed, and a catalog that is stale.

## Wire up Home Assistant entity control

The `home_assistant_entity_control` policy kind (`policies/home_assistant_entity_control.py`) exists
but no `PolicyBinding` references it, so `ha_call_service` still waits for the operator.
Wiring it up is for the owner's agents: choose the entities and the services each may use, add an
`AutoApproveIf` factory in `cluster/cdk8s/providers/agentplane/policy_set.py`, and bind the set in
`cluster/cdk8s/agentplane/actions_staging_policies.py`. First re-check the kind's reviewed argument
keys against the pinned ha-mcp's `ha_call_service` input schema.

## Executors that answer as MCP tools

The MCP edge and sampler share an [Action result formatter](actionresult/results.go). It
relays an MCP group's stored `CallToolResult` and wraps the JSON objects returned by the Sandbox
and other service executors. If all executors store a `CallToolResult`, the formatter can drop
its per-executor dispatch.

## Submit only if a policy decides

An agent that would rather not spend the operator's attention has no way to ask `request_action`
to run an Action only if a policy decides it, and to be told the refusal instead of queuing it for
a human. `SubmitActionRequest` with `decided_only` already refuses that way for direct tools, before anything
is persisted.

## Refuse an Action the caller's own permissions already cover

### GitHub

Deny a GitHub Action when the requesting agent can already perform the same operation on
the same target directly as `agentydragon-agent`. Tell the agent how to make the request
through its own GitHub API access. Check both the caller's effective egress grant and the
account's permissions for that operation. A public repository alone proves neither write
access nor access to CI logs. If direct access is absent or uncertain, keep the normal
Action policy and approval path.

### Kubernetes

Action Service holds a `kubernetes_admin` call (run with the operator's cluster-admin credential)
for a human even when the caller's own `kubectl` access could do the same thing. Over
2026-12-11..16, 8 `pods_log` calls in `agentplane-staging` were approved by hand although the
`shared-diagnostics` account every Sandbox Identity holds already grants logs there.

Consider refusing such a call with a pointer to the direct path. The check is a
SubjectAccessReview as each Kubernetes account the caller's Identity holds a `k8s-account-*` use
set for (the egress proxy impersonates those accounts; [agent RBAC](../../cluster/docs/agent_rbac.md#kubernetes-accounts)),
not the Identity itself. A call it cannot map to a verb/resource, or whose review fails, still goes
to a human. Start with `pods_log` and `resources_get`/`resources_list`, which map directly.
It needs a policy kind that can refuse; sets have no deny form today ([action policies § Rejected](../docs/action_policies.md#rejected)).

Precedent: Haku Console auto-denied a Kubernetes passthrough call its caller's own SubjectAccessReview
already allowed (`haku/console/auto_approval/kubernetes.py`,
`haku/console/grants/kubernetes/kubectl_passthrough_policy.py`, removed in #8877).

## Direct tools per Connection

Every external Connection sees the same configured `direct_tools`, narrowed only by its
ServiceAccount's policy. A client that should see a different set, or a workload that should see
any, needs a per-caller selection, e.g. on the ServiceAccount or the Connection.

## Expose Actions as MCP tasks only once every harness supports the extension

Added 2026-12-10 after closing PR #9673, which implements `start_action_task` and `tasks/get`
and passed CI; the implementation stays available there.

The benefit would be one protocol: MCP tasks carrying our async work in place of the separate
Action request, receipt and event surfaces. That holds only if every harness we target implements
the tasks extension, and they do not. Codex CLI has no MCP tasks support, and the pinned captures
to re-check are Codex app-server 0.157.0 and Claude Code 2.1.252
([driver tools](../docs/driver_tools.md)). In 2.1.252 the active v2 `tools/call` path does not wire
the task and input-request scaffolding, so driver-hosted MCP task semantics must stay unsupported.
Claude CLI additionally sits behind an Anthropic account feature flag the operator's account lacks,
which is account-specific and not evidence about the CLI itself; both readings are recorded in
PR #9673's comments.

Adopting tasks now keeps two representations of one execution alive, the tasks tools and the
ordinary Action surface, for as long as any targeted harness lacks task support, which is the cost
without the saving. Revisit when each harness we intend to support implements MCP tasks end to end
in its pinned version, checking pinned binaries rather than release notes, and re-run the comparison
the plan asks for
([`HARNESS_MCP_TASKS_EVAL`](../plans/task_freezer.md#harness_mcp_tasks_eval--compare-with-action-receipts)).

## Extend catalog watches if resource membership becomes dynamic

`WatchActionGroups` now covers all executors with explicit filters, field selection and
upserts. MCP connection health is part of the group view. `WatchExecutionProfiles` sends
a complete snapshot because profile configuration is static per replica. Today a reconnect
replaces each set on a roll. If groups or profiles become removable at runtime, add explicit
removal frames and profile upserts. Test filtered membership changes and reconnects without
exposing operator-only diagnostics or waking tool consumers for health-only changes.
