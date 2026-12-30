---
name: visual_stability
description: Find and fix screenshots that change when nothing relevant did. Rank unexplained diffs in recent PR visual reviews, devel baselines and the weekly determinism sweep, rerun visual tests uncached to confirm, trace each cause, send tagged fix PRs and refresh the visual-reliability report. Use for flaky screenshots, noisy PR visual diffs or visual nondeterminism.
---

# Visual stability

Goal: a PR that leaves the UI alone shows no visual diff. Output: one fix PR per cause, each checked by
repeated uncached runs, and an updated report.

Pass/fail flakes belong to `ci_reliability`. This skill owns screenshots that differ between passing runs.
Capture rules: <https://github.com/agentydragon/ducktape/blob/devel/testing/frontend_visual/README.md>.

## 1. Continue the last investigation

Read `visual-reliability/` on [gh-pages](https://github.com/agentydragon/ducktape/tree/gh-pages), and earlier
work with `git log --grep='#visual-stability'` and the `visual-stability` label. Check whether earlier
fixes held.

## 2. Collect leads

- **PRs.** `python3 scripts/pr_flips.py --since <UTC>` ranks screenshots that changed almost alone in their
  target. Many are real UI changes: open both images before calling one unstable. A renamed target
  splits its count, and a test that always changes more than `--lone` screenshots at once is missed.
- **devel.** Compare consecutive devel bundles, at the same URL with the devel commit. A digest that returns
  to an earlier value (A→B→A) is the strongest sign. Cancelled devel CI publishes no bundle.
- **Weekly sweep.** `visual-determinism.yml` runs the fleet five times each Sunday. Its job log lists
  every screenshot that drifted.
- **Your own reruns.** Rerun the whole fleet at one commit at least three times. Each run needs its own
  invocation, so the repeats don't share a machine:

  ```bash
  bb run //devinfra/pr_visuals:determinism_bin -- --runs 5 [targets]
  ```

A cached pass repeats old bytes and says nothing about stability. Several full sweeps at once can overload
the executors: a test that fails only then is a load finding, not a drifting screenshot.

## 3. Find the cause

Diff the pixels, then compare the two captures' `diagnostics` records. Identical geometry with different
pixels means raster or a hover, focus or color state. Name the source line that produces the difference
before changing anything. Causes seen so far:

| Difference                          | Usual cause                                                                                      |
| ----------------------------------- | ------------------------------------------------------------------------------------------------ |
| ID or age text                      | Random UUID, live clock against fixed fixture times, or a count that depends on load order       |
| Dot, badge or spinner               | Capture raced a debounce, a sync, a mark-as-read or a reconnecting stream                        |
| Underline or background             | Pointer left over a control, or a capture before a tap's hover style, which lands a moment later |
| Empty chart or panel                | Data arrived, but the plot draws in a later frame                                                |
| Text one device pixel off           | Sticky layer rastered again after the repaint. Check whether the capture resized the viewport    |
| Different status text from a server | Two backend events race. Order them in the test                                                  |

**Gotcha:** in headless Chromium, `matches(":hover")` can be false while the hover style is drawn. Check the
computed style instead.

Wait for the state the screenshot is meant to show. Never sleep, mask pixels, allow a diff threshold or
drop the screenshot. Fix a cause shared by many tests in the harness. If the race is in the product, fix
the product.

## 4. Prove it

Run the affected targets repeatedly, uncached, before and after the change:

```bash
bbr test --runs_per_test=<n> --nocache_test_results <targets>
```

Choose `n` from the drift rate you saw: for a drift in 1 of 20 runs, ten clean runs prove little. Report
unstable screenshots, captures and runs on both sides. Without a drift observed before and none after under
the same conditions, call it a candidate fix. Say in the PR that its own visual diff is the last one, and
what it shows.

## 5. Send and tag

One PR per cause or closely related group. Tag everything this skill produces, so it can be found later:

- Put the GitHub label `visual-stability` on every PR, including each PR in a stack and the report PR.
  Create the label if it doesn't exist.
- Put `#visual-stability` in every commit message as the trailer `Goal: #visual-stability`, and on its own
  line in the PR description. Squash merges copy the description, so `git log --grep='#visual-stability'`
  finds the merged work.

## 6. Refresh the report

Update `visual-reliability/` on `gh-pages` under the [reporting contract](references/reporting.md). Show the
window, the source commit, runs and captures compared, unstable screenshots by cause, the fix PRs with
before and after counts, and what remains unexplained.
