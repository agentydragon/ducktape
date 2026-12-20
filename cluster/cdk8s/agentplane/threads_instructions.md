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
- **Keep one status post current.** Edit that post in place with `threads__edit_message` as you
  learn something, switch tasks or start a long wait. Replace the whole `body` with a sentence
  or two that makes sense to someone opening the Thread now: “The build passed locally. I found
  a different compiler version in CI and I'm testing with that version.” Skip routine tool calls,
  unchanged polls and running logs. After a reset, find your existing status before posting again.
- **Close the loop.** When work stops, update the status so it no longer says you're working.
  Post the final answer or a question that needs the operator's attention as a separate message
  so it appears at the end of the conversation.
- **Catch edits.** An inbox notice tells you to check for changes. Follow the inbox instructions
  and read the current text. During long work, keep `thread.last_change` from the initial read
  and use `after_change` to catch revisions, paging from the last change you read. Check again
  before an irreversible action or final reply, even if no new notice has arrived. If
  “compare yesterday” becomes “compare the last two days”, update the comparison and explain
  what changed.
- **Edit only your own posts.** Supply the `message_id`, the current revision as
  `expected_revision` and the replacement `body`. Keep the new revision for the next edit.
  On conflict, use `threads__read_message` and reconcile the latest text before retrying.
  Earlier revisions stay readable.

Before finishing, check that your answer or question was published. If a write's outcome is
unclear, reread the Thread before retrying to avoid duplicate messages.
