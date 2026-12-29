"""Agentplane navigation visual behavior tests."""

import json
import re
from collections.abc import Mapping

import pytest
import pytest_bazel
from playwright.async_api import Page, expect

from agentplane.frontend.testing.app import (
    CODEX_ACTIVITY_RESTARTING_SESSION,
    IDLE_SESSION,
    RUNNING_SESSION,
    AgentplaneFixture,
    Flag,
    Scene,
)
from agentplane.frontend.testing.visual_assertions import (
    _assert_phone_composer_layout,
    _expect_notice_badges,
    _open_phone_navigation,
    _open_standalone_reasoning,
)
from agentplane.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE, MOBILE_ONLY
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.page_capture import wait_for_stable
from testing.frontend_visual.viewports import MOBILE_TOUCH, SMALL_MOBILE, Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


_READY_ENVIRONMENT = {"name": "ready-environment", "uid": "0f9c1d2e-0000-4000-8000-00000000a1b2"}
_ENVIRONMENT_HOSTED_PLACEMENT = {
    "environmentHosted": {"environmentUid": _READY_ENVIRONMENT["uid"], "harness": "HARNESS_CLAUDE"}
}
_CENTRAL_SAMPLER_PLACEMENT = {"centralSamplerV1": {"executorEnvironmentUid": _READY_ENVIRONMENT["uid"]}}


def _dispatcher_session(
    session_id: str, *, placement: Mapping[str, object], materialization: str, **status_fields: object
) -> dict[str, object]:
    return {
        "sessionId": session_id,
        "createdAt": "2026-01-01T12:00:00Z",
        "placement": placement,
        "status": {
            "materialization": materialization,
            "requiredEnvironment": "REQUIRED_ENVIRONMENT_AVAILABLE",
            **status_fields,
        },
    }


async def test_dispatcher_sessions_without_history(view: VisualPage, app: AgentplaneFixture) -> None:
    for suffix, materialization in (("31", "WAITING"), ("32", "FAILED")):
        await app.add_session(
            _dispatcher_session(
                f"10000000-0000-4000-8000-0000000000{suffix}",
                placement=_ENVIRONMENT_HOSTED_PLACEMENT,
                materialization=f"MATERIALIZATION_{materialization}",
            )
        )
    await app.mount_app("/")
    navigation = view.page.get_by_role("navigation")
    await expect(navigation.get_by_text("Waiting for placement", exact=True)).to_be_visible()
    await expect(navigation.get_by_text("Session materialization failed", exact=True)).to_be_visible()
    await view.check(context="Dispatcher Sessions visible before History recording")
    await view.capture(target=navigation)


async def test_failed_materialization_without_history(view: VisualPage, app: AgentplaneFixture) -> None:
    session_id = "10000000-0000-4000-8000-000000000032"
    await app.add_session(
        _dispatcher_session(
            session_id,
            placement=_CENTRAL_SAMPLER_PLACEMENT,
            materialization="MATERIALIZATION_FAILED",
            reason="invalid model",
        )
    )
    await app.mount_session(session_id)
    await expect(view.page.get_by_role("alert").filter(has_text="invalid model")).to_be_visible()
    await expect(view.page.get_by_text("Environment no longer exists", exact=False)).to_have_count(0)
    await expect(view.page.get_by_text("Session sync failed", exact=False)).to_have_count(0)
    await view.capture()


@pytest.mark.parametrize("retained", [False, True], ids=["without-history", "with-history"])
async def test_unknown_materialization(view: VisualPage, app: AgentplaneFixture, retained: bool) -> None:
    session_id = IDLE_SESSION if retained else "10000000-0000-4000-8000-000000000033"
    await app.add_session(
        _dispatcher_session(
            session_id,
            placement=_CENTRAL_SAMPLER_PLACEMENT,
            materialization="MATERIALIZATION_UNKNOWN",
            reason="reservation outcome unknown",
        )
    )
    await app.mount_session(session_id)
    await expect(view.page.get_by_role("alert").filter(has_text="reservation outcome unknown")).to_be_visible()
    await expect(view.page.get_by_text("Environment no longer exists", exact=False)).to_have_count(0)
    if retained:
        await expect(view.page.get_by_text("I found the project files and the relevant tests.")).to_be_visible()
    await expect(view.page.get_by_role("textbox", name="Message")).to_be_enabled()
    await expect(view.page.get_by_role("button", name="Send", exact=True)).to_be_disabled()
    await view.check(context="Unconfirmed materialization and retained History readiness")
    await view.capture()


async def test_dispatcher_activity_overrides_history_and_blocks_archive(
    view: VisualPage, app: AgentplaneFixture
) -> None:
    await app.build(Scene.DISPATCHER_ACTIVITY_HOST)
    await app.mount_app("/")
    await view.check(context="Dispatcher activity fixtures ready")
    page = view.page

    def row(name: str):
        return page.locator(".agentplane-sidebar-list-row").filter(has=page.get_by_text(name, exact=True))

    history_idle = row("Codex host reports a running turn")
    running = history_idle.locator(".agentplane-session-status-indicator").first
    await expect(running).to_have_attribute("data-status", "running")
    await expect(running).to_have_attribute("aria-label", "Turn running")

    history_running = row("Codex host reports a dormant harness")
    stopped = history_running.locator(".agentplane-session-status-indicator").first
    await expect(stopped).to_have_attribute("data-status", "stopped")
    await expect(stopped).to_have_attribute("aria-label", "Harness not attached")

    restarting = row("Codex host restarting")
    unknown = restarting.locator(".agentplane-session-status-indicator").first
    await expect(unknown).to_have_attribute("data-status", "unknown")
    await expect(unknown).to_have_attribute("aria-label", re.compile("^Session activity unknown"))
    await expect(restarting.get_by_role("button").first).to_be_disabled()

    await view.capture(target=page.get_by_role("navigation"))


async def test_closed_session_indicator(view: VisualPage, app: AgentplaneFixture) -> None:
    session_id = IDLE_SESSION
    await app.add_session(
        _dispatcher_session(
            session_id,
            placement=_ENVIRONMENT_HOSTED_PLACEMENT,
            materialization="MATERIALIZATION_ACCEPTED",
            admission="ADMISSION_CLOSED",
            activity={
                "observed": {
                    "sessionId": session_id,
                    "activeTurnId": "turn",
                    "environmentHosted": {"setup": "SETUP_STATE_SUCCEEDED", "harness": {"state": "STATE_ATTACHED"}},
                }
            },
        )
    )
    await app.mount_session(session_id)
    mark = view.page.locator(".agentplane-topbar-title .agentplane-session-status-indicator")
    await expect(mark).to_have_attribute("aria-label", "Session closed · Turn running")
    await expect(mark.locator(".agentplane-session-closed-mark")).to_be_visible()
    await expect(mark.locator(".agentplane-sidebar-list-row-notices")).to_have_text("5")
    await view.check(context="closed Session with running turn")
    await view.capture(name="closed-session-indicator")
    await view.page.get_by_role("button", name="More", exact=True).click()
    await expect(view.page.get_by_role("menuitem", name="Reopen Session")).to_be_visible()
    await view.capture(name="closed-session-menu")


async def test_dispatcher_restart_activity_recovers_from_watch_update(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.DISPATCHER_ACTIVITY_HOST)
    page = view.page
    await app.mount_session(CODEX_ACTIVITY_RESTARTING_SESSION)
    await view.check(context="Dispatcher reports the restarted Codex host as unknown")
    status = page.locator(".agentplane-topbar-title .agentplane-session-status-indicator")
    await expect(status).to_have_attribute("data-status", "unknown")
    await view.capture(name="runtime-restart-unknown")

    await app.set_dispatcher_activity(
        CODEX_ACTIVITY_RESTARTING_SESSION,
        {
            "observed": {
                "sessionId": CODEX_ACTIVITY_RESTARTING_SESSION,
                "activeTurnId": "",
                "pendingCommands": 0,
                "environmentHosted": {"setup": "SETUP_STATE_SUCCEEDED", "harness": {"state": "STATE_ATTACHED"}},
            }
        },
    )
    await expect(status).to_have_attribute("data-status", "idle")
    await expect(status).to_have_attribute("aria-label", "Harness attached · ready for input")
    await view.check(context="Dispatcher recovery upsert updated the mounted Session")
    await app.name_session(CODEX_ACTIVITY_RESTARTING_SESSION, "Codex host recovered")
    await expect(page.get_by_role("textbox", name="Session name", exact=True)).to_have_value("Codex host recovered")
    await expect(
        page.locator(".agentplane-sidebar-list-row-name").filter(has_text="Codex host recovered")
    ).to_be_visible()
    await view.capture(name="runtime-restart-recovered")


async def test_archived_session_toggle(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    sidebar = page.get_by_role("navigation")
    filters = sidebar.get_by_role("button", name="Session filters")
    panel = sidebar.get_by_role("region", name="Session filters")
    show_archived = panel.get_by_role("switch", name="Show archived sessions", exact=True)
    toggle_label = panel.locator(".agentplane-sidebar-list-archived-toggle label")
    archived_row = sidebar.locator('.agentplane-session-status-indicator[data-status="archived"]')
    await expect(show_archived).to_be_hidden()
    await filters.click()
    await expect(show_archived).to_be_visible()
    await expect(show_archived).not_to_be_checked()
    await view.capture(name="session-filters-expanded")
    await toggle_label.click()
    await expect(show_archived).to_be_checked()
    await expect(archived_row).to_be_visible()
    await page.mouse.move(0, 0)
    await expect(page.get_by_role("tooltip")).to_have_count(0)
    await view.capture(target=view.page.locator("#app"))
    await toggle_label.click()
    await expect(show_archived).not_to_be_checked()
    await expect(archived_row).to_have_count(0)
    await filters.click()
    await expect(show_archived).to_be_hidden()


async def test_session_row_archive_button_on_hover_or_keyboard_focus(view: VisualPage, app: AgentplaneFixture) -> None:
    """A row's archive button takes width only while the row is hovered or keyboard-focused, and never
    changes the row's height; a click's focus does not keep it open, and Tab from the row still reaches it."""
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    sidebar = page.get_by_role("navigation")
    environment_link = sidebar.get_by_role("link", name="ready-environment", exact=True)
    await environment_link.hover()
    await view.capture(name="environment-row-hover", target=sidebar)
    row = sidebar.locator(".agentplane-sidebar-list-row").filter(has=page.get_by_text("Idle session", exact=True))
    archive = row.get_by_role("button", name="Archive Idle session", exact=True)
    text = row.locator(".agentplane-sidebar-list-row-text")
    await page.mouse.move(0, 0)
    await expect(archive).to_have_css("opacity", "0")
    full_width = await text.evaluate("node => node.getBoundingClientRect().width")
    height = await row.evaluate("node => node.getBoundingClientRect().height")
    await row.hover()
    await expect(archive).to_have_css("opacity", "1")
    assert await text.evaluate("node => node.getBoundingClientRect().width") < full_width
    assert await row.evaluate("node => node.getBoundingClientRect().height") == height
    await view.capture(target=sidebar)

    await row.click()
    await page.mouse.move(0, 0)
    await expect(row).to_be_focused()
    await expect(archive).to_have_css("opacity", "0")
    # Tab passes the status mark and inbox badge on the way to Archive.
    inbox = row.get_by_role("button", name=re.compile("Open inbox:"))
    for _ in range(2):
        await page.keyboard.press("Tab")
    await expect(inbox).to_be_focused()
    await page.keyboard.press("Tab")
    await expect(archive).to_be_focused()
    await expect(archive).to_have_css("opacity", "1")
    await view.capture(name="keyboard-focus", target=sidebar)
    await page.keyboard.press("Shift+Tab")
    await expect(inbox).to_be_focused()
    for _ in range(2):
        await page.keyboard.press("Shift+Tab")
    await expect(row).to_be_focused()
    await expect(archive).to_have_css("opacity", "1")


@pytest.mark.parametrize("viewport", [MOBILE_TOUCH], ids=["mobile-touch"])
async def test_session_row_archive_button_without_hover(view: VisualPage, app: AgentplaneFixture) -> None:
    """Without hover, rows always show their archive button, since a tap on the row opens the Session."""
    await app.mount_app("/")
    home = view.page.get_by_role("region", name="Environments and sessions")
    archive = home.get_by_role("button", name="Archive Idle session", exact=True)
    await expect(archive).to_have_css("opacity", "1")
    await expect(archive).not_to_have_css("position", "absolute")
    await view.capture(target=home)


async def test_off_screen_change_in_topbar(view: VisualPage, app: AgentplaneFixture) -> None:
    """An archive started from the sidebar, still in flight once the sidebar closes: nothing on screen shows it any
    more, so the topbar's spinner lists it with its age."""
    await app.age_outage(2000)
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    sidebar = page.get_by_role("navigation")
    row = sidebar.locator(".agentplane-sidebar-list-row").filter(has=page.get_by_text("Idle session", exact=True))
    await row.hover()
    await row.get_by_role("button", name="Archive Idle session", exact=True).click()
    await page.get_by_role("button", name="Toggle navigation").click()
    await expect(page.locator(".agentplane-sidebar-open")).to_have_count(0)
    # Hovered: after the clicks, a focus would not count as keyboard focus, which opens the tooltip.
    await page.locator('[data-connection="changing"]').hover()
    await expect(page.get_by_text("Archive Idle session · 2 s", exact=True)).to_be_visible()
    await view.capture()


async def test_session_notice_badges(view: VisualPage, app: AgentplaneFixture) -> None:
    """Unprocessed-entry counts and a failed delivery on Session rows; an empty inbox shows nothing."""
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _expect_notice_badges(page, stale=False)
    await view.capture(target=page.get_by_role("navigation"))


@DESKTOP_AND_MOBILE
async def test_current_environment_highlight(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/ready-environment?tab=status")
    await view.check(context="fixture ready")
    page = view.page
    await _open_phone_navigation(page)
    current = page.locator('.agentplane-sidebar-list-group-link[aria-current="page"]')
    await expect(current.locator(".agentplane-sidebar-list-group-name")).to_have_text("ready-environment")
    group = current.locator("..")
    await expect(group).to_have_class(re.compile(r"\bcurrent\b"))
    status = group.get_by_role("button", name="Environment status: Ready")
    await expect(status.get_by_role("img", name="Low memory", exact=True)).to_be_visible()
    await expect(status.get_by_role("img", name="Low disk space", exact=True)).to_be_visible()
    # Warning, healthy, and deleted environment rows should start their names in the same column.
    names = page.locator(".agentplane-sidebar-list-group-name")
    starts = await names.evaluate_all("names => names.map(name => name.getBoundingClientRect().left)")
    assert len(starts) > 1
    assert max(starts) - min(starts) < 1
    await view.capture(target=group.locator(".."))


async def test_vm_console_to_sessions_tab(view: VisualPage, app: AgentplaneFixture) -> None:
    """Leaving the live VM console for Sessions unmounts its stream and keeps the page mounted."""
    await app.as_vm_environment("ready-environment")
    await app.mount_app("/environments/ready-environment?tab=console")
    page = view.page
    await expect(page.get_by_role("tab", name="Console")).to_have_attribute("aria-selected", "true")
    await expect(page.get_by_label("Console output")).to_be_visible()
    await expect(page.get_by_label("Console output")).to_contain_text("guest console output")
    await view.check(context="console attached before changing tabs")
    await view.capture(name="vm-console-before-sessions", target=page.locator("#app"))

    await page.get_by_role("tab", name="Sessions").click()
    await expect(page.get_by_role("tab", name="Sessions")).to_have_attribute("aria-selected", "true")
    await expect(page.get_by_role("button", name="New session", exact=True)).to_be_visible()
    await view.check(context="after changing from VM console to Sessions")
    await view.capture(name="vm-console-to-sessions", target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_pod_environment_hides_vm_console(view: VisualPage, app: AgentplaneFixture) -> None:
    """A Pod Environment has no Console tab, including when a link requests the VM-only tab."""
    await app.mount_app("/environments/ready-environment?tab=console")
    page = view.page
    await expect(
        page.locator(".agentplane-topbar-title").get_by_role("button", name="Environment status: Ready")
    ).to_be_visible()
    await expect(page.get_by_role("tab", name="Sessions")).to_have_attribute("aria-selected", "true")
    await expect(page.get_by_role("tab", name="Console")).to_have_count(0)
    await expect(page.get_by_label("Console output")).to_have_count(0)
    await view.check(context="Pod Environment opened without the VM console")
    await view.capture(target=page.get_by_role("tablist"))


async def test_waiting_session_follows_live_projection_and_survives_return(
    view: VisualPage, app: AgentplaneFixture
) -> None:
    """A waiting Session follows its History projection; the Environment table lists it on return."""
    await app.queue_create_response()
    await app.mount_app("/environments/ready-environment?tab=sessions")
    page = view.page
    await page.get_by_role("button", name="New session", exact=True).click()
    await page.get_by_role("button", name="Create session").click()
    pending = page.get_by_role("status").filter(has_text="Session creation")
    await expect(pending).to_contain_text("Waiting for the placement owner")
    match = re.search(r"Session ([0-9a-f-]{36})", await pending.inner_text())
    assert match is not None
    session_id = match.group(1)

    await app.project_queued_session()
    await expect(page).to_have_url(re.compile(re.escape(session_id)))
    sidebar_session = page.locator(".agentplane-sidebar-list-row-name").filter(has_text="Waiting Session")
    await expect(sidebar_session).to_be_visible()

    await page.locator("a.agentplane-sidebar-list-group-link").filter(has_text="ready-environment").click()
    await page.get_by_role("tab", name="Sessions").click()
    row = page.get_by_role("row", name=re.compile("Waiting Session"))
    await expect(row).to_be_visible()
    await expect(page.locator(".agentplane-sidebar-list-row-name").filter(has_text="Waiting Session")).to_be_visible()
    await view.check(context="accepted Session projected and listed after returning to its Environment")
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_session_view_recorder_in_sidebar_footer(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    await _open_phone_navigation(page)
    sidebar = page.get_by_role("navigation")
    debug = sidebar.locator(".agentplane-sidebar-footer").get_by_role("button", name="Session view recorder")
    await expect(debug).to_be_visible()
    await debug.click()
    await expect(page.get_by_role("menuitem", name="Start recording")).to_be_visible()
    await view.capture(target=page.locator("#app"))


async def test_session_view_recording_contains_session_scope_layouts(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.LONG_STANDALONE_REASONING)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    history = page.get_by_role("region", name="Session history", exact=True)
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await page.get_by_role("button", name="Session view recorder", exact=True).click()
    await page.get_by_role("menuitem", name="Start recording", exact=True).click()
    await page.locator(".agentplane-sidebar-list-row-name", has_text="Running session").click()
    await expect(page.get_by_role("textbox", name="Session name", exact=True)).to_have_value("Running session")
    await expect(history).to_have_attribute("data-layout-settled", "true")
    # Make a real scroll correction necessary; compact histories need no scroll write.
    await _open_standalone_reasoning(page)
    await expect(history).to_have_attribute("data-layout-settled", "true")
    assert await history.evaluate("area => area.scrollHeight > area.clientHeight && area.scrollTop > 0")
    await page.get_by_role("button", name="Session view recorder (recording)", exact=True).click()
    async with page.expect_download() as downloaded:
        await page.get_by_role("menuitem", name="Stop and download recording", exact=True).click()
    download = await downloaded.value
    assert download.suggested_filename.startswith("agentplane-session-view-recording-")
    path = await download.path()
    assert path is not None
    recording = json.loads(path.read_text())
    assert recording["version"] == 4
    layouts = recording["layouts"]
    assert {entry["layout"]["scopeId"] for entry in layouts} == {IDLE_SESSION, RUNNING_SESSION}
    assert len({entry["layout"]["viewId"] for entry in layouts}) == 2
    assert any(entry["phase"] == "frame" for entry in layouts)
    assert any(entry["phase"] == "virtual-change" for entry in layouts)
    assert any(entry["phase"] == "scroll-after" and entry["reason"] == "follow-committed-layout" for entry in layouts)
    populated = [entry["layout"] for entry in layouts if entry["layout"]["mountedRows"]]
    assert populated
    assert all(layout["viewport"]["height"] > 0 for layout in populated)
    assert any(layout["virtualRows"] and layout["plannedRows"] for layout in populated)
    assert "List the repository files." not in json.dumps(recording)
    await expect(page.get_by_role("button", name="Session view recorder", exact=True)).to_be_visible()
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_system_status_page(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    """The System page shows each component's health, then each service's own tables under its name; History's
    dropped migrations watch keeps its last status as Last seen."""
    await app.age_outage(10000)
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _open_phone_navigation(page)
    await page.get_by_role("button", name="System status").click()
    sampler = page.get_by_role("region", name="Sampler")
    await expect(sampler).to_contain_text("1.5 KiB on disk")
    await expect(sampler.get_by_role("table", name="Sampler background migrations")).to_contain_text("running_rewrite")
    await expect(sampler.get_by_text("Selected batch finished")).to_be_visible()
    history = page.get_by_role("region", name="History Service")
    await expect(history.get_by_role("table", name="History background migrations")).to_contain_text("running_backfill")
    await expect(history.get_by_text("Last seen 10 s ago")).to_be_visible()
    await expect(sampler.get_by_text(re.compile("Last seen"))).to_have_count(0)
    rows = page.locator(".agentplane-system-status-table > tbody > tr")
    healthy = rows.filter(has_text=re.compile("Sampler"))
    down = rows.filter(has_text=re.compile("History Service"))
    await expect(healthy.get_by_text("ok", exact=True)).to_be_visible()
    await expect(down.get_by_text("down", exact=True)).to_be_visible()
    await expect(down).to_contain_text("UNAVAILABLE: connection refused")
    if viewport.width <= 560:
        await expect(down).to_have_css("display", "grid")
        table = page.locator(".agentplane-system-status-table")
        assert await table.evaluate("element => element.scrollWidth <= element.clientWidth")
    await wait_for_stable(page)
    await view.capture(target=page.locator("#app"))


@MOBILE_ONLY
async def test_system_status_waiting(view: VisualPage, app: AgentplaneFixture) -> None:
    """Health checks that have not answered stand in as a skeleton, named for them once the wait is past the grace."""
    await app.set_flag(Flag.HEALTH_CHECKS_WAITING)
    await app.age_outage(10000)
    await app.mount_app("/system")
    page = view.page
    await expect(page.get_by_role("status", name="Waiting for Health checks")).to_contain_text(
        "Waiting for Health checks · 10 s"
    )
    await wait_for_stable(page)
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_new_version_notice(view: VisualPage, app: AgentplaneFixture) -> None:
    """A tab returning to the foreground after a rollout offers a reload under the topbar."""
    await app.serve_new_build()
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await page.evaluate("() => document.dispatchEvent(new Event('visibilitychange'))")
    notice = page.get_by_role("region", name="New version")
    await expect(notice.get_by_role("button", name="Reload")).to_be_visible()
    await wait_for_stable(page)
    await view.capture()


async def open_phone_drawer(view: VisualPage, app: AgentplaneFixture) -> Page:
    """Mount the session list and open its navigation drawer."""
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await page.get_by_role("button", name="Toggle navigation").click()
    await expect(page.locator(".agentplane-sidebar-open")).to_be_visible()
    return page


@pytest.mark.parametrize("viewport", [SMALL_MOBILE, MOBILE_TOUCH], ids=["small-mobile", "mobile-touch"])
async def test_mobile_navigation_toggle_same_spot(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    initial_url = page.url
    toggle = page.get_by_role("button", name="Toggle navigation")
    box = await toggle.bounding_box()
    assert box is not None
    x, y = box["x"] + box["width"] / 2, box["y"] + box["height"] / 2
    await page.mouse.click(x, y)
    drawer = page.locator(".agentplane-sidebar-open")
    await expect(drawer).to_be_visible()
    new_session = drawer.get_by_role("button", name="New session (via Environments)")
    new_box = await new_session.bounding_box()
    assert page.viewport_size is not None
    assert new_box is not None
    assert new_box["x"] > page.viewport_size["width"] / 2
    await view.capture()
    await page.mouse.click(x, y)
    await expect(drawer).to_have_count(0)
    assert page.url == initial_url


@MOBILE_ONLY
async def test_mobile_navigation_drawer_sessions_phone_drawer(view: VisualPage, app: AgentplaneFixture) -> None:
    page = await open_phone_drawer(view, app)
    drawer = page.locator(".agentplane-sidebar-open")
    group_names = drawer.locator("a.agentplane-sidebar-list-group-link .agentplane-sidebar-list-group-name")
    await expect(group_names.first).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_mobile_navigation_drawer_sessions_failed_turn_phone_drawer(
    view: VisualPage, app: AgentplaneFixture
) -> None:
    await app.failed_turn(after_content=False)
    page = await open_phone_drawer(view, app)
    await expect(page.locator('.agentplane-session-status-indicator[data-status="turn_error"]').first).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_mobile_navigation_drawer_sessions_provisioning_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.ADD_PROVISIONING_ENVIRONMENT)
    page = await open_phone_drawer(view, app)
    await expect(page.locator('.agentplane-sidebar-open a[href="#/environments/test-provisioning"]')).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_mobile_navigation_drawer_sessions_disconnected_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.SESSION_STREAM_DROPPED)
    await app.set_flag(Flag.NOTIFICATION_STREAM_DROPPED)
    await app.age_outage(10000)
    page = await open_phone_drawer(view, app)
    await expect(page.locator('[data-connection="degraded"]').first).to_be_visible()
    await _expect_notice_badges(page, stale=True)
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_mobile_drawer_covers_session_controls(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.LONG_STANDALONE_REASONING)
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    await _open_standalone_reasoning(page)
    history = page.locator("[aria-label='Session history']")
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await history.evaluate("element => { element.scrollTop = element.scrollHeight / 2; }")
    await wait_for_stable(page)
    await page.get_by_role("button", name="Toggle navigation").click()
    drawer = page.locator(".agentplane-sidebar-open")
    await expect(drawer).to_be_visible()
    # A sticky disclosure heading (z=100) or Jump to latest (z=101) in the main
    # column must never punch through the drawer's lower numeric z-index.
    assert await page.evaluate(
        "() => {\n            const drawer = document.querySelector('.agentplane-sidebar-open');\n            const main = document.querySelector('.agentplane-shell-main');\n            if (!drawer || !main) return false;\n            return getComputedStyle(main).zIndex === '0' &&\n                getComputedStyle(drawer).zIndex === '30' &&\n                document.elementFromPoint(innerWidth / 2, innerHeight / 2)?.closest('.agentplane-sidebar') === drawer;\n        }"
    )
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_mobile_drawer_covers_jump_to_latest(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.STREAMING_INTERLEAVED)
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector("[aria-label='Session history'][data-layout-settled='true']", state="attached")
    await view.check(context="fixture ready")
    page = view.page
    history = page.locator("[aria-label='Session history']")
    await expect(history).to_have_attribute("data-layout-settled", "true")
    # The fixture's folded run is short; open it to create real scroll distance
    # before the reader leaves the bottom of this still-running session.
    await history.locator(".ui-disclosure-summary").filter(has_text="32 tool calls").first.click()
    await history.hover()
    await page.mouse.wheel(0, -2500)
    jump = page.get_by_role("button", name="Jump to latest")
    await expect(jump).to_be_visible()
    point = await jump.bounding_box()
    assert point is not None
    await page.get_by_role("button", name="Toggle navigation").click()
    await expect(page.locator(".agentplane-sidebar-open")).to_be_visible()
    await _expect_notice_badges(page, stale=False)
    # Probe where the actual high-z floating button was painted, not an arbitrary
    # uncovered patch of the drawer.
    assert await page.evaluate(
        "point => {\n            const top = document.elementFromPoint(point.x + point.width / 2, point.y + point.height / 2);\n            return top?.closest('.agentplane-sidebar-open') === document.querySelector('.agentplane-sidebar-open');\n        }",
        point,
    )
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_disconnected_sessions_tooltip(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.SESSION_STREAM_DROPPED)
    await app.age_outage(10000)
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    indicator = page.locator('[data-connection][aria-label*="reconnecting"]')
    # The spinner sits out of the topbar's flow, beside the actions rather than over them.
    spinner_box = await indicator.bounding_box()
    actions_box = await page.locator(".agentplane-topbar-actions").bounding_box()
    assert spinner_box is not None
    assert actions_box is not None
    assert spinner_box["x"] + spinner_box["width"] <= actions_box["x"]
    await indicator.focus()
    tooltip = page.get_by_text(re.compile("Sessions: reconnecting since"))
    await expect(tooltip).to_be_visible()
    assert (await tooltip.inner_text()).count("the harness dropped this stream") == 1
    await view.capture()


async def capture_paused_claude_harness_picker(view: VisualPage, app: AgentplaneFixture, route: str) -> None:
    """With Claude paused, the harness picker defaults to Codex and offers Claude disabled."""
    await app.set_flag(Flag.CLAUDE_PAUSED)
    await app.mount_app(route)
    await view.page.wait_for_selector('[role="option"][data-combobox-disabled]', state="attached")
    await view.check(context="fixture ready")
    page = view.page
    await page.get_by_role("button", name="New session", exact=True).click()
    harness = page.get_by_role("combobox", name="Harness")
    await expect(harness).to_have_value("Codex")
    await harness.click()
    await expect(page.locator('[role="option"][data-combobox-disabled]')).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


async def test_paused_claude_in_environment_details(view: VisualPage, app: AgentplaneFixture) -> None:
    await capture_paused_claude_harness_picker(view, app, "/environments/ready-environment")


async def _expect_matching_composer_controls(page: Page) -> None:
    sizes = []
    for label in ("Drafts", "Interrupt", "Send"):
        button = page.get_by_role("button", name=re.compile(f"^{label}\\b"))
        box = await button.bounding_box()
        assert box is not None
        sizes.extend([round(box["width"]), round(box["height"])])
    assert len(set(sizes)) == 1, sizes


@pytest.mark.parametrize("viewport", [SMALL_MOBILE], ids=["small-mobile"])
async def test_phone_composer_controls_fit(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    await _assert_phone_composer_layout(page)
    await _expect_matching_composer_controls(page)
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_composer_more_menu(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    await page.get_by_role("button", name="More", exact=True).click()
    await expect(page.get_by_role("menuitem", name="Debug history")).to_be_visible()
    await expect(page.get_by_role("menuitem", name="Session traces Grafana")).to_be_visible()
    await expect(page.get_by_role("menu")).to_be_visible()
    await expect(page.locator('[data-session-anchor="34"]')).to_be_attached()
    await view.capture()


@MOBILE_ONLY
async def test_uid_only_environment_menu_before_inventory(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.CENTRAL_SAMPLER_ENABLED)
    await app.set_flag(Flag.INVENTORY_WAITING)
    await app.central_sampler_on_environment(IDLE_SESSION, _READY_ENVIRONMENT["name"])
    await app.mount_session(IDLE_SESSION)
    await view.page.get_by_role("button", name="More", exact=True).click()
    menu = view.page.get_by_role("menu")
    await expect(menu.get_by_text(f"Environment: {_READY_ENVIRONMENT['uid']}", exact=True)).to_be_visible()
    await view.capture(target=menu)


@DESKTOP_AND_MOBILE
async def test_long_session_name_environment_label(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    """A phone's topbar gives a long session name the row and drops the Environment label, which the More
    menu still lists; a desktop topbar has room for both."""
    await app.name_session(
        IDLE_SESSION, "Idle session whose long name leaves its Environment no room in a phone topbar"
    )
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    label = page.locator(".agentplane-session-heading-environment")
    if viewport.width <= 560:
        await expect(label).not_to_be_in_viewport()
    else:
        await expect(label).to_be_in_viewport()
    await view.capture("topbar", target=page.locator(".agentplane-topbar"))
    await page.get_by_role("button", name="More", exact=True).click()
    await expect(page.get_by_role("menu")).to_contain_text("Environment: ready-environment")
    await view.capture()


async def test_authored_inbox_badge(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app("/threads")
    page = view.page
    sidebar = page.get_by_role("navigation")
    badge = sidebar.get_by_role("button", name=re.compile("Open inbox:"))
    await badge.click()
    drawer = page.get_by_role("dialog", name=re.compile("Notifications"))
    await expect(drawer.get_by_text(f"Session {IDLE_SESSION}")).to_be_visible()
    await expect(drawer.get_by_text("Entries after acknowledgement · 5 not acknowledged")).to_be_visible()
    await app.publish(Flag.NOTIFICATION_EXTRA_ENTRY)
    await expect(drawer.get_by_text("Entries after acknowledgement · 6 not acknowledged")).to_be_visible()
    await view.capture(name="linked-inbox")
    await page.keyboard.press("Escape")
    await expect(drawer).to_be_hidden()
    await expect(page).to_have_url(re.compile("/threads$"))
    await expect(badge).to_have_text("6")
    await expect(sidebar.get_by_role("img", name="Unread changes")).to_be_visible()
    # The status mark beside the inbox badge opens the conversation itself.
    row = sidebar.locator(".agentplane-sidebar-list-row").filter(has_text="public-coder")
    await row.locator(".agentplane-session-status-mark").click(position={"x": 4, "y": 5})
    await expect(page).to_have_url(re.compile("/threads/demo$"))


async def test_authored_unread_and_title(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app("/threads")
    page = view.page
    sidebar = page.get_by_role("navigation")
    unread = sidebar.get_by_role("img", name="Unread changes")
    await expect(unread).to_be_visible()
    await expect(sidebar.get_by_role("img", name="Previous session archived")).to_be_visible()
    await expect(sidebar.get_by_role("img", name="No confirmed session link")).to_have_count(1)
    starts = await sidebar.locator(".agentplane-sidebar-list-row-name:visible").evaluate_all(
        "rows => rows.map(row => row.getBoundingClientRect().left)"
    )
    assert len(starts) == 3
    assert len(set(starts)) == 1
    counts = page.locator(".agentplane-session-status-indicator .agentplane-sidebar-list-row-notices")
    await expect(counts).to_have_text(["5", "5"])
    await expect(counts.first).to_have_attribute("aria-label", re.compile("2 notifications queued"))
    await view.capture(name="unread-thread", target=sidebar)
    await sidebar.get_by_role("link", name=re.compile("public-coder")).click()
    await expect(unread).to_have_count(0)
    await expect(counts).to_have_text(["5", "5"])
    await app.publish(Flag.NOTIFICATION_EXTRA_ENTRY)
    await expect(counts).to_have_text(["6", "6"])
    title = page.get_by_role("textbox", name="Thread name", exact=True)
    await title.fill("WAL investigation")
    await title.press("Enter")
    await expect(sidebar.get_by_role("link", name=re.compile("WAL investigation"))).to_be_visible()
    await expect(unread).to_have_count(0)
    await title.fill("Discard this change")
    await title.press("Escape")
    await expect(title).to_have_value("WAL investigation")
    await view.capture(name="named-thread")


@pytest.mark.parametrize("attached", [False, True], ids=["standalone", "closed-session"])
async def test_authored_close_without_open_session(view: VisualPage, app: AgentplaneFixture, attached: bool) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.set_flag(Flag.CLOSED_SESSION)
    await app.mount_app(f"/threads/demo?session={IDLE_SESSION}" if attached else "/threads/standalone")
    page = view.page
    if attached:
        await expect(page.get_by_role("link", name="Inspect Session")).to_be_visible()
    await page.get_by_role("button", name="Thread actions").click()
    await page.get_by_role("menuitem", name="Close Thread").click()
    await expect(page.get_by_role("button", name="Reopen Thread", exact=True)).to_be_visible()
    await expect(page.get_by_role("dialog")).to_have_count(0)


async def test_authored_close(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app(f"/threads/demo?session={IDLE_SESSION}")
    page = view.page
    sidebar = page.get_by_role("navigation")
    row = sidebar.get_by_role("link", name=re.compile("public-coder"))
    editor = page.get_by_role("textbox", name="Message", exact=True)
    await expect(row).to_be_visible()
    await editor.fill("Still drafting")
    close = sidebar.get_by_role("button", name=re.compile("Close Thread: public-coder"))
    await expect(close).to_have_css("opacity", "0")
    await view.capture(name="thread-row-rest")
    await row.hover()
    await expect(close).to_have_css("opacity", "1")
    await view.capture(name="thread-row-hover")
    await close.click()
    await page.get_by_role("button", name="Cancel", exact=True).click()
    await expect(page).to_have_url(re.compile(rf"/threads/demo\?session={IDLE_SESSION}$"))
    await page.get_by_role("button", name="Thread actions").click()
    await expect(page.get_by_role("menuitem", name="Close Thread")).to_be_visible()
    await view.capture(name="thread-title-menu")
    await page.get_by_role("menuitem", name="Close Thread").click()
    dialog = page.get_by_role("dialog", name="Close Thread?")
    await expect(dialog).to_be_visible()
    await view.capture(name="close-thread")
    await dialog.get_by_role("button", name="Close Thread").click()
    await expect(row).to_have_count(0)
    await expect(editor).to_have_count(0)
    await expect(page.get_by_role("button", name="Edit", exact=True)).to_have_count(0)
    await expect(page.get_by_role("button", name="Edited · v2")).to_be_visible()
    await sidebar.get_by_role("switch", name="Show closed").check()
    await expect(row).to_contain_text("Closed")
    await row.hover()
    await view.capture(name="closed-thread")
    await sidebar.get_by_role("button", name="Reopen Thread").click()
    await expect(editor).to_have_value("Still drafting")
    await expect(row).not_to_contain_text("Closed")


async def test_authored_scroll_older(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.set_flag(Flag.MANY_SESSIONS)
    await app.mount_app("/threads")
    page = view.page
    times = page.get_by_role("navigation").locator("time")
    await expect(times.first).to_be_visible()
    while (loaded := await times.count()) < 45:
        await times.last.scroll_into_view_if_needed()
        await expect(times.nth(loaded)).to_be_attached()
    await expect(page.get_by_role("link", name=re.compile("discussion-42"))).to_have_count(2)
    await view.capture(name="thread-scroll-older")


async def test_authored_read_retry(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.set_flag(Flag.READ_POSITION_OUTAGE)
    await app.mount_app(f"/threads/demo?session={IDLE_SESSION}")
    await app.age_outage(500)  # Advance the shared progress clock past the spinner grace period.
    pending = view.page.get_by_role("status", name=re.compile("Mark Thread demo read"))
    await expect(pending.first).to_be_visible()
    await view.capture(name="thread-read-pending")
    await app.set_flag(Flag.READ_POSITION_OUTAGE, False)
    await expect(view.page.get_by_role("img", name="Unread changes")).to_have_count(0)
    await expect(pending).to_have_count(0)


async def test_authored_read_refusal(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.set_flag(Flag.READ_POSITION_DENIED)
    await app.mount_app(f"/threads/demo?session={IDLE_SESSION}")
    await expect(view.page.get_by_text(re.compile("Could not mark read:.*denied")).first).to_be_visible()
    await expect(view.page.get_by_role("img", name="Unread changes")).to_be_visible()
    await view.capture(name="thread-read-refused")


async def test_authored_live_reorder(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.other_thread_reply("")
    await app.mount_app(f"/threads/demo?session={IDLE_SESSION}")
    page = view.page
    rows = (
        page.get_by_role("navigation").get_by_role("tabpanel", name="Threads").locator(".agentplane-sidebar-list-row")
    )
    await expect(rows).to_have_count(2)
    await expect(rows.first).to_contain_text("public-coder")
    editor = page.get_by_role("textbox", name="Message", exact=True)
    await editor.fill("Check the checkpoint times too.")
    await app.other_thread_reply("Review complete.")
    await expect(rows.first).to_contain_text("Review complete.")
    await expect(rows.first.get_by_role("img", name="Unread changes")).to_be_visible()
    await expect(rows.last).to_contain_text("public-coder")
    await expect(editor).to_have_value("Check the checkpoint times too.")
    await view.capture(name="live-thread-reorder")


async def test_authored_sidebar(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.set_flag(Flag.CENTRAL_SAMPLER_ENABLED)
    await app.seed_read_thread()  # Opening the Thread would otherwise clear its unread badge mid-capture.
    await app.mount_app("/")
    page = view.page
    sidebar = page.get_by_role("navigation")
    rows = sidebar.locator(".agentplane-sidebar-list-row")
    public_coder = rows.filter(has_text="public-coder")
    await sidebar.get_by_role("link", name=re.compile("public-coder")).click()
    await expect(page).to_have_url(re.compile("/threads/demo$"))
    await expect(public_coder).to_contain_class("current")
    await expect(sidebar.locator("strong").filter(has_text="database restart")).to_be_visible()
    await expect(public_coder.locator(".agentplane-session-status-indicator")).to_be_visible()
    await page.mouse.move(0, 0)  # Keep the hover-only Archive action out of the capture.
    await view.capture(name="thread-sidebar", target=sidebar)
    await sidebar.get_by_role("button", name="New thread", exact=True).click()
    await page.get_by_role("dialog").get_by_role("button", name="ready-environment", exact=True).click()
    checkbox = page.get_by_role("checkbox", name="Also create a Thread")
    await expect(checkbox).to_be_checked()
    await sidebar.get_by_role("tab", name=re.compile(r"Sessions · \d+ running")).click()
    await view.capture(name="session-sidebar", target=sidebar)
    await sidebar.get_by_role("button", name="New session", exact=True).click()
    await page.get_by_role("dialog").get_by_role("button", name="ready-environment", exact=True).click()
    await expect(checkbox).not_to_be_checked()

    # Both tabs open the item even at the padded left edge of the highlighted row.
    idle = rows.filter(has_text="Idle session")
    await idle.click(position={"x": 3, "y": 8})
    await expect(page).to_have_url(re.compile(f"/sessions/{IDLE_SESSION}$"))
    # The URL can change before the sidebar applies the route and selects Sessions.
    await expect(idle).to_contain_class("current")
    await sidebar.get_by_role("tab", name="Threads").click()
    await public_coder.click(position={"x": 3, "y": 8})
    await expect(page).to_have_url(re.compile("/threads/demo$"))
    await expect(public_coder).to_contain_class("current")


async def test_authored_launch(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.set_flag(Flag.CENTRAL_SAMPLER_ENABLED)
    await app.mount_app("/environments/ready-environment")
    page = view.page
    await page.get_by_role("button", name="New session", exact=True).click()
    await page.get_by_role("combobox", name="Harness", exact=True).click()
    await page.get_by_role("option", name="Central sampler").click()
    checkbox = page.get_by_role("checkbox", name="Also create a Thread")
    await expect(checkbox).to_be_checked()
    await view.capture(target=page.get_by_role("group", name="New session", exact=True))
    await checkbox.uncheck()
    await expect(checkbox).not_to_be_checked()


async def test_authored_direct_thread_inspect(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app("/threads/demo")
    page = view.page
    inspect = page.get_by_role("link", name="Inspect Session")
    await expect(inspect).to_have_attribute("href", re.compile(f"/sessions/{IDLE_SESSION}$"))
    await expect(page.locator(".agentplane-topbar .agentplane-sidebar-list-row-notices")).to_have_text("5")
    await view.capture(target=page.locator(".agentplane-topbar"))
    await inspect.click()
    await expect(page.get_by_role("link", name="Back to Thread")).to_be_visible()


async def test_authored_inspector(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    direct = page.get_by_role("checkbox", name="Send directly to Session")
    editor = page.get_by_role("textbox", name="Message")
    await expect(direct).to_be_visible()
    await expect(page.get_by_role("button", name="More", exact=True)).to_be_visible()
    await expect(editor).to_have_count(0)
    await expect(page.get_by_role("button", name="Send", exact=True)).to_have_count(0)
    await view.capture(name="authored-inspector")
    await direct.check()
    await editor.fill("This message goes directly to the Session.")
    await expect(page.get_by_role("button", name="Send", exact=True)).to_be_enabled()
    await view.capture(name="authored-direct")
    await page.get_by_role("link", name="Back to Thread").click()
    await page.get_by_role("link", name="Inspect Session").click()
    await expect(direct).not_to_be_checked()
    await expect(editor).to_have_count(0)


async def test_authored_messenger(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app("/")
    page = view.page
    sidebar = page.get_by_role("navigation")
    await sidebar.get_by_role("tab", name="Sessions").click()
    await sidebar.get_by_text("Idle session", exact=True).click()
    await expect(page).to_have_url(re.compile(f"/sessions/{IDLE_SESSION}$"))
    await page.get_by_role("link", name="Back to Thread").click()
    await expect(sidebar.get_by_role("tab", name="Threads")).to_have_attribute("aria-selected", "true")
    await expect(page.get_by_role("link", name="Inspect Session")).to_have_attribute(
        "href", re.compile(f"/sessions/{IDLE_SESSION}$")
    )
    await expect(
        page.locator(".agentplane-shell-main-content").get_by_text("The spike starts", exact=False)
    ).to_be_visible()
    await expect(page.get_by_role("button", name="Interrupt")).to_be_disabled()
    await expect(page.locator("strong").filter(has_text="two days")).to_be_visible()
    await view.capture(name="authored-messenger")
    await page.get_by_role("button", name="Edited · v2").click()
    await expect(page.get_by_text("Compare the last day of WAL growth.")).to_be_visible()
    await view.capture(name="authored-revision")
    await page.keyboard.press("Escape")
    await page.get_by_text("Compare the last", exact=False).hover()
    await page.get_by_role("button", name="Edit", exact=True).click()
    await expect(page.get_by_label("Message", exact=True)).to_have_value("Compare the last **two days** of WAL growth.")
    await view.capture(name="authored-edit")
    await page.evaluate("location.hash = '/threads'")
    await expect(page.locator(".agentplane-shell-main-content").get_by_text("public-coder · demo")).to_be_visible()
    await view.capture(name="authored-index")


@pytest.mark.parametrize("viewport", [MOBILE_TOUCH], ids=["mobile-touch"])
async def test_authored_tap_to_edit(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app(f"/threads/demo?session={IDLE_SESSION}")
    page = view.page
    pencil = page.get_by_role("button", name="Edit", exact=True)
    await expect(pencil).to_have_css("opacity", "0")
    await page.get_by_text("Compare the last", exact=False).tap()
    await expect(pencil).to_have_css("opacity", "1")
    await view.capture()
    await pencil.tap()
    await expect(page.get_by_label("Message", exact=True)).to_have_value("Compare the last **two days** of WAL growth.")


@DESKTOP_AND_MOBILE
async def test_authored_running(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app(f"/threads/demo?session={RUNNING_SESSION}")
    page = view.page
    await expect(page.get_by_role("button", name="Interrupt")).to_be_enabled()
    await page.get_by_label("Message", exact=True).fill("Can you also compare the checkpoint times?")
    await expect(page.get_by_role("button", name="Send", exact=True)).to_be_enabled()
    await _expect_matching_composer_controls(page)
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_authored_drafts(view: VisualPage, app: AgentplaneFixture) -> None:
    page = view.page
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app(f"/threads/demo?session={IDLE_SESSION}")
    editor = page.get_by_role("textbox", name="Message", exact=True)
    drafts = page.get_by_role("button", name=re.compile("^Drafts"))
    pencil = page.get_by_role("img", name="Unsent draft").first
    await editor.fill("Which writers were active during the restart?")
    await expect(pencil).to_have_count(0)
    await drafts.click()
    await page.get_by_role("menuitem", name="+ New draft").click()
    await expect(pencil).to_be_visible()
    await editor.fill("Check the checkpoint times too.")
    await expect(drafts).to_have_accessible_name("Drafts (1)")
    await drafts.click()
    saved = page.get_by_role("menuitem", name=re.compile("Which writers"))
    await expect(saved).to_be_visible()
    await view.capture()
    await saved.click()
    await app.mount_app(f"/threads/another?session={IDLE_SESSION}")
    await expect(editor).to_have_value("")
    if await page.get_by_role("navigation").is_visible():
        await expect(page.get_by_role("navigation").get_by_role("img", name="Unsent draft")).to_be_visible()
    await editor.fill("A separate investigation")
    await app.mount_app(f"/threads/demo?session={RUNNING_SESSION}")
    await expect(editor).to_have_value("Which writers were active during the restart?")
    await page.reload()
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app("/threads/another")
    await expect(editor).to_have_value("A separate investigation")
    await app.mount_app("/threads/demo")
    await expect(editor).to_have_value("Which writers were active during the restart?")


async def test_authored_retry(view: VisualPage, app: AgentplaneFixture) -> None:
    page = view.page
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app("/threads/demo")
    editor = page.get_by_role("textbox", name="Message", exact=True)
    await editor.fill("Check the checkpoint times.")
    send = page.get_by_role("button", name="Send", exact=True)
    await expect(send).to_be_enabled()
    ready = await send.bounding_box()
    assert ready is not None
    await page.evaluate("Object.defineProperty(navigator, 'onLine', {value: false, configurable: true})")
    await editor.press("Enter")
    await expect(page.get_by_text("Could not post message", exact=False)).to_be_visible()
    await expect(page.get_by_role("button", name=re.compile("Draft sync unavailable"))).to_be_visible()
    await expect(editor).to_have_value("Check the checkpoint times.")
    await view.capture()
    await page.evaluate("delete navigator.onLine; window.dispatchEvent(new Event('online'))")
    await app.hold_posts(True)
    await editor.press("Enter")
    await expect(send).to_be_disabled()
    pending = await send.bounding_box()
    assert pending is not None
    assert pending["y"] == ready["y"]
    await page.evaluate("location.hash = '/threads'")
    await page.locator(".agentplane-shell-main-content").get_by_role("link", name="public-coder · demo").click()
    await expect(editor).to_have_value("Check the checkpoint times.")
    await expect(send).to_be_disabled()
    await editor.fill("Compare them to last week.")
    await app.hold_posts(False)
    await expect(send).to_be_enabled()
    first, retry = await app.post_keys()
    assert first
    assert retry == first
    await expect(editor).to_have_value("Compare them to last week.")
    await page.evaluate("location.hash = '/threads'")
    await page.locator(".agentplane-shell-main-content").get_by_role("link", name="public-coder · demo").click()
    await expect(editor).to_have_value("Compare them to last week.")
    await expect(page.get_by_role("button", name=re.compile("^Drafts"))).to_have_accessible_name("Drafts")
    await editor.press("Enter")
    await expect(editor).to_have_value("")
    assert (await app.post_keys())[-1] != first


async def test_authored_follow(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.AUTHORED_THREADS)
    await app.mount_app(f"/threads/demo?session={IDLE_SESSION}")
    page = view.page
    history = page.get_by_role("region", name="Thread messages")
    composer = page.get_by_label("Message", exact=True)
    draft = "\n\n".join(f"Observation {n}" for n in range(32))
    await composer.fill(draft)
    await composer.press("Shift+Enter")
    await expect(composer).to_have_value(draft + "\n")
    await composer.press("Enter")
    await expect(composer).to_have_value("")
    await expect(history.get_by_text("Observation 31", exact=False)).to_be_in_viewport()
    await history.hover()
    await page.mouse.wheel(0, -2000)
    first = history.get_by_text("Compare the last", exact=False)
    await expect(first).to_be_in_viewport()
    await composer.fill("One more observation")
    await composer.press("Enter")
    await expect(composer).to_have_value("")
    await expect(first).to_be_in_viewport()
    await view.capture()
    await history.get_by_role("button", name="Jump to latest").click()
    await expect(history.get_by_text("One more observation")).to_be_in_viewport()


if __name__ == "__main__":
    pytest_bazel.main()
