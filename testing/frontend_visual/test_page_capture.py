import pytest
import pytest_bazel
from playwright.async_api import Page

from testing.frontend_visual.page_capture import PageErrors, wait_for_stable

# gazelle:include_dep //util:playwright

pytest_plugins = ("util.playwright",)


async def test_page_errors_name_what_the_page_threw(page: Page) -> None:
    errors = PageErrors(page)
    errors.assert_none(context="scene foo")

    async with page.expect_event("pageerror"):
        await page.set_content("<script>throw new Error('boom from the scene')</script>")

    with pytest.raises(AssertionError, match=r"scene foo: uncaught page errors:\n\s+Error: boom from the scene"):
        errors.assert_none(context="scene foo")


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
