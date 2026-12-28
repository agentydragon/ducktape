"""Agentplane disclosures visual behavior tests."""

import pytest
import pytest_bazel
from playwright.async_api import Locator, expect

from agentplane.frontend.testing.app import AgentplaneFixture
from agentplane.frontend.testing.visual_assertions import _in_viewport, _open_run
from agentplane.frontend.testing.visual_fixtures import routed_width
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.page_capture import wait_for_stable
from testing.frontend_visual.viewports import DESKTOP, MOBILE, Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


async def _mount_run(app: AgentplaneFixture, viewport: Viewport) -> Locator:
    await app.mount_tool_run(width=routed_width(viewport))
    summary = app.page.locator(".ui-disclosure-summary").filter(has_text="2 tool calls, 1 reasoning step")
    await expect(summary.get_by_role("img", name="Streaming")).to_be_visible()
    return summary


@pytest.mark.parametrize(
    ("state", "viewport"),
    [
        ("collapsed-hover", DESKTOP),
        ("collapsed-hover", MOBILE),
        ("expanded-hover", DESKTOP),
        ("expanded-hover", MOBILE),
        ("tool-hover", DESKTOP),
        ("tool-hover", MOBILE),
        ("expanded-focus", DESKTOP),
        ("expanded-focus", MOBILE),
    ],
    ids=[
        "collapsed-hover-desktop",
        "collapsed-hover-mobile",
        "expanded-hover-desktop",
        "expanded-hover-mobile",
        "tool-hover-desktop",
        "tool-hover-mobile",
        "expanded-focus-desktop",
        "expanded-focus-mobile",
    ],
)
@pytest.mark.parametrize("color_scheme", ["light", "dark"])
async def test_disclosure_control_reaches_card_edges(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport, state: str
) -> None:
    page = view.page
    control = await _mount_run(app, viewport)
    if state != "collapsed-hover":
        await _open_run(page)
        await page.mouse.move(0, 0)
    if state == "tool-hover":
        control = page.locator(".transcript-step-details .ui-disclosure-summary").filter(has_text="Check local changes")
    await wait_for_stable(page)
    await _in_viewport(control)
    card = control.locator("xpath=ancestor::*[@data-open][1]")
    control_box = await control.bounding_box()
    card_box = await card.bounding_box()
    assert control_box is not None
    assert card_box is not None
    # Allow the card's one-pixel border. The top and both sides belong to the actual control,
    # including the padding around its rectangular hover fill.
    assert abs(control_box["x"] - card_box["x"]) <= 1
    assert abs(control_box["y"] - card_box["y"]) <= 1
    assert abs(control_box["x"] + control_box["width"] - card_box["x"] - card_box["width"]) <= 1
    assert await control.evaluate("el => parseFloat(getComputedStyle(el).borderTopLeftRadius)") > 0
    if state in {"collapsed-hover", "tool-hover"}:
        assert await control.evaluate("el => parseFloat(getComputedStyle(el).borderBottomLeftRadius)") > 0
    assert await control.evaluate(
        "el => {\n                const r = el.getBoundingClientRect();\n                return [[r.x + 5, r.y + 2], [r.right - 5, r.y + 2]].every(([x, y]) =>\n                    el.contains(document.elementFromPoint(x, y)));\n            }"
    )
    if state == "expanded-focus":
        await control.focus()
        await page.keyboard.press("Tab")
        await page.keyboard.press("Shift+Tab")
        await expect(control).to_be_focused()
        assert await control.evaluate("el => el.matches(':focus-visible')")
    else:
        await control.hover(position={"x": 5, "y": 2})
        assert await control.evaluate("el => el.matches(':hover')")
    await view.capture(target=card if state == "tool-hover" else page.get_by_test_id("history-row-frame"))


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE], ids=["desktop", "mobile"])
@pytest.mark.parametrize("color_scheme", ["light", "dark"])
async def test_run_summary_keeps_horizontal_position(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    page = view.page
    control = await _mount_run(app, viewport)
    await wait_for_stable(page)
    label = control.locator(".ui-disclosure-summary-content")
    chevron = control.locator(".mantine-Accordion-chevron")
    before = [await label.bounding_box(), await chevron.bounding_box()]
    await control.click()
    await expect(control).to_have_attribute("aria-expanded", "true")
    await wait_for_stable(page)
    for element, previous in zip((label, chevron), before, strict=True):
        current = await element.bounding_box()
        assert current is not None
        assert previous is not None
        assert abs(current["x"] - previous["x"]) <= 1
    await page.mouse.move(0, 0)
    await view.capture(target=page.get_by_test_id("history-row-frame"))


if __name__ == "__main__":
    pytest_bazel.main()
