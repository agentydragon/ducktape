---
name: workspace-gc
description: >-
  Inspect and safely clean stale local dev state: unused Git worktrees, merged
  branches, orphaned Bazel output bases, unreferenced repo-contents-cache
  entries. Use for pruning worktrees/branches or reclaiming Bazel disk — drive
  the `workspace-gc` tool and apply PR judgment to REVIEW items.
---

# Clean Workspaces

`workspace-gc` runs **one joint scan** over four coupled domains and classifies them
together (the domains depend on each other: a branch checked out in a live worktree can't be
deleted; an output base orphans when its workspace worktree is removed; a repo-cache entry is
unreferenced once the bases linking to it are gone):

- **worktrees** — local worktrees whose work is already merged;
- **branches** — local branches whose work is already in the default branch;
- **bazel-bases** — orphaned Bazel output bases (the default MD5-named ones and Claude Code's
  per-session ones) and bases linked to workspaces under `/tmp`;
- **repo-cache** — entries of Bazel's repo contents cache that no output base links to.

`workspace-gc` with no subcommand runs `all` (every domain). The `worktrees`, `branches`,
`bazel-bases`, and `repo-cache` subcommands scan one domain each.
All are dry by default and report eligible, kept, and review counts. Per-item details
label eligible entries `candidate`. Cleanup rechecks candidates before removing them.
Bazel bases and repo-cache entries are rechecked under Bazel's locks.
The workspace must not be modified by other processes while workspace-gc runs: checks and
removals are not atomic.
Gitignored files are not uncommitted changes: removing a worktree or foreign clone deletes
them (a gitignored `.env` or local data is lost), so inspect KEEP/REVIEW reasons for
anything you would miss.

In a terminal, scans and removals show live progress counts on stderr. The summary prints
the path to the per-item log. Add `--all` to print findings and removal outcomes to stdout.

Git or filesystem failures inspecting a worktree, branch, or foreign clone go to review
with the error, leaving that item intact while other items continue. Failures that block the
entire command exit nonzero with a diagnostic. A skipped deletion, such as when a Bazel lock
is busy or a candidate has changed, appears in the summary. A failed removal exits nonzero.

**The tool automates what's easy to automate; you apply intelligence where the automation
needs supplementation.** It makes the clear-cut calls — an ancestor merge, a merged PR, a
missing workspace. You supplement: inspect the dirty KEEP trees the tool can't reason about
(build noise vs. real work), judge the REVIEW items, and never recreate its deletion logic
with an ad hoc script.

## Establish Intent And Scope

- If the user asks what _could_ be cleaned, inventory and report without deleting.
- If the user asks to clean up, remove clear candidates, report every ambiguous item, and
  summarize retained state. Do not turn that into permission to delete remote branches,
  unique work, shared caches, or unrelated build state.
- Keep the active worktree, the main checkout, and anything used by a running process.
- Never discard uncommitted changes on your own. Reverting (`git checkout`/`restore`,
  `git clean`, `worktree remove --force`) is destructive and requires explicit user
  approval each time — surface the finding and propose it, but let the user decide.
- Prefer the `workspace-gc` **binary already on PATH** — it is released via Nix and
  installed as part of `ducktape`, so it is present on your machines. Run it directly
  (`workspace-gc …`). Check with `command -v workspace-gc` first; only if it is absent
  (e.g. a bare Ducktape source checkout without the package installed) do you fall back
  to building and running it under Bazel. From the Ducktape checkout, load the devshell
  and run `bb run //devinfra/gc/native -- worktrees --repo "$PWD"`.

## Inventory First

Run these read-only views before deleting anything:

```bash
workspace-gc                            # all domains
workspace-gc worktrees --all            # individual worktree findings
workspace-gc branches                   # local branches
workspace-gc bazel-bases                # Bazel output bases
workspace-gc repo-cache                 # Bazel repo contents cache
git worktree prune --dry-run --verbose   # stale admin records
```

Pass `--repo PATH` to scan a Git checkout from another directory. Pass `--sizes` to
measure allocated bytes for eligible Bazel bases and repo-cache entries in a preview.
After the scan, the terminal announces size measurement before the first `du`. Results
appear as each candidate finishes, and large caches can delay the final summary.

GitHub checks use the GitHub CLI's credential settings. Open PRs protect their refs.
When credentials, API results, or same-named fork branches leave open-PR status
uncertain, affected refs go to review. Non-GitHub remotes and `--no-prs` scans use
local Git evidence.

The base scanner covers one Bazel output user root (default
`${XDG_CACHE_HOME:-$HOME/.cache}/bazel/_bazel_$USER`) and the Claude Code per-session
bases at `~/.claude/session-env/*/bazel-output-base`. Use `--bazel-output-user-root PATH`
for a custom root.

## Worktrees

`workspace-gc worktrees` classifies each worktree.

- `candidate`: a clean, idle linked worktree whose tip is proven landed by Git or a
  merged PR. Use `workspace-gc worktrees --prune` for worktree-only cleanup. Git
  removes the worktree without force and retains its branch.
- `keep`: the main checkout, the invoking worktree, a worktree with uncommitted
  changes, an open PR, a live process, an in-progress Git operation, or index flags
  that can hide edits.
- `review`: a worktree whose eligibility could not be established. Inspect the
  reason in the report and check the commits and PR before deciding its fate.

After pruning, re-run `git worktree prune --dry-run --verbose`
and run `git worktree prune --verbose` only if every listed record is confirmed stale.

### Inspect dirty worktrees

For dirty worktrees, use the following checks to identify uncommitted work and
build-tool output.

- **What is dirty?** `git -C PATH status --porcelain`, then `git -C PATH diff --stat`. If
  the only changes are regenerated or reformatted `BUILD.bazel` / other build-tool output
  (e.g. a buildifier reflow of a `third_party` file), that is noise, not work. Report it and
  **propose** reverting just those files (`git -C PATH checkout -- FILE`), which makes the
  tree flip to a clean PRUNE — but never run the revert without explicit user approval:
  `git checkout` discards uncommitted state and is not the agent's to decide.
- **How far has it diverged?** `git -C PATH rev-list --left-right --count origin/HEAD...HEAD`.
  Use the counts to guide which commits and changes you inspect.
- **Is the work already safe elsewhere?** Check for a remote branch containing the tip
  or a PR merged into the default branch whose head contains the tip. Confirm that
  uncommitted changes have been saved or approved for disposal before removing the worktree.

Classify each dirty KEEP as build-noise, abandoned-spike, or live-WIP; only live-WIP is a
genuine keep.

## Branches

Run `workspace-gc branches` for local branch findings or `workspace-gc all` to
consider worktree cleanup in the same run.

- `candidate`: its work is provably in the default branch and it is not held by a kept worktree —
  established by git (an ancestor, an empty branch, a squash/rebase-merge no-op, or every
  branch-only commit in a linear series having a patch-equivalent on the default branch) **or** by
  a PR merged into the default branch whose head contains the scanned branch tip.
  `all --prune` removes an eligible worktree before pruning its branch. Before deleting
  the branch, cleanup rechecks worktree checkouts and requires the ref to still point
  to the inspected commit. It also removes the branch's local Git configuration.
- `keep`: the default branch, branches with open PRs, branches checked out in
  retained worktrees, and symbolic branch aliases with their targets.
- `review`: a branch whose tip cannot be proven landed or whose PR status is unknown.
  Inspect the commits and PR before deciding its fate.

Patch IDs preserve whitespace and ignore line numbers. This recognizes ordinary rebases and
cherry-picks when lines shift. Identical edits in repeated sections can match.

Branch deletion requires `--prune`. Run it while the repository is idle so that
worktree checkouts stay stable through the deletion.

## Independent clones

The default scan reports other clones of the same project discovered through Bazel workspace
metadata. Run `workspace-gc all --prune --delete-foreign-clones` to remove eligible clones.
Both flags are required.

Both CLIs check the primary checkout, linked worktrees, and local refs before removing a
clone. Stashes and unshared local refs block deletion. Unchecked-out branches need proof from
the source checkout. Go also accepts a PR merged into the matching source upstream's default
branch when the PR covers the clone's branch tip. Remote-tracking refs are cached remote state.
Removing an eligible clone can delete older remote-tracking history absent from the source checkout.
In the Go CLI, removing a clone can make its output bases and cache entries eligible in the
same run.

## Bazel Output Bases

`workspace-gc bazel-bases` classifies each base; interpret it literally:

- `candidate`: a default MD5-named base, or a per-session base under `~/.claude/session-env/`,
  whose recorded workspace is absent or under `/tmp`, with no live server or nested mount. A
  server is live only when some process's argv names that very base as `--output_base` — a
  bare recorded PID proves nothing, since a sandboxed server records its namespace-local PID
  and a host PID is recycled once the server exits. Remove with `workspace-gc bazel-bases --delete`;
  it revalidates and locks every candidate before deletion. Deleting a `/tmp` output base
  leaves its workspace intact.
- `keep`: for example, the base still has a workspace outside `/tmp`. Run `all --prune`
  to clean up eligible worktrees and their newly orphaned bases in one pass.
- `review`: inspect the stated metadata, ownership, symlink, mount, live-use, or
  failed-quarantine issue. Never convert `REVIEW` into `rm -rf` without proving what the
  directory is and why removal is safe.

Re-run the dry scan after deletion. Inspect failed removals, including any remaining
`.workspace-gc-base-*` or legacy `.bazel-output-base-gc-*` quarantines.

## Repo Contents Cache

Bazel stores every fetched repository once, under `<output user root>/cache/repos/v1/contents/
<hash>/<uuid>/` with a sibling `<uuid>.recorded_inputs`, and an output base uses it through the
symlink `external/<repo>`. Bazel's own GC (`--repo_contents_cache_gc_max_age`) is age-based,
runs only on an idle server, and never asks whether anything still links to an entry.
`workspace-gc repo-cache` does; interpret it literally:

- `candidate`: no output base the scan knows — the root's and the per-session ones — links to the
  entry, and every known base's reference inventory was complete. A missing `external/`
  directory, a vanished entry, or a real non-symlink entry is harmless. Remove with
  `workspace-gc repo-cache --delete`: it takes Bazel's `gc_lock` exclusively (every Bazel
  command holds it shared while it runs, so nothing can be fetching or linking meanwhile; a
  busy lock skips the round), re-lists the bases and their links, then removes the entry the
  way Bazel's GC does (recorded inputs first, directory via `_trash/`). An incomplete fresh
  reference inventory skips every candidate for that round.
- `keep`: a known output base links to the entry. Run `all --prune` to remove eligible
  bases and the entries they stop referencing in one pass.
- `review`: a malformed name, a directory without its `.recorded_inputs` (or the reverse), a
  nested mount, an unreadable entry, or an entry with no known referrers when any base's
  `external/` directory or a link could not be inspected. Never `rm -rf` one without proving
  what it is.

The log's `last_used` field is the recorded-inputs mtime, which Bazel touches on every
cache hit. The scan derives the cache location from `--bazel-output-user-root` as Bazel's
default does. A base under _another_ output user root that points
`--repo_contents_cache` at this cache may have to re-fetch an entry it alone references.

## Leave Judgment Where It Belongs

Handle these manually per situation instead of expanding the tool's deletion surface:

- `REVIEW` worktrees (unmerged commits, detached heads, missing upstreams) and open PRs;
- stale directories that are not registered Git worktrees;
- `REVIEW` output bases and failed GC quarantines;
- nondefault output-base layouts and additional output-user-roots; and
- Bazel's shared repository (download), disk, and install caches.

`workspace-gc` deletes only **local** branches it proves are merged; deleting remote branches
is never implied — do that only when the user separately requests it and its safety is
established.

Finish with a concise ledger: worktrees removed and retained, branches deleted and retained,
output bases and repo-cache entries deleted, space reclaimed, roots scanned, and every item
still requiring review.
