"""Chromium can raster a sticky receipt heading differently at the same scroll position."""

import json

import pytest
import pytest_bazel
from PIL import Image, ImageChops
from playwright.async_api import expect

from agentplane.app.frontend.actions.testing.home_assistant import MANAGE_UPDATES
from agentplane.app.frontend.testing.app import AgentplaneFixture
from agentplane.app.frontend.testing.visual_fixtures import MOBILE_ONLY
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.page_capture import wait_for_stable
from testing.frontend_visual.viewports import Viewport


@pytest.mark.asyncio(loop_scope="session")
@MOBILE_ONLY
async def test_sticky_receipt_scroll_round_trip(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    example = MANAGE_UPDATES
    result = {
        "content": [{"type": "text", "text": json.dumps(example.result)}],
        "structuredContent": example.result,
        "isError": False,
    }
    await app.show_action_receipt(example.group, example.name, example.arguments, result)
    await app.show_action_preview(example.group, example.name, example.arguments)
    await app.mount_action_presentations(sidebar_width=viewport.width - 16, detail_width=viewport.width - 32, mcp=True)
    page = view.page
    sidebar = page.locator("[data-action-visual=sidebar]")
    await sidebar.locator(".agentplane-actions-sidebar-summary").click(position={"x": 25, "y": 8})
    await expect(sidebar.get_by_role("button", name="Collapse ", exact=False)).to_be_visible()

    history = page.locator("[data-action-visual=history]")
    details = history.get_by_role("button", name="Receipt details", exact=True)
    align = "element => element.scrollIntoView({block: 'end'})"
    await history.evaluate(align)
    await details.click()
    await expect(details).to_have_attribute("aria-expanded", "true")
    await history.evaluate(align)
    await expect(history).to_contain_text(example.result_text)
    await expect(history.locator(".ui-code-block-placeholder")).to_have_count(0)
    reference = await view.capture("expanded", target=history)
    position = await page.evaluate("window.scrollY")
    bounds = await details.bounding_box()
    assert bounds is not None

    # Paint at both intermediate offsets. Returning from the second reproduced the original
    # one-device-pixel shift at the phone's fractional device scale.
    for offset in (1, 2):
        await page.evaluate("offset => window.scrollBy(0, -offset)", offset)
        await wait_for_stable(page)
        assert await page.evaluate("window.scrollY") < position
        await history.evaluate(align)
        restored = await view.capture(f"returned-from-{offset}px", target=history)
        assert await page.evaluate("window.scrollY") == position
        assert await details.bounding_box() == bounds
        with Image.open(reference) as before, Image.open(restored) as after:
            assert before.size == after.size
            difference = ImageChops.difference(before.convert("RGB"), after.convert("RGB")).getbbox()
            assert difference is None, f"Receipt changed after a {offset}px scroll round trip at {difference}"


if __name__ == "__main__":
    pytest_bazel.main()
