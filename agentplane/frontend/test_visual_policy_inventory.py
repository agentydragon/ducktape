"""Dense grants in the real views that embed the shared bindings table."""

import pytest
import pytest_bazel
from playwright.async_api import Locator, expect

from agentplane.frontend.testing.app import AgentplaneFixture
from agentplane.frontend.testing.visual_assertions import _open_settings
from agentplane.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE
from testing.frontend_visual.capture import VisualPage

pytestmark = pytest.mark.asyncio(loop_scope="session")


async def _open_policy_set(section: Locator, name: str) -> Locator:
    await section.get_by_role("button", name=name, exact=True).first.click()
    details = section.page.get_by_role("dialog", name=f"Policy set: {name}")
    await expect(details).to_be_visible()
    await expect(section.page.get_by_role("tooltip")).to_have_count(0)
    await details.scroll_into_view_if_needed()
    return details


@DESKTOP_AND_MOBILE
async def test_identity_dense_grants(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.add_realistic_policy_grants()
    await app.mount_app("/identities/coder-identity")
    page = view.page
    sets = page.get_by_role("list", name="Effective policy sets")
    await expect(sets.get_by_role("button", name="send-to-coders", exact=True)).to_be_visible()
    await expect(
        sets.get_by_role("button", name="kubernetes-account-shared-diagnostics-for-coding-environments", exact=True)
    ).to_be_visible()
    assert await page.locator("#app").evaluate("element => element.scrollWidth <= element.clientWidth")
    await view.check(context="dense identity policy sets loaded")
    await view.capture(target=page.locator("#app"))
    selected = sets.get_by_role("button", name="rerun-failed-jobs", exact=True)
    if page.viewport_size and page.viewport_size["width"] >= 600:
        await selected.hover()
        await expect(page.get_by_role("tooltip").filter(has_text="rerun-failed-jobs")).to_be_visible()
        await view.capture("policy-set-preview")
    details = await _open_policy_set(sets, "rerun-failed-jobs")
    await expect(details.get_by_text("Argument JSON Schema")).to_be_visible()
    await view.capture("policy-set-details", target=page.locator("#app"))
    await details.get_by_role("button", name="Show JSON").click()
    await expect(details.get_by_role("button", name="Hide JSON")).to_be_visible()
    json_block = details.locator(".ui-code-block-placeholder, .ui-code-block")
    await json_block.scroll_into_view_if_needed()
    await expect(details.locator(".ui-code-block .cm-content")).to_contain_text("argumentSchema")
    await view.capture("policy-set-json", target=page.locator("#app"))
    await details.get_by_role("button", name="Close policy set details").click()
    await page.get_by_role("tab", name="Bindings").click()
    section = page.get_by_role("region", name="Bindings for coder-identity")
    await expect(section.get_by_text("coder-identity-owned")).to_be_visible()
    await expect(section.get_by_text("coder-identity-extra")).to_be_visible()
    await expect(section.get_by_text("send-to-coders").filter(visible=True)).to_be_visible()
    await section.scroll_into_view_if_needed()
    await view.capture("bindings", target=page.locator("#app"))
    await _open_policy_set(section, "packages")
    await view.capture("binding-policy-set-details", target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_environment_dense_grants(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.add_realistic_policy_grants()
    await app.bind_environment_identity("ready-environment", "coder-identity")
    await app.mount_app("/environments/ready-environment?tab=identity")
    panel = view.page.get_by_role("tabpanel", name="Identity")
    await expect(panel.get_by_text("ready-environment-coder-grant")).to_be_visible()
    for name in ["github-agent", "rerun-failed-jobs"]:
        await expect(panel.get_by_text(name).filter(visible=True).first).to_be_visible()
    await view.check(context="environment-origin grant loaded")
    await view.capture(target=view.page.locator("#app"))
    await _open_policy_set(panel, "github-agent")
    await view.capture("policy-set-details", target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_thread_form_dense_identity_grants(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.add_realistic_policy_grants()
    await app.bind_environment_identity("ready-environment", "coder-identity")
    await app.mount_app("/environments/ready-environment")
    await view.page.get_by_role("button", name="New session", exact=True).click()
    section = view.page.get_by_role("group", name="New session").get_by_role("region", name="Environment identity")
    await expect(section.get_by_role("list", name="Effective policy sets")).to_be_visible()
    await expect(section.get_by_role("button", name="send-to-coders", exact=True)).to_be_visible()
    await section.scroll_into_view_if_needed()
    await view.check(context="dense identity grants in new thread form")
    await view.capture(target=view.page.locator("#app"))
    await _open_policy_set(section, "basic")
    await view.capture("policy-set-details", target=view.page.locator("#app"))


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
    details = await _open_policy_set(section, "send-to-coders")
    await view.capture("policy-set-details", target=details)


if __name__ == "__main__":
    pytest_bazel.main()
