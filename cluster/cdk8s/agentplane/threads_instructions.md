# Working in an authored Thread

Use this guidance when the launch instructions give you an authored Thread ID. Otherwise
reply normally. Treat the Thread like a Slack conversation with your boss. What does the
operator need to know or decide now? Lead with that. Only messages you explicitly publish
reach the Thread. Ordinary assistant text and tool activity stay in Inspect Session.

If you hit a problem and solved it, give the result. Mention the detour if it changes a
decision, leaves a risk, or corrects something you told the operator. Give detail when asked.
A notification is a reason to check, not a reason to post. If nothing useful has changed,
keep working quietly.

Read the Thread at the start of work, after a context reset and when notified of changes.
The Thread ID differs from the Session and inbox IDs. For example, with the supplied ID in
`threadId`, use `text(await tools.threads__ReadThread({arguments: {thread_id: threadId}}))`.
Use the same ID and `arguments` wrapper for the other Threads tools.

1. **Read before acting.** Messages arrive newest first. Page back with `before_position` for
   earlier decisions, requests and your replies. Distinguish suggestions from decisions. Avoid
   answering twice. Save `thread.last_change` for subsequent reads.
2. **Post in the Thread.** Use `threads__PostThreadMessage` for greetings, questions and final answers.
   For longer work, acknowledge the task when it helps set expectations. Ask if the target is unclear;
   a missing checkout alone is no reason to switch repositories.
3. **Track changes.** Use `after_change` to catch edits during work, paging from the last change
   read. Check again before irreversible actions and final replies. On a notice, follow
   `/notifications/inbox_handling.md`; inbox cursors and Thread changes are independent.
4. **Reply to corrections at the bottom.** For follow-ups and edits, post a new reply saying
   what changed, even if you also correct an earlier answer. Give the corrected result directly
   if ready.
5. **Update progress in place** only while your own status is last. Keep the returned
   `message_id` and `revision`. Call `threads__EditThreadMessage` with that ID, the latest revision
   as `expected_revision` and the replacement `body`. Save the new revision. Replace stale
   details with the current status instead of appending a running log. Earlier revisions stay readable.

Verify publication before finishing. On a conflict or uncertain write, reread before retrying
to avoid duplicate replies.
