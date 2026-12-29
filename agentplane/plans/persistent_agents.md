# Persistent agents and scheduled wake

[`SCHEDULED_AGENT_WAKE_DESIGN`](task_dag.md#scheduled_agent_wake_design--choose-the-durable-scheduled-wake-contract)
is unscheduled. **No implementation released.** Settle the four questions
below in priority order. Adjacent wake, authorization and lifetime decisions
stay with their existing owners.

## User-facing configuration and ownership

**Operator choices, 2026-11-17.** Flux applies one small CR per managed
agent. A new reconciler calls backend APIs. An agent may unsubscribe until
the next reconciliation (option B). Keep stricter
[manager-only mutations](task_dag.md#managed_subscription_protection--managed-subscriptions-the-owning-session-cannot-cancel)
independent. Manual agents work without a CR.

Proposed fields for `daily-ci-maintainer` — stable key, execution
[Identity](../policy/SPEC.md) reference, `SessionSpec`, initial instructions
reference, required GitHub CI watches, cron `0 9 * * *` UTC, minimum notice
interval `10m` and operator pause. Show bounded reconciliation conditions
even when the app is down. Keep Session IDs, creation keys, delivery state,
payloads, cursors and checkpoints in [service Postgres](../controlplane/docs/adr_environment_session_control.md).

## Per-Session notice interval

**1. Which event starts the clock?** Propose measuring from observed
harness confirmation to submission of the next new notice across all sources.
Default off for manual Sessions. The recipient may lengthen the operator
minimum. No priority bypass.

[Dispatcher](../controlplane/session_dispatcher/internal/store/mailbox_notice.go)
currently waits for debounce and the previous command's terminal state.
Admission, failure, cancellation and unknown outcome all end that wait.
None proves harness receipt. A confirmation-based interval therefore needs
a durable observation and a decision for missing or uncertain receipts.
Coordinate with [idleness](task_dag.md#session_activity_stream--schedule-inbox-notices-by-session-idleness)
and [sampler progress](task_dag.md#sampler_notice_delivery_design--schedule-inbox-notices-by-agent-progress-in-the-sampler)
before combining deadlines.

For oldest/newest unannounced entries `a`/`b`, quiet window `Q`, maximum
debounce wait `M`, observed confirmation time `p` and interval `I`, propose

```text
eligible_at = max(min(b + Q, a + M), p + I)
```

- Omit the interval term for a first notice. With debounce disabled,
  apply only the interval. Report the limiting deadline in mailbox status.
- Persist `p` with receipt reconciliation. Recheck before preparation and
  first submission. Restart or a delayed retry mustn't allow an immediate
  second notice. Reconcile the original command, retaining its ID, text
  and evidence of possible forwarding. Exempt retries from the new interval.
- Keep ingesting, reading and acknowledging entries. Batch new entries
  in the next notice. Reading and preparation never acknowledge entries.
  Acknowledgement lag alone shouldn't trigger reminders.
- Test long receipt lag, uncertain submissions and both deadlines. This
  paces submissions. Strict receipt spacing needs a host contract, and
  the interval alone cannot cap spend.

## Cron source, recovery and overlapping work

**2. How should missed or overlapping ticks behave?** Choose the cron
owner. For an external [provider](../controlplane/session_dispatcher/README.md#provider-subscriptions),
advance checkpoints only on receipt. For a Dispatcher-local source,
commit entry and checkpoint together. Fence both designs by source lease.

- Key each observation by subscription, revision and UTC due instant.
  Include these and any coalesced range/count. Reproduce key and bytes
  after lost replies or duplicate work. Timestamp schedule edits and
  skip superseded ticks. Define daylight-saving behavior before allowing
  named timezones.
- After downtime, emit one catch-up entry and persist the covered range.
  Exclude expired, cancelled or paused intervals. On quota failure expose
  pending progress and coalesce until delivery succeeds.
- Use ordinary `SubmitInput`, which may queue or steer an active turn
  ([native](../env/runtime/SPEC.md), [central](../sampler/internal/residentruntime/session/turn.go)).
  Avoid forced interruption and parallel Sessions. Neither acknowledgement
  nor confirmation proves job completion. Agents needing nonoverlap must
  reconcile durable job state by scheduled instant. Test retries and
  restarts without assuming exactly-once external effects.
- A tick grants no authority to run a command. Leave execution location,
  principal, output baseline and hung processes to `COMMAND_WATCH_SUBSCRIPTION_DESIGN`.
  Decide webhook source versus authenticated inbound endpoint separately.

## Authority, wake and lifetime

**3. Which edits, stops and losses survive reconciliation?**

- Reconcile the latest CR UID/generation with stable backend IDs. Resume
  partial creation without repeating initial instructions. Apply mutable
  fields only. Report immutable drift. Require explicit adoption or
  replacement for placement changes, unmanaged agents and recreated CRs.
- Renew [before expiry](../subscriptions/docs/api.md#subscriptions-retention-and-quotas).
  Report failures, lag and lost quota. During outages the last applied
  policy remains subject to expiry. Replace cancelled required watches
  with [fresh creation keys](../controlplane/session_dispatcher/README.md#subscription-management)
  on the next pass. Test lost replies. If inbox retirement is supported,
  treat retirement as a stop.
- Propose that [operator Stop](session_lifecycle.md#stop-and-start-versus-crossplane-reconciliation)
  and resource deletion override reconciliation. Pause scheduled production
  and new notices. Define a durable removal handoff before relinquishing
  management, e.g. a finalizer. Report pending removal if Dispatcher is down.
  Preserve Session and History. Already submitted notices cannot be recalled.
- Exercise [detachment and explicit handoff](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states).
  Preserve UID fences. Never infer ownership, placement or native recovery
  from a matching name. Leave explicit deletion and central Sessions with
  zero attachments to `SESSION_AND_INBOX_LIFETIME`.

**4. What authorizes unattended work?** Specify the reconciler's own SVID,
method grants and any [delegation](../docs/delegated_authorization.md).
Distinguish service actor, execution Identity and tick provenance.
Kubernetes RBAC and configuration alone grant no backend or source access.

- Map placement and mutation grants against [Dispatcher callers](../controlplane/session_dispatcher/dispatcher/SPEC.md#service-certificate-callers)
  and [source authorization](../subscriptions/docs/api.md#source-authorization).
  Cover native `bind_session`, privileged central creation, renewal and
  revocation. Keep `SUBSCRIPTION_AUTHORIZATION_DESIGN` deferred.
- Keep Dispatcher notice delivery and wake checks. Test requested suspension,
  `wakeOnSend`, budget and exact placement. Never borrow Action provenance
  to wake. Recipient wake preferences stay with `WAKE_ON_DELIVERY_DESIGN`.

## Subscription authority

[Deferred review](task_dag.md#subscription_authorization_design--auto-allow-and-operator-approved-subscriptions).
Compare authority in Actions and Dispatcher. For each caller, list sources, fields and filters,
target incarnations, destination and lifetime. Who administers policy and what can an approver
delegate? Distinguish automatic approval, review and nondelegable access.

- **Session updates.** The operator favors automatic approval within an Identity.
  Decide which fields may cross Identities and when to require approval or refuse.
  Sending mail grants no History access.
- **Kubernetes.** Scope by namespace, resource and UID. Review object, status, event and log
  access separately, including name reuse. Does the watcher inherit the caller's reads or use
  an explicit wider grant? Inbox ownership cannot authorize observation.

Freeze normalized arguments at approval. Use stable keys and idempotent recovery. Create nothing
while pending. Verify caller and decision scope independently of the executor. Choose bounded
grants or standing policy for ongoing access. Avoid per-event approval unless required.
Specify renewal, expansion, policy edits, revocation and retained entries. Cancellation cannot
recall mail. Approval alone never authorizes wake or command execution.

## Session goal loops

[Goal review](task_dag.md#session_goal_loop--keep-a-session-working-toward-a-goal).
Compare two approaches to continuation on idle (2026-12-23 observations).

- [Claude Code](https://code.claude.com/docs/en/goal) uses a Session Stop hook. A small model
  judges the transcript for completion, more work or impossibility. Evaluation waits for
  background work. The hook has no built-in budget.
- Codex (`openai/codex` at `11be221`, `codex-rs/ext/goal`) stores the objective, status,
  token budget and usage in `thread_goals`. The host enforces the budget and
  `continue_if_idle` starts another turn. Compare active, paused, blocked, usage-limited,
  budget-limited and complete states.

Check whether native `create_goal` can start turns outside Dispatcher ordering. Trace
`get_goal`, `update_goal` and [`thread/goal/{set,get,clear}`](../env/native/docs/protocol_roster.md).
Keep [sampler parity](../sampler/plans/codex_parity.md#selected-workflow-work) and the shared
Session contract aligned.
