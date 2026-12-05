# workspace-gc cleanup experience

These are the gaps to close in the [current contract](SPEC.md).

- **Free space while scanning.** With `--prune`, start removing items as soon as there is enough current evidence to do so safely. Start with large, easy-to-verify candidates when available. Keep precise size measurement optional.
- **Keep independent work moving.** A busy workspace or a slow lookup should delay only the items that depend on it. Report anything skipped or left unresolved. Reuse scan results on repeat runs if that measurably helps and the results are still valid. Each deletion needs current evidence that it's safe.
- **Keep default output compact.** Show what the tool is doing, how many items it has removed by type, and how much space it has reclaimed so far. In preview mode, show candidate counts and label any estimates of reclaimable space. Put routine per-item details in a log and show its location. Surface problems that need the user's attention.
- **Stop cleanly.** On Ctrl-C, promptly stop starting removals and leave cleanup safe to rerun. On completion or interruption, summarize items removed, space reclaimed where known, and anything still requiring attention.

## Git patch equivalence

Keep patch equivalence as a cleanup criterion for local branches and worktrees. For a linear series, replace `git cherry` with `git patch-id --verbatim` and require each branch-only patch to have a match in the default branch's history. Ancestry, merged PRs, and unchanged-tree merges remain separate ways to establish that work landed.

Compare whitespace exactly and allow line numbers to shift so ordinary rebases and cherry-picks still match. Accept that identical edits in repeated sections of a file can match. Test that a cherry-pick with shifted lines counts as landed and that changes to `"a b"` and `"ab"` do not match.
