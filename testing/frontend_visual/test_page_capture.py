import textwrap
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import Page

from testing.frontend_visual.page_capture import PageErrors, RequestFence, wait_for_stable

# gazelle:include_dep //util:playwright

pytest_plugins = ("util.playwright",)


async def test_page_errors_name_what_the_page_threw(page: Page) -> None:
    errors = PageErrors(page)
    errors.assert_none(context="scene foo")

    async with page.expect_event("pageerror"):
        await page.set_content("<script>throw new Error('boom from the scene')</script>")

    with pytest.raises(AssertionError, match=r"scene foo: uncaught page errors:\n\s+Error: boom from the scene"):
        errors.assert_none(context="scene foo")


async def test_request_fence_answers_a_served_prefix_and_does_not_count_it_as_an_escape(page: Page) -> None:
    fence = RequestFence(lambda _: False, served_documents={"https://served.test/app/": "<p id='served'>answered</p>"})
    await fence.install(page)
    await page.set_content(
        "<iframe id='framed' src='https://served.test/app/page'></iframe><img src='https://elsewhere.test/x.png'>"
    )

    served = page.frame_locator("#framed").locator("#served")
    await served.wait_for(state="attached")
    assert await served.text_content() == "answered"
    # Only what the prefix does not cover leaves the page.
    with pytest.raises(AssertionError) as escaped:
        fence.assert_none_escaped(context="scene foo")
    assert str(escaped.value) == "scene foo: requests escaped the harness:\n    image https://elsewhere.test/x.png"


async def test_request_fence_aborts_what_it_does_not_allow_and_names_it(page: Page, tmp_path: Path) -> None:
    fence = RequestFence(lambda request: request.url.startswith("file://"))
    await fence.install(page)
    fence.assert_none_escaped(context="scene foo")
    (tmp_path / "local.js").write_text("window.localLoaded = true;")
    (tmp_path / "index.html").write_text(
        textwrap.dedent(
            """\
            <script src="local.js"></script>
            <script src="http://fenced.test/remote.js"></script>
            <img src="data:image/gif;base64,R0lGODlhAQABAAAAACwAAAAAAQABAAA=">
            """
        )
    )

    await page.goto((tmp_path / "index.html").as_uri(), wait_until="load")

    assert await page.evaluate("window.localLoaded") is True
    with pytest.raises(AssertionError) as escaped:
        fence.assert_none_escaped(context="scene foo")
    # The allowed and the in-page requests are not holes; the one that left the page is.
    assert str(escaped.value) == "scene foo: requests escaped the harness:\n    script http://fenced.test/remote.js"


async def test_stable_does_not_wait_on_an_image_that_cannot_decode(page: Page) -> None:
    # A broken src rejects decode(); that is the page's problem to render, not a reason to hang or fail.
    await page.set_content('<img src="data:image/png;base64,AAAA">')

    await wait_for_stable(page)


@pytest.mark.parametrize(
    ("stage", "stall"),
    [
        ("fonts", "Object.defineProperty(document.fonts, 'ready', {value: new Promise(() => {})})"),
        (
            "image decoding",
            """const image = new Image();
            Object.defineProperty(image, 'complete', {value: false});
            image.decode = () => new Promise(() => {});
            document.body.append(image);""",
        ),
        ("paint frames", "window.requestAnimationFrame = () => 0"),
    ],
)
async def test_render_readiness_has_a_deadline_and_names_the_stalled_stage(page: Page, stage: str, stall: str) -> None:
    await page.set_content("<p>ready except for one stalled resource</p>")
    await page.evaluate(f"() => {{ {stall}; }}")
    with pytest.raises(AssertionError, match=f"render readiness: {stage} did not settle within 200ms"):
        await wait_for_stable(page, timeout_ms=200)


if __name__ == "__main__":
    pytest_bazel.main()
