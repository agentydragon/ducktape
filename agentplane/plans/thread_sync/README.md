# Thread sync over History events

**Accepted 2026-12-23 22:53 UTC.** Electric is gone: the browser reads History's Events and folds
the thread view itself ([thread view synchronization](../../docs/thread_view_sync.md)). What
remains are the view's budget questions.

## Open questions

- **Default budgets.** The client's constants (`sessions/history_sync/view.ts`) await a staging
  measurement of open and reload cost on a phone, per model family: visible reasoning (Qwen) and
  hidden reasoning (GPT) differ in size.
- **Folded tool-call line.** A 2 KiB argument budget covers most calls (p90 1.1 KB for GPT and
  1.5 KB for Qwen; p99 4.0 and 4.6 KB). A large argument such as a file write shows the tool name and
  size until opened.
- **Reopening for `follow_items`.** Opening a still-running body costs one stream reopen; the same
  measurement shows whether that is noticeable on a phone.
