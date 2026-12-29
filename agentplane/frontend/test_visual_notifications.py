"""Notification diagnostics seen from a Session and the owning Environment."""

import re

import pytest
import pytest_bazel
from playwright.async_api import Page, expect

from agentplane.frontend.testing.app import DELETED_ENVIRONMENT_SESSION, IDLE_SESSION, AgentplaneFixture, Flag
from agentplane.frontend.testing.visual_assertions import _expect_notice_badges, _open_settings
from agentplane.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE, MOBILE_ONLY
from testing.frontend_visual.capture import VisualPage

pytestmark = pytest.mark.asyncio(loop_scope="session")


async def _hover_notification_drawer(page: Page) -> None:
    # The menu can mount this ScrollArea under the pointer without dispatching pointerenter.
    await page.mouse.move(0, 0)
    scroll_area = page.get_by_role("dialog").locator(".mantine-ScrollArea-root")
    await scroll_area.hover()
    vertical_scrollbar = scroll_area.locator('[data-mantine-scrollbar][data-orientation="vertical"]')
    await expect(vertical_scrollbar).to_have_attribute("data-state", "visible")


async def test_settings_push_registration_follows_other_browser(view: VisualPage, app: AgentplaneFixture) -> None:
    # The visual harness has a file:// origin; model a browser with no local registration.
    await view.page.evaluate("navigator.serviceWorker.getRegistration = async () => undefined")
    await app.mount_app("/")
    page = view.page
    await _open_settings(page)
    await page.get_by_role("tab", name="Notifications").click()
    await expect(page.get_by_text("Second browser")).to_have_count(0)
    await app.publish(Flag.PUSH_BROWSER_ADDED)
    await expect(page.get_by_text("Second browser")).to_be_visible()
    await expect(
        page.get_by_text("Browser notifications are not configured on this server", exact=False)
    ).to_be_visible()
    await expect(page.get_by_text("Could not load notification settings.", exact=False)).to_have_count(0)
    await view.capture(name="settings_push_live_registration")


async def test_session_notifications(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    page = view.page
    await page.get_by_role("button", name="Notifications", exact=True).click()
    await expect(page.get_by_text("2 awaiting notice", exact=False)).to_be_visible()
    await expect(page.get_by_role("dialog").locator(".mantine-Badge-root")).to_have_count(0)
    await expect(
        page.get_by_text('{"event":"check_run","action":"completed","conclusion":"success"}', exact=False)
    ).to_be_visible()
    await expect(page.get_by_text("Entries after acknowledgement · 5 not acknowledged")).to_be_visible()
    await expect(page.get_by_text("Notice covered through #7 · 2 awaiting notice below")).to_be_visible()
    await expect(page.get_by_text("Inbox diagnostics")).to_be_visible()
    await expect(page.get_by_text("Cursors: latest", exact=False)).to_be_hidden()
    await expect(page.get_by_text("Latest notice through 7: runner admitted", exact=False)).to_be_visible()
    await expect(page.get_by_text("Session 5f1c4a2e-0000-4000-8000-000000000000")).to_have_count(0)
    await view.capture()
    await page.get_by_text("Inbox diagnostics").click()
    await expect(page.get_by_text("Cursors: latest", exact=False)).to_be_visible()
    await view.capture(name="session_notifications_diagnostics")


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize(
    ("deleted", "state", "reason", "show_explanation"),
    [
        (True, "DELIVERY_STATE_QUEUED_IN_DISPATCHER", None, True),
        (False, "DELIVERY_STATE_QUEUED_IN_DISPATCHER", None, False),
        (True, "DELIVERY_STATE_FAILED", "runner unreachable", False),
        (True, "DELIVERY_STATE_RUNNER_ADMITTED", None, False),
    ],
    ids=["deleted", "environment-available", "failed", "admitted"],
)
async def test_archived_session_delivery_diagnostic(
    view: VisualPage, app: AgentplaneFixture, deleted: bool, state: str, reason: str | None, show_explanation: bool
) -> None:
    await app.set_retained_mailbox(DELETED_ENVIRONMENT_SESSION, state, reason)
    page = view.page
    drawer = page.get_by_role("dialog", name="Notifications · deleted-environment")
    explanation = drawer.get_by_text("This Session's required Environment was deleted.", exact=False)
    delivery = state.removeprefix("DELIVERY_STATE_").lower().replace("_", " ")
    notice = drawer.get_by_text(f"Latest notice through 740: {delivery}", exact=True)
    if show_explanation:
        # Exercise both sides of the Session's Environment status wiring with the same queued notice.
        await app.set_session_archived(DELETED_ENVIRONMENT_SESSION, True)
        await app.mount_session(DELETED_ENVIRONMENT_SESSION)
        await expect(
            page.get_by_text("Session archived. Showing retained Session history", exact=False)
        ).to_be_visible()
        notifications = page.get_by_role("button", name="Notifications", exact=True)
        if await notifications.is_visible():
            await notifications.click()
        else:
            await page.get_by_role("button", name="More", exact=True).click()
            await page.get_by_role("menuitem", name="Notifications").click()
        await expect(notice).to_be_visible()
        await expect(explanation).to_have_count(0)
        await app.set_required_environment(DELETED_ENVIRONMENT_SESSION, deleted=deleted)
        await expect(explanation).to_be_visible()
    else:
        await app.mount_notification_status(DELETED_ENVIRONMENT_SESSION, deleted=deleted)
        await expect(notice).to_be_visible()
        await expect(explanation).to_have_count(0)

    card = drawer.locator(".mantine-Paper-root").filter(has_text=f"Session {DELETED_ENVIRONMENT_SESSION}")
    await expect(card.get_by_text("Entries after acknowledgement · 2 not acknowledged")).to_be_visible()
    await expect(card.get_by_text("#740", exact=True)).to_be_visible()
    await expect(card.get_by_text("Notice covered through #740 · 1 awaiting notice below")).to_be_visible()
    await expect(card.get_by_text("#741", exact=True)).to_be_visible()
    await expect(card.get_by_text("No unacknowledged entries")).to_have_count(0)
    if reason is not None:
        await expect(card.get_by_text(f"Delivery: {reason}", exact=True)).to_be_visible()
    await expect(card).to_be_in_viewport(ratio=1)
    await view.capture(target=None if show_explanation else card)


async def test_subscription_filter_shows_cancelled_only_on_request(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    page = view.page
    await page.get_by_role("button", name="Notifications", exact=True).click()
    await expect(
        page.get_by_text("Action d49b85b5-849f-4e7d-a644-d4a8b8c16127 · accepted · no current source error")
    ).to_be_visible()
    cancelled = page.get_by_text("test-owner/test-repository · pull request 42 · cancelled")
    await expect(cancelled).to_have_count(0)
    dispatcher_accepted = page.get_by_text("test-owner/dispatcher-accepted · pull request 1 · accepted")
    dispatcher_cancelled = page.get_by_text("test-owner/dispatcher-cancelled · pull request 5 · cancelled")
    for row in (
        dispatcher_accepted,
        page.get_by_text("test-owner/dispatcher-pending · pull request 2 · pending decision"),
        page.get_by_text("test-owner/dispatcher-rejected · pull request 3 · rejected"),
        page.get_by_text("test-owner/dispatcher-expired · pull request 4 · expired"),
    ):
        await expect(row).to_be_visible()
    await expect(dispatcher_cancelled).to_have_count(0)
    session_watch = page.get_by_text("Session 9e6262ed-2325-4574-9789-1218250775c1 · accepted")
    await expect(session_watch).to_be_visible()
    await session_watch.scroll_into_view_if_needed()
    await view.capture(name="notification_session_subscription")
    # Provider status joins onto the accepted watch; the provider has not picked up the pending one.
    provider_access = page.get_by_text(
        "Shared GitHub access · repository 201 · installation 12: GitHub App access unavailable (HTTP 403)", exact=False
    )
    await expect(provider_access).to_be_visible()
    await expect(page.get_by_text("Provider has not picked this up yet")).to_have_count(1)
    await expect(page.locator('.agentplane-last-seen[data-stale="true"]')).to_have_count(0)

    await page.get_by_role("combobox", name="Show subscriptions").click()
    await page.get_by_role("option", name="All", exact=True).click()
    await expect(cancelled).to_be_visible()
    await dispatcher_cancelled.scroll_into_view_if_needed()
    await expect(dispatcher_cancelled).to_be_in_viewport()
    await expect(dispatcher_accepted).to_be_in_viewport()
    await expect(provider_access).to_be_in_viewport()
    await view.capture(name="notification_dispatcher_subscriptions_all")
    await expect(page.get_by_text("owner/repo · pull request 1 · accepted · rate limited")).to_be_visible()
    await expect(page.get_by_text("owner/repo · pull request 2 · accepted · access denied")).to_be_visible()
    await page.get_by_text("owner/repo · pull request 2 · accepted · access denied").scroll_into_view_if_needed()
    conversation_comments = page.get_by_text("Shared conversation comments: Conversation comments denied (HTTP 403)")
    inline_comments = page.get_by_text("Shared inline review comments: last success", exact=False)
    await expect(conversation_comments).to_be_visible()
    await expect(inline_comments).to_be_visible()
    await inline_comments.scroll_into_view_if_needed()
    await expect(conversation_comments).to_be_in_viewport()
    await expect(inline_comments).to_be_in_viewport()
    await view.capture(name="notification_subscriptions_all")

    await page.get_by_role("combobox", name="Show subscriptions").click()
    await page.get_by_role("option", name="Cancelled", exact=True).click()
    await expect(cancelled).to_be_visible()
    await expect(dispatcher_cancelled).to_be_visible()
    await expect(dispatcher_accepted).to_have_count(0)
    await expect(
        page.get_by_text("Action d49b85b5-849f-4e7d-a644-d4a8b8c16127 · accepted · no current source error")
    ).to_have_count(0)


async def test_notification_drawer_updates_without_reopening(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    page = view.page
    await page.get_by_role("button", name="Notifications", exact=True).click()
    await expect(page.get_by_text("Entries after acknowledgement · 5 not acknowledged")).to_be_visible()
    await app.publish(Flag.NOTIFICATION_EXTRA_ENTRY)
    await expect(page.get_by_text("Entries after acknowledgement · 6 not acknowledged")).to_be_visible()
    await expect(page.get_by_text('"event":"workflow_run"', exact=False)).to_be_visible()


async def test_environment_notifications(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/ready-environment")
    page = view.page
    await page.get_by_role("button", name="Notifications", exact=True).click()
    await expect(page.get_by_text("Session 5f1c4a2e-0000-4000-8000-000000000000")).to_be_visible()
    await expect(page.get_by_text("Session 5f1c4a2e-0000-4000-8000-000000000002")).to_be_visible()
    await expect(page.get_by_text('"event":"pull_request","action":"synchronize"', exact=False)).to_be_visible()
    await expect(page.get_by_text("Notice covered through #1 · 2 awaiting notice below")).to_be_visible()
    await expect(page.get_by_text("runner unavailable", exact=False)).to_be_visible()
    await expect(page.get_by_text("Notice: debounce · eligible in 1 min", exact=False)).to_be_visible()
    # A mailbox with no subscription history is not a disconnection.
    await expect(page.locator('.agentplane-last-seen[data-stale="true"]')).to_have_count(0)
    await view.capture()


async def test_empty_notifications(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/suspended-environment")
    page = view.page
    await page.get_by_role("button", name="Notifications", exact=True).click()
    await expect(page.get_by_text("No inbox for Session", exact=False)).to_be_visible()
    await view.capture()


async def test_notification_status_reconnect(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.NOTIFICATION_STATUS_UNAVAILABLE)
    await app.age_outage(6000)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    await page.get_by_role("button", name="Notifications", exact=True).click()
    waiting = page.get_by_role("status", name="Waiting for Notification status")
    await expect(waiting).to_be_visible()
    await expect(page.get_by_text(re.compile(r"^Waiting for Notification status · \d+ s$"))).to_be_visible()
    await view.capture(name="notification_status_unavailable")
    await app.set_flag(Flag.NOTIFICATION_STATUS_UNAVAILABLE, on=False)
    await page.keyboard.press("Escape")
    await expect(waiting).to_have_count(0)
    await page.get_by_role("button", name="Notifications", exact=True).click()
    # The drawer's three watches open afresh, and any of them can land before the others.
    await expect(page.get_by_text("Notice covered through #7 · 2 awaiting notice below")).to_be_visible()
    await expect(
        page.get_by_text("Action d49b85b5-849f-4e7d-a644-d4a8b8c16127 · accepted · no current source error")
    ).to_be_visible()
    await expect(page.locator('.agentplane-last-seen[data-stale="true"]')).to_have_count(0)
    # The sidebar's and topbar's inbox watches were left retrying through the outage. Each comes back
    # once its unanswered request times out and its jittered backoff runs, so wait for every badge.
    await _expect_notice_badges(page, stale=False)
    await expect(page.locator(".agentplane-sidebar-list-row-notices")).to_have_count(7)
    await view.capture(name="notification_status_reconnected")


@MOBILE_ONLY
async def test_session_notifications_mobile_menu(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_session(IDLE_SESSION)
    page = view.page
    await expect(page.get_by_role("button", name="Notifications", exact=True)).to_have_count(0)
    await page.get_by_role("button", name="More", exact=True).click()
    await expect(page.get_by_role("menuitem", name="Notifications")).to_be_visible()
    await view.check(context="Session notifications menu")
    await page.get_by_role("menuitem", name="Notifications").click()
    await expect(page.get_by_text("2 awaiting notice", exact=False)).to_be_visible()
    await _hover_notification_drawer(page)
    await view.capture(name="session_notifications_mobile_drawer")


@MOBILE_ONLY
async def test_environment_notifications_mobile_menu(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/ready-environment")
    page = view.page
    await expect(page.get_by_role("button", name="Notifications", exact=True)).to_have_count(0)
    await page.get_by_role("button", name="More Environment actions").click()
    await expect(page.get_by_role("menuitem", name="Notifications")).to_be_visible()
    await view.check(context="Environment notifications menu")
    await page.get_by_role("menuitem", name="Notifications").click()
    await expect(page.get_by_text("Session 5f1c4a2e-0000-4000-8000-000000000000")).to_be_visible()

    await _hover_notification_drawer(page)
    await view.capture(name="environment_notifications_mobile_drawer")


if __name__ == "__main__":
    pytest_bazel.main()
