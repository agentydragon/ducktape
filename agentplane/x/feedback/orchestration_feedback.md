# Agent orchestration feedback

See the [December 20–23 staging investigation](thread_orchestration_audit.md) for the first case review.

## 2027-01-02 · Open: an audit-only task in standing instructions blocked later code work

**Observed.** At 10:09 UTC an orchestrating agent created
[worker Session `84661381-1fa6-4dd7-83a5-c0ec20d99ddd`](https://agentplane-staging.allegedly.works/#/sessions/84661381-1fa6-4dd7-83a5-c0ec20d99ddd)
to audit agent prompts. It put the task, beginning “Your task: audit only, no PR and no code
changes”, into the Session's standing `instructions`, ahead of its project rules block. The
audit arrived at 10:20. At 11:00 the orchestrator sent a code task as user input, saying “this
one is a code change, so the audit-only rule no longer applies”. At 11:02 the worker answered
“I can't take over #30346 from this audit-only Session”, made no edits and cancelled its PR
watch. The orchestrator missed the refusal, and the operator merged #30346 at 11:42 without
the two requested review changes. Between 11:56 and 11:58 the orchestrator sent three more code
tasks, the operator's picks from the audit. The worker refused each one, though it still added
useful verification notes. The operator noticed at 12:10.

**Why.** The worker ranked its standing instructions above a later user message, as intended.
The restriction was meant for the first task only, but it sat where only a relaunch can change
it. This is a second case of [the launch review below](#2026-12-23--open-review-what-workers-receive-at-launch):
a task constraint in developer text that a later user message could not correct. The
[delegation guide](../../action_service/docs/agents/session_delegation.md) already keeps
standing `additional_instructions` separate from the first task, sent as input. The
orchestrator did not follow it. The same standing text also told the worker to open PRs, so it
contradicted itself.

**Fix.** The orchestrator moved the code tasks to write-capable workers. From now on, standing
instructions hold only the worker's role and project rules. Each task, including any read-only
scope, goes in as input.

**Operator's words (12:10 UTC).** “record in our feedback this as one other case where you
apparently made the session be read only and now you're trying to use it to also write and
it's refusing”

## 2027-01-01 · Open: Session status notices flooded a worker, then an instruction silenced its inbox

**Observed.** At 14:59 UTC an orchestrating agent sent
[worker Session `c83916a1-c3b0-490d-9644-4e060e9cf8e4`](https://agentplane-staging.allegedly.works/#/sessions/c83916a1-c3b0-490d-9644-4e060e9cf8e4)
a diagnosis task that ended: “Please stop re-reading your inbox on routine notices while you
work on this.” From about 15:06 the worker stopped acknowledging entries; its acknowledged
cursor stayed at 4493. From 15:12 it answered each inbox notice with “Inbox notice left unread
as requested”. The diagnosis finished around 15:19. The worker kept skipping notices through
its later tasks, including PR check and review notices for its own open PRs, until the
operator noticed around 19:40. The orchestrator lifted the instruction at 19:45.

**Why the orchestrator said it.** The worker did not decide this; the orchestrator did. At its
14:53 check it found the worker's 13:17 failure report about 90 minutes late: later turns
started by inbox notices (“Routine session activity only …”) had replaced it as the worker's
last report. 57 of the worker's 59 turns between 13:17 and 15:00 started from notices alone.
The orchestrator did not look at what the notices were. “While you work on this” named no end
the worker could check, and no later message revoked it.

**What the inbox held.**

- From December 31 08:44 to January 1 19:51 the worker received 2,232 inputs. 2,165 were inbox
  notices, and 419 of its 460 turns started from notices alone.
- From 15:06 to 19:45 the inbox gained 622 entries: 306 Session status entries from one
  subscription, 310 GitHub entries from five PR subscriptions and six Action request events.
  None needed action.
- The Session subscription watches the
  [Runtime worker `3c668cb0-ad69-44d4-b201-139dcecf391d`](https://agentplane-staging.allegedly.works/#/sessions/3c668cb0-ad69-44d4-b201-139dcecf391d).
  The Actions worker created it at 04:55 with `agentplane notifications subscribe session`,
  while the two split a Code Mode task by mailbox. Nobody cancelled it when that work merged
  around 13:10.
- Its 306 entries are full status snapshots. The pending command count rose 133 times and fell
  117 times, a turn started 39 times and went idle 39 times, and 10 entries reported
  `REASON_STREAM_LOST`.

**A chain, not a loop.**

- The Runtime worker watches the `rendered` branch head. Each push adds two entries to its
  inbox: the webhook and the branch-head observation. 955 of its first 1,000 inputs were
  notices, and 98 of those 130 turns started from notices alone.
- Each notice delivered to the Runtime worker is a queued command, and each turn sets and
  clears its active turn. Every such change is a new status snapshot, so it becomes an entry in
  the Actions worker's inbox and wakes that worker.
- One push to `rendered` thus leads to one Runtime worker turn and several entries and turns
  for the Actions worker. The Runtime worker does not watch the Actions worker, so the chain
  ends there. Because a notice delivery itself changes the receiving Session's status, two
  Sessions watching each other would keep waking each other.
- The orchestrator is a Claude thread outside Agentplane. It reads workers through History on
  an hourly check and has no Agentplane inbox. The queue, turn and stream counts above are the
  Actions worker's own summary of its 306 entries.

**Second-level cause: both watches outlived their reasons.**

- The Runtime worker created its `rendered` watch at 08:58 to learn when the Code Mode supervisor
  image got pinned. That need ended when the sidecar merged at 13:10. At 19:33 it cancelled its
  PR watches and kept this one. 222 commits reached `rendered` between 08:58 and 20:05.
- The Actions worker's Session subscription served a handoff. The orchestrator had split the
  task and told it to mail the Runtime worker the supervisor facts. The Runtime worker was a
  peer, not a worker the Actions worker created or managed. The Actions worker gave no reason
  for subscribing. It subscribed in the same command as its first message to that peer.
- The Session source takes only a Session ID. It delivers the current record, then a coalesced
  snapshot on every meaningful status change, and it has no filter.
- The [delegation guide](../../action_service/docs/agents/session_delegation.md#follow-worker-progress)
  says to subscribe on creating or taking over a worker, and to cancel on no longer managing it.
  Nothing told either worker to cancel a watch once its reason was gone.
- Most notices steered a running turn rather than starting one. Of the Runtime worker's 1,041
  notices from December 31 08:44 to January 1 20:05, 917 arrived during a running turn and 124
  started one. None queued. Still, 120 of its 152 turns had only notices as input. At least
  1,705 of the Actions worker's 2,165 notices arrived during a running turn.

**Operator's decision (January 1, 20:09 UTC).** “we should make sure that agents know that their
subscriptions are theirs to manage, i.e. if they subscribed to something and the reason is no
longer there, they should unsubscribe from it”. The orchestrator had both workers cancel their
watches. The agent-facing text for subscriptions and watches is to say so as a plain instruction,
with no new mechanism.

**Operator's thoughts, not decisions.**

- Even a watch that was still needed should not have reported every status change to the
  watching Session.
- Session subscriptions as built may cause amplification. He had in mind something narrower, such
  as telling an orchestrator that a Session it started has just completed its turn.
- He does not want to choose a solution yet.

**Lesson for orchestrators.** An instruction that suspends standing guidance names its end
(“until you report the diagnosis”) and is lifted explicitly in the next task message.

## 2026-12-28 · Open: a worker requested operator approval to read its own inbox

**Observed.** Between 19:38 and 20:18 PST, the operator approved 14 `ReadMailbox` requests
from [worker Session `3ef5062b-7902-453b-a5e9-9a8127fd91f4`](https://agentplane-staging.allegedly.works/#/sessions/3ef5062b-7902-453b-a5e9-9a8127fd91f4).
All 14 used the “Action Service” (`action_service`) execution profile. In each request the
Session ID in the provenance matched the target `session_id`. The first four reads all
specified `after_cursor: "146"`. The first and last Action request IDs in this sample were
`e85613e3-a240-4a09-9133-20d17705a3d9` and `1e68ef46-c932-438a-93ed-aa199047ef82`.

**Expected.** Agents should use their own authority (`caller_identity`) to read their inbox.
The operator considers service authority an escalation that usually interrupts them for
approval. Agents should avoid it when their own authority suffices.

**Open questions.** Did the usual mailbox guidance reach the worker? The operator suspects
it may have been lost when composing the delegated Session's instructions. Compare the
[launching Session](https://agentplane-staging.allegedly.works/#/sessions/33b9521a-2906-47ce-8dcf-8b701ab95dfb)
with [what the worker received at launch](#2026-12-23--open-review-what-workers-receive-at-launch).

The Code Mode tool lists `action_service` first and describes the
service's credentials and grants. It doesn't say when to escalate or that doing so can
prompt the operator. Would a label like “admin-level escalation” or “sudo” make the
tradeoff clearer? We don't know why the worker chose the service profile.

## 2026-12-23 · Open: review what workers receive at launch

**Reported.** A launching agent put a task constraint in a developer message. When the
constraint proved wrong, the operator couldn't easily correct it with a user message.
Separately, a custom briefing may omit useful preset instructions, such as how to follow
notifications. We don't yet know which launches lost guidance.

**Existing safeguards.** The [delegation guide](../../action_service/docs/agents/session_delegation.md)
separates standing `additional_instructions` from the first task sent via `sessions__submit_input`.
The [shared composer](../../session_instructions/README.md) preserves platform guidance.
That alone doesn't establish which [preset instructions](../../plans/session_delegation_workflows.md#instruction-composition-still-open)
reached a worker. [Codex receives standing instructions as developer instructions](../../env/runtime/docs/session_protocol.md#standing-instructions-across-a-resume).

**Follow-up.** Sample agent launches before and after those safeguards. Compare the launch
request, applicable preset or equivalent App launch, and first model-visible messages.
Record the launch path and harness. Check which role carried the task, whether a later
operator correction worked, and which notification instructions reached the worker.
Distinguish missing guidance from guidance the worker received but didn't follow. Report
patterns without publishing private prompts.

Second case: [2027-01-02](#2027-01-02--open-an-audit-only-task-in-standing-instructions-blocked-later-code-work).

Depending on the findings, consider reminding orchestrators what presets supply, making
important defaults harder to drop accidentally, or changing the role of the initial task.

## 2026-12-23 · Observation: repeated guide calls with discarded output

The operator has seen agents repeatedly run `agentplane guide` while effectively
discarding the output, as if redirected to `/dev/null`. One possibility is that agents
interpret an instruction to understand the GitHub workflow as a requirement to run a
command before every GitHub request. The wording responsible, if any, is unknown.

**Follow-up.** In [two interviews about repeated guide calls](/agentplane/x/feedback/guide_interviews.md),
both agents retrieved lines their keyword searches had omitted. Neither case showed
discarded output or a requirement to reread the guide before each request.

## 2026-12-23 · Open: agents need reminders to fix CI on their own PRs

**Observed.** The operator often has to ask an agent to return to a PR it opened and
fix failing checks. We don't yet know where follow-up stops.

**Expected.** On opening a PR, the agent subscribes to checks, feedback, conflicts and
lifecycle events, confirms the watch and checks current state. It follows failures through
a fix or reports a concrete blocker without waiting for a reminder. It cancels the watch
after merge or closure.

**How to investigate.** Start with operator messages in Session history and human posts
and edits in authored Threads. Exclude generated Agentplane inbox notices from this pass,
even when they have the user role. Look for reminders such as “fix CI” or “check your PR”.
For each example, identify the owning Session, PR, failing head SHA and time of the reminder.
Only then inspect the relevant events around PR creation, failure and follow-up:

1. Did the delivered prompt or guidance tell the agent to subscribe? The
   [shared PR instructions](../../../cluster/cdk8s/agentplane/ducktape_pr_instructions.md)
   describe opening a PR. The [GitHub guide](../../subscriptions/docs/agents/github.md)
   explains how to subscribe. Check what the agent actually saw at the time.
2. Did it request a watch for the right PR and Session? Was the subscription accepted,
   still active and covering that check when it failed?
3. Did the observer see the failure by webhook or by checking the current head? Did an
   entry reach the right inbox, wake the Session and appear in the agent's input?
4. Did the agent read and act on the failure? An inbox acknowledgement alone doesn't
   establish that it investigated, pushed a fix or reported a blocker.

Compare with PRs handled without reminders. Use the first missing step to decide whether
to change guidance, automate watch creation, repair delivery or improve follow-up. Mark
missing evidence as unknown. Keep private transcripts out of public reports.

**Options to compare.** Check whether explicit instructions at PR creation suffice. If
watches are still missing, consider using a successful PR creation observed by the egress
proxy or GitHub Observer to nudge the owning Session or subscribe it automatically.
First establish which Session owns follow-up: multiple Sessions can share a workload
Identity and GitHub account. Check for an existing watch before acting.

**Longer-term design question.** If each Session had its own Identity and no two Sessions
shared one, an Identity on an egress request could identify the originating Session.
Consider this when revisiting [Session identity and shared Environments](../../plans/task_dag.md#session_identity_contract--session-identity-and-shared-environment-admission).
This would change the authorization model. Shared Environments would need to distinguish
each Session's requests. Some self-orchestration works without approval today because the
Sessions share an Identity. Before changing that, work through a parent launching a worker,
sending follow-ups, receiving replies and inspecting progress. Which relationship or grant
would let those actions proceed without prompting the operator each time?

## 2026-12-23 · Open: every message to a worker needs an approval

**Observed.** In [this Session](https://agentplane-staging.allegedly.works/#/sessions/d8a517aa-0575-4985-b776-415ed6a9886d),
the orchestrator used the “send message” Action to talk to its workers. The operator had to
approve each send, even for routine coordination.

**Expected.** Once a worker is running, agents sharing an Identity should be able to exchange
updates without interrupting the operator. The recipient should see who sent each message
and recognize it as agent correspondence, even when the body sounds like an instruction.

**Proposed direction.** Teach the orchestrator how to follow up wherever it learns to launch
workers. The [delegation guide](../../action_service/docs/agents/session_delegation.md) shows
how to start the first turn with `sessions__submit_input`. The separate
[messaging guide](../../subscriptions/docs/agents/messages.md) describes `agentplane notifications send`:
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

## 2026-12-23 · Open: auto-approved worker creation fails in the caller's own Environment

**Expected.** A public-coder agent should be able to start a worker as itself in its
own running Environment without operator intervention. Check the launch preset and
Dispatcher grants together with the Action approval rule.

**Observed.** An orchestrator followed the [delegation guide](../../action_service/docs/agents/session_delegation.md)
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

**Diagnosis.** In Tempo, filter `Dispatcher CreateSession` by the worker's `session.id`
between 10:09 and 10:13 UTC on December 23. All three failed RPCs returned
`PERMISSION_DENIED: caller may not bind a Session to this sandbox`. The second and fourth
requests had identical arguments. Only the service-profile request reached the sampler.

All three decisions recorded the same binding. Its `basic` rule auto-approved the
Action under `caller_identity`. The [Dispatcher placement check](https://github.com/agentydragon/ducktape/blob/26fe78c254c27a0e58b610c4494e19f8c31a783f/agentplane/controlplane/session_dispatcher/dispatcher/api.go#L276-L285)
requires both `bind_session` on the Environment and `session_access.create` on the
execution Identity. The same error covers either missing grant. None of the 19 PolicySets
in the decision evidence supplied either permission in the [staging configuration](https://github.com/agentydragon/ducktape/blob/26fe78c254c27a0e58b610c4494e19f8c31a783f/cluster/k8s/agentplane-staging/agentplane-staging.k8s.yaml).
An Identity has implicit read and control over its own Sessions, which explains why
submitting input worked after creation.

**Why the agent couldn't tell.** The
[error mapping](../../action_service/internal/serviceexec/result.go) combines authentication
and permission failures, so the refusal alone does not identify a missing grant.

**How to verify a fix.** Start a fresh public-coder Environment with the normal preset.
Using `caller_identity`, create one worker in that Environment and submit its first task.
Verify that exactly one worker starts and consumes the task without an approval prompt.
Check that an unrelated Environment and a different execution Identity remain inaccessible
without separate grants.
