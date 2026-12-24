# Authored Threads experiment feedback

Use this log for bugs and usability observations from the [Thread experiment](../../plans/thread_spike.md).
For each entry, include the date, a Session link, what the operator expected, what happened,
and how to tell whether a fix works. Keep open design questions separate from observations.

## 2026-12-23 · Open: find a Thread independently of its Sessions

**Observed.** In the [Thread messenger](../../app/frontend/SPEC.md#authored-threads), selecting
a Session can open its attached Thread. The Thread offers a single Inspect Session link.
Together these make a conversation and a Session look like a one-to-one pair.

The sidebar and Home list use the same row to open either the Session transcript or its
attached Thread. To choose the destination, the [click handler](../../app/frontend/sessions/thread_list.tsx)
usually waits for the Session Dispatcher's subscription lookup before navigating. The row gives
no feedback while it waits. If the lookup times out after five seconds, the UI opens the Session
transcript.

**Expected.** A Thread is a sequence of messages with its own identity and history. The
operator should be able to find it even when no Session is attached, and keep it when
moving to a Session in another Environment. From a Thread, show which Sessions are attached
so the operator can inspect each agent's processing. From a Session, show which Threads
it participates in. Both directions should handle zero, one or several links.

**Design option.** Offer separate Threads and Sessions views in the sidebar. Give each row a
single destination so opening it does not depend on a subscription lookup.

**How to verify.** Detach the only Session, reopen the Thread from the list, then attach a
different Session. The Thread URL and messages should stay the same. With several attachments
in each direction, follow every link and verify the UI never silently chooses one.
With the subscription lookup delayed, selecting a Thread or Session should change the route
immediately and open the selected item.

## 2026-12-22 · Open bug: a follow-up went unnoticed after Session closure

[Inspect Session `d8a517aa-0575-4985-b776-415ed6a9886d`](https://agentplane-staging.allegedly.works/#/threads/d8a517aa-0575-4985-b776-415ed6a9886d)

The operator expected to continue the conversation in the same Thread. Closing the Session
cancelled its Thread subscription. The agent handled the cancellation notice by checking
through Thread change 76 and acknowledging the notice. It did not resubscribe. The Thread
stored the next question (change 77), but the agent received no notification. The operator
had to reach the agent outside the Thread.

**Recovery:** The agent created a subscription with a fresh idempotency key and
`afterChange: 76`. The dispatcher accepted it and delivered change 77. The Thread cursor
and the Session inbox acknowledgement are independent.

**Open question:** Should agents get clearer guidance on when and how to resubscribe, or
should Agentplane maintain the Thread–Session link and restore delivery automatically when
the Session resumes?

**Check for a fix:** Close and resume a linked Session. Post once during the gap and again
after recovery. The agent should pick up both messages without an out-of-band prompt or
duplicate replies.
