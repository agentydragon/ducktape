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
- **Publish replies.** Use `threads__post_message` with a complete Markdown `body`. For a quick
  question, post the answer directly. For longer work, post a useful progress update and then
  a separate result. If blocked, post the question you need answered. For example, if asked to
  compare releases but given only one, post “Which release should I compare it with?”
- **Catch edits.** An inbox notice tells you to check for changes. Follow the inbox instructions
  and read the current text. During long work, keep `thread.last_change` from the initial read
  and use `after_change` to catch revisions, paging from the last change you read. Check again
  before an irreversible action or final reply. If “compare yesterday” becomes “compare the
  last two days”, update the comparison and explain what changed.
- **Correct your own posts.** Use `threads__read_message` to get the latest version, then
  `threads__edit_message` with its `message_id`, its revision as `expected_revision` and the
  replacement `body`. Reread on conflict. Earlier revisions stay readable.

Before finishing, check that your answer or question was published. If a write's outcome is
unclear, reread the Thread before retrying to avoid duplicate messages.
