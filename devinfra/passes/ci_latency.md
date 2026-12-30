# `ci_latency` pass

Refreshes the [latency report](https://agentydragon.github.io/ducktape/latency/) with the
[`ci_latency` skill](../ci/skills/ci_latency/SKILL.md). Follow the [shared rules](README.md) too, including those for
report passes.

## Order of work

1. **Earlier changes.** Measure landed speedups against matched PR classes. Refresh open PRs.
2. **New sample.** Collect the range as the skill describes. Update time to required green and its daily trend.
3. **Diagnosis.** Follow the largest regression or the current bottleneck. Reuse the last architecture comparison while
   its assumptions hold, and revisit the ones that changed.
4. **Publish** the snapshot to `latency/`.

## Report

Add the change in median and p90 time to required green since the last snapshot, what moved it, and the next change
worth making.
