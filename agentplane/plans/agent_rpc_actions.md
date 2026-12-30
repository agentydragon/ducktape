# Remaining Agentplane RPCs for agents without a shell

[Task DAG: Agent-facing RPCs](task_dag.md#agent-facing-rpcs) owns scheduling and dependencies.
Remove candidates here as they land.

## P1: keep work moving between Sessions

Egress needs a new endpoint and [Action group](../action_service/README.md#direct-tools).

| Service and candidate RPCs                                                          | Agent task and first check                                                                                                                                                                    |
| ----------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Egress](../egress/api/egress_rules.proto): `GetRules`                              | Check the caller's permitted routes and credential placeholders before an external call. Requires a verified caller path to this service. Never return credentials or the bridge's own rules. |
| Action Service: `GetActionPolicy`, `ListActionRequestEvents`, `CancelActionRequest` | Use caller-scoped reads for policy and progress. Review cancellation separately as a write. Test withdrawal racing execution.                                                                 |

## P2: address narrower gaps when a caller needs them

- Environments: review `SuspendEnvironment`, `SetEnvironmentIdleSuspend` and
  `SetEnvironmentWakeOnSend` separately because other Sessions may share the target.
  Delegate `GetEnvironmentIdentityRecord` and `GetRuntimeDiagnostics` in `_ENVIRONMENT_SERVICE_DELEGATED_METHODS`
  (`cluster/cdk8s/agentplane/environment_controller.py`) once staging pins an Environments
  image whose CEL allowlist names them.
- Dispatcher: `ReopenSession` for callers with control access; today only the App reopens.
  Delegate `CloseSession` in `control_plane_workload.py`'s Dispatcher delegation list, with its
  [guide](../action_service/docs/agents/session_delegation.md) entry, once staging pins a
  control-plane image whose settings check accepts admission methods there.
  Keep archive decisions with the [Session lifecycle work](task_dag.md#session_archive_contract--what-archiving-a-session-means).
- [Policy](../policy/api/policy_service.proto): `ListPolicySetNames`, `GetPolicySet`,
  `GrantIdentityPolicyBinding` and `RevokeIdentityPolicyBinding` belong to the existing
  [permission request track](task_dag.md#agent_permission_requests--request-and-manage-permissions-on-an-identity).
  Its approval and discovery decisions govern these calls.

## Publishing a candidate

1. Recheck the service proto for `agentplane.proto.action`, the live catalog and the tools
   visible to the intended caller. Reuse an existing tool if it already answers the question.
   Prefer bounded unary reads and subscriptions to exposing long-lived streams.
2. For a registered group, annotate the method with the correct read/write effect and describe
   constraints the [schema generator](../action_service/internal/serviceexec/schema.go) can express.
   Review [staging profiles](../../cluster/cdk8s/agentplane/staging.py): a group can offer service
   authority as well as caller authority. Prefer caller-only for these tasks. Check actual approval
   policy separately. [Code Mode](../sampler/SPEC.md#action-tools) and [direct MCP tools](../action_service/README.md#direct-tools)
   have different discovery rules.
3. Exercise a representative workflow through the delegated binding without a shell. Check the
   result, refusal for the wrong Identity, and retry behavior for writes. Update the agent guide
   and its generated staging copy. Retire the corresponding DAG node when the workflow passes.

Keep operator decisions, provider event injection, credential resolution, runtime control and
service health probes on their existing interfaces. In particular, `AppendMailboxEvent` asserts
provider provenance and `WakeEnvironment` spends an executor's wake budget.
