# Long-running repository goals

A goal file such as <parsimony.md> says **what good looks like**. This README says **how to run** a goal
for days without wasting tokens or the owner's review time. <frontier.py> is the one tool here so far.

## What the parsimony run showed

Measured 2026-12-04 from GitHub (`label:parsimony`):

- 1,265 PRs merged, 52 closed unmerged, 28 open. About 1,000 of them were opened Nov 19 – Dec 3, with a
  peak of 242 in one day (Nov 22).
- In a sample of 50 merged PRs, the median PR changed 164 lines and removed a net 20 lines. The goal asks
  for grouped PRs of roughly 100–1,000 lines, so most units were smaller than the goal wanted.
- Some PRs under the label were features ("Report Grocy stock by physical location"), not parsimony.
  Nothing stopped a pass from drifting outside its lens.
- The stop rule, "until you can no longer find changes the owner is likely to want", never fires.
  A large repository always has another acceptable change, so the run ended on quota, not on the goal.

The merge rate (96%) says the changes were wanted. The waste was elsewhere: the same areas
re-read on later passes, empty passes that left no record and were then repeated, and a review queue
that grew faster than one person reads.

## Patterns

1. **Scope a pass as one area and one lens,** for example `agentplane/notifications` × `dead-code`. Give it
   a `done_when` that the session's own output can prove, because `/goal`'s evaluator sees only the
   transcript and runs no tools ([docs](https://code.claude.com/docs/en/goal)):

   ```text
   /goal The ledger comment for agentplane/notifications [dead-code] is posted with the HEAD sha, every
   finding is either in an open PR or listed with a rejection reason, and `bbr test` on the touched
   targets passed — or stop after 40 turns.
   ```

   One fresh session per pass. A long session pays for its whole history on every step, and compaction
   loses the brief.

2. **Keep a ledger, including empty passes.** After each pass, post one line on the goal's ledger issue:

   ```text
   goal-pass: {"area": "agentplane/notifications", "lens": "dead-code", "sha": "<HEAD>", "found": 3, "prs": [21901]}
   ```

   A pass that finds nothing still posts, with `"found": 0`. That record is what stops the next session from
   paying to rediscover the same nothing. The ledger lives in an issue, not the tree, so empty passes cost
   no PR and no review.

3. **Sweep the frontier, not the repository.** Before choosing an area, run:

   ```bash
   bb run //x/goals:frontier_bin -- --repo "$PWD" --ledger-issue <N> \
     --lens dead-code --lens stale-docs --label parsimony --max-open 10
   ```

   It lists areas never swept for a lens (largest first), then swept areas by lines changed since their
   sweep. It drops areas unchanged since their last pass. Revisit those only when the lens itself
   changes, for example a new rule in `STYLE.md`.

4. **Respect review backpressure.** The owner's review is the scarce resource (root `AGENTS.md`). When
   the goal has `--max-open` PRs open, stop opening new ones. Spend the session getting open ones
   mergeable, regrouping small ones into one reviewable PR (the goal file already asks for this), or stop.
   With a cap of 10 open PRs, the 242-PR day could not have happened, and that would have been correct.

5. **Let cheap detectors find candidates and the model judge them.** For dead code, use `bazel query`
   reverse deps, `ruff`, and the existing dead-code checks. For stale pointers, use the link checkers. For
   dependencies, use the [Renovate dashboard](https://github.com/agentydragon/ducktape/issues/976). The
   model's tokens go to judging and editing, not to reading every file to find out what exists.

6. **Stop on yield, not on exhaustion.** The tool flags when the last 5 passes found nothing. Also stop
   when the merged net change per pass falls to a level the owner wouldn't open a PR for. Record the stop
   and its reason as the last ledger line, so a future run knows the goal was finished, not abandoned.

7. **Hold the lens.** A pass may only make changes of its own kind. A feature idea or a bug it notices
   goes into a note on the ledger issue, not into a PR under the goal's label.

8. **Claim before working.** Check the goal's open PRs for the area first. Two concurrent sessions
   duplicated a fix in haku-state for exactly this reason (haku-state
   `memory/improvements/concurrent-runs-duplicate-work.md`).

9. **Spend surplus quota.** Run passes when a weekly window would otherwise expire. aiquota's
   `/v1/quotas` reports each window's usage and reset. On 2026-12-04 the Codex weekly windows were 12–15%
   used with six days left, which is plenty for routine passes.

## Dependency bumps

The [`update_deps`](../../devinfra/skills/update_deps/SKILL.md) skill already batches well. What it
needs from a loop:

- **Wake on events, not on a timer.** A cloud scheduled task can trigger on GitHub pull-request events
  filtered by author or label ([docs](https://code.claude.com/docs/en/routines)). Fire on Renovate PRs and
  on failed checks, plus a weekly batch run. Polling an unchanged dashboard is pure waste.
- **Record blockers with a revisit condition.** "Blocked on upstream X ≥ 1.4" is skipped until X releases
  1.4. Without the condition, every run re-tries the same failing bump.
- **Done means accounted for.** Every candidate is merged, ready, waiting on a named check, or blocked
  with a revisit condition. That is the skill's existing rule, and it is also the loop's stop rule.
