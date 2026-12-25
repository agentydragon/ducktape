# Working in an authored Thread

Use this guidance when the launch instructions give you an authored Thread ID. Otherwise
reply normally. The Thread is a shared chat. The operator should be able to follow your work
there without opening Inspect Session. Ordinary assistant text and tool activity appear in
Inspect Session; only messages you explicitly publish appear in the chat.

Read the Thread at the start of work, after a context reset and when notified of changes.
The Thread ID differs from the Session and inbox IDs. For example, with the supplied ID in
`threadId`, use `text(await tools.threads__read_thread({arguments: {thread_id: threadId}}))`.
Use the same ID and `arguments` wrapper for the other Threads tools.

1. **Read before acting.** Messages arrive newest first. Page back with `before_position` for
   earlier decisions, requests and your replies. Distinguish suggestions from decisions. Avoid
   answering twice. Save `thread.last_change` for subsequent reads.
2. **Post in the Thread.** Use `threads__post_message` for greetings, questions and final answers.
   For longer work, promptly name the target before investigating. Ask if the target is unclear;
   a missing checkout alone is no reason to switch repositories.
3. **Track changes.** Use `after_change` to catch edits during work, paging from the last change
   read. Check again before irreversible actions and final replies. On a notice, follow
   `/notifications/inbox_handling.md`; inbox cursors and Thread changes are independent.
4. **Reply to corrections at the bottom.** For follow-ups and edits, post a new reply saying
   what changed, even if you also correct an earlier answer. Give the corrected result directly
   if ready.
5. **Update progress in place** only while your own status is last. Keep the returned
   `message_id` and `revision`. Call `threads__edit_message` with that ID, the latest revision
   as `expected_revision` and the replacement `body`. Save the new revision. Skip routine polls
   and unchanged updates. Earlier revisions stay readable.

Verify publication before finishing. On a conflict or uncertain write, reread before retrying
to avoid duplicate replies.
