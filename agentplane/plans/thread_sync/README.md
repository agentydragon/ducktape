# Thread view budgets

Measure staging open and reload cost on a phone for GPT (reasoning summaries)
and Qwen (full reasoning). Compare with the [observed body sizes and estimates](../../docs/thread_view_sync.md#reads).

- Set [default budgets](../../app/frontend/sessions/history_sync/view.ts) from those measurements.
  Check whether the 2 KiB folded tool-argument limit leaves enough context for large calls.
- Measure the extra stream reopen when expanding a running body with
  [`follow_items`](../../docs/thread_view_sync.md#browser-window).
