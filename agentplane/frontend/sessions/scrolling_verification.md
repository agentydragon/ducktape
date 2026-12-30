# Verifying Session history scrolling

Start with the [reader guarantees](../SPEC.md#session-history-scrolling).
[Session frontend](README.md) maps the History sync and [shared transcript](../../../util/frontend/transcript/README.md)
to their owners. The viewport reconciles reader intent once mounted boxes agree with the committed
plan. It alone writes scroll positions. A stable scrollbar gutter prevents overflow from changing width.

## Observing the history

Inspect the **Session history** region. `data-scroll-mode` is `following` at the tail or `reading`
away from it. For a line's resting position, use
[`holdingStill`](visual/history_gestures.ts). By default it waits for
`data-layout-settled=true` before measuring drift. That covers mounted rows, their scroll correction
and their busy content. Off-screen rows and undrawn lines in wrapped CodeMirror blocks can still
change height. See the [scrolling review scenes](../AGENTS.md#scrolling-review-scenes).

- **Browser tests.** The [Session browser fixture](../../app/testing/session_browser.py) installs
  [the mark collector](../../app/testing/session_view_marks.js) before the app starts. Tests can read the
  last 2,000 decisions through `window.__sessionViewTiming.events()`. Look for
  `<test>-session-view-marks.jsonl` in undeclared outputs and relevant excerpts in failure messages.
- **Production.** Choose **Session view recorder → Start recording** to enable the same
  `agentplane:session-view:*` marks in the Performance timeline. **Stop and download** saves local
  [diagnostic JSON](../../../util/frontend/transcript/history_recorder.ts). It includes supported
  browser timings and layout snapshots at virtual-size changes, React commits, before and after scroll
  writes, and on animation frames with changed geometry. Compare planned keys, positions, estimates
  and measurements against mounted rectangles and viewport geometry for the same Session and view.
  Each row array keeps its first 128 entries. Check `rowCount` and, after 1,000 snapshots,
  `droppedLayouts`. Frame callbacks precede paint. The file cannot establish which frames painted or
  be imported as a Chrome profile. Nothing is uploaded. It excludes message bodies, tool arguments
  and output. Review sensitive Session and row IDs before sharing.
- **Frame-by-frame diagnostics.** Add `--test_env=AGENTPLANE_HISTORY_PROBE=1` to inject the
  [history probe](../../app/testing/history_probe.js). It scans visible rows every frame, so it is
  off by default. Inspect `<test>-history-probe.json` for gaps or overlaps between absolutely positioned
  rows, movement unexplained by scrolling, layout instability, long frames and completed `/sync/`
  reads. Try `--test_env=AGENTPLANE_CPU_THROTTLE=4` for a fourfold slowdown to expose timing races.

## Existing coverage

These Playwright targets exercise the production frontend. The `app/browser` targets use the real
backend. The `visual` targets use deterministic fixtures.

- [`//agentplane/frontend/sessions/visual:visual_live_history_test`](visual/live_history.test.ts) checks
  following the tail until the reader scrolls up (desktop and phone),
  and jumping back to a live tail after scrolling up or opening a row. It covers a streaming message
  taller than the viewport on both devices, expanding streaming output, resize above an upward
  gesture and a small upward scroll during streaming. The tall unsent-message
  case scrolls beyond the last visible row while a message arrives above the reader.
- [`//agentplane/app/browser:test_session_observation_browser`](../../app/browser/test_session_observation_browser.py)
  checks lazy chronological debug pagination.
- [`//agentplane/app/browser:test_session_window_browser`](../../app/browser/test_session_window_browser.py)
  checks eager loading, short sessions without extra requests or scrollbars, and a growing tail while
  reading earlier pages. Exercise older pages arriving mid-gesture, continuous scrolling across a
  prepend, repeated pagination through uneven heights, and following on from the same cursor with the draft intact after a
  long offline gap.
- [`//agentplane/frontend/sessions/visual:visual_history_layout_test`](visual/history_layout.test.ts) checks
  disclosure position and whether long output stays collapsible while reading it, both mid-session
  and following on desktop and phone. For nested tool steps, the shared
  [viewport test](../../../util/frontend/transcript/visual/virtualized_history_scroll.test.ts) isolates
  upward wheel scrolling after expansion.

## Comparing implementations

Use the [react-virtuoso evaluation](https://github.com/agentydragon/ducktape/issues/7841) as the
precedent, including for a `content-visibility` and native `overflow-anchor` experiment. See also
[#7784](https://github.com/agentydragon/ducktape/issues/7784) and
[#7829](https://github.com/agentydragon/ducktape/issues/7829).

1. Run each candidate and an unmodified `devel` control three times. Include the Agentplane targets
   above, all `visual_*` targets in `//agentplane/frontend/...`, the frontend Vitest specs
   (`*_test` under `//agentplane/frontend/...`) and
   `//agentplane/frontend/actions/push/service_worker:sw_test`.
2. Require **3/3 for every guarantee**, including streaming and idle resize. Verify the setup
   actually mounted rows above the viewport and grew the intended rows. Reject a competing scroll
   correction layer like `it2` in #7841.
3. Check for performance regressions at 500 and 2,000 rows using a Playwright trace or Chrome's
   Performance timeline. The larger case is a stress test. Revisit it against staging session lengths
   if it affects the decision.
4. Report the lines changed in `virtualized_history.tsx`, before/after ref and state counts, and the
   bundled JavaScript size delta. Savings cannot offset a regression.
