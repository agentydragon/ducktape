"""Agentplane render-only checkpoints; interactions live in the feature tests."""

import re
from collections.abc import Callable
from urllib.parse import parse_qs, urlsplit

import pytest
import pytest_bazel
from playwright.async_api import Locator, Page, expect

from agentplane.frontend.testing.app import (
    DELETED_ENVIRONMENT_SESSION,
    IDLE_SESSION,
    RUNNING_SESSION,
    SUSPENDED_SESSION,
    UNNAMED_SESSION,
    AgentplaneFixture,
    Flag,
    Scene,
)
from agentplane.frontend.testing.visual_assertions import _focus, _open_phone_navigation
from agentplane.frontend.testing.visual_fixtures import (
    DESKTOP_AND_MOBILE,
    LINKED_REASONING,
    MOBILE_ONLY,
    routed_content_width,
    routed_width,
)
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.page_capture import wait_for_stable
from testing.frontend_visual.viewports import DESKTOP, MOBILE, Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


@pytest.mark.parametrize(
    "viewport", [Viewport(width=1200, height=900), Viewport(width=740, height=360)], ids=["desktop", "landscape"]
)
async def test_running_environment_status_hover(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_running_environment_conditions("ready-environment")
    await app.mount_app("/environments/ready-environment")
    status = view.page.locator(".agentplane-topbar-title").get_by_role("button", name="Environment status: Ready")
    await expect(status.get_by_role("img", name="Low memory", exact=True)).to_be_visible()
    await expect(status.get_by_role("img", name="Low disk space", exact=True)).to_be_visible()
    await view.capture(
        name="environment-header-resource-warnings", target=view.page.locator(".agentplane-topbar-title")
    )
    await status.hover()
    preview = view.page.get_by_role("dialog", name="Environment status")
    usage = preview.get_by_role("table", name="Resource usage")
    for resource, warning, used in (
        ("codex-executor", "Low memory", "90.3%"),
        ("Workspace backing filesystem", "Low disk space", "93.2%"),
    ):
        row = usage.get_by_role("row").filter(has_text=resource)
        await expect(row.get_by_role("img", name=warning, exact=True)).to_be_visible()
        await expect(row.get_by_role("cell", name=used, exact=True)).to_be_visible()
    await expect(preview.get_by_role("link", name="Open Status")).to_have_count(0)
    await expect(preview).to_contain_text("3 of 3 containers running")
    await expect(preview).not_to_contain_text("EnvironmentRuntimeConnected")
    await expect(preview).to_be_in_viewport(ratio=1)
    await view.capture(target=status, include=preview)
    await status.focus()
    await view.page.keyboard.press("Enter")
    await preview.get_by_role("link", name="Open Status").press("Enter")
    await expect(view.page.get_by_role("tab", name="Status", exact=True)).to_have_attribute("aria-selected", "true")
    await expect(preview).to_be_hidden()


@DESKTOP_AND_MOBILE
async def test_starting_environment_status_hover(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_environment_status_trigger("pending-environment")
    status = view.page.get_by_role("button", name="Environment status: Starting")
    await status.hover()
    tooltip = view.page.get_by_role("dialog", name="Environment status")
    await expect(tooltip).to_contain_text("Waiting for the Environment Pod to become ready")
    await expect(tooltip).to_be_in_viewport(ratio=1)
    await status.click()
    viewport = view.page.viewport_size
    assert viewport is not None
    await view.page.mouse.move(1, viewport["height"] - 1)
    await expect(tooltip).to_be_visible()
    await view.capture(target=status, include=tooltip)
    await view.page.mouse.click(1, viewport["height"] - 1)
    await expect(tooltip).to_be_hidden()


@DESKTOP_AND_MOBILE
async def test_session_recovery_messages(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.recovery("messages")
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[aria-label="Retention unknown"]', state="attached")
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_dispatch_coverage_loss_alert(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    await app.record_dispatch_coverage_loss(IDLE_SESSION)
    alert = view.page.get_by_role("alert").filter(has_text="Some earlier delivery updates or deletions may be missing")
    await expect(alert).to_be_visible()
    await view.capture()


async def test_session_recovery_tools(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.recovery("tools")
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[aria-label="Retention unknown"]', state="attached")
    await view.capture()


async def test_session_recovery_quiet(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.recovery("quiet")
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="50"]', state="attached")
    await view.capture()


async def test_session_error(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.failed_turn(after_content=False)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="6"]', state="attached")
    await view.page.wait_for_selector(
        '.agentplane-session-status-indicator[data-status="turn_error"]', state="attached"
    )
    await view.capture()


@MOBILE_ONLY
async def test_session_error_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.failed_turn(after_content=True)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="8"]', state="attached")
    await view.page.wait_for_selector(
        '.agentplane-session-status-indicator[data-status="turn_error"]', state="attached"
    )
    await view.capture()


async def test_session_interleaved(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.INTERLEAVED_EVENTS)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="18"]', state="attached")
    await view.capture()


async def test_session_lifecycle_group(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.LIFECYCLE_GROUP)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="50"]', state="attached")
    await view.capture()


async def test_session_setup(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.SESSION_SETUP)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector(':text("Session setup complete")', state="attached")
    await view.capture()


async def test_sessions(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.page.wait_for_selector(
        "a.agentplane-sidebar-list-group-link .agentplane-sidebar-list-group-name", state="attached"
    )
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_sessions_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    """A phone opens on the landing page's Environments and Sessions, not behind the drawer."""
    await app.mount_app("/")
    home = view.page.get_by_role("region", name="Environments and sessions")
    await expect(home.locator(".agentplane-sidebar-list-row-detail time").first).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


async def test_sessions_failed_turn(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.failed_turn(after_content=False)
    await app.mount_app("/")
    await view.page.wait_for_selector(
        ".agentplane-session-status-indicator[data-status='turn_error']", state="attached"
    )
    await view.capture(target=view.page.locator("#app"))


async def test_sessions_provisioning(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.ADD_PROVISIONING_ENVIRONMENT)
    await app.mount_app("/")
    await view.page.wait_for_selector('a[href="#/environments/test-provisioning"]', state="attached")
    await view.capture(target=view.page.locator("#app"))


async def test_sessions_updates_disconnected(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.SESSION_DATABASE_DISCONNECTED)
    await app.mount_app("/")
    await view.page.wait_for_selector('[data-connection="stale"]', state="attached")
    await view.capture(target=view.page.locator("#app"))


async def test_sessions_watch_stale(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.WATCH_STALE)
    await app.age_outage(90000)
    await app.mount_app("/")
    await view.page.wait_for_selector('[data-connection="stale"]', state="attached")
    await view.capture(target=view.page.locator("#app"))


async def test_session_list_waiting(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.SESSIONS_WAITING)
    await app.age_outage(6000)
    await app.mount_app("/")
    session_list = view.page.get_by_role("region", name="Environments and sessions")
    await expect(session_list.get_by_text(re.compile(r"^Waiting for Sessions · \d+ s$"))).to_be_visible()
    await view.capture(target=session_list)


async def test_environment_sessions_waiting(view: VisualPage, app: AgentplaneFixture) -> None:
    """The Environment page's sessions before their watch sends anything: a skeleton, not an empty table."""
    await app.set_flag(Flag.SESSIONS_WAITING)
    await app.age_outage(6000)
    await app.mount_app("/environments/ready-environment")
    panel = view.page.get_by_role("tabpanel", name="Sessions")
    await expect(panel.get_by_text(re.compile(r"^Waiting for Sessions · \d+ s$"))).to_be_visible()
    await view.capture(target=panel)


async def test_session_list_waits_for_environments(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.INVENTORY_WAITING)
    await app.age_outage(6000)
    await app.mount_app("/")
    session_list = view.page.get_by_role("region", name="Environments and sessions")
    await expect(session_list.get_by_role("status", name="Waiting for Environments").first).to_be_visible()
    await expect(session_list.get_by_text("Idle session", exact=True)).to_be_visible()
    await view.capture(target=session_list)


async def test_environments_waiting(view: VisualPage, app: AgentplaneFixture) -> None:
    """The Environments table keeps its header while its rows wait, each skeleton row as tall as an Environment's."""
    await app.set_flag(Flag.INVENTORY_WAITING)
    await app.age_outage(6000)
    await app.mount_app("/environments")
    # The session list's Environment marks wait on the same watch; the table's rows are the one status in a table body.
    rows = view.page.locator('tbody[role="status"][aria-label="Waiting for Environments"]')
    await expect(rows).to_have_text(re.compile(r"^Waiting for Environments · \d+ s$"))
    table = view.page.locator("table").filter(has=rows)
    # The table starts below the fold, in the page's scrolling pane.
    await table.scroll_into_view_if_needed()
    await view.capture(target=table)


def _session_list_rows(page: Page) -> Locator:
    return page.get_by_role("region", name="Environments and sessions").locator(".agentplane-sidebar-list-row")


def _table_rows(header: str) -> Callable[[Page], Locator]:
    return lambda page: (
        page.locator("table")
        .filter(has=page.get_by_role("columnheader", name=header, exact=True))
        .locator("tbody > tr")
    )


async def _row_heights(rows: Locator) -> list[float]:
    await wait_for_stable(rows.page)
    heights: list[float] = await rows.evaluate_all("rows => rows.map((row) => row.getBoundingClientRect().height)")
    return heights


@pytest.mark.parametrize(
    ("viewport", "flag", "route", "waiting_for", "rows"),
    [
        pytest.param(DESKTOP, Flag.SESSIONS_WAITING, "/", "Sessions", _session_list_rows, id="session-list"),
        pytest.param(
            DESKTOP, Flag.INVENTORY_WAITING, "/environments", "Environments", _table_rows("Name"), id="environments"
        ),
        pytest.param(
            MOBILE,
            Flag.INVENTORY_WAITING,
            "/environments",
            "Environments",
            _table_rows("Name"),
            id="environments-mobile",
        ),
        # Phones show each loaded health check as a card of its own, and the skeleton rows as one card.
        pytest.param(
            DESKTOP, Flag.HEALTH_CHECKS_WAITING, "/system", "Health checks", _table_rows("Component"), id="health"
        ),
    ],
)
async def test_skeleton_rows_are_as_tall_as_loaded_rows(
    view: VisualPage, app: AgentplaneFixture, flag: Flag, route: str, waiting_for: str, rows: Callable[[Page], Locator]
) -> None:
    """A skeleton row stands for the plainest loaded row: as tall as the shortest one, which no extra content grows."""
    page = view.page
    await app.set_flag(flag)
    # Past the moment a skeleton stays hidden, short of the caption: the rows are the skeleton's alone.
    await app.age_outage(1000)
    await app.mount_app(route)
    # On the Environments page, the session list's Environment marks wait on the same watch.
    await expect(page.get_by_role("status", name=f"Waiting for {waiting_for}", exact=True).first).to_be_visible()
    skeleton = await _row_heights(rows(page))
    await page.reload()
    await app.mount_app(route)
    await expect(rows(page).first).to_be_visible()
    loaded = await _row_heights(rows(page))
    # A table's last row has no bottom border, so the comparison leaves the last of each out.
    plainest = min(loaded[:-1])
    assert len(skeleton) > 1, skeleton
    assert all(abs(height - plainest) <= 1 for height in skeleton[:-1]), (skeleton, loaded)


@DESKTOP_AND_MOBILE
async def test_environments(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.ADD_SUSPENDED_ENVIRONMENTES)
    await app.mount_app("/environments")
    await view.page.wait_for_selector('[aria-label="Wake on message for ready-environment"]', state="attached")
    await view.capture(target=view.page.locator("#app"))


async def test_environment_setting_change_in_flight(view: VisualPage, app: AgentplaneFixture) -> None:
    """Wake on message while its change is sent: the checkbox holds, and the mark beside it names the change and how
    long it has run."""
    await app.age_outage(2000)
    await app.mount_app("/environments")
    page = view.page
    # The row also carries the phone layout's copy of the checkbox, hidden at this width.
    checkbox = page.locator('input[aria-label="Wake on message for ready-environment"]:visible')
    await checkbox.click()
    await expect(checkbox).to_be_disabled()
    await page.locator('[role="status"][aria-label="Change wake on message for ready-environment"]:visible').hover()
    await expect(page.get_by_text("Change wake on message for ready-environment · 2 s", exact=True)).to_be_visible()
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_runtime_assignment_inventory(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.ADD_SUSPENDED_ENVIRONMENTES)
    await app.mount_app("/environments")
    section = view.page.locator('[aria-labelledby="runtime-assignments-title"]')
    table = section.get_by_role("table", name="Runtime assignments")
    await expect(table).to_contain_text("ready-environment")
    await expect(table).to_contain_text("10.42.0.18:7443")
    await expect(table).to_contain_text("SERVING")
    await expect(table).to_contain_text("runtime-boot-12")
    await section.scroll_into_view_if_needed()
    await view.capture(target=section)


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize(
    ("environment", "pending", "reason"),
    [
        ("suspended-environment", False, "Resume it or enable wake on send"),
        ("pending-environment", False, "Waiting for the environment-runtime image"),
        ("ready-environment", True, "Check its status"),
    ],
    ids=["suspended", "not-ready", "unconfirmed-create"],
)
async def test_create_session_disabled_tooltip(
    view: VisualPage, app: AgentplaneFixture, environment: str, pending: bool, reason: str
) -> None:
    page = view.page
    if pending:
        await page.evaluate(
            "name => sessionStorage.setItem(`agentplane:pending-create:${name}`, 'unconfirmed-session')", environment
        )
    await app.mount_app(f"/environments/{environment}")
    await page.get_by_role("button", name="New session", exact=True).click()
    await expect(page.get_by_role("combobox", name="Model")).not_to_have_value("")
    button = page.get_by_role("button", name="Create session", exact=True)
    await expect(button).to_be_disabled()
    if pending:
        await expect(
            page.get_by_role("button", name="Forget attempt; Session creation may still complete")
        ).to_be_visible()
    inline_reason = page.get_by_role("group", name="New session").get_by_role("status").filter(has_text=reason)
    if page.viewport_size and page.viewport_size["width"] < 768:
        await expect(inline_reason).to_be_visible()
        await button.scroll_into_view_if_needed()
        await expect(inline_reason).to_be_in_viewport(ratio=1)
        await view.capture(target=button, include=inline_reason)
        return
    wrapper = button.locator("..")
    await wrapper.hover()
    tooltip = page.get_by_role("tooltip")
    await expect(tooltip).to_contain_text(reason)
    await expect(tooltip).to_be_in_viewport(ratio=1)
    await view.capture(target=button, include=tooltip)
    await page.mouse.move(0, 0)
    await expect(tooltip).to_be_hidden()
    await page.get_by_role("button", name="Close", exact=True).focus()
    await page.keyboard.press("Tab")
    await expect(wrapper).to_be_focused()
    await expect(tooltip).to_be_visible()
    await expect(tooltip).to_contain_text(reason)


@DESKTOP_AND_MOBILE
async def test_environment_create_session_suspended(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.ADD_SUSPENDED_ENVIRONMENTES)
    await app.mount_app("/environments/idle-suspended-environment")
    await expect(view.page.get_by_text("Creating a session will wake the Environment.", exact=False)).to_be_visible()
    await view.page.get_by_role("button", name="New session", exact=True).click()
    await expect(view.page.get_by_role("combobox", name="Model")).not_to_have_value("")
    await expect(view.page.get_by_role("button", name="Create session")).to_be_enabled()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_environment_status_idle_suspended(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.build(Scene.ADD_SUSPENDED_ENVIRONMENTES)
    await app.mount_environment_status("idle-suspended-environment", width=routed_content_width(viewport))
    minutes = view.page.get_by_label("Idle suspend minutes for idle-suspended-environment")
    await expect(minutes).to_have_value("30")
    diagnostics = view.page.get_by_test_id("environment-environment-runtime-diagnostics")
    await expect(diagnostics).to_contain_text("Runtime diagnostics are unavailable until it is running.")
    await view.capture(target=view.page.get_by_role("table").filter(has=minutes), include=diagnostics)


async def test_environments_stale(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.WATCH_STALE)
    await app.age_outage(90000)
    await app.mount_app("/environments")
    await view.page.wait_for_selector('[data-connection="stale"]', state="attached")
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_environment_status_last_seen(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.WATCH_STALE)
    await app.age_outage(90000)
    await app.mount_app("/environments/ready-environment?tab=status")
    page = view.page
    await expect(page.get_by_text("Last seen", exact=False).first).to_be_visible()
    await expect(page.get_by_text("Credential at last check: environment-policy-identity")).to_be_visible()
    await expect(page.get_by_label("Wake on message for ready-environment")).to_be_disabled()
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_profiled_action_requires_full_review(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.PROFILED_ACTION)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    await _open_phone_navigation(page)
    section = page.locator(".agentplane-actions-sidebar")
    await page.wait_for_selector('.agentplane-actions-sidebar-toggle[aria-expanded="true"]', state="attached")
    await expect(
        section.get_by_text("Execution profile · action_service. Review full details before deciding.")
    ).to_be_visible()
    await expect(section.get_by_role("button", name="Approve restart the test backup service")).to_have_count(0)
    await view.capture("profiled-action-sidebar", target=section)

    await section.get_by_role("link", name="View details for restart the test backup service").click()
    await expect(
        page.get_by_text("Selected principal · Agentplane Action Service workload", exact=True)
    ).to_be_visible()
    await expect(page.locator('[data-testid="action-execution-profile"]')).to_contain_text(
        "Execution profile · action_service"
    )
    await expect(page.get_by_role("button", name="Approve", exact=True)).to_be_enabled()
    await expect(page.get_by_role("button", name="Deny", exact=True)).to_be_enabled()
    await view.capture("profiled-action-details", target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_action_request_audit_details(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.show_action_preview(
        "github",
        "create_pull_request",
        {
            "owner": "example",
            "repo": "docs",
            "title": "Document environment launch",
            "head": "environment-guide",
            "base": "devel",
        },
    )
    await app.mount_app("/actions/70000000-0000-4000-8000-000000000009")
    page = view.page
    audit_toggle = page.get_by_role("button", name="ready-environment ·", exact=False)
    await expect(audit_toggle).to_have_count(1)
    await expect(audit_toggle.locator("time")).to_be_visible()
    await expect(audit_toggle).to_have_attribute("aria-expanded", "false")
    await expect(page.get_by_role("button", name="Approve", exact=True)).to_be_visible()
    await expect(page.get_by_role("button", name="Deny", exact=True)).to_be_visible()
    await view.check(context="fixture ready")
    await audit_toggle.click()
    audit_item = page.locator(".ui-disclosure-item").filter(has=audit_toggle).first
    audit_body = audit_item.locator(".ui-disclosure-body")
    await expect(audit_body.get_by_text("Requested by agentplane-visual/ready-environment", exact=True)).to_be_visible()
    await expect(audit_body.get_by_text("70000000-0000-4000-8000-000000000009", exact=True)).to_be_visible()
    await _focus(page, audit_body)
    await page.mouse.move(0, 0)
    await view.capture(target=page.locator("#app"))


async def test_actions_history_groups_unavailable(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.ACTION_GROUPS_UNAVAILABLE)
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_app("/actions")
    await view.page.wait_for_selector(".ui-disclosure-summary", state="attached")
    await view.page.wait_for_selector('[role="alert"]', state="attached")
    await view.capture(target=view.page.locator("#app"))


async def test_actions_hidden_codepoints(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.HIDDEN_CODEPOINTS)
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_app("/actions")
    await view.page.wait_for_selector(".cm-ui-special-char-bidi", state="attached")
    await view.page.wait_for_selector(".cm-ui-special-char-ignorable", state="attached")
    await view.page.wait_for_selector(".cm-ui-special-char-control", state="attached")
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_consent(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/connection-enrollments/test-only-opaque-handle")
    await expect(view.page.locator('select[name="identity"]')).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_environment(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/ready-environment")
    page = view.page
    await expect(page.get_by_role("table")).to_be_visible()
    await view.capture(target=page.locator("#app"))
    await page.get_by_role("button", name="More Environment actions").click()
    await expect(page.get_by_role("menuitem", name="Environment traces Grafana")).to_be_visible()
    await expect(page.get_by_role("menuitem", name="Identity LLM traces Langfuse")).to_be_visible()
    for brand_item in ("Environment traces Grafana", "Identity LLM traces Langfuse"):
        icon = page.get_by_role("menuitem", name=brand_item).locator("img")
        await page.wait_for_function("img => img.complete && img.naturalWidth > 0", arg=await icon.element_handle())
    await view.capture(name="environment_trace_menu")
    await page.get_by_role("button", name="More Environment actions").click()
    await page.get_by_role("button", name=f"More actions for {IDLE_SESSION}").click()
    await expect(page.get_by_role("menuitem", name="Session traces Grafana")).to_be_visible()
    await view.capture(name="session_trace_menu")

    await page.get_by_role("button", name="New session", exact=True).click()
    await expect(page.get_by_role("combobox", name="Model")).not_to_have_value("")
    await expect(page.get_by_role("button", name="Create session")).to_be_enabled()
    await view.capture(target=page.locator("#app"), name="new_session")
    for label, checkpoint in (
        ("Standing instructions", "standing_instructions"),
        ("Session setup script", "session_setup_script"),
    ):
        toggle = page.get_by_role("button", name=label, exact=True)
        await expect(toggle).to_be_visible()
        await toggle.click()
        textarea = page.get_by_role("textbox", name=label)
        await expect(textarea).to_be_visible()
        # Keep the editable body in the viewport so the checkpoint shows the actual terminal
        # content rather than only the sticky disclosure heading.
        await _focus(page, textarea)
        await page.mouse.move(0, 0)
        await view.capture(target=page.locator("#app"), name=f"{checkpoint}_expanded")


@pytest.mark.parametrize("existing", [False, True], ids=["new", "existing"])
async def test_route_groups(view: VisualPage, app: AgentplaneFixture, existing: bool) -> None:
    await app.set_flag(Flag.ROUTE_GROUPS)
    page = view.page
    if existing:
        await app.mount_session(IDLE_SESSION)
    else:
        await app.mount_app("/environments/ready-environment")
        await page.get_by_role("button", name="New session", exact=True).click()
        await page.get_by_role("combobox", name="Harness", exact=True).click()
        await page.get_by_role("option", name="Claude", exact=True).click()
    picker = page.get_by_role("combobox", name="Model", exact=True)
    await expect(picker).to_have_value("Subscription · Harness Claude Model")
    await picker.click()
    await expect(page.get_by_text("Subscription", exact=True)).to_be_visible()
    await expect(page.get_by_text("API", exact=True)).to_be_visible()
    await expect(page.get_by_role("option")).to_have_count(2)
    await view.capture()
    await page.keyboard.press("Escape")
    await expect(picker).to_have_value("Subscription · Harness Claude Model")


@DESKTOP_AND_MOBILE
async def test_central_sampler_launch(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.CENTRAL_SAMPLER_ENABLED)
    await app.mount_app("/environments/ready-environment")
    page = view.page
    await page.get_by_role("button", name="New session", exact=True).click()
    await page.get_by_role("combobox", name="Harness", exact=True).click()
    await page.get_by_role("option", name="Central sampler").click()
    await expect(page.get_by_role("combobox", name="Model")).not_to_have_value("")
    await expect(page.get_by_role("button", name="Create session")).to_be_enabled()
    await page.get_by_role("button", name="Session setup script", exact=True).click()
    script = page.get_by_role("textbox", name="Session setup script")
    await expect(script).to_be_visible()
    await script.fill("printf 'workspace ready\\n' > setup-marker.txt")
    await _focus(page, script)
    await page.mouse.move(0, 0)
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("environment", ["suspended-environment", "pending-environment"])
async def test_central_sampler_unavailable_executor(view: VisualPage, app: AgentplaneFixture, environment: str) -> None:
    await app.set_flag(Flag.CENTRAL_SAMPLER_ENABLED)
    await app.central_sampler_on_environment(IDLE_SESSION, environment)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    await expect(
        page.get_by_text("Execution Environment is unavailable. Central sampling controls remain available.")
    ).to_be_visible()
    await expect(page.get_by_role("textbox", name="Message", exact=True)).to_be_enabled()
    if page.viewport_size and page.viewport_size["width"] < 768:
        await expect(
            page.get_by_role("button", name=re.compile(r"^Model and effort: Harness Codex Model"))
        ).to_be_enabled()
    else:
        await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_enabled()
        await expect(page.get_by_role("combobox", name="Model", exact=True)).to_have_value("Harness Codex Model")
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_enabled()
    await expect(page.get_by_role("button", name="Resume Environment", exact=True)).to_have_count(0)
    await page.get_by_role("textbox", name="Message", exact=True).fill("Continue the conversation")
    await expect(page.get_by_role("button", name="Send", exact=True)).to_be_enabled()
    await view.capture()
    await page.get_by_role("button", name="More", exact=True).click()
    await expect(page.get_by_role("menu").get_by_text(f"Environment: {environment}", exact=True)).to_be_visible()
    link = page.get_by_role("menuitem", name="Session LLM traces Langfuse", exact=True)
    await expect(link).to_be_visible()
    href = await link.get_attribute("href")
    assert href is not None
    assert parse_qs(urlsplit(href).query)["filter"] == [
        f"metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id;=;{IDLE_SESSION}"
    ]
    await view.capture(name="session_trace_menu")


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("kind", ["pod", "vm"])
async def test_environment_resources(view: VisualPage, app: AgentplaneFixture, kind: str) -> None:
    if kind == "vm":
        await app.as_vm_environment("ready-environment")
    await app.mount_app("/environments/ready-environment?tab=status")
    resources = view.page.get_by_role("heading", name="Resources", exact=True).locator("../..")
    if kind == "pod":
        for container in ("environment-runtime", "codex-executor", "egress-sidecar"):
            await expect(resources.get_by_role("progressbar", name=f"{container} used")).to_be_visible()
        await expect(resources.get_by_role("progressbar", name="Workspace backing filesystem used")).to_be_visible()
    else:
        await expect(resources.get_by_role("progressbar", name="Guest RAM used")).to_be_visible()
        await expect(resources.get_by_role("progressbar", name="Guest workspace used")).to_be_visible()
        await expect(resources.get_by_text("Workspace backing filesystem")).to_have_count(0)
    await expect(resources.get_by_text("Low memory", exact=False)).to_be_visible()
    await view.capture(target=resources)


@DESKTOP_AND_MOBILE
async def test_environment_status(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/ready-environment?tab=status")
    page = view.page
    diagnostics = page.get_by_test_id("environment-environment-runtime-diagnostics")
    await view.page.get_by_text("PID 18001", exact=True).wait_for(state="visible")
    await diagnostics.get_by_text("Blocked at History acknowledgement", exact=False).wait_for(state="visible")
    await view.page.get_by_text("Acknowledged cursor · 18 of 19 · sealed yes", exact=True).wait_for(state="visible")
    assignment = diagnostics.get_by_text("Assigned Sessions · ready-session", exact=True)
    await assignment.wait_for(state="visible")
    # Keep one routed overview per viewport before inspecting the diagnostics below it.
    await expect(page.get_by_role("progressbar", name="Workspace backing filesystem used")).to_be_visible()
    await view.capture("status-overview")
    await diagnostics.evaluate("element => element.scrollIntoView({ block: 'start', inline: 'nearest' })")
    await view.check(context="fixture ready")
    await expect(assignment).to_be_in_viewport()
    await view.capture(target=diagnostics)


@DESKTOP_AND_MOBILE
async def test_environment_status_details(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.set_environment_preset("ready-environment", "test-coder")
    await app.mount_environment_status("ready-environment", width=routed_content_width(viewport))
    page = view.page
    details = page.get_by_role("table").filter(has=page.get_by_role("rowheader", name="Launch preset"))
    await expect(details.get_by_text("test-coder", exact=True)).to_be_visible()
    await expect(details.get_by_role("rowheader", name="Wake on message")).to_be_visible()
    await expect(page.get_by_text("Loading Runtime diagnostics…")).to_have_count(0)
    await view.capture(target=details)


@pytest.mark.parametrize("color_scheme", ["light", "dark"])
async def test_environment_status_headlamp_links(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.mount_environment_status("ready-environment", width=routed_content_width(viewport))
    page = view.page
    pod_row = page.get_by_role("row").filter(has=page.get_by_role("rowheader", name="Pod", exact=True))
    icons = pod_row.get_by_role("link").filter(has=page.locator("img")).locator("img")
    await expect(icons).to_have_count(2)
    # An <img> that fails to decode (e.g. an SVG without xmlns) has naturalWidth 0 and draws nothing.
    for icon in await icons.all():
        await page.wait_for_function("img => img.complete && img.naturalWidth > 0", arg=await icon.element_handle())
        box = await icon.bounding_box()
        assert box is not None
        assert box["width"] >= 8, f"{box=}"
    # The icon must not move the link's text off the baseline of the text around it.
    node_link = pod_row.get_by_role("link", name="harness-node")
    offset = await node_link.evaluate(
        """link => {
            const box = node => { const r = document.createRange(); r.selectNodeContents(node); return r.getBoundingClientRect(); };
            return box(link.lastChild).bottom - box(link.parentElement.firstChild).bottom;
        }"""
    )
    assert abs(offset) < 0.5, f"{offset=}"
    await view.capture(target=pod_row)


@DESKTOP_AND_MOBILE
async def test_environment_status_unmet_conditions(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    await app.mount_environment_status("pending-environment", width=routed_content_width(viewport))
    page = view.page
    status = page.locator(".mantine-Accordion-root").filter(has_text="Environment conditions")
    pending = status.get_by_role("cell", name="PodPending", exact=True)
    failure = status.get_by_role("cell", name=re.compile("ImagePullBackOff"))
    await expect(page.get_by_text("Loading Runtime diagnostics…")).to_have_count(0)
    # Each table scrolls horizontally on phones. The capture spans the whole accordion
    # vertically, so the two rows need not fit on screen at the same time.
    for cell in (pending, failure):
        await cell.scroll_into_view_if_needed()
        await expect(cell).to_be_in_viewport(ratio=1)
    await view.capture(target=status)


@DESKTOP_AND_MOBILE
async def test_identity_bindings(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/identities/environment-policy-identity?tab=bindings")
    await expect(view.page.get_by_role("img", name="Binding has issues", exact=True)).to_have_count(1)
    await expect(view.page.get_by_role("img", name="Diagnostics pending", exact=True)).to_have_count(1)
    stale = view.page.get_by_role("row").filter(has_text="ready-environment-stale-refusal")
    await expect(stale.get_by_role("img", name="Diagnostics pending", exact=True)).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_identity_bindings_stale_refusal_hover(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/identities/environment-policy-identity?tab=bindings")
    await view.page.get_by_role("img", name="Diagnostics pending", exact=True).hover()
    await expect(view.page.get_by_role("tooltip")).to_contain_text("judged generation 1")
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_identity_bindings_rules(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/identities/environment-policy-identity?tab=bindings")
    page = view.page
    row = page.get_by_role("row").filter(has_text="ready-environment-github-public")
    target = row.get_by_role("button", name="github-public")
    await target.focus()
    preview = page.get_by_role("tooltip")
    await expect(preview).to_contain_text("api.github.com")
    await view.capture("effective-policy-set-preview", target=page.locator("#app"))

    await target.press("Enter")
    details = page.get_by_role("dialog", name="Policy set: github-public")
    await expect(details).to_contain_text("api.github.com")
    await expect(details).to_contain_text("resolves for egress")
    await view.capture("identity-policy-set-details", target=page.locator("#app"))

    await details.get_by_role("button", name="Close policy set details").click()
    await expect(details).to_have_count(0)
    await target.press("Enter")
    await expect(details).to_be_visible()
    await page.keyboard.press("Escape")
    await expect(details).to_have_count(0)


@DESKTOP_AND_MOBILE
async def test_identity_policy_set_details(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/identities/environment-policy-identity")
    page = view.page
    sets = page.get_by_role("list", name="Effective policy sets")
    target = sets.get_by_role("button", name="github-public")
    await target.focus()
    preview = page.get_by_role("tooltip")
    await expect(preview).to_contain_text("api.github.com")
    await view.capture("identity-policy-set-preview", target=page.locator("#app"))

    await target.press("Enter")
    details = page.get_by_role("dialog", name="Policy set: github-public")
    await expect(details).to_contain_text("api.github.com")
    await expect(details).to_contain_text("resolves for egress")
    await view.capture("effective-policy-set-details", target=page.locator("#app"))

    await details.get_by_role("button", name="Close policy set details").click()
    await expect(details).to_have_count(0)


@DESKTOP_AND_MOBILE
async def test_identity_bindings_refused_binding_hover(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/identities/environment-policy-identity?tab=bindings")
    await view.page.get_by_role("img", name="Binding has issues", exact=True).hover()
    await expect(view.page.get_by_role("tooltip")).to_contain_text("harness-release")
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_session(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_session_deleted_environment(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(DELETED_ENVIRONMENT_SESSION)
    await expect(view.page.get_by_role("button", name="Attach and resume")).to_be_visible()
    await view.page.wait_for_selector(
        '[aria-label="Session detached · previous Environment deleted"]', state="attached"
    )
    await expect(
        view.page.get_by_text("Session detached. Messages queue until you attach", exact=False)
    ).to_be_visible()
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_session_suspended_environment(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(SUSPENDED_SESSION)
    await view.page.wait_for_selector('[aria-label="Environment suspended"]', state="attached")
    field = view.page.get_by_role("textbox", name="Message")
    await expect(field).to_be_editable()
    await expect(field).to_have_attribute(
        "placeholder",
        "Environment is suspended. Wake on message is off; submitted commands stay queued until you resume it manually.",
    )
    await expect(view.page.get_by_text("Environment is suspended.", exact=True)).to_have_count(0)
    await expect(view.page.get_by_role("button", name="Interrupt")).to_have_count(0)
    await expect(view.page.get_by_role("button", name="Send")).to_have_count(0)
    await expect(view.page.get_by_role("button", name="Resume Environment")).to_be_visible()
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await field.fill("Pick up the rollout review after resuming.")
    await field.press("Enter")
    await expect(field).to_have_value("Pick up the rollout review after resuming.")
    await view.capture()


async def test_session_inventory_stale(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.WATCH_STALE)
    await app.age_outage(90000)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-connection="stale"]', state="attached")
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await view.capture()


@MOBILE_ONLY
async def test_session_inventory_stale_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.WATCH_STALE)
    await app.age_outage(90000)
    await app.mount_session(DELETED_ENVIRONMENT_SESSION)
    await view.page.wait_for_selector(':text("Current availability unknown")', state="attached")
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_session_inventory_dropped(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.INVENTORY_STREAM_DROPPED)
    await app.age_outage(90000)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-connection="stale"]', state="attached")
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_session_unnamed(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(UNNAMED_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await view.capture()


async def test_session_markdown_code_fence(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.mount_message(
        width=routed_width(viewport),
        author="assistant",
        streaming=False,
        text=(
            "Done. The signature now declares its types explicitly:\n\n"
            "```python\n"
            "def greet(name: str) -> str:\n"
            '    return f"Hello, {name}!"\n'
            "```\n"
        ),
    )
    code = view.page.locator(".ui-code-block")
    await expect(code).to_be_visible()
    await expect(code.locator(".cm-content")).to_contain_text("def greet(name: str) -> str:")
    await view.check(context="fixture ready")
    await view.capture(target=view.page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("color_scheme", ["light", "dark"])
async def test_session_mermaid_diagrams(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.mount_message(
        width=routed_width(viewport),
        author="assistant",
        streaming=False,
        text=(
            "**Dependencies**\n\n"
            "```mermaid\n"
            "flowchart LR\n"
            "    A[Verify rollout] --> B[Inventory consumers]\n"
            "    B --> C[Remove legacy executor]\n"
            "```\n\n"
            "**Attachment lifecycle**\n\n"
            "```mermaid\n"
            "stateDiagram-v2\n"
            "    Attached --> Detaching: Request detachment\n"
            "    Detaching --> Detached: History sealed\n"
            "    Detached --> Attached: Restore\n"
            "```\n"
        ),
    )
    diagrams = view.page.locator(".ui-mermaid img")
    await expect(diagrams).to_have_count(2)
    await expect(diagrams.first).to_be_visible()
    await expect(diagrams.last).to_be_visible()
    await view.page.wait_for_function(
        "() => [...document.querySelectorAll('.ui-mermaid img')].every(img => img.complete && img.naturalWidth > 0)"
    )
    # The full-page toggle is offered even when the diagram already fits at natural size.
    await expect(view.page.locator(".ui-mermaid-expand")).to_have_count(2)
    # A loaded SVG can still lose its labels during sanitization.
    labels = await diagrams.evaluate_all(
        """images => images.map(img => {
          const svg = decodeURIComponent(img.src.split(',').slice(1).join(','));
          return new DOMParser().parseFromString(svg, 'image/svg+xml').documentElement.textContent;
        })"""
    )
    assert "Verify rollout" in labels[0]
    assert "Attached" in labels[1]
    await view.capture(target=view.page.get_by_test_id("history-row-frame"))
    await view.page.locator(".ui-mermaid summary").first.click()
    await expect(view.page.locator(".ui-mermaid .cm-content").first).to_contain_text("flowchart LR")


_WIDE_MERMAID = "flowchart LR\n" + "\n".join(
    f"    S{i}[Stage {i} of the release pipeline] --> S{i + 1}[Stage {i + 1} of the release pipeline]" for i in range(3)
)
_TALL_MERMAID = "flowchart TB\n" + "\n".join(f"    T{i}[Step {i}] --> T{i + 1}[Step {i + 1}]" for i in range(9))


@DESKTOP_AND_MOBILE
async def test_session_mermaid_large_diagrams(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.mount_message(
        width=routed_width(viewport),
        author="assistant",
        streaming=False,
        text=f"**Pipeline**\n\n```mermaid\n{_WIDE_MERMAID}\n```\n\n**Steps**\n\n```mermaid\n{_TALL_MERMAID}\n```\n",
    )
    await expect(view.page.locator(".ui-mermaid img")).to_have_count(2)
    await view.page.wait_for_function(
        "() => [...document.querySelectorAll('.ui-mermaid img')].every(img => img.complete && img.naturalWidth > 0)"
    )
    # Both overflow their natural size: the wide one the message, the tall one the viewport height.
    toggles = view.page.locator(".ui-mermaid-expand")
    await expect(toggles).to_have_count(2)
    sizes = await view.page.locator(".ui-mermaid-image").evaluate_all(
        """frames => frames.map(frame => {
          const img = frame.querySelector('img');
          return {
            shown: img.getBoundingClientRect().width,
            natural: Number(img.style.getPropertyValue('--mermaid-width')),
            scrolls: frame.scrollWidth > frame.clientWidth,
          };
        })"""
    )
    for size in sizes:
        assert size["natural"] * 0.6 - 1 <= size["shown"] < size["natural"], size
        if size["scrolls"]:
            assert size["shown"] == pytest.approx(size["natural"] * 0.6, abs=1), size
    await view.capture(name="inline", target=view.page.get_by_test_id("history-row-frame"))
    # The entry button opens an in-page full-page view, not browser fullscreen.
    await toggles.first.click()
    dialog = view.page.get_by_role("dialog")
    await expect(dialog).to_be_visible()
    full = dialog.locator(".ui-mermaid-fullstage img")
    await expect(full).to_be_visible()
    # fitOnInit scales the whole diagram into the view; the wide diagram fills the width.
    viewport_size = view.page.viewport_size
    assert viewport_size is not None
    # The view is a body-level layer covering the viewport, not an in-tree overlay.
    layer = await dialog.evaluate(
        "el => { const r = el.getBoundingClientRect(); return {x: r.x, y: r.y, width: r.width, height: r.height}; }"
    )
    assert layer["x"] == 0
    assert layer["y"] == 0
    assert layer["width"] == pytest.approx(viewport_size["width"], abs=1)
    assert layer["height"] == pytest.approx(viewport_size["height"], abs=1)
    fitted = await full.evaluate(
        "img => { const r = img.getBoundingClientRect(); "
        "return {x: r.x, y: r.y, width: r.width, right: r.right, bottom: r.bottom}; }"
    )
    assert fitted["x"] >= -1
    assert fitted["y"] >= -1
    assert fitted["right"] <= viewport_size["width"] + 1
    assert fitted["bottom"] <= viewport_size["height"] + 1
    assert fitted["width"] >= viewport_size["width"] * 0.9
    await view.capture(name="full_page", target=dialog)
    # The view's own button enters browser fullscreen; Esc leaves fullscreen but keeps the view.
    await dialog.get_by_role("button", name="View diagram fullscreen").click()
    await view.page.wait_for_function("() => document.fullscreenElement !== null")
    await view.capture(name="full_size")
    await view.page.keyboard.press("Escape")
    await view.page.wait_for_function("() => document.fullscreenElement === null")
    await expect(dialog).to_be_visible()
    # Wheel zoom enlarges the diagram; dragging pans it.
    center_x = (fitted["x"] + fitted["right"]) / 2
    center_y = (fitted["y"] + fitted["bottom"]) / 2
    await view.page.mouse.move(center_x, center_y)
    await view.page.mouse.wheel(0, -120)
    await view.page.wait_for_function(
        "(width) => document.querySelector('.ui-mermaid-fullstage img').getBoundingClientRect().width > width + 1",
        arg=fitted["width"],
    )
    panned_x = await full.evaluate("img => img.getBoundingClientRect().x")
    await view.page.mouse.down()
    await view.page.mouse.move(center_x - 120, center_y, steps=5)
    await view.page.mouse.up()
    assert await full.evaluate("img => img.getBoundingClientRect().x") < panned_x - 50
    await dialog.get_by_role("button", name="Close diagram").click()
    await expect(dialog).to_have_count(0)


async def test_session_mermaid_untrusted_link(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.mount_message(
        width=routed_width(viewport),
        author="assistant",
        streaming=False,
        text=('```mermaid\nflowchart LR\nA[Start] --> B[Done]\nclick A "javascript:alert(1)"\n```\n'),
    )
    diagram = view.page.locator(".ui-mermaid img")
    await expect(diagram).to_be_visible()
    assert await diagram.evaluate(
        """img => {
          const svg = decodeURIComponent(img.src.split(',').slice(1).join(','));
          const doc = new DOMParser().parseFromString(svg, 'image/svg+xml');
          return !doc.querySelector('a, script, foreignObject, image, [onclick]');
        }"""
    )
    await view.capture(target=view.page.get_by_test_id("history-row-frame"))


async def test_session_mermaid_error(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.mount_message(
        width=routed_width(viewport),
        author="assistant",
        streaming=False,
        text="An invalid diagram:\n\n```mermaid\nflowchart LR\n  A -->\n```\n",
    )
    await expect(view.page.get_by_text("Could not render diagram.")).to_be_visible()
    await expect(view.page.locator(".ui-mermaid .cm-content")).to_contain_text("flowchart LR")
    await view.capture(target=view.page.get_by_test_id("history-row-frame"))


async def test_session_standalone_reasoning(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    text = "Weighing which path to try next."
    await app.mount_reasoning(width=routed_width(viewport), steps=[text])
    await expect(view.page.locator(".transcript-step-preview .ui-markdown--single-line")).to_have_text(text)
    await view.capture(target=view.page.get_by_test_id("history-row-frame"))


@MOBILE_ONLY
async def test_session_standalone_reasoning_preview(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    await app.mount_reasoning(width=routed_width(viewport), steps=[LINKED_REASONING])
    summary = view.page.locator(".transcript-step-details .ui-disclosure-summary")
    await expect(summary).to_contain_text("projection path")
    await expect(summary.locator("a")).to_have_count(0)
    await view.capture(target=view.page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
async def test_session_unfinished_reasoning(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.UNFINISHED_REASONING)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector(".transcript-step-title--streaming", state="attached")
    await view.capture()


async def test_session_states(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="16"]', state="attached")
    await view.page.wait_for_selector('.transcript-user-bubble[data-message-phase="failed"]', state="attached")
    await view.page.wait_for_selector('.transcript-user-bubble[data-message-phase="noop"]', state="attached")
    await view.page.wait_for_selector('.agentplane-session-status-indicator[data-status="running"]', state="attached")
    await view.capture()


async def test_session_streaming_interleaved(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.STREAMING_INTERLEAVED)
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector('.ui-streaming-cursor[aria-label="Streaming"]', state="attached")
    await view.page.wait_for_selector('[aria-label="Session history"][data-layout-settled="true"]', state="attached")
    await view.capture(target=view.page.locator(".agentplane-shell-main-content"))


@DESKTOP_AND_MOBILE
async def test_session_dormant(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.DORMANT_SESSION)
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector('[aria-label="Harness not attached"]', state="attached")
    await expect(view.page.get_by_role("textbox", name="Message")).to_be_enabled()
    page = view.page
    if page.viewport_size and page.viewport_size["width"] < 768:
        await expect(page.get_by_role("button", name=re.compile(r"^Model and effort:"))).to_be_enabled()
    else:
        await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_enabled()
        await expect(page.get_by_role("combobox", name="Reasoning effort")).to_be_enabled()
    await expect(view.page.get_by_role("button", name="Resume harness")).to_have_count(0)
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_session_pending(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.PENDING_COMMANDS)
    await app.build(Scene.REMEMBER_PENDING_INPUT)
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector('[data-command-id="queued-model"]', state="attached")
    await view.page.wait_for_selector('[data-session-anchor="16"]', state="attached")
    await view.page.wait_for_selector('.transcript-user-bubble[data-message-phase="local"]', state="attached")
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_session_pending_input_echo(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.PENDING_INPUT_ECHO)
    await app.build(Scene.REMEMBER_INPUT_ECHO)
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector(
        '[data-command-id="locally-retained"] .transcript-verbatim:has-text("This browser already knows the text it sent.")',
        state="attached",
    )
    await view.page.wait_for_selector(
        '[data-command-id="remote-pending"] [role="status"][aria-label="Waiting for Complete revision"]',
        state="attached",
    )
    await view.capture()


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize(
    ("flag", "stage", "summary", "reason"),
    [
        (Flag.COMMAND_ADMISSION_TIMED_OUT, "unconfirmed", "Dispatcher receipt unconfirmed", "deadline exceeded"),
        (Flag.COMMAND_SUBMISSION_REFUSED, "refused", "Submission refused", "Permission denied by Dispatcher"),
    ],
    ids=["unconfirmed", "refused"],
)
async def test_session_pending_failed(
    view: VisualPage, app: AgentplaneFixture, flag: Flag, stage: str, summary: str, reason: str
) -> None:
    await app.set_flag(flag)
    await app.build(Scene.PENDING_COMMANDS)
    await app.build(Scene.REMEMBER_PENDING_INPUT)
    await app.mount_session(RUNNING_SESSION)
    outcome = view.page.locator(f'[data-stage="{stage}"]')
    await expect(outcome).to_have_text(summary)
    await expect(outcome).to_have_role("alert" if stage == "refused" else "status")
    lights = outcome.locator(".agentplane-command-light")
    await expect(lights).to_have_count(4)
    await expect(lights.nth(0)).to_have_attribute("data-state", "failed" if stage == "refused" else "uncertain")
    for index in range(1, 4):
        await expect(lights.nth(index)).to_have_attribute("data-state", "future")
    await outcome.get_by_role("button", name=f"{summary} · delivery details").click()
    details = view.page.get_by_role("dialog", name="Delivery details")
    await expect(details).to_contain_text(reason)
    await view.page.keyboard.press("Escape")
    await expect(details).to_have_count(0)
    await view.page.wait_for_selector('[data-session-anchor="16"]', state="attached")
    await view.page.wait_for_selector('.transcript-user-bubble[data-message-phase="local"]', state="attached")
    await view.page.locator(".transcript-user-message-aside").get_by_role("button", name="Retry").wait_for()
    await outcome.scroll_into_view_if_needed()
    await expect(outcome).to_be_in_viewport(ratio=1)
    await view.capture()


async def test_session_pending_controls(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.PENDING_COMMANDS)
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="16"]', state="attached")
    model = view.page.locator('[data-command-id="queued-model"]')
    interrupt = view.page.locator('[data-command-id="queued-interrupt"]')
    await expect(model).to_be_in_viewport(ratio=1)
    await expect(interrupt).to_be_in_viewport(ratio=1)
    # The two rows span the history width. Frame the controls from the first indicator to the last label.
    await view.capture(
        target=model.locator(".transcript-user-message-aside"), include=interrupt.locator(".transcript-user-bubble")
    )


@MOBILE_ONLY
async def test_session_command_outcomes_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.COMMAND_OUTCOMES)
    await app.build(Scene.REMEMBER_SETTLED_COMMANDS)
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector('[data-command-id="queued-model"]', state="attached")
    await view.page.wait_for_selector('[data-session-anchor="16"]', state="attached")
    await view.page.wait_for_selector('.transcript-user-bubble[data-message-phase="failed"]', state="attached")
    await view.page.wait_for_selector('.transcript-user-bubble[data-message-phase="noop"]', state="attached")
    await view.capture()


async def test_session_catching_up(view: VisualPage, app: AgentplaneFixture) -> None:
    """A window catching up with nothing saved, past the topbar's grace: the Session skeleton, named."""
    await app.set_flag(Flag.SESSION_CATCHING_UP)
    await app.age_outage(6000)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-session-catchup="true"]', state="attached")
    await expect(
        view.page.get_by_role("status", name="Waiting for Session", exact=True).filter(
            has_text="Waiting for Session · 6 s"
        )
    ).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


async def test_session_saved_rows_catching_up(view: VisualPage, app: AgentplaneFixture) -> None:
    """Saved rows of a window still catching up, past the topbar's grace: dimmed and labelled last seen."""
    await app.set_flag(Flag.SESSION_SAVED_CATCHING_UP)
    await app.age_outage(6000)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-session-catchup="true"]', state="attached")
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await expect(
        view.page.locator('.agentplane-last-seen[data-stale="true"] .agentplane-last-seen-label')
    ).to_have_text("Last seen")
    await view.capture(target=view.page.locator("#app"))


async def test_session_sync_unavailable(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.SESSION_HISTORY_SYNC_UNAVAILABLE)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[role="alert"]', state="attached")
    await view.capture(target=view.page.locator("#app"))


async def test_session_sync_reconnecting(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.SESSION_HISTORY_SYNC_RECONNECTING)
    await app.age_outage(10000)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[aria-label="Harness attached · ready for input"]', state="attached")
    await view.page.wait_for_selector('[data-connection="degraded"]', state="attached")
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await view.capture()


@MOBILE_ONLY
async def test_session_sync_reconnecting_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.SESSION_HISTORY_SYNC_RECONNECTING)
    await app.age_outage(90000)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[aria-label="Harness attached · ready for input"]', state="attached")
    await view.page.wait_for_selector('[data-connection="stale"]', state="attached")
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await view.capture()


@MOBILE_ONLY
async def test_session_states_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="16"]', state="attached")
    await view.capture()


if __name__ == "__main__":
    pytest_bazel.main()
