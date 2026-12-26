# Session lifecycle decisions

[`SESSION_AND_INBOX_LIFETIME`](task_dag.md#session_and_inbox_lifetime--decide-session-and-inbox-lifetimes)
owns review and prerequisites. [Dispatcher states](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states)
and [admission](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state)
describe implemented behavior.

## When can a Session continue?

Proposal — show Open or Stopped from admission. Derive restartability and
explain the blocker beside the web control. A stored `ENDED` simplifies
filtering but duplicates placement facts and can outlive the reason.

- Distinguish reopening a closed Session from
  [reattaching an open native Session](../controlplane/session_dispatcher/README.md#reattaching-a-native-session).
  A detached owner may still queue input. Closing then forecloses restore.
  Never infer a usable continuation from a workspace or matching name.
- Check [materialization](../controlplane/session_dispatcher/dispatcher/SPEC.md#opening-outcomes-and-dependent-commands)
  separately. Correct a proven rejection under a new Session UUID.
  Resolve `UNKNOWN` and legacy `FAILED` openings without rejection
  evidence against receipts and History. Never replay uncertain work.
  Apply existing wake policy on suspended hosts. Keep held work in
  order on reopen.
- Central V1 requires the original executor. For
  [independent central Sessions](session_environment_model.md#decision-session-and-inbox-lifetimes-after-environment-deletion)
  keep the continuation and authorized notices usable with zero attachments.
- Preserve the full context, execution log, receipts and unread mail through Stop. Review
  [explicit deletion](service_and_storage_boundaries.md#delete-one-session-by-id)
  separately. Decide whether Stop must precede deletion of the context
  and execution log. Keep authored Thread messages available to other participants.

## What must Stop settle?

1. Decide [host behavior](task_dag.md#session_admission_close_reopen--host-stop-on-close)
   for unobserved, late and already-forwarded work, an unreachable Runtime
   and a quick reopen. Closing admission alone doesn't prove execution stopped.
   Keep other Sessions on a shared host running. [Settlement proposal](https://github.com/agentydragon/ducktape/pull/23435).
2. Reconcile [the intended claim release](identity_ownership.md#stopped-sessions)
   with [actual claims](../controlplane/session_dispatcher/dispatcher/SPEC.md#identity-claims).
   Define safe release and claim reacquisition before restart. Under the
   UID-pinned rule, refuse a missing or mismatched Identity until an
   authorized rebind. Preserve past execution attribution and coordinate
   any change of principal semantics.
3. Keep the [archive decision](task_dag.md#session_archive_contract--what-archiving-a-session-means)
   deferred. Decide which bindings it releases and how to resume after
   Identity loss. Preserve existing archives.
4. Keep web Stop and Restart available. Decide any expansion beyond
   [current control authority](../controlplane/session_dispatcher/README.md),
   including delegated or CLI restart of child Sessions.

## Deleting a Sandbox with open Sessions

The [app](../app/frontend/sandboxes/lifecycle.tsx) lists open Sessions
and checks again before deleting. [EnvironmentService](../controlplane/environments/internal/service/management/access.go)
checks the exact suspended Sandbox and concurrent wake. The UI check
cannot serialize deletion against creation, reopen or handoff.

[`SANDBOX_DELETE_OPEN_SESSIONS`](task_dag.md#sandbox_delete_open_sessions--what-deleting-a-sandbox-does-to-its-open-sessions)
compares backend refusal and explicit or default cascade. Account for
out-of-band loss under every option. Closing on every `EndSandbox`
would cancel subscriptions, stop collection and strand retained input.
Resolve [pending notices](task_dag.md#mailbox_notice_deleted_environment--resolve-notices-without-a-live-placement)
for recoverable and permanently lost placements separately. No blanket
close of existing detached Sessions.

## Stop and start versus Crossplane reconciliation

- **Managed Sessions** — choose declared run state (reject manual Stop),
  operator Stop wins (report Stopped, skip reconciliation until Restart),
  or automatic restart. Prefer operator Stop. Only then resume restoring
  required subscriptions under the [managed-agent policy](persistent_agents.md).
  Preserve the cancellation summary, allow for missed GitHub events and
  [use fresh creation keys](../subscriptions/docs/agents/subscriptions.md).
- **Environment declarations** — prefer operational suspend/resume so
  reconciliation won't undo a manual stop. Declare template, Identity and
  settings. Leave run state to EnvironmentService.
- **Identity deletion** — keep the finalizer while claims block deletion.
  Test Git removal with a stopped Session and another live claimant.
