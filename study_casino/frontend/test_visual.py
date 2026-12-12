"""Render fixture states with explicit Python readiness and capture."""

import pytest
import pytest_bazel
from playwright.async_api import expect

from testing.frontend_visual.capture import VisualHarness
from testing.frontend_visual.viewports import Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


@pytest.mark.parametrize("scene", ["main_page", "active_bonus_countdown", "active_bonus_unlocked"])
async def test_main_page(visual: VisualHarness, scene: str) -> None:
    async with visual.open(query={"page": scene}, viewport=Viewport(height=1400, width=1200)) as view:
        await expect(view.page.locator("#app > *").first).to_be_attached()
        await view.page.wait_for_selector('[data-testid="sync-banner-offline"]', state="attached")
        await view.capture(scene, target=view.page.locator("#app"))


async def test_streak_rest(visual: VisualHarness) -> None:
    async with visual.open(query={"page": "streak_rest"}, viewport=Viewport(width=800, height=180)) as view:
        strip = view.page.locator("#shot")
        await expect(strip.get_by_text("1 rest day banked")).to_be_visible()
        await expect(strip.get_by_text("daily bonus: +30 at 5 min")).to_be_visible()
        await view.capture("streak_rest", target=strip)


async def test_changelog(visual: VisualHarness) -> None:
    async with visual.open(query={"page": "changelog"}, viewport=Viewport(height=900, width=1200)) as view:
        await expect(view.page.locator("#app > *").first).to_be_attached()
        await view.capture("changelog", target=view.page.locator("#app"))


async def test_session_award(visual: VisualHarness) -> None:
    async with visual.open(query={"page": "session_award"}, viewport=Viewport()) as view:
        await expect(view.page.locator("#app > *").first).to_be_attached()
        await view.capture("session_award", target=view.page.locator("#shot"))


if __name__ == "__main__":
    pytest_bazel.main()
