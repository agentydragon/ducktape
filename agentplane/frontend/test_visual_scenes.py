"""Agentplane render-only checkpoints; interactions live in the feature tests."""

import re
from urllib.parse import parse_qs, urlsplit

import pytest
import pytest_bazel
from playwright.async_api import expect

from agentplane.frontend.testing.app import (
    IDLE_SESSION,
    RUNNING_SESSION,
    UNNAMED_SESSION,
    AgentplaneFixture,
    Flag,
    Scene,
)
from agentplane.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE, MOBILE_ONLY
from testing.frontend_visual.capture import VisualPage

pytestmark = pytest.mark.asyncio(loop_scope="session")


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
async def test_session(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_session_unnamed(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(UNNAMED_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="34"]', state="attached")
    await view.capture()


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


@MOBILE_ONLY
async def test_session_states_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(RUNNING_SESSION)
    await view.page.wait_for_selector('[data-session-anchor="16"]', state="attached")
    await view.capture()


if __name__ == "__main__":
    pytest_bazel.main()
