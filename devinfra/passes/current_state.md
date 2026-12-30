# `current_state` pass

Runs the [`current_state` skill](../skills/current_state/SKILL.md) every 24 hours, concentrating on what changed since
the last run. Follow the [shared rules](README.md) too.

- **PR tag:** `#current-state`, applied as the skill's section 5 says.
- **START fallback:** the newest commit from `git log --grep='#current-state' origin/devel`.
- **Extra state:** the backlog, meaning when each app was last swept in full.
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
