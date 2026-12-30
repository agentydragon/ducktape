# `current_state` pass

Runs the [`current_state` skill](../skills/current_state/SKILL.md) every 24 hours, concentrating on what changed since
the last run. Follow the [shared rules](README.md) too.

- **PR tag:** `#current-state`, applied as the skill's section 5 says.
- **Range:** END is the `devel` head. START is `swept_through` from the state file. If that is missing or not an ancestor
  of END, use the newest commit from `git log --grep='#current-state' origin/devel` and say so in the report.
- **Extra state:** `swept_through`, the last `devel` commit fully covered, and the backlog, meaning when each app was last
  swept in full. Set `swept_through` to END only if all of START..END was covered; otherwise set it to the last commit up
  to which everything was.
- **Extra access:** read `agentydragon/gaffer-private` for the skill's caller checks.

## Order of work

1. **Existing `current-state` PRs.** Do the skill's section 1, including PRs merged or closed since `last_run`.
2. **Waiting list.** Recheck each condition against live evidence and act on those now met.
3. **START..END**, the main focus. Read the commits and merged PRs. There can be hundreds, so group them by app and
   start from file lists and diffs. Look for old forms they orphaned, cuts they started, migrations they added,
   `CLEANUP` tombstones they added or whose gates they met, and docs they made stale. The leftover may sit outside the
   changed files.
4. **Backlog,** if time remains. Sweep one app: one never swept, otherwise the one swept longest ago.

## Report

Add what the skill's section 6 asks for, including each proposal's main unknown.
