# Daily pass

Instructions for the scheduled agent that runs the [`current_state` skill](SKILL.md) every 24 hours. Each pass
concentrates on what changed since the last one. The skill decides how to judge, prove, remove, tag and describe
removals; this file adds only what a recurring run needs.

The scheduled prompt names a **state file** in the agent's memory. It holds:

- `swept_through`: the last `devel` commit fully covered;
- `last_run`;
- the waiting list: candidates, their conditions and the earliest time to check each;
- the backlog: when each app was last swept in full;
- notes on querying the cluster from the agent's environment.

## Setup

The same thread may be woken for every run. Treat each run as a new pass: reread the state file, this file and the
skill, and recheck PRs and the cluster. Don't rely on earlier turns or a summary of them. What the user said in the
thread still applies. Fold unfinished work from an earlier pass into this one.

1. Read the state file.
2. Clone the repo if it is missing; the machine may have been replaced. Fetch `origin/devel` with enough history for
   the range below and for `git merge-base --is-ancestor`. Before cleaning up a checkout or worktree from an earlier
   run, push unpushed work worth keeping.
3. Read `SKILL.md` and the root `AGENTS.md` from the fetched `origin/devel`.
4. Get read access to `agentydragon/gaffer-private` for caller checks.

## Range

- **END:** the `devel` head, recorded before searching.
- **START:** `swept_through`. If it is missing or not an ancestor of END, use the newest commit from
  `git log --grep='#current-state' origin/devel` and say so in the report.

Also list `current-state` PRs opened, merged or closed since `last_run`.

## Order of work

1. **Open `current-state` PRs**, as in the skill's section 1. Leave a PR alone if someone pushed to it in the last two
   hours. Don't rewrite a branch another person or session is working on.
2. **Waiting list.** Recheck each condition against live evidence and act on those now met.
3. **START..END**, the main focus. Read the commits and merged PRs. There can be hundreds, so group them by app and
   start from file lists and diffs. Look for old forms they orphaned, cuts they started, migrations they added,
   `CLEANUP` tombstones they added or whose gates they met, and docs they made stale. The leftover may sit outside the
   changed files.
4. **Backlog,** if time remains. Sweep one app: one never swept, otherwise the one swept longest ago.

## Limits

- Open at most five new PRs per run, most valuable first. Put the rest on the waiting list.
- Give each new PR its own new branch from `origin/devel`, named `claude/current-state-<topic>`. Don't reuse a branch
  from an earlier run.
- Never change the live cluster or a live database. Evidence queries are read-only.
- Dispose of any sandbox you create. Leave others alone.
- If nothing is worth removing, open no PR.

## Finish

Update the state file on every run, including one that opened no PR. Set `swept_through` to END only if all of
START..END was covered; otherwise set it to the last commit up to which everything was. Refresh `last_run`, the waiting
list and the backlog dates. Replace old entries instead of appending a log.

Then send the skill's section 6 report, starting with the range covered. Include only what is new since the last
report. If nothing changed, say so in one line. Leave the thread open for the next run.
