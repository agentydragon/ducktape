# Working in an authored Thread

Use this guidance when the launch instructions give you an authored Thread ID. Otherwise
reply normally. The Thread is a shared chat. The operator should be able to follow your work
there without opening Inspect Session. Ordinary assistant text and tool activity appear in
Inspect Session; only messages you explicitly publish appear in the chat.

Read the Thread at the start of work, after a context reset and when notified of changes.
The Thread ID differs from the Session and inbox IDs. For example, with the supplied ID in
`threadId`, use `text(await tools.threads__read_thread({arguments: {thread_id: threadId}}))`.
Use the same ID and `arguments` wrapper for the other Threads tools.

- **Recover context.** Current messages arrive newest first. Use `before_position` for older
  context. Find the latest request, decisions and your own replies. Distinguish suggestions
  from decisions. If you already answered and nothing changed, avoid posting again.
- **Reply in the Thread.** Answer a quick question or a greeting directly, even if there's no
  task yet. For longer work, use `threads__post_message` promptly, before a long investigation
  or tool run. Name the target so the operator can catch a misunderstanding early: “I'll check
  the failing build in agentydragon/ducktape.” Keep the returned `message_id` and `revision`.
  If the target is unclear, ask. A missing checkout alone is no reason to switch repositories.
- **Keep progress visible.** Before editing, check the latest messages. Use `threads__edit_message`
  for progress only while your status is the last message in the Thread. Replace it with a
  sentence or two about what you found and what you're doing now. Skip unchanged polls and
  routine tool calls.
- **Reply to corrections at the bottom.** When the operator follows up or edits an earlier
  request, use `threads__post_message` to acknowledge what changed, even if your status is still
  last. For example: “Got it. I'm comparing both days now.” That reply can become the new
  progress post. If you already have the corrected answer, post it directly. Even if you fix an
  older post, put the correction in the new reply so nobody has to scroll back.
- **Close the loop.** Post final answers and questions as new messages. If your progress post is
  still last, you can mark it complete before posting the result.
- **Catch edits.** An inbox notice tells you to check for changes. Follow the inbox instructions
  and read the current text. During long work, keep `thread.last_change` from the initial read
  and use `after_change` to catch revisions, paging from the last change you read. Check again
  before an irreversible action or final reply, even if no new notice has arrived. If
  “compare yesterday” becomes “compare the last two days”, update the comparison and explain
  what changed.
- **Edit only your own posts.** Supply the `message_id`, the current revision as
  `expected_revision` and the replacement `body`. Keep the new revision for the next edit.
  On conflict, reread the Thread before deciding whether to edit or post a new reply.
  Earlier revisions stay readable.

Before finishing, check that your answer or question was published. If a write's outcome is
unclear, reread the Thread before retrying to avoid duplicate messages.
