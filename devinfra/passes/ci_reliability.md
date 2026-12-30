# `ci_reliability` pass

Refreshes the [reliability report](https://agentydragon.github.io/ducktape/reliability/) with the
[`ci_reliability` skill](../ci/skills/ci_reliability/SKILL.md). Follow the [shared rules](README.md) too, including those
for report passes.

## Order of work

1. **Earlier fixes.** Compare each landed flake fix with its baseline at matching exposure. Refresh open fix PRs.
2. **New sample.** Collect the range as the skill describes. Update the headline metric and its daily trend.
3. **Diagnosis.** Take the failures that recur most or cost the most reruns, starting with those that have no known
   cause.
4. **Publish** the snapshot to `reliability/`.

## Report

Add the change in the headline metric since the last snapshot, new flakes with their causes, and fixes that did or
didn't hold.
