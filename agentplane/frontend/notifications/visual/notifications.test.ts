import { desktop, mobile, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import { vi } from "vitest";
import { expect } from "playwright/test";
import type { Page } from "playwright";
import type {} from "./notifications.fixture";

vi.setConfig({ testTimeout: 45000 });

const acceptedAction = "Action d49b85b5-849f-4e7d-a644-d4a8b8c16127 · accepted · no current source error";
const covered = "Notice covered through #7 · 2 awaiting notice below";
const firstSessionHref = "#/sessions/5f1c4a2e-0000-4000-8000-000000000000";
const stale = '.agentplane-last-seen[data-stale="true"]';

function notifications(page: Page) {
  return page.getByRole("button", { name: "Notifications", exact: true });
}

async function openThreadDrawer(page: Page) {
  await page.evaluate(() => window.notificationControls.mountSession("idle"));
  await notifications(page).click();
}

visual("test_settings_push_registration_follows_other_browser", desktop, async (page, capture) => {
  await page.evaluate(() => {
    // The file:// harness has no local registration.
    navigator.serviceWorker.getRegistration = async () => undefined;
    window.notificationControls.mountPushSettings();
  });
  const other = page.getByText("Second browser");
  await expect(other).toHaveCount(0);
  await page.evaluate(() => window.notificationControls.addPushBrowser());
  await expect(other).toBeVisible();
  await expect(page.getByText("Browser notifications are not configured on this server")).toBeVisible();
  await expect(page.getByText("Could not load notification settings.")).toHaveCount(0);
  await capture({ checkpoint: "settings_push_live_registration" });
});

visual("test_session_notifications", desktop, async (page, capture) => {
  await openThreadDrawer(page);
  await expect(page.getByText("2 awaiting notice")).toBeVisible();
  await expect(page.getByRole("dialog").locator(".mantine-Badge-root")).toHaveCount(0);
  await expect(page.getByText('{"event":"check_run","action":"completed","conclusion":"success"}')).toBeVisible();
  await expect(page.getByText("Entries after acknowledgement · 5 not acknowledged")).toBeVisible();
  await expect(page.getByText(covered)).toBeVisible();
  const diagnostics = page.getByText("Inbox diagnostics");
  const cursors = page.getByText("Cursors: latest");
  await expect(diagnostics).toBeVisible();
  await expect(cursors).toBeHidden();
  await expect(page.getByText("Latest notice through 7: runner admitted")).toBeVisible();
  await expect(page.getByRole("dialog").locator(`a[href="${firstSessionHref}"]`)).toHaveCount(0);
  await capture();
  await diagnostics.click();
  await expect(cursors).toBeVisible();
  await capture({ checkpoint: "session_notifications_diagnostics" });
});

for (const { id, deleted, state, reason } of [
  { id: "deleted", deleted: true, state: "QUEUED_IN_DISPATCHER" },
  { id: "environment-available", deleted: false, state: "QUEUED_IN_DISPATCHER" },
  { id: "failed", deleted: true, state: "FAILED", reason: "runner unreachable" },
  { id: "admitted", deleted: true, state: "RUNNER_ADMITTED" },
]) {
  visual(`test_archived_session_delivery_diagnostic[${id}]`, "both", async (page, capture) => {
    const thread = await page.evaluate(
      ({ state, reason }) => {
        const c = window.notificationControls;
        c.setRetainedMailbox(c.deletedThread, "DELIVERY_STATE_" + state, reason);
        return c.deletedThread;
      },
      { state, reason: reason ?? null }
    );
    const drawer = page.getByRole("dialog", { name: /^Notifications/ });
    const explanation = drawer.getByText("This Session's required Environment was deleted.");
    const delivery = state.toLowerCase().replaceAll("_", " ");
    const notice = drawer.getByText("Latest notice through 740: " + delivery, { exact: true });
    const showExplanation = deleted && state === "QUEUED_IN_DISPATCHER";
    if (showExplanation) {
      await page.evaluate((thread) => {
        const c = window.notificationControls;
        c.setSessionArchived(thread, true);
        c.mountSessionScreen("/sessions/" + thread);
      }, thread);
      await expect(page.getByText("Session archived. Showing retained Session history")).toBeVisible();
      if (await notifications(page).isVisible()) await notifications(page).click();
      else {
        await page.getByRole("button", { name: "More", exact: true }).click();
        await page.getByRole("menuitem", { name: "Notifications" }).click();
      }
    } else {
      await page.evaluate(
        ({ thread, deleted }) => window.notificationControls.mountNotificationStatus(thread, deleted),
        { thread, deleted }
      );
    }
    await expect(notice).toBeVisible();
    await expect(explanation).toHaveCount(0);
    if (showExplanation) {
      await page.evaluate((thread) => window.notificationControls.setRequiredEnvironment(thread, true), thread);
      await expect(explanation).toBeVisible();
    }
    const card = drawer.locator(".mantine-Paper-root").filter({ has: page.locator(`a[href="#/sessions/${thread}"]`) });
    await expect(card.getByText("Entries after acknowledgement · 2 not acknowledged")).toBeVisible();
    await expect(card.getByText("#740", { exact: true })).toBeVisible();
    await expect(card.getByText("Notice covered through #740 · 1 awaiting notice below")).toBeVisible();
    await expect(card.getByText("#741", { exact: true })).toBeVisible();
    await expect(card.getByText("No unacknowledged entries")).toHaveCount(0);
    if (reason) await expect(card.getByText("Delivery: " + reason, { exact: true })).toBeVisible();
    await expect(card).toBeInViewport({ ratio: 1 });
    await capture(showExplanation ? {} : { target: card });
  });
}

visual("test_subscription_filter_shows_cancelled_only_on_request", desktop, async (page, capture) => {
  await openThreadDrawer(page);
  const action = page.getByText(acceptedAction);
  const cancelled = page.getByText("test-owner/test-repository · pull request 42 · cancelled");
  const accepted = page.getByText("test-owner/dispatcher-accepted · pull request 1 · accepted");
  const dispatcherCancelled = page.getByText("test-owner/dispatcher-cancelled · pull request 5 · cancelled");
  await expect(action).toBeVisible();
  await expect(cancelled).toHaveCount(0);
  await expect(accepted).toBeVisible();
  await expect(page.getByText("test-owner/dispatcher-pending · pull request 2 · pending decision")).toBeVisible();
  await expect(page.getByText("test-owner/dispatcher-rejected · pull request 3 · rejected")).toBeVisible();
  await expect(page.getByText("test-owner/dispatcher-expired · pull request 4 · expired")).toBeVisible();
  await expect(dispatcherCancelled).toHaveCount(0);
  const session = page.getByRole("dialog").locator('a[href="#/sessions/9e6262ed-2325-4574-9789-1218250775c1"]');
  await expect(session).toBeVisible();
  await session.scrollIntoViewIfNeeded();
  await capture({ checkpoint: "notification_session_subscription" });
  const access = page.getByText(
    "Shared GitHub access · repository 201 · installation 12: GitHub App access unavailable (HTTP 403)"
  );
  await expect(access).toBeVisible();
  await expect(page.getByText("Provider has not picked this up yet")).toHaveCount(1);
  await expect(page.locator(stale)).toHaveCount(0);
  const filter = page.getByRole("combobox", { name: "Show subscriptions" });
  await filter.click();
  await page.getByRole("option", { name: "All", exact: true }).click();
  await expect(cancelled).toBeVisible();
  await dispatcherCancelled.scrollIntoViewIfNeeded();
  await expect(dispatcherCancelled).toBeInViewport();
  await expect(accepted).toBeInViewport();
  await expect(access).toBeInViewport();
  await capture({ checkpoint: "notification_dispatcher_subscriptions_all" });
  await expect(page.getByText("owner/repo · pull request 1 · accepted · rate limited")).toBeVisible();
  const denied = page.getByText("owner/repo · pull request 2 · accepted · access denied");
  await expect(denied).toBeVisible();
  await denied.scrollIntoViewIfNeeded();
  const comments = page.getByText("Shared conversation comments: Conversation comments denied (HTTP 403)");
  const inline = page.getByText("Shared inline review comments: last success");
  await expect(comments).toBeVisible();
  await expect(inline).toBeVisible();
  await inline.scrollIntoViewIfNeeded();
  await expect(comments).toBeInViewport();
  await expect(inline).toBeInViewport();
  await capture({ checkpoint: "notification_subscriptions_all" });
  await filter.click();
  await page.getByRole("option", { name: "Cancelled", exact: true }).click();
  await expect(cancelled).toBeVisible();
  await expect(dispatcherCancelled).toBeVisible();
  await expect(accepted).toHaveCount(0);
  await expect(action).toHaveCount(0);
});

visual("test_notification_drawer_updates_without_reopening", desktop, async (page) => {
  await openThreadDrawer(page);
  await expect(page.getByText("Entries after acknowledgement · 5 not acknowledged")).toBeVisible();
  await page.evaluate(() => window.notificationControls.addNotificationEntry());
  await expect(page.getByText("Entries after acknowledgement · 6 not acknowledged")).toBeVisible();
  await expect(page.getByText('"event":"workflow_run"')).toBeVisible();
});

visual("test_environment_notifications", desktop, async (page, capture) => {
  await page.evaluate(() => window.notificationControls.mountEnvironment("ready-environment"));
  await notifications(page).click();
  await expect(page.getByRole("dialog").locator(`a[href="${firstSessionHref}"]`)).toBeVisible();
  await expect(
    page.getByRole("dialog").locator('a[href="#/sessions/5f1c4a2e-0000-4000-8000-000000000002"]')
  ).toBeVisible();
  await expect(page.getByText('"event":"pull_request","action":"synchronize"')).toBeVisible();
  await expect(page.getByText("Notice covered through #1 · 2 awaiting notice below")).toBeVisible();
  await expect(page.getByText("runner unavailable")).toBeVisible();
  await expect(page.getByText("Notice: debounce · eligible in 1 min")).toBeVisible();
  // A mailbox with no subscription history is not a disconnection.
  await expect(page.locator(stale)).toHaveCount(0);
  await capture();
});

visual("test_empty_notifications", desktop, async (page, capture) => {
  await page.evaluate(() => window.notificationControls.mountEnvironment("suspended-environment"));
  await notifications(page).click();
  await expect(page.getByText("No inbox for", { exact: false })).toBeVisible();
  await capture();
});

for (const scope of ["thread", "environment"]) {
  visual(`test_${scope}_notifications_mobile_menu[mobile]`, mobile, async (page, capture) => {
    const thread = scope === "thread";
    if (thread) await page.evaluate(() => window.notificationControls.mountSession("idle"));
    else await page.evaluate(() => window.notificationControls.mountEnvironment("ready-environment"));
    await expect(notifications(page)).toHaveCount(0);
    await page.getByRole("button", { name: thread ? "More" : "More Environment actions", exact: thread }).click();
    const item = page.getByRole("menuitem", { name: "Notifications" });
    await expect(item).toBeVisible();
    await waitForStable(page);
    await item.click();
    await expect(
      thread ? page.getByText("2 awaiting notice") : page.getByRole("dialog").locator(`a[href="${firstSessionHref}"]`)
    ).toBeVisible();
    // The menu can mount under the pointer without dispatching pointerenter.
    await page.mouse.move(0, 0);
    const scroll = page.getByRole("dialog").locator(".mantine-ScrollArea-root");
    await scroll.hover();
    await expect(scroll.locator('[data-mantine-scrollbar][data-orientation="vertical"]')).toHaveAttribute(
      "data-state",
      "visible"
    );
    await capture({ checkpoint: scope + "_notifications_mobile_drawer" });
  });
}
