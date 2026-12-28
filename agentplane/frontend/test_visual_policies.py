"""Agentplane policies visual behavior tests."""

import re

import pytest
import pytest_asyncio
import pytest_bazel
from playwright.async_api import expect

from agentplane.frontend.testing.app import BOUND_CONNECTION, AgentplaneFixture, Flag
from agentplane.frontend.testing.visual_assertions import (
    _focus,
    _in_viewport,
    _open_raw_switches,
    _open_select,
    _open_settings,
    _select_reconnect,
)
from agentplane.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE, MOBILE_ONLY
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import MOBILE, Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


@DESKTOP_AND_MOBILE
async def test_environment_egress_watch(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    # On a phone the harness refuses the watch: age the outage so its skeleton and caption show.
    await app.age_outage(6000)
    await app.mount_app("/environments/ready-environment?tab=egress_log")
    page = view.page
    await expect(page.get_by_text("Requests made as Identity environment-policy-identity", exact=False)).to_be_visible()
    if viewport == MOBILE:
        await expect(
            page.get_by_role("status", name="Waiting for Egress decisions of Identity environment-policy-identity")
        ).to_be_visible()
        await expect(
            page.get_by_text(re.compile(r"^Waiting for Egress decisions of Identity .* · \d+ s$"))
        ).to_be_visible()
    else:
        await expect(page.get_by_text("example.invalid", exact=False)).to_be_visible()
    await view.check(context="Egress watch has answered")
    await view.capture(target=page.locator("#app"))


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
async def test_external_caller_grants(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    page = view.page
    await _open_settings(page)
    await page.get_by_role("button", name="View grants", exact=True).first.click()
    grants = page.get_by_role("region", name="Grants for personal")
    await expect(grants.get_by_role("heading", name="Bindings", exact=True)).to_be_visible()
    await expect(grants.get_by_role("button", name="Revoke", exact=True)).to_have_count(0)
    policy_set = grants.get_by_role("button", name="kube-reader")
    await expect(policy_set).to_be_visible()
    await policy_set.click()
    details = page.get_by_role("dialog", name="Policy set: kube-reader")
    await expect(details).to_be_visible()
    assert await details.evaluate("el => el.scrollWidth <= el.clientWidth")
    await view.capture(target=details)


@DESKTOP_AND_MOBILE
async def test_connections_settings_modal_connections(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _open_settings(page)
    await expect(page.locator("[data-connection-id]").first).to_be_visible()
    if page.viewport_size and page.viewport_size["width"] < 600:
        assert await page.locator(".mantine-Modal-content").evaluate("el => el.scrollWidth <= el.clientWidth")
        assert await page.locator(".agentplane-connections").evaluate("el => el.scrollWidth <= el.clientWidth")
        await expect(page.locator(".agentplane-connection-mobile-label").first).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_connection_identity_rebind_confirmation(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _open_settings(page)
    picker = page.get_by_role("combobox", name="Identity for Claude desktop")
    await picker.click()
    await page.get_by_role("option", name="operator-assistant · UID", exact=False).click()
    await page.get_by_role("button", name="Apply").click()
    confirm = page.get_by_role("button", name="Confirm change")
    await expect(confirm).to_be_visible()
    await expect(page.get_by_text("Existing client tokens will act as", exact=False)).to_be_visible()
    row = page.locator(f'[data-connection-id="{BOUND_CONNECTION}"]')
    await expect(row.get_by_role("button", name="Confirm change")).to_be_visible()
    await expect(row.get_by_role("button", name="Apply")).to_have_count(0)
    if page.viewport_size and page.viewport_size["width"] < 600:
        assert await page.locator(".mantine-Modal-content").evaluate("el => el.scrollWidth <= el.clientWidth")
        await confirm.scroll_into_view_if_needed()
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_connection_unlink_confirmation(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _open_settings(page)
    row = page.locator(f'[data-connection-id="{BOUND_CONNECTION}"]')
    await row.get_by_role("button", name="Unlink", exact=True).click()
    confirm = row.get_by_role("button", name="Confirm unlink")
    await expect(confirm).to_be_visible()
    await expect(row.get_by_text("Work already claimed will continue", exact=False)).to_be_visible()
    await expect(row.get_by_role("button", name="Unlink", exact=True)).to_have_count(0)
    if page.viewport_size and page.viewport_size["width"] < 600:
        assert await page.locator(".mantine-Modal-content").evaluate("el => el.scrollWidth <= el.clientWidth")
        await confirm.scroll_into_view_if_needed()
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_connection_rename_editing(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _open_settings(page)
    name = page.locator(f'[data-connection-id="{BOUND_CONNECTION}"]').get_by_role("textbox", name="Client name")
    await expect(name).to_have_value("Claude desktop")
    await name.fill("Name being typed")
    await expect(name).to_be_focused()
    if page.viewport_size and page.viewport_size["width"] < 600:
        assert await page.locator(".mantine-Modal-content").evaluate("el => el.scrollWidth <= el.clientWidth")
    await view.capture()


async def test_oauth_clients_update_while_settings_stays_open(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    page = view.page
    await _open_settings(page)
    name = page.locator(f'[data-connection-id="{BOUND_CONNECTION}"]').get_by_role("textbox", name="Client name")
    await expect(name).to_have_value("Claude desktop")
    await app.publish(Flag.CONNECTION_RENAMED)
    await expect(name).to_have_value("Updated OAuth client")
    await view.capture(name="oauth_clients_live_rename")


@pytest_asyncio.fixture(loop_scope="session")
async def reconnect_review(view: VisualPage, app: AgentplaneFixture) -> VisualPage:
    """The consent page with an existing Connection picked for reconnecting."""
    await app.mount_app("/connection-enrollments/test-only-opaque-handle")
    await view.check(context="fixture ready")
    await _select_reconnect(view.page)
    return view


async def test_consent_reconnect_warning_desktop(reconnect_review: VisualPage) -> None:
    view = reconnect_review
    page = view.page
    await _in_viewport(page.locator("[data-reconnect-review]").get_by_text("Replace authorization", exact=False))
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_mcp_servers_linked_and_expired(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/mcp-servers")
    await view.page.wait_for_selector("[data-mcp-server]", state="attached")
    await view.check(context="fixture ready")
    page = view.page
    await _in_viewport(page.locator('[data-mcp-server="linkage:example_docs"]').get_by_text("linked", exact=True))
    await _in_viewport(page.locator('[data-mcp-server="linkage:example_cluster"]').get_by_text("expired", exact=True))
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_mcp_servers_last_seen(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.WATCH_STALE)
    await app.age_outage(90000)
    await app.mount_app("/mcp-servers")
    page = view.page
    await expect(page.get_by_text("Last seen", exact=False).first).to_be_visible()
    docs = page.locator('[data-mcp-server="linkage:example_docs"]')
    await expect(docs.get_by_text("linked", exact=True)).to_be_visible()
    await expect(docs.get_by_role("button", name="Reconnect")).to_be_disabled()
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_mcp_servers_schema_warning(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/mcp-servers")
    row = view.page.locator('[data-mcp-server="group:example_notes"]')
    await expect(row.get_by_text("Some tool arguments are not validated")).to_be_visible()
    await row.scroll_into_view_if_needed()
    await view.capture(target=row)


async def test_mcp_servers_unknown_linkage_status(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.UNKNOWN_MCP_STATUS)
    await app.mount_app("/mcp-servers")
    page = view.page
    row = page.locator('[data-mcp-server="linkage:example_future"]')
    await expect(row.get_by_text("OAuth link", exact=True)).to_be_visible()
    await expect(row.get_by_text("Connection", exact=True)).to_be_visible()
    await expect(row.get_by_text("unknown (91)", exact=True)).to_have_count(2)
    await expect(row.get_by_text("unknown refresh action (91)", exact=False)).to_be_visible()
    await view.check(context="unknown MCP linkage and health are rendered")
    await row.scroll_into_view_if_needed()
    await _in_viewport(row)
    await view.capture(name="mcp_unknown_linkage_and_health", target=row)

    reason_row = page.locator('[data-mcp-server="group:example_future_reason"]')
    await expect(reason_row.get_by_text("unknown (92)", exact=True)).to_be_visible()
    await reason_row.scroll_into_view_if_needed()
    await _in_viewport(reason_row)
    await view.capture(name="mcp_unknown_health_reason", target=reason_row)


async def test_mcp_servers_linkage_and_health_update_while_open(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/mcp-servers")
    page = view.page
    docs = page.locator('[data-mcp-server="linkage:example_docs"]')
    await expect(docs.get_by_text("linked", exact=True)).to_be_visible()
    await app.publish(Flag.MCP_LINKAGE_CHANGED)
    await expect(docs.get_by_text("expired", exact=True)).to_be_visible()
    await app.publish(Flag.MCP_HEALTH_CHANGED)
    await expect(docs.get_by_text("connect_failed", exact=True)).to_be_visible()
    await view.capture(name="mcp_linkage_and_health_live")


@pytest.mark.parametrize(
    ("focus_key", "focus_state", "other_key", "other_state", "viewport"),
    [
        ("linkage:example_pantry", "unlinked", "linkage:example_calendar", "degraded", MOBILE),
        ("group:example_notes", "available", "group:example_mail", "connect_failed", MOBILE),
    ],
    ids=[
        "linkage:example-pantry-unlinked-linkage:example-calendar-degraded-mobile",
        "group:example-notes-available-group:example-mail-connect-failed-mobile",
    ],
)
async def test_mcp_servers_lower_statuses_mcp_servers_phone(
    view: VisualPage, app: AgentplaneFixture, focus_key: str, focus_state: str, other_key: str, other_state: str
) -> None:
    await app.mount_app("/mcp-servers")
    await view.page.wait_for_selector("[data-mcp-server]", state="attached")
    await view.check(context="fixture ready")
    page = view.page
    focused = page.locator(f'[data-mcp-server="{focus_key}"]').get_by_text(focus_state, exact=True)
    await _focus(page, focused)
    await _in_viewport(page.locator(f'[data-mcp-server="{other_key}"]').get_by_text(other_state, exact=True))
    await view.capture(target=view.page.locator("#app"))


async def test_mcp_servers_lower_statuses_mcp_servers(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/mcp-servers")
    await view.page.wait_for_selector("[data-mcp-server]", state="attached")
    await view.check(context="fixture ready")
    page = view.page
    focused = page.locator('[data-mcp-server="group:example_notes"]').get_by_text("available", exact=True)
    await _focus(page, focused)
    await _in_viewport(page.locator('[data-mcp-server="group:example_mail"]').get_by_text("connect_failed", exact=True))
    # All lower states fit together at desktop width, so one focused image covers them.
    await _in_viewport(page.locator('[data-mcp-server="linkage:example_calendar"]').get_by_text("degraded", exact=True))
    await _in_viewport(page.locator('[data-mcp-server="linkage:example_pantry"]').get_by_text("unlinked", exact=True))
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_consent_reconnect_warning_phone(reconnect_review: VisualPage) -> None:
    view = reconnect_review
    page = view.page
    await _in_viewport(page.locator("[data-reconnect-review]").get_by_text("Replace authorization", exact=False))
    await _in_viewport(page.get_by_text(re.compile("I confirm replacing this Connection")))
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_consent_reconnect_decision_phone(reconnect_review: VisualPage) -> None:
    view = reconnect_review
    page = view.page
    authorize = page.get_by_role("button", name="Authorize")
    await _focus(page, authorize)
    await _in_viewport(page.get_by_role("button", name="Deny"))
    await expect(authorize).to_be_disabled()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_policy_set_selector_hides_picked_option(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments?preset=test-coder")
    await view.page.wait_for_selector('.mantine-Pill-root:has-text("test-basic")', state="attached")
    await view.check(context="fixture ready")
    page = view.page
    await _open_select(page, label="Policy sets", available="pypi", picked="test-basic", press_arrow_down=True)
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


@DESKTOP_AND_MOBILE
async def test_launch_with_existing_identity(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.bind_environment_identity("ready-environment", "referenced-identity")
    await app.mount_app("/environments?preset=test-coder")
    await view.page.get_by_role("combobox", name="Identity name", exact=True).fill("referenced")
    await view.page.get_by_role("option", name="referenced-identity", exact=True).click()
    await expect(view.page.get_by_role("combobox", name="Policy sets")).to_have_count(0)
    await expect(view.page.get_by_role("textbox", name="Name", exact=True)).to_have_attribute(
        "placeholder", "test-coder-1"
    )
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_environment_policy_grant_pick_updates_options(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/ready-environment?tab=identity")
    await expect(view.page.get_by_role("link", name="Manage Identity bindings")).to_be_visible()
    await expect(view.page.get_by_text("github: create_issue", exact=True)).to_be_visible()
    await view.capture("environment_identity", target=view.page.locator("#app"))
    await view.page.get_by_role("link", name="Manage Identity bindings").click()
    await expect(view.page.get_by_role("tab", name="Bindings")).to_have_attribute("aria-selected", "true")
    await expect(view.page.get_by_role("region", name="Bindings for environment-policy-identity")).to_be_visible()
    # test_identity_bindings captures the destination on both viewports.
    await view.check(context="Manage Identity bindings opened the Bindings tab")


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
