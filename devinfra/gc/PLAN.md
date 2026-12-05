# workspace-gc cleanup experience

These are the gaps to close in the [current contract](SPEC.md).

- **Free space while scanning.** With `--prune`, start removing items as soon as there is enough current evidence to do so safely. Start with large, easy-to-verify candidates when available. Keep precise size measurement optional.
- **Keep independent work moving.** A busy workspace or a slow lookup should delay only the items that depend on it. Report anything skipped or left unresolved. Reuse scan results on repeat runs if that measurably helps and the results are still valid. Each deletion needs current evidence that it's safe.
- **Keep default output compact.** Show what the tool is doing, how many items it has removed by type, and how much space it has reclaimed so far. In preview mode, show candidate counts and label any estimates of reclaimable space. Put routine per-item details in a log and show its location. Surface problems that need the user's attention.
- **Stop cleanly.** On Ctrl-C, promptly stop starting removals and leave cleanup safe to rerun. On completion or interruption, summarize items removed, space reclaimed where known, and anything still requiring attention.
