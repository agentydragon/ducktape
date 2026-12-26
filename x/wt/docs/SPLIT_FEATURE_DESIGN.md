# Split feature proposal

## Status

Proposal only: `wt split` and `wt split-status` are not implemented. The feature
would move selected files or hunks from an existing change into a new worktree
and branch, leaving a smaller change for review. Commit-history handling is
undecided.

## Draft interface and flow

```text
wt split [options] [worktree-name] [files...]
wt split -i [options] [worktree-name]
wt split-status
```

Whole-file mode selects the positional files. Interactive mode proposes file
selection and then hunk selection; positional files are ignored. Its draft REPL
uses `s` to show the plan,
`a`/`r` to add or remove a file, `p` to select hunks, `e` to execute, and `q` to
exit. At each hunk, `y` moves it and `n` retains it in the source. The earlier
hunk prompt also assigned `s` to “skip to next file”; choose a distinct key
before implementation.
`--base-branch` (`-b`) selects the destination base (default: current branch),
`--message` (`-m`) supplies a commit message template, and `--dry-run` prints
the plan. The earlier draft also proposed `--abort` for interrupted work.

Before implementation, settle two interface conflicts in this draft: whether a
name is required or generated as `split-<timestamp>-<description>`, and whether
selected changes are committed in the destination or left uncommitted. The
overview promised a clean source branch, while hunk selection leaves unselected
changes there.

## Decisions and safety requirements

- Define behavior for a dirty source worktree and untracked files; verify
  selected paths exist and define behavior for destination-name collisions and
  patch conflicts.
- Decide whether to preserve source commit history. The draft's patch approach
  does not specify how commits map to the destination.
- Show a reviewable plan before mutation. Keep selected and retained patches
  separate so retained hunks stay in the source.
- Make interrupted operations recoverable: the draft proposes backup refs and
  persistent state at `.git/wt-split-state`, with `--abort` and
  `wt split-status` reporting progress. The rollback procedure still needs a
  design.
- Reuse `wt create` for branch and worktree setup. Have `wt list` and `wt status`
  show a split worktree's origin.
- Decide how to identify related tests or dependencies, and what validation is
  required before suggesting a split is ready for review.

## Implementation order

1. Implement whole-file selection and basic safety checks.
2. Add interactive file selection, a printable plan, execution, and abort.
3. Add hunk-level patching after conflict and rollback behavior is specified.

Draft ideas for later work are draft-PR linking, dependency suggestions, and
undo/merge-back support. They are outside the split operation's initial scope.
