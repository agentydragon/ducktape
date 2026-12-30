# Visual flakes

A visual flake is a screenshot that changes when nothing relevant did. Every run passes, so the failure history in
[`SKILL.md`](../SKILL.md) never shows it. The goal: a PR that leaves the UI alone shows no visual diff. This file
covers only what differs for screenshots. Capture rules:
<https://github.com/agentydragon/ducktape/blob/devel/testing/frontend_visual/README.md>.

## Collect leads

- **PRs.** `python3 "$SKILL_DIR/scripts/pr_flips.py" --since <UTC>` ranks screenshots that changed almost alone in
  their target. Many are real UI changes: open both images before calling one unstable. A renamed target splits its
  count, and a test that always changes more than `--lone` screenshots at once is missed.
- **devel.** Compare consecutive devel bundles, at the same URL with the devel commit. A digest that returns to an
  earlier value (A→B→A) is the strongest sign. Cancelled devel CI publishes no bundle.
- **Weekly sweep.** `visual-determinism.yml` runs every visual test five times each Sunday. Its job log lists every
  screenshot that drifted.
- **Your own reruns.** Rerun all the visual tests at one commit at least three times. Each run needs its own
  invocation, so the repeats don't share a machine:

  ```bash
  bb run //devinfra/pr_visuals:determinism_bin -- --runs 5 [targets]
  ```

An unexpected diff on a PR can come from the baseline: compare both images with your own reruns to see which side is
the odd one. A cached pass repeats old bytes and says nothing about stability, and a cached devel baseline can keep
showing the rare image to every PR. Several full sweeps at once can overload the executors: a test that fails only
then is a load finding, not a drifting screenshot.

**Headline metric:** PR visual reviews with a likely false diff, out of all published reviews, by UTC day. It is an
upper bound, because some of those changes are real. Report it beside the false-red metric, never added to it.

## Find the cause

Diff the pixels, then compare the two captures' `diagnostics` records. Identical geometry with different pixels means
raster or a hover, focus or color state. Name the source line that produces the difference before changing anything.
Causes seen so far:

| Difference                          | Usual cause                                                                                                            |
| ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| ID or age text                      | Random UUID, live clock against fixed fixture times, or a count that depends on load order                             |
| Dot, badge, spinner or dimmed icon  | Capture raced a debounce, a sync, a mark-as-read or a loading overlay, or a fixture's dropped stream briefly came back |
| Underline or background             | Pointer left over a control, or a capture before a tap's hover style, which lands a moment later                       |
| Tooltip missing                     | Capture taller than the viewport resized the page under the pointer. Grow the viewport before hovering                 |
| Empty chart or panel                | Data arrived, but the plot draws in a later frame                                                                      |
| Text one device pixel off           | Sticky layer rastered again after the repaint. Check whether the capture resized the viewport                          |
| Different status text from a server | Two backend events race. Order them in the test                                                                        |

**Gotcha:** in headless Chromium, `matches(":hover")` can be false while the hover style is drawn. Check the computed
style instead.

Wait for the state the screenshot is meant to show. Never sleep, mask pixels, allow a diff threshold or drop the
screenshot. Fix a cause shared by many tests in the harness. If the race is in the product, fix the product.

## Prove it

Run the affected targets repeatedly, uncached, before and after the change:

```bash
bbr test --runs_per_test=<n> --nocache_test_results <targets>
```

Choose `n` from the drift rate you saw: for a drift in 1 of 20 runs, ten clean runs prove little. Report unstable
screenshots, captures and runs on both sides. Without a drift observed before and none after under the same
conditions, call it a candidate fix. Also compare the usual images with those from before the change. Say in the PR
which ones change and what the diff shows.
