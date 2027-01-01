# Visual tests

Run on RBE through `bbr` or PR CI. [PR review policy](../../devinfra/pr_visuals/README.md#review-policy)

## TypeScript suites

[`ts_visual_suite`](ts_visual_test.bzl) pairs `<suite>.fixture.ts[x]`, which runs in Chromium and
mounts components in `#app`, with the Playwright spec `<suite>.test.ts`. The fixture puts its typed
API on `window`; the spec calls it with `page.evaluate`, then drives and captures the page through
[`visual`](visual_page.ts). Give each component its own suite, so a change reruns only the suites
that mount it. Set `page_url` for a page that needs a web origin.
A frontend with several suites binds its title prefix, test rule and tsconfig once with
[`ts_visual_suite_for`](ts_visual_test.bzl). [`visual_suite`](ts_visual_test.bzl) takes a fixture that is
plain or generated JavaScript.
[Example suites](../../agentplane/frontend/AGENTS.md#adding-a-visual-test)

## Python tests

Use Python for a page behind a real server or one that Python generates. Mount components in a
TypeScript suite. The rest of this page is about Python tests, except where [Traces](#traces) and
[Health and determinism](#health-and-determinism) describe the shared Chromium setup.

Tests choose data, wait for the intended content, drive interactions and position scroll and
pointer. A ready-state screenshot suffices for visual review. Add behavioral assertions for user
flows. [Browser](../browser/) owns Chromium and launch flags. [Visual capture](capture.py) adds
health checks and output records. Example: [Plaid Link](../../finance/plaid/link/visual_test.py).

Write an ordinary `py_test` with the `visual` tag. To share one Playwright driver across a session,
register [`testing.frontend_visual.fixtures`](fixtures.py) via `pytest_plugins` and declare its dep.

## One way in

Publish browser screenshots through `VisualPage.capture()` inside a
[deterministic context](context.py). Ordinary `util.playwright` pages omit
the font and raster profile. Reserve raw screenshots for diagnostics.

- **Browser page.** Own the context, cookies, routes and navigation. Use
  `async with open_visual_page(context, test_outputs, title="…") as view:`.
  The helper manages the page.
  For a page you own, enter `with VisualPage(page, outputs=test_outputs, title="…") as view:`
  before navigation. Both check page errors through teardown and attach
  them to any propagating failure.
- **Native UI.** Publish directly via `test_outputs.publish` as in
  [GNOME](../../gnome/testing/session.py).

### Captures and output identity

[BoundTestOutputs](../../devinfra/testing/output_writer.py) uses the full
repository-relative pytest node ID including parameter IDs. Use readable
IDs. `test_outputs` and `view.outputs` share that identity.
Outside pytest pass `outputs=BoundTestOutputs(output_dir, case_id)` explicitly.

- `await view.capture()` publishes the viewport with no checkpoint. Give
  each additional capture a distinct name and optional `label`. Duplicate
  case/checkpoint/role claims fail.
- Choose `full_page=True` or a strict `target` locator for a nearest-pixel
  crop. Capture never clicks, scrolls or moves the pointer.
- Publish additional records via `view.outputs.publish(role="diagnostics", suffix="json", data=json.dumps(details))`.
  Accepts UTF-8 text or bytes. Use `publish_file` for files already on disk.

### Traces

Traces include DOM and network activity. Use synthetic cases only.
TypeScript suites record by default, including passes. A Python test records only inside
`playwright_trace(context, outputs, checkpoint)`. To isolate one case, set the exact full case ID
and filter the target.

```sh
bbr test //package:visual_test \
  --test_arg=-k --test_arg=test_details \
  --test_env=VISUAL_TRACE_CAPTURE_NAME='example/test_visual.py::test_details'
```

- `VISUAL_TRACE=0` disables tracing (default `1`). In Python, give each trace of a case its own
  checkpoint. Staging protects earlier captures.
- Find role `trace` under `test-outputs/` in undeclared outputs. If a
  failing test cannot publish an existing trace, check the exception note
  for its recovery path.

### Failure diagnostics

A failed TypeScript case also publishes role `diagnostics`, checkpoint `failure`: since case start, the page's
longest main-thread stall (how late a 100 ms timer fired, and when), the runner's event-loop delay, and the
machine's CPU time (`iowait`, `steal`), PSI and busiest processes (Chromium's `--type`). Read it before blaming
the app for a timeout. Python `VisualPage` has no equivalent.

## Health and determinism

- Assert app readiness first. [Capture checks](page_capture.py) cover fonts,
  image decoding and paint. TypeScript suites also fail on unexpected requests. Keep locale, timezone and clock fixed. Use context
  `frozen_now_ms=None` only for real-time behavior.
- Pin animations before mount. TypeScript suites do so. In Python install `disable_animations_script()` as a context init script or
  pass `animations="disabled"` to capture.
- [Font checks](test_context.py) publish a specimen and verify Chromium uses
  Liberation, DejaVu Sans 2.37 (↻) and Noto Color Emoji (🔥, 💭). Noto
  shares GNOME's Debian snapshot. Fontconfig preserves system aliases and
  caches inside the temporary profile.
- Full repaint avoids a one-device-pixel text shift when sticky headings
  reuse tiles rasterized at another alignment. Captures hide the blinking caret.
- Pin native Chromium scale via `--force-device-scale-factor` to match
  emulation. Otherwise the [screenshot handler] rescales the compositor
  during capture. An unchanged mobile SVG showed two edge rasters even
  after fonts and paint settled. Adopting the pin can shift fractional-scale
  SVG edges and font metrics once.

[screenshot handler]: https://chromium.googlesource.com/chromium/src/+/151.0.7922.34/content/browser/devtools/protocol/page_handler.cc#1476

Compare artifacts across repeated runs (`bbr test --runs_per_test=5 //study_casino:visual_test`)
or the weekly visual determinism sweep. Passing reruns alone cannot establish
identical pixels. Keep repeat renders outside the screenshot test.
