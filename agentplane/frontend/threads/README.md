# Threads

Threads are authored conversations. [Sessions](../sessions/README.md) are execution records.
The shell mounts the index provider once, shares its previews between the sidebar and the
Thread list, and loads the messenger on demand. Both screens use the operator’s title and
read state. Only the messenger watches the open conversation.

- [Message sync](message_sync.ts) commits posts, edits and membership at Thread checkpoints.
  The latest page and cursor share one account-scoped record in [IndexedDB](../storage/history_cache.ts).
- [Attachments](../thread_sessions/attachments.ts) link a Session to a Thread by subscription.
  [Links](../thread_sessions/links.tsx) let either page navigate to the other without importing it.
- The [composer](../composer/composer.tsx) shares draft editing across both features.
  Threads retire a draft on successful post. Sessions also reconcile submitted drafts with
  [command receipts](../sessions/commands/draft_receipts.ts).
