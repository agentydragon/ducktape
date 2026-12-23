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
