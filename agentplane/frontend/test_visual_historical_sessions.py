"""Visual states for History-only Session records."""

import pytest
import pytest_bazel
from playwright.async_api import expect

from agentplane.frontend.testing.app import DELETED_ENVIRONMENT_SESSION, AgentplaneFixture
from testing.frontend_visual.capture import VisualPage

pytestmark = pytest.mark.asyncio(loop_scope="session")


async def test_historical_session_row_and_read_only_detail(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_historical_session(DELETED_ENVIRONMENT_SESSION, archived=False)
    await app.mount_app("/")
    page = view.page
    session_list = page.get_by_role("region", name="Environments and sessions")
    await session_list.get_by_role("textbox", name="Search sessions").fill("Retained session")
    await expect(session_list.get_by_text("Idle session", exact=True)).to_have_count(0)

    row = session_list.locator(".agentplane-sidebar-list-row.readonly").filter(has_text="Retained session")
    await expect(row).to_be_visible()
    group = row.locator("xpath=..")
    await expect(group.locator(".agentplane-sidebar-list-group-name")).to_have_text("Historical · deleted-environment")
    await expect(group.locator(".agentplane-sidebar-list-state-icon[data-status='historical']")).to_have_count(1)
    await expect(group.get_by_role("link")).to_have_count(0)
    await expect(row.get_by_role("button", name="Archive Retained session")).to_be_enabled()
    await view.capture(name="historical_session_row", target=page.locator("#app"))

    await row.locator(".agentplane-sidebar-list-row-name").click()
    await expect(page.get_by_role("textbox", name="Session name")).to_have_value("Retained session")
    await expect(page.get_by_role("textbox", name="Session name")).to_be_disabled()
    await expect(page.get_by_text("Historical transcript · read only", exact=True)).to_be_visible()
    await expect(
        page.get_by_text("Historical transcript. Showing retained history in read-only mode", exact=False)
    ).to_be_visible()
    await expect(page.get_by_text("List the repository files.", exact=True)).to_be_visible()
    await expect(page.get_by_role("textbox", name="Message")).to_have_attribute("placeholder", "Write a draft…")
    await expect(page.get_by_role("button", name="Send", exact=True)).to_be_disabled()

    await page.get_by_role("button", name="More", exact=True).click()
    menu = page.get_by_role("menu")
    await expect(menu).to_contain_text("Historical record · no live Session")
    await expect(menu.get_by_text("Environment:", exact=False)).to_have_count(0)
    await expect(menu.get_by_text("Harness:", exact=False)).to_have_count(0)
    await expect(menu.get_by_role("menuitem", name="Delivery history", exact=True)).to_have_count(0)
    await expect(menu.get_by_role("menuitem", name="Close Session", exact=True)).to_have_count(0)
    await view.capture(name="historical_session_read_only_detail", target=page.locator("#app"))


if __name__ == "__main__":
    pytest_bazel.main()
