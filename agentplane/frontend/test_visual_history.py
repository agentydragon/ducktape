"""Agentplane history visual behavior tests."""

import re
from typing import Literal

import pytest
import pytest_asyncio
import pytest_bazel
from playwright.async_api import Locator, Page, expect

from agentplane.frontend.testing.app import (
    IDLE_SESSION,
    RUNNING_SESSION,
    SUSPENDED_SESSION,
    UNNAMED_SESSION,
    AgentplaneFixture,
    Flag,
    Scene,
)
from agentplane.frontend.testing.visual_assertions import (
    _expand_tool_steps,
    _focus,
    _in_viewport,
    _open_debug_history,
    _open_run,
    _open_standalone_reasoning,
    _open_tool_run,
    _rollout_run,
    _rollout_start,
    _tool_steps,
)
from agentplane.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE, LINKED_REASONING, MOBILE_ONLY, routed_width
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.page_capture import wait_for_stable
from testing.frontend_visual.viewports import DESKTOP, MOBILE, MOBILE_TOUCH, Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


@pytest.mark.parametrize(
    "viewport", [Viewport(width=828, height=866, device_scale_factor=1.25)], ids=["session-switch"]
)
async def test_switching_to_short_session_keeps_history_compact(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.SHORT_SESSION_SWITCH_HISTORY)
    page = view.page

    # Measure the exact same seven rows on a different Session before seeding the target Session.
    await app.mount_session(UNNAMED_SESSION)
    warmup_history = page.get_by_role("region", name="Session history", exact=True)
    await expect(warmup_history.locator("[data-history-row-key]")).to_have_count(7)
    await expect(warmup_history).to_have_attribute("data-layout-settled", "true")
    await wait_for_stable(page)
    wide_width = round(await warmup_history.evaluate("element => element.clientWidth"))
    await warmup_history.evaluate("element => { element.style.overflowY = 'scroll'; }")
    await expect(warmup_history).to_have_attribute("data-layout-settled", "true")
    await wait_for_stable(page)
    narrow_width = round(await warmup_history.evaluate("element => element.clientWidth"))
    warmup_rows = await warmup_history.locator("[data-history-row-key]").evaluate_all(
        """rows => rows.map(row => {
          const rect = row.getBoundingClientRect();
          return { key: row.dataset.historyRowKey, height: rect.height };
        })"""
    )
    heights = {row["key"]: row["height"] for row in warmup_rows}
    assert len(heights) == 7, warmup_rows
    for key in ("lifecycle:visual-lifecycle-before", "lifecycle:visual-lifecycle-after"):
        await app.remember_history_row_height(IDLE_SESSION, wide_width, key, heights[key])
    for key, height in heights.items():
        await app.remember_history_row_height(IDLE_SESSION, narrow_width, key, height)

    await app.mount_session(RUNNING_SESSION)
    session_name = page.get_by_role("textbox", name="Session name", exact=True)
    await expect(session_name).to_have_value("Running session")
    history = page.get_by_role("region", name="Session history", exact=True)
    await expect(history).to_have_attribute("data-layout-settled", "true")
    probe = await page.evaluate_handle("() => window.startSwitchProbe()")

    target_session = page.locator(".agentplane-sidebar-list-row[role='button']").filter(
        has_text="Short session arriving"
    )
    await expect(target_session).to_be_visible()
    await target_session.click()
    await expect(session_name).to_have_value("Short session arriving")
    await expect(history.locator("[data-history-row-key]")).to_have_count(7)
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await wait_for_stable(page)

    row_keys = await history.locator("[data-history-row-key]").evaluate_all(
        "rows => rows.map(row => row.dataset.historyRowKey)"
    )
    assert set(row_keys) == set(heights), row_keys
    await view.check(context="short session after switch")
    await view.capture()

    samples = await probe.evaluate("stop => stop()")
    final = samples[-1]
    assert any(sample["rowCount"] == 0 for sample in samples), "the switched-to Session never mounted empty"
    assert final["contentHeight"] < final["clientHeight"], final
    assert final["contentHeight"] < 450, final
    transient_geometry = [
        sample
        for sample in samples
        if sample["rowCount"] == 7
        and (
            sample["rowSpan"] > 450
            or sample["scrollHeight"] > sample["clientHeight"] + 1
            or sample["historyScrollTop"] > 1
            or sample["windowScrollY"] > 1
            or sample["documentScrollTop"] > 1
        )
    ]
    assert not transient_geometry, f"short history transiently expanded or scrolled: {transient_geometry[:8]}"


@DESKTOP_AND_MOBILE
async def test_single_tool_expansion_reserves_height(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(RUNNING_SESSION)
    page = view.page
    row = page.locator('[data-session-anchor="7"]')
    following = page.locator('[data-session-anchor="10"]')
    await expect(row.locator(".ui-disclosure-summary")).to_have_count(1)
    control = row.locator(
        ".transcript-step-details > .ui-disclosure-item > .ui-disclosure-heading > .ui-disclosure-summary"
    ).first
    await expect(control).to_contain_text("git branch -d stale")
    await control.scroll_into_view_if_needed()
    # The running Session overview already shows this collapsed tool on both viewports.
    await view.check(context="collapsed tool before expansion")
    before = await row.bounding_box()
    assert before is not None
    await control.click()
    await expect(control).to_have_attribute("aria-expanded", "true")
    await expect(row.get_by_text("fatal: branch 'stale' not found.", exact=True)).to_be_visible()
    await wait_for_stable(page)
    after = await row.bounding_box()
    next_box = await following.bounding_box()
    assert after is not None
    assert next_box is not None
    assert after["height"] > before["height"]
    assert next_box["y"] >= after["y"] + after["height"] - 1
    await view.capture(name="single-tool-expanded")


@pytest.mark.parametrize(
    ("viewport", "color_scheme"),
    [(DESKTOP, "light"), (MOBILE, "light"), (DESKTOP, "dark")],
    ids=["desktop-light", "mobile-light", "desktop-dark"],
)
async def test_completed_rollout_overview(completed_rollout: VisualPage) -> None:
    await _rollout_start(completed_rollout)
    await completed_rollout.capture()


@pytest_asyncio.fixture(loop_scope="session")
async def reported_rollout(view: VisualPage, app: AgentplaneFixture) -> VisualPage:
    await app.build(Scene.REPORTED_ROLLOUT)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector("[aria-label='Session history'][data-layout-settled='true']", state="attached")
    await view.check(context="fixture ready")
    return view


async def test_reported_rollout_overview(reported_rollout: VisualPage) -> None:
    await _rollout_start(reported_rollout)
    await reported_rollout.capture()


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE_TOUCH], ids=["desktop", "mobile"])
async def test_composer_drafts(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.build(Scene.AUTOSUSPEND_COUNTDOWN)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    composer = page.get_by_role("textbox", name="Message", exact=True)
    drafts = page.get_by_role("button", name=re.compile(r"^Drafts"))
    if viewport.has_touch:
        settings = page.get_by_role("button", name=re.compile(r"^Model and effort: Harness Claude Model"))
        await expect(settings).to_be_enabled()
        await expect(page.get_by_role("combobox", name="Model", exact=True)).to_have_count(0)
    else:
        await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_enabled()
    pencils = page.get_by_role("img", name="Unsent draft", exact=True)
    await composer.fill("Compare the rollout plans, including a restart mid-deploy.")
    await expect(pencils).to_have_count(0)
    await expect(drafts).to_have_accessible_name(re.compile(r"^Drafts(?::|$)"))
    await drafts.click()
    await expect(page.get_by_role("menuitem", name=re.compile("Compare the rollout plans.*Open here"))).to_be_visible()
    await page.get_by_role("menuitem", name="+ New draft").click()
    await composer.fill("Check the staging logs before we merge.")
    await expect(pencils.first).to_be_visible()
    await expect(drafts).to_have_accessible_name("Drafts (1)")
    count = drafts.locator(".mantine-Indicator-indicator").filter(has_text="1")
    await expect(count).to_be_visible()
    assert await count.evaluate("""badge => {
        const bounds = badge.getBoundingClientRect();
        for (let parent = badge.parentElement; parent; parent = parent.parentElement) {
            const style = getComputedStyle(parent);
            const box = parent.getBoundingClientRect();
            if (style.overflowX !== 'visible' && (bounds.left < box.left || bounds.right > box.right)) return false;
            if (style.overflowY !== 'visible' && (bounds.top < box.top || bounds.bottom > box.bottom)) return false;
        }
        return true;
    }""")
    synced_box = await drafts.bounding_box()
    assert synced_box
    await view.capture("composer")

    if viewport.has_touch:
        send = page.get_by_role("button", name="Send", exact=True)
        for control in [settings, drafts, send]:
            await expect(control).to_be_in_viewport(ratio=1)
        bounds = [await control.bounding_box() for control in [settings, drafts, send]]
        field = await composer.bounding_box()
        assert field
        assert all(bounds)
        centers = [box["y"] + box["height"] / 2 for box in bounds if box]
        assert max(centers) - min(centers) <= 1
        assert all(center > field["y"] + field["height"] for center in centers)

        await settings.tap()
        dialog = page.get_by_role("dialog", name="Model and effort")
        await expect(dialog.get_by_role("combobox", name="Model", exact=True)).to_have_value("Harness Claude Model")
        effort = dialog.get_by_role("combobox", name="Reasoning effort", exact=True)
        await expect(effort).to_be_enabled()
        await view.capture("model_and_effort")
        await effort.tap()
        await expect(page.get_by_role("option", name="low", exact=True)).to_be_in_viewport(ratio=1)
        high = page.get_by_role("option", name="high", exact=True)
        await expect(high).to_be_in_viewport(ratio=1)
        await view.capture("effort_options")
        await dialog.get_by_role("button", name="Close model settings").tap()
        await expect(composer).to_have_value("Check the staging logs before we merge.")

    await drafts.click()
    await expect(page.get_by_role("menuitem", name=re.compile("Check the staging logs.*Open here"))).to_be_visible()
    await view.capture("picker")
    await page.get_by_role("menuitem", name=re.compile("Compare the rollout")).click()
    await expect(composer).to_have_value("Compare the rollout plans, including a restart mid-deploy.")
    synced_editor = await composer.bounding_box()
    assert synced_editor

    offline_status = "Draft sync unavailable · Saved on this device · waiting to sync"
    # The capture pipeline can reset browser network emulation between screenshots.
    # Pin the signal read by this fixture's draft endpoint through the captures.
    await page.evaluate("Object.defineProperty(navigator, 'onLine', {value: false, configurable: true})")
    try:
        await composer.fill("Preserve this offline edit to the rollout draft.")
        await expect(drafts).to_have_accessible_name(f"Drafts (1): {offline_status}")
        await expect(drafts).to_have_attribute("title", offline_status)
        pending_box = await drafts.bounding_box()
        assert pending_box
        assert pending_box["width"] == synced_box["width"]
        offline_editor = await composer.bounding_box()
        assert offline_editor
        assert offline_editor["y"] == pytest.approx(synced_editor["y"], abs=1)
        await view.capture("offline")
        await drafts.click()
        await expect(page.get_by_role("menu").get_by_text(offline_status, exact=True)).to_be_visible()
        await view.capture("offline_menu")
        await page.keyboard.press("Escape")
        await composer.press("Control+A")
        await composer.press("Backspace")
        await expect(composer).to_have_value("")
        await expect(page.get_by_text("Draft discarded", exact=True)).to_have_count(0)
        await expect(drafts).to_have_accessible_name(f"Drafts (1): {offline_status}")
        await view.capture("cleared")
        await composer.press("Control+Z")
        await expect(composer).to_have_value("Preserve this offline edit to the rollout draft.")
    finally:
        await page.evaluate("delete navigator.onLine; window.dispatchEvent(new Event('online'))")

    await expect(drafts).to_have_accessible_name("Drafts (1)")
    await app.mount_session(RUNNING_SESSION)
    await expect(composer).to_have_value("")
    await app.mount_session(IDLE_SESSION)
    await expect(composer).to_have_value("Preserve this offline edit to the rollout draft.")
    await expect(drafts).to_have_accessible_name("Drafts (1)")


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE], ids=["desktop", "mobile"])
async def test_composer_autosuspend_countdown(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.AUTOSUSPEND_COUNTDOWN)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector("[aria-label='Session history'][data-layout-settled='true']", state="attached")
    autosuspend = view.page.locator(
        ".agentplane-composer-autosuspend:visible, .agentplane-session-tail-autosuspend:visible"
    )
    activity = view.page.locator(
        ".agentplane-composer-model-activity:visible, .agentplane-session-tail-model-activity:visible"
    )
    await expect(autosuspend).to_be_visible()
    await expect(autosuspend).to_have_text("Environment autosuspends in ~12m")
    await expect(activity).to_be_visible()
    await expect(activity).to_contain_text("Model activity: 13 min ago · Idle")
    await view.check(context="autosuspend composer ready")
    await view.capture()


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE], ids=["desktop", "mobile"])
async def test_composer_autosuspend_busy(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.AUTOSUSPEND_BUSY)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector("[aria-label='Session history'][data-layout-settled='true']", state="attached")
    hint = view.page.locator(".agentplane-composer-autosuspend:visible, .agentplane-session-tail-autosuspend:visible")
    await expect(hint).to_have_text("Environment in active use by Session running a turn · Details")
    await expect(hint.get_by_role("link", name="Session running a turn")).to_have_attribute(
        "href", f"#/sessions/{RUNNING_SESSION}"
    )
    await view.capture()
    await hint.get_by_role("button", name="Show autosuspend blockers").click()
    details = view.page.get_by_role("dialog", name="Show autosuspend blockers")
    await expect(details).to_be_visible()
    await expect(details.get_by_role("link", name="Session running a turn", exact=True)).to_be_visible()
    await expect(details.get_by_role("link", name="Session running setup", exact=True)).to_be_visible()
    await expect(details).to_contain_text("Command being admitted")
    await view.capture(name="blockers")


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE], ids=["desktop", "mobile"])
async def test_composer_autosuspend_starting(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.AUTOSUSPEND_STARTING)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector("[aria-label='Session history'][data-layout-settled='true']", state="attached")
    hint = view.page.locator(".agentplane-composer-autosuspend:visible, .agentplane-session-tail-autosuspend:visible")
    await expect(hint).to_have_text("Autosuspend waiting: Environment starting")
    await expect(view.page.get_by_text("Continue when the Environment is ready.", exact=True)).to_be_visible()
    await view.capture()


@pytest.mark.parametrize(
    ("viewport", "color_scheme"),
    [(DESKTOP, "light"), (MOBILE, "light"), (DESKTOP, "dark")],
    ids=["desktop-light", "mobile-light", "desktop-dark"],
)
@pytest.mark.parametrize("position", ["start", "end"])
async def test_completed_rollout_run(completed_rollout: VisualPage, position: str) -> None:
    await _rollout_run(completed_rollout, position)
    await completed_rollout.capture()


@pytest.mark.parametrize("position", ["start", "end"], ids=["start", "end"])
async def test_reported_rollout_run(reported_rollout: VisualPage, position: str) -> None:
    await _rollout_run(reported_rollout, position)
    await reported_rollout.capture()


@pytest.mark.parametrize(
    ("expanded_output", "viewport"),
    [(False, DESKTOP), (False, MOBILE), (True, DESKTOP), (True, MOBILE)],
    ids=["false-desktop", "false-mobile", "true-desktop", "true-mobile"],
)
@pytest.mark.parametrize("color_scheme", ["light", "dark"])
async def test_realistic_rollout_call(completed_rollout: VisualPage, expanded_output: bool, viewport: Viewport) -> None:
    page = completed_rollout.page
    await _rollout_start(completed_rollout)
    await _open_run(page)
    call = (
        page.locator(".transcript-steps .transcript-step-details")
        .filter(has=page.locator(".transcript-step-title:text-is('Shell')"))
        .nth(1)
    )
    await call.locator(".ui-disclosure-summary").first.click()
    output = call.locator(".ui-clamped-block[data-label='Output']")
    await expect(output).to_be_attached()
    heading = call.locator(".agentplane-output-disclosure > .ui-disclosure-item > .ui-disclosure-heading")
    heading_box = await heading.bounding_box()
    card_box = await call.locator("xpath=ancestor::*[@data-open][1]").bounding_box()
    assert heading_box is not None
    assert card_box is not None
    assert heading_box["x"] >= card_box["x"] - 1
    assert heading_box["x"] + heading_box["width"] <= card_box["x"] + card_box["width"] + 1
    if expanded_output:
        await _focus(page, output)
        await output.get_by_role("button", name=re.compile("^Show all")).click()
        await expect(output).to_have_attribute("data-expanded", "true")
        history = page.get_by_role("region", name="Session history")
        run_steps = page.locator(".transcript-steps").first
        run_anchor = await run_steps.evaluate(
            "element => element.closest('[data-session-anchor]').dataset.sessionAnchor"
        )
        run_card = history.locator(f'[data-session-anchor="{run_anchor}"] > .ui-collapsible-card')
        run_heading = run_card.locator(":scope > .ui-disclosure > .ui-disclosure-item > .ui-disclosure-heading")
        call_heading = call.locator(":scope > .ui-disclosure-item > .ui-disclosure-heading")
        output_heading = call.locator(".agentplane-output-disclosure > .ui-disclosure-item > .ui-disclosure-heading")
        history_box = await history.bounding_box()
        run_box = await run_heading.bounding_box()
        call_box = await call_heading.bounding_box()
        output_box = await output_heading.bounding_box()
        assert history_box is not None
        assert run_box is not None
        assert call_box is not None
        assert output_box is not None
        output_stack_top = run_box["height"] + call_box["height"]
        await history.evaluate(
            "(element, delta) => { element.scrollTop += delta; }",
            output_box["y"] - history_box["y"] - output_stack_top + 12,
        )
        await wait_for_stable(page)
        history_box = await history.bounding_box()
        assert history_box is not None
        for heading, expected_top in (
            (run_heading, 0),
            (call_heading, run_box["height"]),
            (output_heading, output_stack_top),
        ):
            heading_box = await heading.bounding_box()
            assert heading_box is not None
            actual_top = heading_box["y"] - history_box["y"]
            assert abs(actual_top - expected_top) <= 4, (
                f"{await heading.inner_text()} at {actual_top}px; expected sticky slot at {expected_top}px"
            )
        geometry = [
            await heading.evaluate(
                """element => {
                    const bounds = element.getBoundingClientRect();
                    const control = element.querySelector('.ui-disclosure-summary');
                    const label = element.querySelector('.ui-disclosure-summary-content');
                    const chevron = element.querySelector('.mantine-Accordion-chevron');
                    const controlBounds = control.getBoundingClientRect();
                    const labelBounds = label.getBoundingClientRect();
                    return {
                        left: labelBounds.left,
                        right: chevron.getBoundingClientRect().right,
                        headingLeft: bounds.left,
                        headingRight: bounds.right,
                        headingHeight: bounds.height,
                        controlHeight: controlBounds.height,
                        labelCenterOffset: labelBounds.top + labelBounds.height / 2 - (bounds.top + bounds.height / 2),
                        size: getComputedStyle(label).fontSize
                    };
                }"""
            )
            for heading in (run_heading, call_heading, output_heading)
        ]
        assert len({item["size"] for item in geometry}) == 1, geometry
        assert max(item["right"] for item in geometry) - min(item["right"] for item in geometry) <= 1, geometry
        assert max(item["headingLeft"] for item in geometry) - min(item["headingLeft"] for item in geometry) <= 1, (
            geometry
        )
        assert max(item["headingRight"] for item in geometry) - min(item["headingRight"] for item in geometry) <= 1, (
            geometry
        )
        expected_header_height = 44 if viewport.width < 768 else 28
        assert max(item["headingHeight"] for item in geometry) - min(item["headingHeight"] for item in geometry) <= 1, (
            geometry
        )
        assert all(abs(item["headingHeight"] - expected_header_height) <= 1 for item in geometry), geometry
        assert all(abs(item["controlHeight"] - item["headingHeight"]) <= 1 for item in geometry), geometry
        assert all(abs(item["labelCenterOffset"]) <= 1 for item in geometry), geometry
        indents = [geometry[index + 1]["left"] - geometry[index]["left"] for index in range(2)]
        assert all(abs(indent - 5) <= 1 for indent in indents), indents
    else:
        await _focus(page, call.locator(".ui-clamped-block[data-label='Command']"))
    await page.mouse.move(0, 0)
    await completed_rollout.capture()
    if expanded_output:
        # The user can shorten output, close the call, and close the run from the
        # current reading position. Assert visibility before clicks can auto-scroll.
        show_less = output_heading.get_by_role("button", name="Show less Output")
        await expect(show_less).to_be_in_viewport(ratio=1)
        await show_less.click()
        await expect(output).to_have_attribute("data-expanded", "false")
        await expect(output.get_by_role("button", name=re.compile("^Show all"))).to_be_visible()
        await page.mouse.move(0, 0)
        await completed_rollout.capture(name="output_preview")
        shell_control = call_heading.get_by_role("button").first
        await expect(shell_control).to_be_in_viewport(ratio=1)
        await shell_control.click()
        await expect(shell_control).to_have_attribute("aria-expanded", "false")
        run_control = run_heading.get_by_role("button").first
        await expect(run_control).to_be_in_viewport(ratio=1)
        await run_control.click()
        await expect(run_control).to_have_attribute("aria-expanded", "false")


async def _open_discarded_recovery(page: Page) -> None:
    discarded = page.locator(".ui-disclosure-summary").filter(has_text="not retained in model context")
    await expect(discarded).to_have_count(1)
    await discarded.click()
    await expect(discarded).to_have_attribute("aria-expanded", "true")


@pytest_asyncio.fixture(loop_scope="session")
async def recovery_tools(view: VisualPage, app: AgentplaneFixture) -> VisualPage:
    await app.recovery("tools")
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    await _open_run(view.page)
    await _open_discarded_recovery(view.page)
    await _expand_tool_steps(view.page)
    tools = _tool_steps(view.page)
    # The discarded call uses DiscardedCard, not a normal StepLine.
    await expect(tools).to_have_count(3)
    await expect(view.page.get_by_text("Succeeded, then discarded from context", exact=True)).to_be_visible()
    await expect(tools.locator(".ui-disclosure-summary[aria-expanded='false']")).to_have_count(0)
    # Expansion resizes virtual rows and can still restore the reading anchor.
    # Position the screenshot only after the history's own layout work finishes.
    await expect(view.page.get_by_role("region", name="Session history")).to_have_attribute(
        "data-layout-settled", "true"
    )
    # Fixture clicks must not select a hover state when the scene subsequently scrolls.
    await view.page.mouse.move(0, 0)
    return view


@DESKTOP_AND_MOBILE
async def test_recovery_messages_open(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.recovery("messages")
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    await _open_discarded_recovery(page)
    await expect(page.get_by_text("Remember the name in the margin", exact=True)).to_be_visible()
    await expect(page.locator('[aria-label="Not retained in context"]')).to_be_visible()
    await expect(page.locator('[aria-label="Retention unknown"]')).to_be_visible()
    await expect(page.locator(".ui-disclosure-summary[aria-expanded='true']").first).to_be_visible()
    await view.capture()


async def test_recovery_quiet_open(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.recovery("quiet")
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    await _open_tool_run(page)
    tools = _tool_steps(page)
    await expect(tools).to_have_count(2)
    await expect(tools.locator(".ui-disclosure-summary[aria-expanded='false']")).to_have_count(0)
    await expect(page.locator(".transcript-step-details .ui-code-block").first).to_be_visible()
    await view.capture()


async def _debug_drawer(view: VisualPage, app: AgentplaneFixture, *, height: int) -> Locator:
    # The drawer fills the viewport height. Preserve the desktop and phone disclosure breakpoints.
    size = view.page.viewport_size
    assert size is not None
    await view.page.set_viewport_size({**size, "height": height})
    await app.mount_debug_history()
    await view.page.get_by_role("button", name="Debug history").click()
    await view.page.mouse.move(0, 0)
    return view.page.get_by_role("dialog", name="Chronological debug")


async def _expand_observation(drawer: Locator, cursor: int, kind: str, content: str) -> None:
    row = drawer.locator(f'[data-debug-observation="{cursor}"]')
    summary = row.locator(".ui-disclosure-summary")
    await expect(summary).to_have_text(f"Observation {cursor} · {kind}")
    await summary.click()
    await expect(row.locator(".ui-code-block")).to_contain_text(content)


async def _capture_debug_drawer(view: VisualPage, drawer: Locator) -> None:
    await expect(drawer.locator("[data-debug-observation]").last).to_be_in_viewport(ratio=1)
    await view.capture(target=drawer)


async def test_debug_history_latest_session_error_raw(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.failed_turn(after_content=True)
    drawer = await _debug_drawer(view, app, height=520)
    await expect(drawer.locator("[data-debug-observation]").first).to_contain_text("Observation 6 · item_started")
    await _expand_observation(drawer, 8, "turn_completed", "HTTP 429")
    await _capture_debug_drawer(view, drawer)


@MOBILE_ONLY
async def test_debug_history_latest_session_error_raw_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.failed_turn(after_content=False)
    drawer = await _debug_drawer(view, app, height=560)
    await _expand_observation(drawer, 6, "turn_completed", "HTTP 429")
    await _capture_debug_drawer(view, drawer)


@DESKTOP_AND_MOBILE
async def test_debug_history_latest_session_interleaved_raw(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.INTERLEAVED_EVENTS)
    drawer = await _debug_drawer(view, app, height=800)
    await expect(drawer.locator(".ui-disclosure-summary")).to_have_text(
        [
            "Observation 8 · item_started",
            "Observation 10 · harness_user_message_confirmed",
            "Observation 15 · item_started",
            "Observation 18 · turn_completed",
        ]
    )
    await _expand_observation(drawer, 10, "harness_user_message_confirmed", "Also inspect tests.")
    await _capture_debug_drawer(view, drawer)


@DESKTOP_AND_MOBILE
async def test_debug_history_latest_session_raw(view: VisualPage, app: AgentplaneFixture) -> None:
    drawer = await _debug_drawer(view, app, height=340)
    await expect(drawer.locator(".ui-disclosure-summary")).to_have_text(
        ["Observation 31 · harness_stderr", "Observation 34 · item_started"]
    )
    await _capture_debug_drawer(view, drawer)


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE_TOUCH], ids=["desktop", "mobile"])
async def test_command_progress_semantics(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.build(Scene.COMMAND_PROGRESS)
    await app.mount_session(RUNNING_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    input_row = page.locator('[data-command-id="progress-input"]')
    await expect(input_row.locator('[data-stage="admitted"]')).to_be_visible()
    await expect(input_row.locator(".agentplane-command-light")).to_have_count(4)
    detail = input_row.get_by_role("tooltip")
    await expect(detail).to_be_hidden()
    model_row = page.locator('[data-command-id="progress-model"]')
    await expect(model_row).to_contain_text("test-model-next")
    await expect(model_row.locator(".transcript-user-message-aside .agentplane-command-progress")).to_be_visible()
    for command_id in ("progress-noop", "progress-noop-input"):
        no_op = page.locator(f'[data-command-id="{command_id}"]')
        await expect(no_op.get_by_text("No-op")).to_be_visible()
        await expect(no_op.locator(".agentplane-command-progress")).to_have_count(0)
    await input_row.scroll_into_view_if_needed()
    await view.check(context="input bubble widths before geometry checks")
    failed_input = page.locator('[data-command-id="progress-failed-input"]')
    applied_input = page.locator('[data-command-id="progress-applied-input"]')
    await expect(failed_input.get_by_role("alert")).to_have_text("Execution failed")
    await expect(applied_input.locator('[data-stage="effected"]')).to_be_attached()
    await failed_input.scroll_into_view_if_needed()
    await wait_for_stable(page)
    bubble_selector = ".transcript-user-bubble"
    pending_box = await input_row.locator(bubble_selector).bounding_box()
    assert pending_box
    await _expect_dismiss_below_status(
        failed_input.get_by_role("alert"),
        failed_input.get_by_role("button", name="Dismiss execution failure", exact=False),
    )
    for row in (failed_input, applied_input):
        box = await row.locator(bubble_selector).bounding_box()
        assert box
        assert box["width"] == pytest.approx(pending_box["width"], abs=1)
        assert box["x"] == pytest.approx(pending_box["x"], abs=1)
    await view.page.mouse.move(0, 0)
    await view.capture(name="input_bubble_widths")
    effected = page.locator('[data-command-id="progress-effected"]')
    await expect(effected).to_contain_text("applied-model")
    await expect(effected.locator(".agentplane-command-check")).to_have_count(1)
    history = page.get_by_role("region", name="Session history")
    for row in (model_row, effected):
        assert await row.evaluate("node => !!node.closest('[aria-label=\"Session history\"]')")
    assert await model_row.evaluate(
        "node => node.closest('[data-session-anchor]').dataset.sessionAnchor"
    ) < await effected.evaluate("node => node.closest('[data-session-anchor]').dataset.sessionAnchor")
    await model_row.scroll_into_view_if_needed()
    await view.capture(name="controls", target=history)
    input_indicator = input_row.locator(".agentplane-command-progress-hit")
    if viewport.has_touch:
        await input_indicator.tap()
        await expect(input_row.locator('[data-touch-open="true"]')).to_be_visible()
    else:
        await input_indicator.hover()
    await expect(detail).to_be_visible()
    await expect(detail).to_be_in_viewport(ratio=1)
    await view.capture(name="detail")
    effort_row = page.locator('[data-command-id="progress-effort"]')
    effort_failure = effort_row.get_by_role("alert")
    await expect(effort_failure).to_have_text("Execution failed")
    await _expect_command_lights(effort_row, ["done", "done", "done", "failed"])
    await effort_row.scroll_into_view_if_needed()
    await expect(effort_failure).to_be_in_viewport(ratio=1)
    effort_details = effort_row.get_by_role("button", name="Execution failed · delivery details")
    if viewport.has_touch:
        await effort_details.tap()
    else:
        await effort_details.press("Enter")
    await expect(page.get_by_role("dialog", name="Delivery details")).to_contain_text("Not supported by harness")
    await view.capture(name="effort_detail")
    await effort_details.click()
    await expect(page.get_by_role("dialog", name="Delivery details")).to_have_count(0)
    dismiss = effort_row.get_by_role("button", name="Dismiss execution failure", exact=False)
    await _expect_dismiss_below_status(effort_failure, dismiss)
    await dismiss.click()
    await expect(effort_row).to_have_count(0)
    await failed_input.get_by_role("button", name="Dismiss execution failure", exact=False).click()
    await expect(failed_input).to_have_count(0)
    await page.mouse.move(0, 0)
    noop_input = page.locator('[data-command-id="progress-noop-input"]')
    await noop_input.get_by_role("button", name="Dismiss no-op", exact=False).click()
    await expect(noop_input).to_have_count(0)
    await view.capture(name="execution_failures_dismissed")
    await page.get_by_role("button", name="More", exact=True).click()
    await page.get_by_role("menuitem", name="Delivery history", exact=True).click()
    archive = page.get_by_role("dialog", name="Delivery history")
    await archive.get_by_role("tab", name="Dismissed outcomes").click()
    await expect(archive).to_contain_text("Nothing to do")
    await expect(archive).to_contain_text("Not supported by harness")
    await expect(archive).to_contain_text("The harness stopped before processing the message.")
    await page.mouse.move(0, 0)
    await view.capture(name="dismissed_execution_failures_archive", target=archive)
    await page.keyboard.press("Escape")
    await expect(archive).to_have_count(0)
    input_hit = applied_input.locator(".agentplane-command-progress-hit")
    await expect(applied_input.locator(".agentplane-command-light")).to_have_count(0)
    await expect(input_hit).to_have_css("opacity", "0")
    if viewport.has_touch:
        await applied_input.locator(".transcript-user-bubble").tap()
    else:
        await applied_input.locator(".transcript-user-bubble").hover()
    await expect(input_hit).to_have_css("opacity", "1")
    await view.capture(name="applied_input", target=applied_input)


@DESKTOP_AND_MOBILE
async def test_dispatcher_queued_while_environment_wakes(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    await app.build(Scene.PENDING_COMMANDS)
    await app.enable_suspended_environment_wake_on_message()
    await app.remember_dispatch(SUSPENDED_SESSION)
    await app.mount_session(SUSPENDED_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    await expect(page.get_by_role("textbox", name="Message")).to_be_enabled()
    await expect(page.get_by_role("textbox", name="Message")).to_have_attribute(
        "placeholder",
        "Environment is suspended (on request). Wake on message is on; submitted commands will queue while it wakes. Enter sends, Shift+Enter or Ctrl+Enter for a new line",
    )
    await expect(page.get_by_text("Environment is suspended", exact=False)).to_have_count(0)
    await expect(page.get_by_role("button", name="Resume Environment")).to_have_count(0)
    row = page.locator('[data-command-id="queued-dispatch"]')
    await expect(row).to_contain_text("Environment is waking; message is queued")
    await expect(row.locator('[data-stage="queued"]')).to_be_visible()
    await expect(row.locator(".agentplane-command-light")).to_have_count(4)
    await expect(row.get_by_role("button", name="Retry")).to_have_count(0)
    await expect(row.get_by_role("button", name="Cancel")).to_have_count(0)
    await view.capture(name="wake_composer_placeholder")
    await page.get_by_role("textbox", name="Message").fill("Please wake the Environment and continue.")
    await expect(page.get_by_role("button", name="Send")).to_be_enabled()
    await view.capture()


@MOBILE_ONLY
async def test_session_waiting(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.SESSION_WINDOW_WAITING)
    await app.mount_session(RUNNING_SESSION)
    waiting = view.page.get_by_role("status", name="Waiting for Session", exact=True)
    # The wait starts on the frozen clock when the session mounts; aging the outage after that ages the wait.
    await expect(waiting).to_be_attached()
    await app.age_outage(6000)
    await expect(view.page.get_by_text(re.compile(r"^Waiting for Session · \d+ s$"))).to_be_visible()
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_history_sync_unavailable(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.SESSION_HISTORY_SYNC_RECONNECTING)
    await app.age_outage(90000)
    await app.mount_session(RUNNING_SESSION)
    kept = view.page.locator('.agentplane-last-seen[data-stale="true"]')
    await expect(kept.get_by_role("region", name="Session history")).to_be_visible()
    await expect(kept.get_by_text("Last seen", exact=False).first).to_be_visible()
    await view.capture()
    await app.set_flag(Flag.SESSION_HISTORY_SYNC_RECONNECTING, on=False)
    await expect(kept).to_have_count(0, timeout=15000)


@DESKTOP_AND_MOBILE
async def test_dispatch_watch_interruption_and_recovery(view: VisualPage, app: AgentplaneFixture) -> None:
    """A stored queued command whose Dispatcher watch is out past the grace: dimmed under an undated Last seen."""
    await app.remember_dispatch()
    await app.set_flag(Flag.DISPATCH_WATCH_UNAVAILABLE)
    await app.age_outage(6000)
    await app.mount_session(RUNNING_SESSION)
    page = view.page
    queued = page.locator('[data-command-id="queued-dispatch"] [data-stage="queued"]')
    kept = page.locator('.agentplane-last-seen[data-stale="true"]').filter(has=queued)
    await expect(kept.locator(".agentplane-last-seen-label")).to_have_text("Last seen")
    await expect(queued).to_be_visible()
    await view.capture(name="dispatch_watch_disconnected")

    await app.set_flag(Flag.DISPATCH_WATCH_UNAVAILABLE, on=False)
    await expect(kept).to_have_count(0, timeout=15000)
    await expect(queued).to_be_visible()
    await view.capture(name="dispatch_watch_recovered")


@DESKTOP_AND_MOBILE
async def test_dispatcher_workset(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.DISPATCH_WORKSET)
    await app.set_flag(Flag.SESSION_HISTORY_SYNC_UNAVAILABLE)
    await app.mount_session(RUNNING_SESSION)
    queued = view.page.locator('[data-command-id="7988d401-0000-4000-8000-000000000002"]')
    unknown = view.page.locator('[data-command-id="5034baaf-0000-4000-8000-000000000001"]')
    cancelled = view.page.locator('[data-command-id="2e08b63a-0000-4000-8000-000000000003"]')
    await expect(queued).to_contain_text("Continue when the Environment is ready.")
    history = view.page.get_by_role("region", name="Session history")
    await expect(history).to_have_count(0)
    await view.capture(name="pending_before_history")
    await app.set_flag(Flag.SESSION_HISTORY_SYNC_UNAVAILABLE, on=False)
    await expect(history).to_be_visible()
    await expect(queued).to_have_count(1)
    await expect(unknown).to_contain_text("Outcome unknown")
    await expect(cancelled).to_have_count(0)
    await expect(view.page.get_by_role("button", name="Older delivery issues")).to_be_visible()
    await expect(view.page.get_by_role("region", name="Dispatcher delivery")).to_have_count(0)
    await unknown.scroll_into_view_if_needed()
    await view.page.mouse.move(0, 0)
    await view.capture(name="workset", target=unknown)

    await unknown.get_by_role("button", name="Outcome unknown · delivery details").click()
    details = view.page.get_by_role("dialog", name="Delivery details")
    await details.get_by_role("button", name="Show full reason").click()
    await expect(details).to_contain_text("disconnected execution stream.")
    await expect(details.get_by_role("button", name="Show full reason")).to_have_count(0)
    await view.page.mouse.move(0, 0)
    await view.capture(name="workset_full_reason")


@DESKTOP_AND_MOBILE
async def test_dispatcher_notice_acknowledgement(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.VERSIONED_DISPATCH_WORKSET)
    await app.mount_session(RUNNING_SESSION)
    unknown = view.page.locator('[data-command-id="5034baaf-0000-4000-8000-000000000001"]')
    failure = view.page.locator('[data-command-id="ef4ce91a-0000-4000-8000-000000000004"]')
    await expect(unknown).to_contain_text("Outcome unknown")
    await expect(failure.get_by_role("button", name="Delivery failed · delivery details")).to_be_visible()
    dismiss = unknown.get_by_role("button", name="Dismiss delivery issue", exact=False)
    await dismiss.scroll_into_view_if_needed()
    await view.page.mouse.move(0, 0)
    await view.capture(name="delivery_issues", target=unknown)
    await dismiss.click()
    await expect(unknown).to_have_count(0)
    await expect(failure).to_be_visible()
    await view.page.mouse.move(0, 0)
    await view.capture(name="delivery_issue_acknowledged", target=failure)

    older_issues = view.page.get_by_role("button", name="Older delivery issues")
    await older_issues.focus()
    await older_issues.press("Enter")
    history = view.page.get_by_role("dialog", name="Delivery history")
    await expect(history.get_by_role("tab", name="Retained receipts")).to_have_attribute("aria-selected", "true")
    await history.get_by_role("tab", name="Acknowledged").click()
    await expect(history).to_contain_text("Model change · Outcome unknown")
    await history.get_by_role("button", name="Show full reason").click()
    await expect(history).to_contain_text("disconnected execution stream.")
    await view.page.mouse.move(0, 0)
    await view.capture(name="delivery_issue_history", target=history)


async def _expect_command_lights(row: Locator, states: list[str]) -> None:
    lights = row.locator(".agentplane-command-light")
    await expect(lights).to_have_count(len(states))
    for index, state in enumerate(states):
        await expect(lights.nth(index)).to_have_attribute("data-state", state)


async def _expect_dismiss_below_status(progress: Locator, dismiss: Locator) -> None:
    status_box = await progress.bounding_box()
    dismiss_box = await dismiss.bounding_box()
    assert status_box
    assert dismiss_box
    assert dismiss_box["y"] >= status_box["y"] + status_box["height"]
    assert dismiss_box["x"] + dismiss_box["width"] == pytest.approx(status_box["x"] + status_box["width"], abs=1)


async def _expect_delivery_gutter(row: Locator) -> None:
    bubble = row.locator(".transcript-user-bubble")
    aside = row.locator(".transcript-user-message-aside")
    progress = aside.locator(".agentplane-command-progress-inline")
    dismiss = aside.get_by_role("button", name="Dismiss delivery issue", exact=False)
    bubble_box = await bubble.bounding_box()
    aside_box = await aside.bounding_box()
    assert bubble_box
    assert aside_box
    assert aside_box["y"] < bubble_box["y"] + bubble_box["height"]
    for element in (progress, progress.locator(".agentplane-command-lights"), dismiss):
        await expect(element).to_be_visible()
        box = await element.bounding_box()
        assert box
        assert box["width"] > 0
        assert box["x"] + box["width"] <= bubble_box["x"]
    await _expect_dismiss_below_status(progress, dismiss)


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE_TOUCH], ids=["desktop", "mobile"])
async def test_outstanding_command_conversation(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.build(Scene.OUTSTANDING_COMMAND_CONVERSATION)
    await app.mount_session(RUNNING_SESSION)
    history = view.page.get_by_role("region", name="Session history")
    phase = view.page.locator('[data-command-id="4d396206-d814-4443-8978-000000000012"]')
    continuation = view.page.locator('[data-command-id="4d396206-d814-4443-8978-000000000003"]')
    model = view.page.locator('[data-command-id="4d396206-d814-4443-8978-000000000010"]')
    queued = view.page.locator('[data-command-id="4d396206-d814-4443-8978-000000000011"]')

    await expect(history.get_by_text("The previous deployment is healthy.", exact=False)).to_be_visible()
    await expect(phase).to_have_count(1)
    await expect(phase.get_by_role("status")).to_have_text("Outcome unknown")
    await _expect_command_lights(phase, ["done", "done", "done", "uncertain"])
    await expect(continuation.get_by_text("continue", exact=True)).to_be_visible()
    model_text = model.locator(".transcript-verbatim")
    await expect(model_text).to_have_text("Set model: chatgpt-sub/oai-responses/gpt-6.2-sol")
    await expect(model_text).to_have_css("font-style", "italic")
    await expect(model_text).to_have_css("text-align", "right")
    await expect(queued).to_contain_text("Review the deployment once the Environment is ready.")
    await expect(history.locator('[data-command-id^="ad710000-"]')).to_have_count(0)
    await expect(view.page.get_by_text("More commands in Delivery history")).to_have_count(0)

    await phase.scroll_into_view_if_needed()
    await _expect_delivery_gutter(phase)
    await _expect_delivery_gutter(continuation)
    await view.page.mouse.move(0, 0)
    await view.capture(name="unknown_on_history_input")
    collapsed = await phase.bounding_box()
    assert collapsed
    details_button = phase.get_by_role("button", name="Outcome unknown · delivery details")
    details = view.page.get_by_role("dialog", name="Delivery details")
    await expect(details).to_have_count(0)
    if viewport.has_touch:
        await details_button.tap()
    else:
        await details_button.focus()
        await details_button.press("Enter")
    await expect(details).to_contain_text("Dispatcher did not receive an outcome before the runner disconnected.")
    await expect(details).to_contain_text("Runner accepted the command")
    expanded = await phase.bounding_box()
    assert expanded
    assert expanded["height"] == pytest.approx(collapsed["height"], abs=1)
    await view.page.mouse.move(0, 0)
    await view.capture(name="unknown_on_history_input_details")
    if viewport.has_touch:
        await details_button.tap()
    else:
        await view.page.keyboard.press("Escape")
        await expect(details_button).to_be_focused()
    await expect(details).to_have_count(0)
    await phase.get_by_role("button", name="Dismiss delivery issue", exact=False).click()
    await expect(phase).to_have_count(1)
    await expect(phase.locator(".transcript-user-message-aside")).to_have_count(0)
    await expect(phase.get_by_text("Save a deployment summary.", exact=True)).to_be_visible()
    await view.page.mouse.move(0, 0)
    await view.capture(name="history_input_after_dismissal")

    await model.scroll_into_view_if_needed()
    await expect(model.locator(".transcript-user-bubble")).to_have_css("background-color", "rgba(0, 0, 0, 0)")
    await _expect_delivery_gutter(model)
    model_status = model.get_by_role("status")
    await expect(model_status).to_have_text("Outcome unknown")
    await expect(model_status).to_have_accessible_name("Outcome unknown · latest delivery attempt returned an error")
    await expect(model.get_by_role("alert")).to_have_count(0)
    await _expect_command_lights(model, ["done", "failed", "future", "future"])
    await view.page.mouse.move(0, 0)
    await view.capture(name="outstanding_controls_and_new_input")
    model_collapsed = await model.bounding_box()
    assert model_collapsed
    model_details = model.get_by_role("button", name="Outcome unknown · delivery details")
    if viewport.has_touch:
        await model_details.tap()
    else:
        composer = view.page.get_by_role("textbox", name="Message")
        await composer.focus()
        await model_details.hover()
        await expect(details).to_contain_text("the current model configuration is no longer available")
        await expect(composer).to_be_focused()
        await details.hover()
        # Stay past the pointer-exit grace period to verify entry canceled the scheduled close.
        await view.page.wait_for_timeout(300)
        await expect(details).to_be_visible()
        await view.page.mouse.move(0, 0)
        await expect(details).to_have_count(0)
        await model_details.click()
    await expect(details).to_contain_text("the current model configuration is no longer available")
    model_expanded = await model.bounding_box()
    assert model_expanded
    assert model_expanded["height"] == pytest.approx(model_collapsed["height"], abs=1)
    await view.page.mouse.move(0, 0)
    await view.capture(name="outstanding_control_details")
    if viewport.has_touch:
        await model_details.tap()
    else:
        await view.page.keyboard.press("Escape")
        await expect(model_details).to_be_focused()
        await model_details.press("Space")
        await expect(details).to_be_visible()
        await view.page.keyboard.press("Escape")
    await expect(details).to_have_count(0)
    await model.get_by_role("button", name="Dismiss delivery issue", exact=False).click()
    await expect(model).to_have_count(0)
    await expect(queued).to_be_visible()
    await view.page.mouse.move(0, 0)
    await view.capture(name="outstanding_controls_after_dismissal")

    await view.page.get_by_role("button", name="More", exact=True).click()
    await view.page.get_by_role("menuitem", name="Delivery history", exact=True).click()
    archive = view.page.get_by_role("dialog", name="Delivery history")
    await expect(
        archive.get_by_text("Review the deployment once the Environment is ready.", exact=False)
    ).to_be_visible()
    label = archive.get_by_text("Change model to chatgpt-sub/oai-responses/gpt-6-astra · Outcome unknown", exact=True)
    await expect(label).to_be_visible()
    await view.page.mouse.move(0, 0)
    # The menu click can leave the pointer over the newly opened ScrollArea. Mantine
    # delays hiding its hover scrollbar after pointer exit.
    scrollbar = archive.locator('[data-mantine-scrollbar][data-state="visible"]')
    await expect(scrollbar).to_be_hidden()
    await view.capture(name="delivery_history_with_original_excerpts", target=archive)
    queued_receipt = archive.locator('[data-receipt-id="4d396206-d814-4443-8978-000000000011"]')
    await queued_receipt.get_by_role("button", name="Show original command").click()
    await expect(
        archive.get_by_text("Include build status and the last deployment result in the report.", exact=False)
    ).to_be_visible()


@DESKTOP_AND_MOBILE
async def test_acknowledge_saved_issue_outside_workset(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.SAVED_DELIVERY_ISSUE_OUTSIDE_WORKSET)
    await app.mount_session(RUNNING_SESSION)
    local = view.page.locator('[data-command-id="73343335-0000-4000-8000-000000000001"]')
    await expect(local).to_contain_text("Please keep the original text.")
    acknowledge = local.get_by_role("button", name="Dismiss delivery issue", exact=False)
    await expect(acknowledge).to_be_visible()
    await local.scroll_into_view_if_needed()
    await _expect_delivery_gutter(local)
    await view.page.mouse.move(0, 0)
    await view.capture(name="saved_delivery_issue", target=local)
    await acknowledge.click()
    await expect(local).to_have_count(0)

    await view.page.get_by_role("button", name="More").click()
    await view.page.get_by_role("menuitem", name="Delivery history", exact=True).click()
    history = view.page.get_by_role("dialog", name="Delivery history")
    await history.get_by_role("tab", name="Acknowledged").click()
    await expect(history).to_contain_text("Dispatcher could not deliver the saved input.")
    await view.page.mouse.move(0, 0)
    await view.capture(name="acknowledged_saved_issue", target=history)


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE_TOUCH], ids=["desktop", "mobile"])
async def test_dispatcher_reports_failed_and_unknown_outcomes_inline(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.PENDING_COMMANDS)
    await app.remember_failed_and_unknown_dispatches()
    await app.mount_session(RUNNING_SESSION)
    await view.check(context="fixture ready")
    row = view.page.locator('[data-command-id="wake-deadline-dispatch"]')
    failure = row.get_by_role("alert")
    await expect(failure).to_be_visible()
    await expect(failure).to_have_text("Delivery failed")
    await _expect_command_lights(row, ["done", "failed", "future", "future"])
    unknown = view.page.locator('[data-command-id="unknown-dispatch"]')
    status = unknown.get_by_role("status")
    await expect(status).to_have_text("Outcome unknown")
    await _expect_command_lights(unknown, ["done", "uncertain", "future", "future"])
    await row.scroll_into_view_if_needed()
    await view.capture(name="delivery_failure_and_unknown")
    await failure.get_by_role("button", name="Delivery failed · delivery details").click()
    details = view.page.get_by_role("dialog", name="Delivery details")
    await expect(details).to_contain_text("Environment did not become Ready within 10 minutes")
    await expect(details).to_contain_text("Unschedulable: 0/2 nodes are available: PVC is not bound")
    await row.scroll_into_view_if_needed()
    await expect(failure).to_be_in_viewport(ratio=1)
    await view.capture(name="failed")
    await view.page.keyboard.press("Escape")
    await expect(details).to_have_count(0)
    await expect(unknown.get_by_role("alert")).to_have_count(0)
    await status.get_by_role("button", name="Outcome unknown · delivery details").click()
    await expect(details).to_contain_text("Connection to the runner closed before it returned a receipt")
    await expect(status).to_be_visible()
    await unknown.scroll_into_view_if_needed()
    await expect(status).to_be_in_viewport(ratio=1)
    await view.capture()
    await view.page.keyboard.press("Escape")
    await expect(details).to_have_count(0)
    refused = view.page.locator('[data-command-id="runner-refused-dispatch"]')
    refusal = refused.get_by_role("alert")
    await expect(refusal).to_have_text("Runner refused")
    await _expect_command_lights(refused, ["done", "done", "failed", "future"])
    await refusal.get_by_role("button", name="Runner refused · delivery details").click()
    await expect(details).to_contain_text("runner FailedPrecondition: session is blocked")
    await refused.scroll_into_view_if_needed()
    await expect(refusal).to_be_in_viewport(ratio=1)
    await view.capture(name="runner_refused")


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE_TOUCH], ids=["desktop", "mobile"])
async def test_detail_of_a_short_message_stays_on_the_page(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    await app.build(Scene.PENDING_COMMANDS)
    await app.remember_short_refused_wake()
    await app.mount_session(RUNNING_SESSION)
    await view.check(context="fixture ready")
    row = view.page.locator('[data-command-id="short-wake-refused"]')
    indicator = row.locator(".agentplane-command-progress-hit")
    if viewport.has_touch:
        await indicator.tap()
    else:
        await indicator.hover()
    tooltip = row.get_by_role("tooltip")
    await expect(tooltip).to_be_visible()
    await expect(tooltip).to_contain_text("could not wake the Environment")
    await expect(tooltip).to_be_in_viewport(ratio=1)
    assert await view.page.evaluate(
        "() => document.documentElement.scrollWidth <= document.documentElement.clientWidth"
    ), "the open detail made the page scroll sideways"
    await view.capture()


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE_TOUCH], ids=["desktop", "mobile"])
async def test_cancel_unsent_input(view: VisualPage, app: AgentplaneFixture) -> None:
    await view.page.evaluate(
        "() => Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => false })"
    )
    await app.build(Scene.REMEMBER_PENDING_INPUT)
    await app.mount_session(RUNNING_SESSION)
    await view.check(context="fixture ready")
    row = view.page.locator('[data-command-id="locally-retained"]')
    await expect(row.get_by_role("button", name="Cancel")).to_be_visible()
    await expect(row.locator('[data-stage="local"]')).to_have_attribute(
        "aria-label", "Saved in browser · waiting for connection to send"
    )
    await view.capture(target=row)
    await row.get_by_role("button", name="Cancel").click()
    await expect(row).to_have_count(0)


async def test_debug_history_latest_session_pending_raw(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.PENDING_COMMANDS)
    await app.build(Scene.REMEMBER_PENDING_INPUT)
    await app.mount_session(RUNNING_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    await expect(page.locator('[data-session-anchor="16"]')).to_be_visible()
    pending = page.locator('.transcript-user-bubble[data-message-phase="local"]')
    await expect(pending).to_contain_text("Continue when ready.")
    await _open_debug_history(page)
    drawer = page.get_by_role("dialog", name="Chronological debug")
    await _expand_observation(drawer, 26, "command_admitted", "Continue past the failing test")
    await view.capture()
    await page.keyboard.press("Escape")
    await expect(drawer).to_be_hidden()
    await expect(pending).to_be_visible()
    await expect(pending).to_contain_text("Continue when ready.")


async def test_debug_history_stderr_disclosure(view: VisualPage, app: AgentplaneFixture) -> None:
    drawer = await _debug_drawer(view, app, height=540)
    await _expand_observation(drawer, 31, "harness_stderr", "harnessStderr")
    await expect(drawer.get_by_text("warning: fixture stderr", exact=True)).to_be_visible()
    await _capture_debug_drawer(view, drawer)


async def test_lifecycle_group_expands_in_order(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.LIFECYCLE_GROUP)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    group = page.locator(".ui-disclosure-summary").filter(has_text="Turn started, Harness started, Turn completed")
    await group.click()
    await expect(group).to_have_attribute("aria-expanded", "true")
    labels = page.locator('[data-session-anchor="10"] .transcript-inspection-owner').get_by_text(
        re.compile(r"^(Turn started|Harness started|Turn completed)$")
    )
    await expect(labels).to_have_text(["Turn started", "Harness started", "Turn completed"])
    await expect(page.get_by_text("Harness lost", exact=True)).to_be_visible()
    await view.capture()


async def test_session_setup_progress(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.SESSION_SETUP_RUNNING)
    await app.name_session(IDLE_SESSION, "Setting up session")
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    setup = page.locator(".ui-disclosure-summary").filter(has_text="Session setup running")
    await expect(setup.get_by_text("Cloning into project...")).to_be_visible()
    await expect(setup.get_by_text("Updating files: 100%")).to_be_visible()
    await expect(setup.get_by_text("Updating files: 10%")).to_have_count(0)
    await expect(page.get_by_role("textbox", name="Message")).to_be_enabled()
    await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_enabled()
    await view.capture(name="session_setup_live_progress")


async def test_session_setup_output(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.SESSION_SETUP)
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    setup = page.locator(".ui-disclosure-summary").filter(has_text="Session setup complete")
    await setup.click()
    await expect(setup).to_have_attribute("aria-expanded", "true")
    await expect(page.get_by_text("Setup stdout")).to_be_visible()
    await expect(page.get_by_text("Setup stderr", exact=True).first).to_be_visible()
    await view.capture()


@MOBILE_ONLY
async def test_recovery_tool_lower_states(recovery_tools: VisualPage) -> None:
    view = recovery_tools
    page = view.page
    await _in_viewport(page.get_by_text("Failed, still in context", exact=True))
    await _focus(page, page.locator('[aria-label="Retention unknown"]').last)
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_revised_recovery_tool_output(recovery_tools: VisualPage, viewport: Viewport) -> None:
    view = recovery_tools
    page = view.page
    output = page.locator(".agentplane-output-label").filter(has_text="Continuation output")
    # The label is sticky: scroll its content into view from the content's natural position.
    await _focus(page, page.get_by_text("aborted", exact=True))
    await _in_viewport(output)
    if viewport == DESKTOP:
        # The lower states fit alongside the continuation on desktop. Phones need another scroll position.
        await _in_viewport(page.get_by_text("Failed, still in context", exact=True))
        await _in_viewport(page.locator('[aria-label="Retention unknown"]').last)
    await view.capture()


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("color_scheme", ["light", "dark"])
async def test_reasoning_inside_tool_run(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.mount_reasoning(
        width=routed_width(viewport),
        steps=[
            {
                "tool": "Read",
                "arguments": {"path": "README.md"},
                "output": "# test-repository\n\nRepository instructions are available.",
            },
            (
                "I will compare the projected row with its source payload. **The streamed body must retain its Markdown "
                "formatting** while the one-line preview clips what does not fit. I will verify the fetch path and "
                "expanded content before changing behavior. "
            )
            * 2,
        ],
    )
    page = view.page
    await _open_run(page)
    reasoning = page.locator(".transcript-step-details").filter(
        has=page.locator(".transcript-step-title:text-is('Reasoning')")
    )
    title_size = await reasoning.locator(".transcript-step-title").evaluate("el => getComputedStyle(el).fontSize")
    preview_size = await reasoning.locator(".ui-markdown--single-line").evaluate("el => getComputedStyle(el).fontSize")
    assert title_size == preview_size
    await reasoning.locator(".ui-disclosure-summary").first.click()
    await expect(reasoning.locator(".ui-disclosure-panel .ui-markdown")).to_be_visible()
    await page.mouse.move(0, 0)
    await view.capture(target=page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("color_scheme", ["light", "dark"])
async def test_consecutive_reasoning_group_inside_tool_run(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    # Three empty reasoning summaries should fold into one group between the tool calls.
    await app.mount_reasoning(
        width=routed_width(viewport),
        steps=[
            {"tool": "Bash", "arguments": {"command": "agentplane actions submit sandbox/exec"}},
            "",
            "",
            "",
            {"tool": "Bash", "arguments": {"command": "agentplane actions submit kubernetes_admin/pods_log"}},
        ],
    )
    page = view.page
    await _open_run(page)
    steps = page.locator(".transcript-steps").first
    reasoning_group = steps.locator(":scope > .ui-collapsible-card").nth(1)
    summary = reasoning_group.locator(".ui-disclosure-summary").first
    await expect(summary).to_have_attribute("aria-expanded", "false")
    await expect(reasoning_group.locator(".transcript-step-title")).to_have_text("Reasoning")
    await expect(reasoning_group.locator(".transcript-step-preview .ui-markdown--single-line")).to_be_attached()
    await page.mouse.move(0, 0)
    await view.capture(target=page.get_by_test_id("history-row-frame"))

    await summary.click()
    await expect(summary).to_have_attribute("aria-expanded", "true")
    await expect(reasoning_group.locator(".ui-disclosure-panel .transcript-step-title")).to_have_text(
        ["Reasoning", "Reasoning", "Reasoning"]
    )
    await page.mouse.move(0, 0)
    await view.capture(name="reasoning_items", target=page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("color_scheme", ["light", "dark"])
async def test_reasoning_heading_sticks_at_history_bottom(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.build(Scene.LONG_STANDALONE_REASONING)
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    reasoning = await _open_standalone_reasoning(page)
    history = page.locator("[aria-label='Session history']")
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await history.evaluate("element => { element.scrollTop = element.scrollHeight; }")
    await wait_for_stable(page)
    control = reasoning.locator(".ui-disclosure-summary").first
    await expect(control).to_have_attribute("aria-expanded", "true")
    title_size = await reasoning.locator(".transcript-step-title").evaluate("el => getComputedStyle(el).fontSize")
    preview_size = await reasoning.locator(".ui-markdown--single-line").evaluate("el => getComputedStyle(el).fontSize")
    assert title_size == preview_size
    await page.mouse.move(0, 0)
    await view.capture(target=view.page.locator("#app"))
    await expect(control).to_be_in_viewport(ratio=1)
    await control.click()
    await expect(control).to_have_attribute("aria-expanded", "false")
    await page.mouse.move(0, 0)
    await view.capture(name="collapsed", target=page.locator("#app"))


async def test_standalone_reasoning_opens_session_standalone_reasoning_open(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    await app.mount_reasoning(width=routed_width(viewport), steps=[LINKED_REASONING])
    page = view.page
    reasoning = page.locator(".transcript-step-details")
    summary = reasoning.locator(".ui-disclosure-summary")
    await summary.click()
    await expect(summary).to_have_attribute("aria-expanded", "true")
    await expect(reasoning.locator(".ui-disclosure-panel .ui-markdown")).to_be_visible()
    await expect(reasoning.locator('a[href="https://example.test/projection"]')).to_have_text("projection path")
    await page.mouse.move(0, 0)
    await view.capture(target=page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
async def test_standalone_reasoning_compact_markdown_and_code_fence(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    markdown = """> Check

| State | Count |
| --- | --- |
| Ready | 2 |

- Parsed
- Complete

```python
def greet(name: str) -> str:
    return f"Hello, {name}!"
```

The complete result remains available when expanded."""
    await app.mount_reasoning(width=routed_width(viewport), steps=[markdown])
    page = view.page
    reasoning = page.locator(".transcript-step-details")
    summary = reasoning.locator(".ui-disclosure-summary").first
    preview = reasoning.locator(".transcript-step-preview .ui-markdown--single-line")
    await expect(summary).to_have_attribute("aria-expanded", "false")
    await expect(preview.locator(".ui-code-inline")).to_be_attached()
    await expect(preview).to_contain_text("> Check")
    await expect(preview).to_contain_text("State | Count ; Ready | 2")
    await expect(preview).to_contain_text("• Parsed • Complete")
    await wait_for_stable(page)
    await view.capture(target=page.get_by_test_id("history-row-frame"))

    await summary.click()
    await expect(summary).to_have_attribute("aria-expanded", "true")
    await expect(reasoning.locator(".ui-disclosure-panel .ui-markdown")).to_be_visible()
    await expect(reasoning.locator(".ui-code-block .cm-content")).to_be_attached()
    await wait_for_stable(page)
    await page.mouse.move(0, 0)
    await view.capture(name="expanded", target=page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
async def test_shell_call_run_previews(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.mount_shell_call(
        width=routed_width(viewport), steps=["containerList", "reasoning", "holdings", "failedScript", "streaming"]
    )
    page = view.page
    await _open_run(page)
    await expect(page.locator(".transcript-step-details .transcript-step-preview").first).to_be_visible()
    await expect(page.locator(".transcript-step-details [aria-busy='true']")).to_have_count(0)
    steps = page.locator(".transcript-steps .transcript-step-details .ui-disclosure-summary[aria-expanded='false']")
    await expect(steps.first).to_be_attached()
    # Both kinds share the step disclosure control. Its normal mobile min-height
    # and label padding must not turn every collapsed step into a full-size card.
    assert await steps.first.evaluate("el => getComputedStyle(el).minHeight") == "24px"
    assert (
        await steps.first.locator(".ui-disclosure-summary-content").evaluate(
            "el => getComputedStyle(el).paddingBlockStart"
        )
        == "0px"
    )
    await _focus(page, steps.first)
    await view.capture(target=page.get_by_test_id("history-row-frame"))


async def _open_isolated_tool_call(page: Page) -> None:
    call = page.locator(".transcript-step-details").first
    await expect(call).to_be_visible()
    control = call.locator(".ui-disclosure-summary").first
    await control.click()
    await expect(control).to_have_attribute("aria-expanded", "true")
    await expect(call.locator('[aria-busy="true"]')).to_have_count(0)
    await wait_for_stable(page)


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("color_scheme", ["light", "dark"])
@pytest.mark.parametrize("author", ["user", "assistant"], ids=["user-message", "assistant-text"])
async def test_session_evidence_panel(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport, author: Literal["user", "assistant"]
) -> None:
    text = "List the repository files." if author == "user" else "Next I will read the focused implementation."
    await app.mount_message(width=routed_width(viewport), author=author, text=text)
    owner = view.page.get_by_test_id("history-row")
    await expect(owner).to_contain_text(text)
    button = owner.locator("button.transcript-inspection-toggle")
    await button.focus()
    await button.press("Enter")
    await expect(button).to_have_attribute("aria-expanded", "true")
    await expect(owner.locator("[data-evidence-observation]").first).to_be_visible()
    if author == "user":
        bubble = owner.locator(".transcript-user-bubble")
        panel = owner.locator(".ui-disclosure").first
        await expect(bubble.locator(".ui-disclosure")).to_have_count(0)
        bubble_box = await bubble.bounding_box()
        panel_box = await panel.bounding_box()
        owner_box = await owner.bounding_box()
        assert bubble_box is not None
        assert panel_box is not None
        assert owner_box is not None
        assert panel_box["y"] >= bubble_box["y"] + bubble_box["height"]
        assert abs(panel_box["x"] - owner_box["x"]) <= 1
        assert abs(panel_box["width"] - owner_box["width"]) <= 1
    await button.blur()
    await _capture_evidence(view, view.page.get_by_test_id("history-row-frame"))


async def _capture_evidence(view: VisualPage, target: Locator) -> None:
    frames = target.locator("[data-evidence-observation]").first
    await expect(frames).to_be_visible()
    await view.page.mouse.move(0, 0)
    await view.capture(target=target)
    await frames.get_by_role("button", name=re.compile("Observation .* raw frames")).click()
    await expect(frames.locator(".ui-code-block")).to_be_visible()
    await view.page.mouse.move(0, 0)
    await view.capture(name="raw_frames", target=target)


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("color_scheme", ["light", "dark"])
async def test_bash_evidence_panel(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    await app.mount_tool_run(width=routed_width(viewport))
    page = view.page
    await _open_run(page)
    owner = (
        page.locator(".ui-collapsible-card.transcript-inspection-owner")
        .filter(has=page.locator(".transcript-step-title:text-is('Bash')"))
        .first
    )
    await expect(owner.locator(".transcript-step-title")).to_have_text("Bash")
    await owner.locator(".transcript-step-details .ui-disclosure-summary").click()
    await expect(owner.locator(".transcript-step-details .ui-code-block .cm-content").first).to_be_attached()
    button = owner.locator(".transcript-step-inspect > .transcript-inspection-toggle")
    await expect(button).to_be_attached()

    # Keyboard and pointer activation both reach the separate action beside the chevron.
    await button.focus()
    await button.press("Enter")
    await expect(button).to_have_attribute("aria-expanded", "true")
    await button.press("Enter")
    await button.blur()
    await page.mouse.move(0, 0)
    await owner.hover()
    await expect(button).to_have_css("opacity", "1")
    heading = owner.locator(".transcript-step-details .ui-disclosure-heading").first
    button_box = await button.bounding_box()
    heading_box = await heading.bounding_box()
    assert button_box is not None
    assert heading_box is not None
    assert button_box["x"] >= heading_box["x"] - 1
    assert button_box["x"] + button_box["width"] <= heading_box["x"] + heading_box["width"] + 1

    await button.click()
    await expect(button).to_have_attribute("aria-expanded", "true")
    await _capture_evidence(view, owner)


@pytest.mark.parametrize("viewport", [MOBILE_TOUCH], ids=["mobile-touch"])
async def test_bash_evidence_button_reveals_on_tap(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    await app.mount_tool_run(width=routed_width(viewport))
    page = view.page
    await expect(page.get_by_test_id("history-row")).to_be_attached()
    await view.check(context="fixture ready")
    await _open_run(page)
    owner = (
        page.locator(".ui-collapsible-card.transcript-inspection-owner")
        .filter(has=page.locator(".transcript-step-title:text-is('Bash')"))
        .first
    )
    await expect(owner.locator(".transcript-step-title")).to_have_text("Bash")
    await owner.locator(".transcript-step-details .ui-disclosure-summary").tap()
    await expect(owner).to_have_attribute("data-inspection-revealed", "")
    button = owner.locator(".transcript-step-inspect > .transcript-inspection-toggle")
    await expect(button).to_have_css("opacity", "1")
    # The panel itself is covered by test_bash_evidence_panel. Show the newly revealed control here.
    await _in_viewport(button)
    await view.capture(target=owner)
    await button.tap()
    await expect(button).to_have_attribute("aria-expanded", "true")
    await expect(owner.locator("[data-evidence-observation]").first).to_be_visible()
    await view.check(context="touch opened Bash evidence")


@pytest.mark.parametrize(
    ("author", "owner_selector"),
    [("user", ".transcript-user-bubble"), ("assistant", ".transcript-inspection-owner")],
    ids=[
        '[data-session-anchor="4"] .transcript-user-bubble',
        '[data-session-anchor="34"] .transcript-inspection-owner',
    ],
)
async def test_evidence_button_reveals_on_hover(
    view: VisualPage,
    app: AgentplaneFixture,
    viewport: Viewport,
    author: Literal["user", "assistant"],
    owner_selector: str,
) -> None:
    text = "List the repository files." if author == "user" else "Next I will read the focused implementation."
    await app.mount_message(width=routed_width(viewport), author=author, text=text)
    page = view.page
    row = page.get_by_test_id("history-row")
    await expect(row).to_contain_text(text)
    owner = row.locator(owner_selector)
    button = row.get_by_role("button", name="Evidence")
    await view.check(context="fixture ready")
    await owner.hover()
    await expect(button).to_have_css("opacity", "1")
    await view.capture(target=page.get_by_test_id("history-row-frame"))


@pytest.mark.parametrize("viewport", [MOBILE_TOUCH], ids=["mobile-touch"])
async def test_evidence_button_reveals_on_tap(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    text = "Next I will read the focused implementation."
    await app.mount_message(width=routed_width(viewport), author="assistant", text=text)
    page = view.page
    row = page.get_by_test_id("history-row")
    await expect(row).to_contain_text(text)
    owner = row.locator(".transcript-inspection-owner")
    button = owner.get_by_role("button", name="Evidence")
    await view.check(context="fixture ready")
    await owner.tap()
    await expect(owner).to_have_attribute("data-inspection-revealed", "")
    await expect(button).to_have_css("opacity", "1")
    await expect(button).to_have_attribute("aria-expanded", "false")
    await view.check(context="reveal ready")
    await view.capture(target=page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
async def test_open_tool_calls_and_output_session_tool_payloads(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector(".ui-disclosure-summary", state="attached")
    await view.check(context="fixture ready")
    page = view.page
    await _open_tool_run(page)
    await expect(
        page.locator(".agentplane-output-disclosure .ui-disclosure-summary[aria-expanded='true']").first
    ).to_be_attached()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_open_tool_calls_and_output_session_shell_calls_open(shell_calls: VisualPage) -> None:
    view = shell_calls
    page = view.page
    await _open_tool_run(page)
    history = page.get_by_role("region", name="Session history")
    call = page.locator(".transcript-step-details").filter(has_text="step 16")
    output_control = call.locator(".agentplane-output-disclosure .ui-disclosure-summary[aria-expanded='true']")
    output = call.locator(".agentplane-output-disclosure .ui-code-block")
    await _in_viewport(output_control)
    await expect(output).to_contain_text("step 16")
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await _focus(page, output)
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await history.evaluate("element => { element.scrollTop = element.scrollHeight; }")
    await wait_for_stable(page)
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await expect(history).to_have_attribute("data-scroll-mode", "following")
    await _in_viewport(output_control)
    await _in_viewport(output)
    scroll = await history.evaluate(
        "element => ({scrollTop: element.scrollTop, scrollHeight: element.scrollHeight, clientHeight: element.clientHeight})"
    )
    assert abs(scroll["scrollHeight"] - scroll["scrollTop"] - scroll["clientHeight"]) <= 1, scroll
    await page.mouse.move(0, 0)
    await view.capture(target=view.page.locator("#app"))


@pytest.mark.parametrize(
    ("call_text", "tool", "viewport", "step"),
    [
        ("List every container and its status", "Bash", DESKTOP, "containerList"),
        ("List every container and its status", "Bash", MOBILE, "containerList"),
        ("Test Bank", "Shell", DESKTOP, "holdings"),
        ("Test Bank", "Shell", MOBILE, "holdings"),
    ],
    ids=[
        "list every container and its status-bash-desktop",
        "list every container and its status-bash-mobile",
        "test bank-shell-desktop",
        "test bank-shell-mobile",
    ],
)
async def test_shell_call_command_and_output(
    view: VisualPage,
    app: AgentplaneFixture,
    call_text: str,
    tool: str,
    viewport: Viewport,
    step: Literal["containerList", "holdings"],
) -> None:
    await app.mount_shell_call(width=routed_width(viewport), steps=[step])
    page = view.page
    await _open_isolated_tool_call(page)
    call = page.locator(".transcript-step-details").filter(has_text=call_text)
    await expect(call.locator(".transcript-step-title")).to_have_text(tool)
    await _focus(page, call.locator(".ui-clamped-block[data-label='Command']"))
    await _in_viewport(call.locator(".agentplane-output-label"))
    await view.capture(target=page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
async def test_shell_call_raw_arguments_and_json_output(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    await app.mount_shell_call(width=routed_width(viewport), steps=["holdings"])
    page = view.page
    await _open_isolated_tool_call(page)
    call = (
        page.locator(".transcript-step-details")
        .filter(has=page.locator(".transcript-step-title:text-is('Shell')"))
        .first
    )
    await _focus(page, call.locator(".transcript-step-controls"))
    await call.locator("label").filter(has_text=re.compile(r"^Raw$")).click()
    await expect(call.get_by_role("switch", name="Show raw arguments and output")).to_be_checked()
    arguments = call.locator(".ui-clamped-block[data-label='Arguments']")
    await expect(arguments).to_be_visible()
    await expect(call.locator(".ui-clamped-block[data-label='Command']")).to_have_count(0)
    await expect(call.locator(".agentplane-output-disclosure .ui-code-block")).to_contain_text('"institution_name"')
    await _focus(page, arguments)
    await expect(call.locator(".transcript-step-controls")).to_be_in_viewport(ratio=1)
    await expect(call.locator(".agentplane-output-label")).to_be_in_viewport(ratio=1)
    await page.mouse.move(0, 0)
    await view.capture(target=page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
async def test_expanded_command_uses_heading_to_collapse(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    step: Literal["holdings", "failedScript"] = "holdings" if viewport == MOBILE else "failedScript"
    await app.mount_shell_call(width=routed_width(viewport), steps=[step])
    page = view.page
    await _open_isolated_tool_call(page)
    command = (
        page.locator(".ui-clamped-block[data-label='Command']")
        .filter(has=page.get_by_role("button", name=re.compile("^Show all")))
        .first
    )
    await expect(command).to_be_attached()
    await command.get_by_role("button", name=re.compile("^Show all")).click()
    # The Show all control disappears after expansion, so use the expanded
    # block rather than a locator that keeps filtering for Show all.
    heading = page.locator(
        ".ui-clamped-block[data-label='Command'][data-expanded='true'] .ui-clamped-disclosure .ui-disclosure-heading"
    ).first
    await expect(heading.locator("button")).to_have_count(1)
    await expect(heading.get_by_role("button", name="Command", expanded=True)).to_be_visible()
    await _focus(page, heading)
    await view.capture(target=page.get_by_test_id("history-row-frame"))


@DESKTOP_AND_MOBILE
async def test_expanded_shell_output_sticks_while_scrolling(shell_calls: VisualPage) -> None:
    view = shell_calls
    page = view.page
    await _open_tool_run(page)
    output = page.locator(".agentplane-output-disclosure .ui-disclosure-summary[aria-expanded='true']")
    await expect(output.first).to_be_attached()
    # The long Codex command and output are present before enumerating expansion controls.
    await expect(page.locator(".ui-clamped-block[data-label='Command']").first).to_be_attached()
    await expect(page.locator(".ui-clamped-block[data-label='Arguments']").first).to_be_attached()
    await expect(page.locator(".ui-clamped-block[data-label='Output']").first).to_be_attached()
    await expect(page.locator(".transcript-step-details [aria-busy='true']")).to_have_count(0)
    await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']")).to_be_attached()
    controls = page.locator(".ui-clamped-block button[aria-expanded='false']")
    count = await controls.count()
    assert count > 0, "long command/output had no expansion controls"
    for _ in range(count):
        await controls.first.click()
        await wait_for_stable(page)
    await expect(controls).to_have_count(0)
    await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']")).to_be_attached()
    await page.locator("[aria-label='Session history']").evaluate(
        "element => { element.scrollTop = element.scrollHeight; }"
    )
    await wait_for_stable(page)
    await view.capture()


async def test_storage_settings_preserve_saved_session_totals_on_upgrade(
    view: VisualPage, app: AgentplaneFixture
) -> None:
    # Seed the v1 thread count before the app opens and upgrades the database.
    page = view.page
    await page.evaluate(
        """async () => {
            const bucket = await navigator.storageBuckets.open("agentplane-history");
            await new Promise((resolve, reject) => {
                const request = bucket.indexedDB.open("agentplane-history-v2", 1);
                request.onupgradeneeded = () => {
                    const db = request.result;
                    db.createObjectStore("entries", {keyPath: "id"});
                    db.createObjectStore("usage", {keyPath: "id"}).createIndex("eviction", "used");
                    db.createObjectStore("totals").put({threads: 2, bytes: 1536}, "history");
                };
                request.onerror = () => reject(request.error);
                request.onsuccess = () => { request.result.close(); resolve(); };
            });
        }"""
    )
    await app.mount_app("/environments")
    await page.get_by_role("button", name="Settings", exact=True).click()
    await page.get_by_role("tab", name="Storage", exact=True).click()
    storage = page.get_by_role("tabpanel", name="Storage", exact=True)
    await expect(storage.get_by_text("2 sessions", exact=True)).to_be_visible()
    await expect(storage.get_by_text("1.5 KiB of saved history", exact=True)).to_be_visible()


if __name__ == "__main__":
    pytest_bazel.main()
