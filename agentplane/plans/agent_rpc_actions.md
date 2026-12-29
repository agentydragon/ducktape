# Remaining Agentplane RPCs for agents without a shell

[Task DAG: Agent-facing RPCs](task_dag.md#agent-facing-rpcs) owns scheduling and dependencies.
Remove candidates here as they land.

## P0: distinguish a quiet watch from a broken one

A watch can be accepted and later stop delivering. Add an optional provider status snapshot
to [`GetSubscription`](../controlplane/session_dispatcher/api/session_dispatcher.proto) for the
inbox owner. Report the last successful check and current error independently of the renewal
version. Reuse the diagnostics from `WatchSubscriptions` so agents can check one watch without
opening a stream.

## P1: keep work moving between Sessions

Reuse the [registered groups](../action_service/internal/services/services.go) for Dispatcher,
History and Environments. Egress needs a new binding.

| Service and candidate RPCs                                                          | Agent task and first check                                                                                                                                                                    |
| ----------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Dispatcher: `ListSessionDispatches`, `BatchGetDispatches`                           | Reconcile several worker commands without resubmitting. Page one Session, then fetch exact receipts. Prefer these over the unpaged `ListDispatches`.                                          |
| History: `FindSessions`, `BatchGetSessionSummaries`                                 | Find retained work after an Environment disappears. Test missing and inaccessible Sessions separately from Dispatcher inventory.                                                              |
| Environments: `GetEnvironmentByName`                                                | Resolve a known name once and use the returned UID. Reject a stale UID after replacement.                                                                                                     |
| [Egress](../egress/api/egress_rules.proto): `GetRules`                              | Check the caller's permitted routes and credential placeholders before an external call. Requires a verified caller path to this service. Never return credentials or the bridge's own rules. |
| Action Service: `GetActionPolicy`, `ListActionRequestEvents`, `CancelActionRequest` | Use caller-scoped reads for policy and progress. Review cancellation separately as a write. Test withdrawal racing execution.                                                                 |

## P2: address narrower gaps when a caller needs them

- History: `ReadEventBodies` for truncated output when rereading an item is insufficient.
  Bound bytes and handle retention gaps. Keep raw frames and projection debugging out of routine tools.
- Environments: `ListEnvironmentTemplates` and `GetEnvironmentTemplate` for template discovery.
  The [MCP launch milestone](unified_environment_api.md#first-milestone-run-a-command-from-mcp-in-agentplane-staging)
  uses typed specs. Review `SuspendEnvironment`, `SetEnvironmentIdleSuspend` and
  `SetEnvironmentWakeOnSend` separately because other Sessions may share the target.
- Dispatcher: `CloseSession` and `ReopenSession` for worker cleanup after reviewing
  [subscription loss on close](task_dag.md#session_close_subscriptions--cancel-subscriptions-on-close).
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
