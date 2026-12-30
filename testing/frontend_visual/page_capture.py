"""Deterministic-screenshot primitives for a Playwright page.

Nothing prepares the page here: viewport, colour scheme, reduced motion and the frozen clock are
context options, set by `context.deterministic_browser_context`. What is here is what a page
records or waits for, and each recorder is a value the caller holds, so asserting on a page nobody
instrumented cannot be written.

Loading content and orchestrating shots stay with the test. `capture` combines these
primitives with deterministic page lifecycles and visual-review publication.
"""

from __future__ import annotations

import asyncio
import re
from collections.abc import Callable, Mapping
from contextlib import AsyncExitStack
from types import MappingProxyType

from playwright.async_api import Error as PlaywrightError, Page, Request, Route

# The bound every wait in a visual test takes: navigations, the mount wait, a scenario's own
# condition. Measured across a 49-target parallel uncached run: the
# slowest navigation to network idle took 1.9s and the slowest mount after it 79ms, so this is
# ~380x the slowest healthy mount seen under the load that produces flakes. It is no larger because
# a bound only helps while it is what reports the failure: a `small` target (60s) must fail here,
# naming the selector it waited for, rather than be killed by Bazel.
WAIT_TIMEOUT_MS = 30_000


async def wait_for_stable(page: Page, *, timeout_ms: int = WAIT_TIMEOUT_MS) -> None:
    """Wait for fonts, image decoding and a painted frame within one deadline.

    This is render readiness, not application readiness or animation convergence.
    Paused harness animations deliberately never finish. Tests still wait for the
    state they intend to photograph before calling this helper.
    """
    stage = "fonts"
    try:
        async with asyncio.timeout(timeout_ms / 1000):
            await page.evaluate("() => document.fonts.ready.then(() => true)")
            stage = "image decoding"
            await page.evaluate("""() => Promise.all(
                Array.from(document.images)
                    .filter(image => !image.complete)
                    // Broken images are the page's problem to render, not a reason to hang.
                    .map(image => image.decode().catch(() => {}))
            )""")
            stage = "paint frames"
            await page.evaluate("""() => new Promise(resolve =>
                requestAnimationFrame(() => requestAnimationFrame(resolve)))""")
    except TimeoutError as exc:
        raise AssertionError(f"render readiness: {stage} did not settle within {timeout_ms}ms") from exc


async def repaint(page: Page) -> None:
    """Repaint the whole page and wait for the painted frame, so every layer is rastered where it is now.

    Chromium's compositor keeps a layer's tiles rastered at the pixel alignment they were rastered for,
    and re-rasters for a new alignment only when nothing defers it: an active scroll or a pending
    activation does (cc `PictureLayerImpl::UpdateTilingsForRasterScaleAndTranslation`). A sticky
    heading is its own layer and changes alignment as it sticks and unsticks, so which frame last
    rastered it decided whether its text landed a device pixel off. A full paint invalidation makes
    the compositor raster every layer afresh.

    Enabling the DevTools LayerTree domain is that invalidation: Blink turns on paint debug info and,
    finding it newly enabled, invalidates the paint of every view (`LocalFrameView::PaintTree`). Debug
    info changes nothing drawn. Blink drops it again at the first paint after the domain is disabled,
    so a later call, after a painted frame, invalidates again.
    """
    async with AsyncExitStack() as stack:
        session = await page.context.new_cdp_session(page)
        stack.push_async_callback(session.detach)
        await session.send("LayerTree.enable")
        # TODO: Possible ~40 ms/capture saving (~2-3% of a visual shard, measured on RBE 2026-11-10):
        # keep the domain enabled through the screenshot and disable it after, so the screenshot's own
        # frame carries the full repaint and the two-frame wait here goes away. It changes the ordering
        # this relies on, so it needs the x10 determinism runs that #15287 used before it lands.
        await wait_for_stable(page)
        await session.send("LayerTree.disable")


class PageErrors:
    """Uncaught errors a page throws, to fail the capture on.

    With no pixel baseline to compare against, this is the primary crash detector: a component that
    throws out of an effect leaves a partial render that photographs perfectly well, and publishes as
    a plausible-looking baseline nobody re-reads. Construct it before loading content, so an error
    thrown during load is caught too.
    """

    def __init__(self, page: Page) -> None:
        self._errors: list[str] = []
        page.on("pageerror", self._record)

    def _record(self, error: PlaywrightError) -> None:
        self._errors.append(error.stack or str(error))

    def assert_none(self, *, context: str) -> None:
        if self._errors:
            raise AssertionError(f"{context}: uncaught page errors:\n  " + "\n  ".join(self._errors))


class RequestFence:
    """Abort and record every request the page makes that `allow` does not accept.

    For a page whose content is entirely local (`file://` assets, stubbed fetch), any escaping request
    is a hole in its hermeticity. In the test sandbox such a request can only fail, and its failure
    racing the capture is exactly how a transient error state gets published as a plausible-looking
    baseline: so the fence aborts it at once and the caller fails the scene by asserting on it before
    capturing. Install it before navigating.

    A request under a key of `served_documents` (a URL prefix) is answered with that HTML: neither
    allowed nor an escape. It stands in for an origin that does not exist, such as the framed app of a
    shell that embeds one.
    """

    def __init__(
        self, allow: Callable[[Request], bool], *, served_documents: Mapping[str, str] = MappingProxyType({})
    ) -> None:
        self._allow = allow
        self._served_documents = served_documents
        self._escaped: list[str] = []

    async def install(self, page: Page) -> None:
        await page.route(re.compile(r".*"), self._handle)

    async def _handle(self, route: Route) -> None:
        request = route.request
        for prefix, html in self._served_documents.items():
            if request.url.startswith(prefix):
                await route.fulfill(status=200, content_type="text/html; charset=utf-8", body=html)
                return
        if self._allow(request):
            await route.continue_()
            return
        self._escaped.append(f"{request.resource_type} {request.url}")
        await route.abort()

    def assert_none_escaped(self, *, context: str) -> None:
        if self._escaped:
            raise AssertionError(f"{context}: requests escaped the harness:\n    " + "\n    ".join(self._escaped))
