# Agentplane Actions

> Discover and execute catalogued operations under your Identity's auto-approval policy or an operator's decision.

Use this service's base URL from your platform instructions through the configured egress proxy.
The egress sidecar authenticates your Sandbox to this service with its runner certificate. Your identity comes from authentication; a Session ID does
not select an owner or grant access. The operator routes are not a workload API.

Find operations with `agentplane actions list` and fetch the chosen Action's argument schema with
`agentplane rpc actions GetAction '{"groupKey":"GROUP","actionKey":"ACTION"}'`. Check `agentplane rpc actions GetActionPolicy '{}'` for your current
bindings, expiry, and exact argument constraints. A catalog entry alone grants nothing.
`agentplane actions --help` lists every command. Use `agentplane guide /actions/index.md` or
`get_guide(path="/actions/index.md")` for this page. Pass a workflow path below unchanged to either
client. Read current Action descriptions and schemas with `get_action`.

Execution-profile Actions show their accepted IDs in `agentplane rpc actions GetAction` or MCP `get_action`.
Discover profiles with `agentplane rpc actions ListExecutionProfiles '{}'` or MCP `list_execution_profiles`, and inspect one
with `agentplane rpc actions GetExecutionProfile '{"profileId":"ID"}'` or MCP `get_execution_profile`. Submit a multi-profile Action
with `--profile ID` or `request.execution_profile_id`. Auto-approval requires a rule matching that profile ID, Action and arguments.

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
- `/actions/live_facts.md`: Read before asking the operator what a database, Pod log, mounted config or machine holds.
- `/actions/recovery.md`: Read after a lost response, timeout, uncertain execution, or before switching to an alternative.
- `/actions/kubernetes.md`: Read when checking Kubernetes permissions, using admin Actions, or requesting additional PolicySets.
