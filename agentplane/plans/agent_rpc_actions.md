# Which Agentplane RPCs should agents be able to call?

[Task DAG: Agent-facing RPCs](task_dag.md#agent-facing-rpcs) owns scheduling and dependencies.
The first user is a Code Mode agent with an inbox notice and no working shell. It needs to
identify what changed, check the source, act and acknowledge the handled entries.
[Two missed follow-ups](../x/feedback/thread_feedback.md) show why getting a notice is insufficient.

## Starting point

Inventory at `6dda5063` (2026-12-28). The [registered groups](../action_service/internal/services/services.go)
already cover these workflows:

- [Sessions](../controlplane/session_dispatcher/api/session_dispatcher.proto): create, attach,
  list, inspect, submit input, change model or reasoning effort, interrupt, get or cancel a Dispatch.
- [Threads](../thread_service/api/threads.proto): read a Thread or message, post and edit.
- [History](../history_service/api/history_service.proto): read a Session summary, turns and
  events. The local `history/wait_for_turn` Action supplies a bounded wait.
- [Environments](../controlplane/environments/api/environment_service.proto): create, list, get,
  resume and delete, plus pool reads and volume operations. Check the offered profiles before use.

[Mailbox PR #28753](https://github.com/agentydragon/ducktape/pull/28753) covers `ReadMailbox`,
`GetMailboxStatus` and `AcknowledgeMailbox`. Check the deployed catalog before relying on them.
The priorities below rank additional capabilities by the cost of having to use the CLI.

## Proposed order

### P0: resolve a notice without a shell

**Inspect a subscription.** Start with `ListSubscriptions` and `GetSubscription` on the
[Dispatcher](../controlplane/session_dispatcher/dispatcher/subscriptions.go). A Session can
receive events from several watches. Use the subscription IDs in the entry to find the source,
expiry and provider decision. Page by `after_version`. An absent `accepted` means the
decision is pending. Use `decision_cursor` to find the provider's explanation in the inbox.
Test with two providers and a foreign Session. This can ship before any new write authority.

**Provider health.** A watch can be accepted and later stop delivering. Despite the
`include_provider_status` field on `ListSubscriptionsRequest`, only the streaming
`WatchSubscriptions` returns diagnostics today. Consider an optional snapshot on
`GetSubscription` for one watch. Report the last successful check and current error
separately from the subscription version so an agent can distinguish silence from failure.

#### Recover an Action result

After a tool returns a pending receipt, the agent needs [`GetActionRequest`](../action_service/api/action_service.proto)
by request ID. After a lost submission reply, use `ListActionRequests` with the original
idempotency key to recover the ID when available.
An approval alone does not tell the agent whether execution succeeded.

**Decision:** should the sampler expose caller-scoped Action Service reads directly, or should
they themselves submit Actions? Prefer direct reads using the authenticated Session Identity.
Wrapping every lookup in another approval can leave the agent with another pending receipt to
resolve. Compare with existing MCP receipt tools. Verify a lost reply can be reconciled without
repeating the original operation, another Identity cannot read the result, and lookup terminates
when the original request is still pending.

### P1: keep work moving between Sessions

The first six rows use existing groups. Egress needs a new binding, and Action Service calls
depend on the receipt decision above.

| Service and candidate RPCs                                                          | Agent task and first check                                                                                                                                                                    |
| ----------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Dispatcher: `CreateSubscription`, `RenewSubscription`, `CancelSubscription`         | Follow a worker, PR, Action or Thread without the CLI. Check the provider decision after creation.                                                                                            |
| Dispatcher: `GetMailboxMessage`                                                     | Check the sender's receipt after a handoff. Distinguish notice coverage from acknowledgement. Neither proves task completion.                                                                 |
| Threads: `ListThreads`                                                              | Recover a missing Thread ID. Page only through the caller's memberships and recheck after revocation. A listed Thread need not belong to the current Session.                                 |
| Dispatcher: `ListSessionDispatches`, `BatchGetDispatches`                           | Reconcile several worker commands without resubmitting. Page one Session, then fetch exact receipts. Prefer these over the unpaged `ListDispatches`.                                          |
| History: `FindSessions`, `BatchGetSessionSummaries`                                 | Find retained work after an Environment disappears. Test missing and inaccessible Sessions separately from Dispatcher inventory.                                                              |
| Environments: `GetEnvironmentByName`                                                | Resolve a known name once and use the returned UID. Reject a stale UID after replacement.                                                                                                     |
| [Egress](../egress/api/egress_rules.proto): `GetRules`                              | Check the caller's permitted routes and credential placeholders before an external call. Requires a verified caller path to this service. Never return credentials or the bridge's own rules. |
| Action Service: `GetActionPolicy`, `ListActionRequestEvents`, `CancelActionRequest` | Explain a pending request, inspect progress, withdraw before the execution cutoff. Reuse the P0 receipt decision. Test a cancellation racing execution.                                       |

**Manage watches.** The [CLI](../cli/internal/notifications/notifications.go) sends these RPCs
without an authorization preflight. Use caller Identity for all five Code Mode tools.
The Dispatcher checks inbox ownership for these calls. With the Action Service profile,
only `ListSubscriptions` can read other inboxes, and it omits idempotency keys. Keep the
existing source checks in the Dispatcher and providers. These calls can ship independently of the
[deferred approval policy](task_dag.md#subscription_authorization_design--auto-allow-and-operator-approved-subscriptions).

Check the [source union](../subscriptions/api/notifications.proto) against the Action schema
generator. Retry an uncertain create with the same key and input, use `GetSubscription` to
obtain the current version for renewal, and cancel only the selected watch. Verify denial
and revocation even when the caller owns the destination. Keep the operator's
`SetupThreadSubscription` shortcut private.

#### Send a message

`AppendMailboxMessage` would let a worker reply without starting another command.
The [handler](../controlplane/session_dispatcher/dispatcher/mailbox.go) distinguishes direct
Identity admission from a service naming a verified sender. A delegated Action needs an
explicit path. **Decision:** require an Environment, or support a verified Identity alone?
Prefer Identity alone for a detached sender, subject to recipient policy. Derive sender
identity from admission, never from tool arguments. Keep `from_session` an unverified label.
Require denial after revocation and one delivery on retry before publishing this write.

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
