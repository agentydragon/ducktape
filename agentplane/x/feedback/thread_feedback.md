# Authored Threads experiment feedback

[Thread trial](../../plans/thread_spike.md) · Record date, Session link, expected and observed behavior, recovery and a check for the fix.

## 2026-12-28 · Open: agent left notices unread while the shell was unavailable

[Thread and Session `8a60280c-878a-4b55-beba-902172f5a932`](https://agentplane-staging.allegedly.works/#/threads/9e8b4cd3-148e-4646-8a7f-860a78722765?session=8a60280c-878a-4b55-beba-902172f5a932)

**Observed.** On the notice through inbox cursor 691, the agent paired a Thread read
with a Git command in `Promise.all`. The shell failed with `STATE_CONTROL_ROUTE_UNAVAILABLE`,
so the agent saw no Thread result. On later notices through 696 it retried Git alone
and reported no pending work. History shows a failed shell route, but does not
establish that the Session was detached or that the Thread Action failed.

**Recovery.** On notice 697 the shell worked again. The agent read and replied to
the Thread. The notice still showed acknowledgement at 669. History shows no
mailbox read or acknowledgement in these turns (cursors 862708–865977).

**Gap.** The staging Action catalog offered a Thread read but no Session mailbox
Actions. A Thread read alone cannot identify which events triggered a notice.

**Option.** Expose the [Dispatcher RPCs](../../controlplane/session_dispatcher/api/session_dispatcher.proto)
`ReadMailbox`, `GetMailboxStatus` and `AcknowledgeMailbox` as caller-identity Actions.
Keep these calls independent of shell commands and retain the Dispatcher's owner checks.

**Check.** Deliver a Thread question alongside an unrelated event. Try once with
the shell unreachable and again [without an Environment](../../plans/task_dag.md#central_session_notifications--inboxes-for-sessions-without-environments).
Expect the agent to inspect both entries without the CLI, answer once in the Thread
and acknowledge only the entries it has handled, in order.

## 2026-12-28 · Open: agent dismissed delivered Thread notices

[Inspect Session `8202142a-15ed-48f2-8d34-592bb24b92ed`](https://agentplane-staging.allegedly.works/#/sessions/8202142a-15ed-48f2-8d34-592bb24b92ed)

**Observed.** The operator reported an unanswered Thread follow-up. Session History
shows the agent repeatedly checking CI on inbox notices. After #28735 merged, it
cancelled the PR watch. The next two notices covered inbox cursors 762 and 763.
Both showed acknowledgement still at 567. Neither identified the source.

The agent dismissed the first because the PR had merged and the watch was cancelled.
It dismissed the second with “No action needed.” It called no tools in either turn:
no mailbox read, Thread read, reply or acknowledgement (History cursors 892860–892990).
No recovery appears through the end of that trace.

**Options to try.** Include the inbox entries in the notice instead of just cursor
numbers. For Thread changes, include the message text so the agent can see the
request. Alternatively, prompt the agent to read each entry and the latest Thread
revision before deciding whether to act. Acknowledge only the entries it has
read and handled, in order.

**Check.** Send several CI notices, merge the PR and cancel its watch. Post a
question in the still-attached Thread. Expect the agent to read the new change,
answer once in the Thread without a separate prompt and then acknowledge it.

## 2026-12-23 · Open: find a Thread independently of its Sessions

[Sidebar and Home](../../frontend/sessions/session_list.tsx) share a row for Session and
Thread. The row waited silently for subscription lookup. After 5 s it opened the Session
transcript. The [messenger](../../frontend/SPEC.md#authored-threads) offered one Inspect
Session link, suggesting a one-to-one relationship.

**Option.** Separate Threads and Sessions in navigation. Each row opens one destination immediately.

**Check.** Delay subscription lookup. Open either object directly. Detach the last Session,
reopen the Thread and attach a replacement in another Environment. Keep its URL and messages.
With multiple links in either direction, let the user follow each one explicitly.

## 2026-12-22 · Open bug: a follow-up went unnoticed after Session closure

[Inspect Session `d8a517aa-0575-4985-b776-415ed6a9886d`](https://agentplane-staging.allegedly.works/#/sessions/d8a517aa-0575-4985-b776-415ed6a9886d)

The operator expected to continue in the same Thread. Close cancelled the subscription.
The agent checked through change 76 and acknowledged cancellation without resubscribing.
The Thread stored question 77. No notice arrived. The operator intervened outside the Thread.

**Recovery.** A new subscription with a fresh idempotency key and `afterChange: 76` delivered
change 77. The Thread cursor and Session inbox acknowledgement advance independently.

**Check.** Post once between close and resume and again after recovery. Expect both messages
without prompting or duplicate replies. [Resubscription options](../../plans/thread_spike.md#decisions-after-the-trial)
