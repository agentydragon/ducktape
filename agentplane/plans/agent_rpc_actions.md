# Which Agentplane RPCs should agents be able to call?

[Task DAG: Agent-facing RPCs](task_dag.md#agent-facing-rpcs) owns scheduling and dependencies.
The first user is a Code Mode agent with an inbox notice and no working shell. It needs to
identify what changed, check the source, act and acknowledge the handled entries.
[Two missed follow-ups](../x/feedback/thread_feedback.md) show why getting a notice is insufficient.

## Available workflows

The [registered groups](../action_service/internal/services/services.go) cover these workflows:

- [Sessions](../controlplane/session_dispatcher/api/session_dispatcher.proto): create, attach,
  list, inspect, submit input, change model or reasoning effort, interrupt, get or cancel a Dispatch.
- [Threads](../thread_service/api/threads.proto): read a Thread or message, post and edit.
- [History](../history_service/api/history_service.proto): read a Session summary, turns and
  events. The local `history/wait_for_turn` Action supplies a bounded wait.
- [Environments](../controlplane/environments/api/environment_service.proto): create, list, get,
  resume and delete, plus pool reads and volume operations. Check the offered profiles before use.

The [mailbox Actions](https://github.com/agentydragon/ducktape/pull/28753) cover `ReadMailbox`,
`GetMailboxStatus` and `AcknowledgeMailbox`. The [subscription reads](https://github.com/agentydragon/ducktape/pull/28771)
and [writes](https://github.com/agentydragon/ducktape/pull/28817) cover `ListSubscriptions`,
`GetSubscription`, `CreateSubscription`, `RenewSubscription` and `CancelSubscription`.
Check the deployed catalog and follow the [watch guide](../subscriptions/docs/agents/subscriptions.md)
to recover an uncertain create, check acceptance or renew using the current version.

Use the inbox owner's caller Identity for all five calls. The [Dispatcher](../controlplane/session_dispatcher/dispatcher/subscriptions.go)
and providers check source access. The Action Service profile can list other inboxes without
creation keys but cannot fetch or mutate individual watches. These checks are independent of
the [deferred approval policy](task_dag.md#subscription_authorization_design--auto-allow-and-operator-approved-subscriptions).

### Verified in staging, 2026-12-29 UTC

- **Find a Thread.** [`ListThreads`](https://github.com/agentydragon/ducktape/pull/28860)
  found the active conversation. It lists the caller's memberships, newest activity first.
  Page with the last `thread_id` as `after_thread_id`. Membership alone does not tell a Session
  which conversation to answer.
- **Send a [Session message](https://github.com/agentydragon/ducktape/pull/28866).** Use
  `AppendMailboxMessage` as `caller_identity`. The [Dispatcher](../controlplane/session_dispatcher/dispatcher/mailbox.go)
  derives the sender without an Environment and checks `send_message` for cross-Identity sends.
  Omit sender and Environment fields. Treat `from_session` as an unverified reply address.
  Retry with identical content and the same message idempotency key. In a self-send,
  `GetMailboxMessage` confirmed notice coverage and acknowledgement. Neither proves task completion.
- **Recover an [Action receipt](https://github.com/agentydragon/ducktape/pull/28869).** Code Mode's
  `get_action_request` reads directly as the caller without submitting another Action. Pass
  `request_id` for a pending request or the original Action `idempotency_key` after a lost reply.
  Both lookups returned the same execution and message IDs for the send above. A missing receipt
  can race admission. Look it up again instead of resubmitting. Approval alone does not prove execution.

## Proposed order

### P0: resolve a notice without a shell

**Provider health.** A watch can be accepted and later stop delivering. Despite the
`include_provider_status` field on `ListSubscriptionsRequest`, only the streaming
`WatchSubscriptions` returns diagnostics today. Add an optional snapshot on
`GetSubscription` for one watch. Report the last successful check and current error
separately from the subscription version so an agent can distinguish silence from failure.

### P1: keep work moving between Sessions

Dispatcher, History and Environments have existing groups. Egress needs a new binding.

| Service and candidate RPCs                                                          | Agent task and first check                                                                                                                                                                    |
| ----------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Dispatcher: `ListSessionDispatches`, `BatchGetDispatches`                           | Reconcile several worker commands without resubmitting. Page one Session, then fetch exact receipts. Prefer these over the unpaged `ListDispatches`.                                          |
| History: `FindSessions`, `BatchGetSessionSummaries`                                 | Find retained work after an Environment disappears. Test missing and inaccessible Sessions separately from Dispatcher inventory.                                                              |
| Environments: `GetEnvironmentByName`                                                | Resolve a known name once and use the returned UID. Reject a stale UID after replacement.                                                                                                     |
| [Egress](../egress/api/egress_rules.proto): `GetRules`                              | Check the caller's permitted routes and credential placeholders before an external call. Requires a verified caller path to this service. Never return credentials or the bridge's own rules. |
| Action Service: `GetActionPolicy`, `ListActionRequestEvents`, `CancelActionRequest` | Use caller-scoped reads for policy and progress. Review cancellation separately as a write. Test withdrawal racing execution.                                                                 |

### P2: address narrower gaps when a caller needs them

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
   and its generated staging copy. Retire the DAG node when the workflow passes.

Keep operator decisions, provider event injection, credential resolution, runtime control and
service health probes on their existing interfaces. In particular, `AppendMailboxEvent` asserts
provider provenance and `WakeEnvironment` spends an executor's wake budget. Agents already have
an explicit resume operation.
