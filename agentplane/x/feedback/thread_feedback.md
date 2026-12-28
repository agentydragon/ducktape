# Authored Threads experiment feedback

[Thread trial](../../plans/thread_spike.md) · Record date, Session link, expected and observed behavior, recovery and a check for the fix.

## 2026-12-28 · Open: agent dismissed delivered Thread notices

[Inspect Session `8202142a-15ed-48f2-8d34-592bb24b92ed`](https://agentplane-staging.allegedly.works/#/sessions/8202142a-15ed-48f2-8d34-592bb24b92ed)

**Reported.** The operator saw the agent receive repeated Thread notices, assume they
were unrelated to its work and leave the follow-up unanswered. Recovery is unknown.

**Triage.** Check Session History for the last Thread change the agent read. Did it
dismiss the inbox notice before opening the Thread, or read the follow-up and
misjudge its relevance?

**Check.** After several notices that require no reply, post a question in the
attached Thread. Expect the agent to read the new change and answer once in the
Thread without a separate prompt.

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

[Inspect Session `d8a517aa-0575-4985-b776-415ed6a9886d`](https://agentplane-staging.allegedly.works/#/threads/d8a517aa-0575-4985-b776-415ed6a9886d)

The operator expected to continue in the same Thread. Close cancelled the subscription.
The agent checked through change 76 and acknowledged cancellation without resubscribing.
The Thread stored question 77. No notice arrived. The operator intervened outside the Thread.

**Recovery.** A new subscription with a fresh idempotency key and `afterChange: 76` delivered
change 77. The Thread cursor and Session inbox acknowledgement advance independently.

**Check.** Post once between close and resume and again after recovery. Expect both messages
without prompting or duplicate replies. [Resubscription options](../../plans/thread_spike.md#decisions-after-the-trial)
