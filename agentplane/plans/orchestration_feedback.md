# Agent orchestration feedback

## 2026-12-23 · Open: every message to a worker needs an approval

**Observed.** In [this Session](https://agentplane-staging.allegedly.works/#/threads/d8a517aa-0575-4985-b776-415ed6a9886d),
the orchestrator used the “send message” Action to talk to its workers. The operator had to
approve each send, even for routine coordination.

**Expected.** Once a worker is running, agents sharing an Identity should be able to exchange
updates without interrupting the operator. The recipient should see who sent each message
and recognize it as agent correspondence, even when the body sounds like an instruction.

**Proposed direction.** Teach the orchestrator how to follow up wherever it learns to launch
workers. The [delegation guide](../action_service/docs/agents/session_delegation.md) shows
how to start the first turn with `sessions__submit_input`. The separate
[messaging guide](../subscriptions/docs/agents/messages.md) describes `agentplane notifications send`:
same-Identity Sessions can use inbox mail without a per-message Action approval.

The operator leans against automatically approving direct user-role input. A model could give
another agent's words the same authority as the operator's. Preserve an envelope outside the
message body that identifies the sender's Identity and distinguishes agent mail from user input.
Label the current `fromSession` as a claimed reply address: the sender supplies it and the
service does not verify it.

**How to verify.** Give a fresh orchestrator a task that requires two follow-ups with a running
same-Identity worker and a reply. Without hints about messaging, it should use inbox mail in
both directions. Check that the operator sees no approval requests for those exchanges and
that each recipient can distinguish the agent messages from operator instructions.

## 2026-12-23 · Open: an auto-approved worker launch gives no recovery guidance

**Observed.** An orchestrator followed the [delegation guide](../action_service/docs/agents/session_delegation.md)
to start GPT-6.3 Astra in its own running Environment. The Environment advertised both harnesses
for `chatgpt-sub/oai-responses/gpt-6.3-astra`. The orchestrator chose a fresh Session ID and a
separate worktree under the workspace root.

1. `sessions__create` (`sessions/create`, profile `caller_identity`) was auto-approved. The
   orchestrator tried `HARNESS_CENTRAL_SAMPLER` with reasoning effort omitted, then with
   `high`, then `HARNESS_CODEX` with `high`. Every attempt returned
   `EXECUTION_ERROR_KIND_BACKEND_REFUSED`: `Session Dispatcher refused the request`.
2. Between attempts and after the last refusal, `sessions__get_session` for that ID returned
   `EXECUTION_ERROR_KIND_TARGET_NOT_FOUND`: `Session Dispatcher read failed: NotFound`.
3. The operator approved `agentplane actions submit sessions/create --profile action_service`
   with the same ID, Environment, worktree and central sampler settings (`high`). Creation
   succeeded. `sessions__submit_input` under `caller_identity` then queued the task.
   `sessions__get_session` showed the command ID as the active turn.

**Expected.** Explain that Action approval does not grant Dispatcher access. The
[error mapping](../action_service/internal/serviceexec/result.go) combines authentication
and permission failures, so the refusal alone does not identify a missing grant.

**How to verify.** In an Environment where only the operator-reviewed profile can launch,
the orchestrator should discover that path after the first refusal, confirm the original
Session is absent and request approval without changing models or harnesses. Confirm that
exactly one worker starts and consumes the task.
