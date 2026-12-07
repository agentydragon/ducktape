"""Dense grants in the real views that embed the shared bindings table."""

import pytest
import pytest_bazel
from playwright.async_api import expect

from agentplane.app.frontend.testing.app import AgentplaneFixture
from agentplane.app.frontend.testing.visual_assertions import _open_settings
from agentplane.app.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE
from testing.frontend_visual.capture import VisualPage

pytestmark = pytest.mark.asyncio(loop_scope="session")


@DESKTOP_AND_MOBILE
async def test_identity_dense_grants(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.add_realistic_policy_grants()
    await app.mount_app("/identities/coder-identity")
    page = view.page
    sets = page.get_by_role("table", name="Effective policy sets")
    await expect(sets.get_by_role("rowheader", name="send-to-coders")).to_be_visible()
    await view.check(context="dense identity policy sets loaded")
    await view.capture(target=page.locator("#app"))
    await page.get_by_role("tab", name="Bindings").click()
    section = page.get_by_role("region", name="Bindings for coder-identity")
    await expect(section.get_by_text("coder-identity-owned")).to_be_visible()
    await expect(section.get_by_text("coder-identity-extra")).to_be_visible()
    await expect(section.get_by_text("send-to-coders").filter(visible=True)).to_be_visible()
    await section.scroll_into_view_if_needed()
    await view.capture("bindings", target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_sandbox_dense_grants(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.add_realistic_policy_grants()
    await app.bind_sandbox_identity("ready-sandbox", "coder-identity")
    await app.mount_app("/sandboxes/ready-sandbox?tab=policy")
    panel = view.page.get_by_role("tabpanel", name="Policies")
    await expect(panel.get_by_text("ready-sandbox-coder-grant")).to_be_visible()
    for name in ["github-agent", "rerun-failed-jobs"]:
        await expect(panel.get_by_text(name).filter(visible=True).first).to_be_visible()
    await view.check(context="sandbox-origin grant loaded")
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_thread_form_dense_identity_grants(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.add_realistic_policy_grants()
    await app.bind_sandbox_identity("ready-sandbox", "coder-identity")
    await app.mount_app("/sandboxes/ready-sandbox")
    await view.page.get_by_role("button", name="New thread", exact=True).click()
    section = view.page.get_by_role("group", name="New thread").get_by_role("region", name="Environment identity")
    await expect(section.get_by_role("table", name="Effective policy sets")).to_be_visible()
    await expect(section.get_by_role("rowheader", name="send-to-coders")).to_be_visible()
    await section.scroll_into_view_if_needed()
    await view.check(context="dense identity grants in new thread form")
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_connection_dense_caller_grants(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.add_realistic_policy_grants()
    await app.mount_app("/")
    await _open_settings(view.page)
    await view.page.get_by_role("button", name="View grants", exact=True).first.click()
    section = view.page.get_by_role("region", name="Grants for personal")
    await expect(section.get_by_text("personal-coder-grants")).to_be_visible()
    await expect(section.get_by_text("send-to-coders").filter(visible=True)).to_be_visible()
    await section.scroll_into_view_if_needed()
    await view.check(context="dense connection caller grants loaded")
    await view.capture(target=view.page.locator(".mantine-Modal-content"))


if __name__ == "__main__":
    pytest_bazel.main()
