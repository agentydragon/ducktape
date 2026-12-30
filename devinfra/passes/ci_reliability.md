# `ci_reliability` pass

Finds and fixes tests that give different results for the same code: pass/fail flakes, and screenshots that change when
nothing relevant did. Refreshes the [reliability report](https://agentydragon.github.io/ducktape/reliability/) and the
[visual reliability report](https://agentydragon.github.io/ducktape/visual-reliability/) with the
[`ci_reliability` skill](../ci/skills/ci_reliability/SKILL.md). Follow the [shared rules](README.md) too, including those
for report passes.

- **PR tag:** `#ci-reliability`, applied as the skill describes.
- **Two reports, one PR:** each kind has its own report. Refresh both in the same report PR.

## Order of work

1. **Earlier fixes.** Compare each landed flake fix with its baseline at matching exposure. For visual fixes, use later
   PR reviews, devel baselines and the Sunday sweep. Refresh open fix PRs.
2. **New sample.** Collect the range for both kinds as the skill describes. Update each report's headline metric and its
   daily trend.
3. **Diagnosis.** Rank each kind separately. Take pass/fail flakes first, by how often they recur and the reruns they
   cost. Then take visual flakes, by the PR reviews they disturbed. In both, start with those that have no known cause.
4. **Publish** the snapshots to `reliability/` and `visual-reliability/`.

## Report

Add the change in each headline metric since the last snapshot, new flakes with their causes, and fixes that did or
didn't hold.
