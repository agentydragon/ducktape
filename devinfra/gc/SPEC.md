# workspace-gc

`workspace-gc` helps developers reclaim disk space and tidy stale local development state. It covers Git worktrees, local branches whose work has landed, unused Bazel output bases, and unreferenced entries in Bazel's repository contents cache.

- **Preview by default.** Running `workspace-gc` shows what's eligible for cleanup and what needs review. Pass `--prune` to act on eligible items. Deleting independent clones requires a separate opt-in.
- **Protect work in progress.** Keep the main checkout, active worktrees, uncommitted changes, and local branches whose work hasn't landed. In GitHub-aware mode, keep branches with open PRs and mark refs for review when their PR status cannot be confirmed. Non-GitHub remotes and `--no-prs` use local proof only. Run cleanup while the workspace is idle. Removing a checkout also removes its Git-ignored files.
- **Git object formats.** SHA-1 repositories are in scope; SHA-256 repository support is not required. If an implementation cannot inspect a repository's object format, report that and leave its Git worktrees, branches, and clones intact.
- **Clean up related state in one run.** Removing a stale worktree can make its branch and Bazel output base eligible. Removing an output base can make cache entries eligible too.
- **Keep scanning when the Git repository is unavailable.** If the combined command cannot open the repository or resolve its default branch, it reports a skipped Git scan and continues checking Bazel state. Git-only commands report the error and exit nonzero.
- **Free space while scanning.** With `--prune`, an item is removed once there is current evidence that it is safe, without waiting for the other scans. Size measurement is optional.
- **Stop cleanly.** On Ctrl-C, no further removals start, rerunning is safe, and the summary still reports what was removed and what needs attention.
- **Show progress and outcomes.** A terminal shows live counts during scans and removals. Optional size measurement announces its start and prints results as they arrive. By default, output is counts per item type; per-item details go to a log whose path is printed. Reports identify items that need review and removals that were skipped or failed.

See the [operator guide](SKILL.md) for commands and cleanup criteria.
