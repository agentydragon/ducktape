"""Agentplane policies visual behavior tests."""

import re

import pytest
import pytest_bazel
from playwright.async_api import expect

from agentplane.frontend.testing.app import AgentplaneFixture, Flag
from agentplane.frontend.testing.visual_assertions import _open_raw_switches
from agentplane.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE, MOBILE_ONLY
from testing.frontend_visual.capture import VisualPage

pytestmark = pytest.mark.asyncio(loop_scope="session")


@DESKTOP_AND_MOBILE
async def test_environment_status_raw_switches(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/ready-environment?tab=status")
    await view.check(context="fixture ready")
    page = view.page
    await expect(page.get_by_role("rowheader", name="ServiceAccount", exact=True)).to_have_count(0)
    await _open_raw_switches(page)
    await expect(page.locator(".ui-code-block").first).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_volumes_picker(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments")
    await view.page.get_by_role("button", name="Choose Workspace volume").click()
    picker = view.page.get_by_role("table", name="Available volumes")
    await expect(picker).to_be_visible()
    await expect(picker.get_by_role("button", name="Delete")).to_have_count(0)
    await view.capture(target=view.page.locator("#app"))
    allocation = view.page.locator("details").filter(has=view.page.locator('summary:text-is("Create volume")'))
    await allocation.locator("summary").click()
    await view.page.get_by_role("combobox", name="Storage pool", exact=True).click()
    await view.page.get_by_role("option", name="builds", exact=True).click()
    await view.capture(name="pool-allocation", target=allocation)
    await view.page.get_by_label("Capacity (GiB)", exact=True).fill("42")
    await allocation.locator("button").filter(has_text="Create volume").click()
    await expect(picker.get_by_text("test-storage", exact=True)).to_be_visible()


@MOBILE_ONLY
async def test_volumes_inventory_last_seen(view: VisualPage, app: AgentplaneFixture) -> None:
    """The inventory stays through a volume watch outage, dimmed under Last seen, with every delete held."""
    await app.set_flag(Flag.VOLUME_STREAM_DROPPED)
    await app.age_outage(10000)
    await app.mount_app("/volumes")
    table = view.page.get_by_role("table", name="Retained volumes")
    await expect(table.get_by_role("link", name="ready-environment")).to_be_visible()
    await expect(view.page.get_by_text("Last seen 10 s ago")).to_be_visible()
    uid = "98f6fba0-f271-4533-a721-b15667023ab1"
    await expect(table.get_by_role("button", name=f"Delete volume {uid}", exact=True)).to_be_disabled()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_volumes_inventory(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/volumes")
    pools = view.page.get_by_role("table", name="Storage pools")
    builds = pools.get_by_role("row").filter(has_text="builds")
    await expect(builds).to_contain_text("Kubernetes · hdd")
    await expect(builds).to_contain_text("100.0 GiB")
    await expect(builds).to_contain_text("200.0 GiB")
    await expect(pools.get_by_role("row").filter(has_text="fast")).to_contain_text("Unlimited")
    await expect(view.page.get_by_text("Available", exact=True)).to_have_count(2)
    table = view.page.get_by_role("table", name="Retained volumes")
    await expect(table.get_by_text("builds", exact=True)).to_be_visible()
    await expect(table.get_by_text("Unpooled", exact=True)).to_be_visible()
    await expect(table.get_by_role("link", name="ready-environment")).to_have_attribute(
        "href", "#/environments/ready-environment"
    )
    uid = "98f6fba0-f271-4533-a721-b15667023ab1"
    delete = table.get_by_role("button", name=f"Delete volume {uid}", exact=True)
    await expect(delete).to_be_visible()
    await expect(table.get_by_role("button", name="Delete")).to_have_count(2)
    await view.capture(target=view.page.locator("#app"))
    await view.page.get_by_role("button", name="Delete unused (2)").click()
    bulk = view.page.get_by_role("dialog", name="Delete 2 unused volumes?")
    await expect(bulk.get_by_text("110.0 GiB total", exact=False)).to_be_visible()
    await expect(bulk.get_by_text("de124a9d", exact=False)).to_have_count(0)
    await view.capture(name="confirm_unused_volumes", target=bulk)
    await bulk.get_by_role("button", name="Cancel").click()
    await expect(bulk).to_have_count(0)
    await delete.click()
    dialog = view.page.get_by_role("dialog", name="Delete retained volume?")
    await expect(dialog.get_by_text(uid)).to_be_visible()
    await view.capture(name="confirm_volume_deletion", target=dialog)
    await dialog.get_by_role("button", name="Cancel").click()
    await expect(dialog).to_have_count(0)
    search = view.page.get_by_role("searchbox", name="Search volumes")
    await search.fill("DirectoryTree")
    await expect(view.page.get_by_role("button", name="Delete matching unused (1)")).to_be_enabled()
    details = table.locator("details").filter(has_text="de124a9d")
    await details.locator("summary").click()
    await delete.click()
    await dialog.get_by_role("button", name="Delete volume", exact=True).click()
    await expect(dialog).to_have_count(0)
    await expect(table.get_by_role("link", name="ready-environment")).to_be_visible()
    await expect(table.get_by_text(uid[:8], exact=True)).to_have_count(0)
    await expect(search).to_have_value("DirectoryTree")
    await expect(details).to_have_js_property("open", True)
    await expect(builds).to_contain_text("0 B")
    await builds.locator("summary").click()
    await expect(builds.get_by_text("Pool UID: test-pool-uid")).to_be_visible()
    await view.capture(name="after_volume_deletion", target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_volumes_session_link_shows_name(view: VisualPage, app: AgentplaneFixture) -> None:
    """A HarnessStore row links to its Session by IconLogs and the Session name, not the raw id."""
    await app.mount_app("/volumes")
    table = view.page.get_by_role("table", name="Retained volumes")
    link = table.get_by_role("link", name="Running session")
    await expect(link).to_be_visible()
    await expect(link).to_have_attribute("href", "#/sessions/5f1c4a2e-0000-4000-8000-000000000002")
    await view.capture(target=link.locator("xpath=ancestor::tr[1]"))


@DESKTOP_AND_MOBILE
async def test_environment_form_test_coder_preset_layout(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments?preset=test-coder")
    await expect(view.page.get_by_role("combobox", name="Launch preset")).to_be_visible()
    workspace = view.page.get_by_role("group", name="Workspace volume")
    await expect(workspace.get_by_role("combobox", name="Storage pool")).to_have_value("builds")
    await expect(workspace.get_by_label("Capacity (GiB)")).to_have_value("20")
    await expect(view.page.get_by_role("combobox", name="Runtime template")).to_be_visible()
    await expect(
        view.page.get_by_text(
            "Fills the runtime template, policy sets, and inbox tags. Session defaults stay in app configuration."
        )
    ).to_be_visible()
    await expect(view.page.get_by_text("The Pod or VM shape this Environment runs on")).to_be_visible()
    await view.page.wait_for_selector('.mantine-Pill-root:has-text("test-pr-failed-jobs")', state="attached")
    await expect(view.page.locator(".mantine-Pill-root")).to_have_count(14)
    environments = view.page.get_by_role("table").filter(
        has=view.page.get_by_role("columnheader", name="Status", exact=True)
    )
    headers = environments.locator("thead tr th")
    await expect(headers.nth(0)).to_have_text("Status")
    await expect(headers.nth(1)).to_have_text("Name")
    rows = environments.locator("tbody tr")
    await expect(rows).to_have_count(3)
    for row in await rows.all():
        await expect(row.locator("td").nth(0).locator(".agentplane-mark")).to_have_count(1)
    await view.capture(target=view.page.locator("#app"))


if __name__ == "__main__":
    pytest_bazel.main()


@DESKTOP_AND_MOBILE
async def test_launch_storage_recovery(view: VisualPage, app: AgentplaneFixture) -> None:
    page = view.page
    await app.mount_app("/environments?preset=test-coder")
    store = page.get_by_role("group", name="Harness store")
    await expect(store.get_by_role("combobox", name="Storage pool")).to_have_value("builds")
    await expect(store.get_by_label("Capacity (bytes)")).to_have_value("8000000000")
    await store.get_by_label("Capacity (bytes)").fill("100000000000")
    await page.get_by_role("button", name="New environment", exact=True).click()
    recovery = page.get_by_role("group", name=re.compile("Launch interrupted"))
    await expect(recovery).to_contain_text("Pool capacity exceeded")
    await expect(recovery).to_contain_text("Created · test-storage")
    await expect(recovery).to_contain_text("Unconfirmed")
    await view.capture(target=recovery)
    await recovery.get_by_role("button", name="Edit launch").click()
    await page.get_by_role("button", name="Choose Workspace volume").click()
    picker = page.get_by_role("table", name="Available volumes")
    await picker.get_by_role("row").filter(has_text="test-storage").get_by_role("button").click()
    workspace = page.get_by_role("group", name="Workspace volume")
    await expect(workspace.get_by_role("combobox", name="Storage pool")).to_have_count(0)
    await expect(store.get_by_label("Capacity (bytes)")).to_have_value("100000000000")
    await view.capture(name="reused-workspace", target=workspace)
