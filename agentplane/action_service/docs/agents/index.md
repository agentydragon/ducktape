# Agentplane Actions

> Discover and execute catalogued operations under your Identity's auto-approval policy or an operator's decision.

Use the configured CLI or direct tools as your Identity. If a service is missing or refuses
authentication, see `/platform/rpc_troubleshooting.md`. A Session ID does not select an owner or
grant access. The operator routes are not a workload API.

List group keys and Action names with `agentplane rpc actions ListActionGroups '{"fieldMask":"actions.name"}' | jq -c '.actionGroups[]? | {key, actions: [.actions[]?.name]}'`. Fetch the chosen Action's argument schema with
`agentplane rpc actions GetAction '{"groupKey":"GROUP","actionKey":"ACTION"}'`. Check `agentplane rpc actions GetActionPolicy '{}'` for your current
bindings, expiry, and exact argument constraints. A catalog entry alone grants nothing.
`agentplane actions --help` lists every command. Use `agentplane guide /actions/index.md` or
`docs__GetGuide(path="/actions/index.md")` for this page. Pass a workflow path below unchanged to either
client. In MCP, discover Actions with `actions__ListActionGroups` and inspect an Action
with `actions__GetAction`.

Execution-profile Actions show their accepted IDs in `agentplane rpc actions GetAction` or MCP `actions__GetAction`.
Discover profiles with `agentplane rpc actions ListExecutionProfiles '{}'` or MCP `actions__ListExecutionProfiles`, and inspect one
with `agentplane rpc actions GetExecutionProfile '{"profileId":"ID"}'` or MCP `actions__GetExecutionProfile`. Submit a multi-profile Action
with `executionProfileId` in the CLI request, or `execution_profile_id` in MCP `actions__SubmitActionRequest`. Auto-approval requires a rule matching that profile ID, Action and arguments.

Session and Environment results reflect the selected principal. Follow pagination within that scope.
An empty list or `NOT_FOUND` can mean the target is outside your view. See `/actions/session_delegation.md` for
the scopes of Environment, Dispatcher and History reads and for operator-approved lookup.

Prefer your own Kubernetes access, allowed egress credentials, or matching auto-approved Actions
before submitting a request that needs an operator click. A submitted request's decision and
execution result are authoritative; approval alone is not success.

## Workflows

- `/notifications/messages.md`: Prefer authorized inbox messages for existing worker follow-ups from a workload shell. They need no Action approval.
- `/actions/session_delegation.md`: Read before choosing an existing environment, opening a child Session, submitting its task, reading results or controlling it.
- `/actions/action_lifecycle.md`: Read before submitting an Action or following its result.
- `/actions/recovery.md`: Read after a lost response, timeout, uncertain execution, or before switching to an alternative.
- `/actions/kubernetes.md`: Read when checking Kubernetes permissions, using admin Actions, or using another Kubernetes account.
- `/actions/grants.md`: Read before requesting an additional PolicySet.
