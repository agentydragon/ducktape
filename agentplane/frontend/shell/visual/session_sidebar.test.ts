import { expect } from "playwright/test";
import { vi } from "vitest";
import { appMount, desktop, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import { IDLE_SESSION, RUNNING_SESSION, UNNAMED_STOPPED_SESSION } from "../../sessions/testing/session_ids";
import type {} from "./session_sidebar.fixture";

vi.setConfig({ testTimeout: 90000 });

const mount = appMount((route) => window.sidebarVisual.mountApp(route));

for (const [id0, screen] of [["session-switch", { width: 828, height: 866, scale: 1.25 }]] as const) {
  visual("test_switching_to_short_session_keeps_history_compact" + "[" + id0 + "]", screen, async (page, capture) => {
    await page.evaluate(() => window.sidebarVisual.shortSessionSwitchHistory());
    await mount(page, "/sessions/" + UNNAMED_STOPPED_SESSION);
    const warmupHistory = page.getByRole("region", { name: "Session history", exact: true });
    await expect(warmupHistory.locator("[data-history-row-key]")).toHaveCount(7);
    await expect(warmupHistory).toHaveAttribute("data-layout-settled", "true");
    await waitForStable(page);
    const wideWidth = Math.round(await warmupHistory.evaluate((element) => element.clientWidth));
    await warmupHistory.evaluate((element) => {
      (element as HTMLElement).style.overflowY = "scroll";
    });
    await expect(warmupHistory).toHaveAttribute("data-layout-settled", "true");
    await waitForStable(page);
    const narrowWidth = Math.round(await warmupHistory.evaluate((element) => element.clientWidth));
    const warmupRows: { key: string; height: number }[] = await warmupHistory
      .locator("[data-history-row-key]")
      .evaluateAll((rows) =>
        rows.map((row) => {
          const rect = row.getBoundingClientRect();
          return { key: row.getAttribute("data-history-row-key")!, height: rect.height };
        })
      );
    const heights = new Map(warmupRows.map((row: { key: string; height: number }) => [row.key, row.height] as const));
    expect(heights.size).toEqual(7);
    for (const key of ["lifecycle:visual-lifecycle-before", "lifecycle:visual-lifecycle-after"] as const) {
      await page.evaluate((args) => window.sidebarVisual.rememberRowHeight(...args), [
        IDLE_SESSION,
        wideWidth,
        key,
        heights.get(key)!,
      ] as const);
    }
    for (const [key, height] of heights) {
      await page.evaluate((args) => window.sidebarVisual.rememberRowHeight(...args), [
        IDLE_SESSION,
        narrowWidth,
        key,
        height,
      ] as const);
    }
    await mount(page, "/sessions/" + RUNNING_SESSION);
    const sessionName = page.getByRole("textbox", { name: "Session name", exact: true });
    await expect(sessionName).toHaveValue("Running session");
    const history = page.getByRole("region", { name: "Session history", exact: true });
    await expect(history).toHaveAttribute("data-layout-settled", "true");
    const probe = await page.evaluateHandle(() => window.startSwitchProbe());
    const targetSession = page
      .locator(".agentplane-sidebar-list-row[role='button']")
      .filter({ hasText: "Short session arriving" });
    await expect(targetSession).toBeVisible();
    await targetSession.click();
    await expect(sessionName).toHaveValue("Short session arriving");
    await expect(history.locator("[data-history-row-key]")).toHaveCount(7);
    await expect(history).toHaveAttribute("data-layout-settled", "true");
    await waitForStable(page);
    const rowKeys: string[] = await history
      .locator("[data-history-row-key]")
      .evaluateAll((rows) => rows.map((row) => row.getAttribute("data-history-row-key")!));
    expect(new Set(rowKeys)).toEqual(new Set(heights.keys()));
    await capture();
    const samples: Record<string, number>[] = await probe.evaluate((stop) => stop());
    const final = samples.at(-1)!;
    expect(samples.some((sample) => sample.rowCount === 0)).toBeTruthy();
    expect(final.contentHeight < final.clientHeight).toBeTruthy();
    expect(final.contentHeight < 450).toBeTruthy();
    const transientGeometry = samples.filter(
      (sample) =>
        sample.rowCount === 7 &&
        (sample.rowSpan > 450 ||
          sample.scrollHeight > sample.clientHeight + 1 ||
          sample.historyScrollTop > 1 ||
          sample.windowScrollY > 1 ||
          sample.documentScrollTop > 1)
    );
    expect(transientGeometry).toHaveLength(0);
  });
}

visual("test_waiting_session_follows_live_projection_and_survives_return", desktop, async (page, capture) => {
  await page.evaluate(() => window.sidebarVisual.queueCreateResponse());
  await mount(page, "/environments/ready-environment?tab=sessions");
  await page.getByRole("button", { name: "New session", exact: true }).click();
  await page.getByRole("button", { name: "Create session" }).click();
  const pending = page.getByRole("status").filter({ hasText: "Session creation" });
  await expect(pending).toContainText("Waiting for the placement owner");
  const session = pending.getByRole("link");
  await expect(session).toHaveAttribute("href", /^#\/sessions\/[0-9a-f-]{36}$/);
  const expected = new URL((await session.getAttribute("href"))!, page.url()).href;
  await page.evaluate(() => window.sidebarVisual.projectQueuedSession());
  await expect(page).toHaveURL(expected);
  const sidebar = page.locator(".agentplane-sidebar-list-row-name").filter({ hasText: "Waiting Session" });
  await expect(sidebar).toBeVisible();
  await page.locator("a.agentplane-sidebar-list-group-link").filter({ hasText: "ready-environment" }).click();
  await page.getByRole("tab", { name: "Sessions" }).click();
  await expect(page.getByRole("row", { name: /Waiting Session/ })).toBeVisible();
  await expect(sidebar).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_notification_status_reconnect", desktop, async (page, capture) => {
  const notifications = page.getByRole("button", { name: "Notifications", exact: true });
  await page.evaluate(() => {
    const c = window.sidebarVisual;
    c.notificationFlags.set("notificationStatusUnavailable");
    c.ageOutage(6000);
  });
  await mount(page, "/sessions/" + IDLE_SESSION);
  await notifications.click();
  const waiting = page.getByRole("status", { name: "Waiting for Notification status" });
  await expect(waiting).toBeVisible();
  await expect(page.getByText(/^Waiting for Notification status · \d+ s$/)).toBeVisible();
  await capture({ checkpoint: "notification_status_unavailable" });
  await page.evaluate(() => window.sidebarVisual.notificationFlags.set("notificationStatusUnavailable", false));
  await page.keyboard.press("Escape");
  await expect(waiting).toHaveCount(0);
  await notifications.click();
  await expect(page.getByText("Notice covered through #7 · 2 awaiting notice below")).toBeVisible();
  await expect(
    page.getByText("Action d49b85b5-849f-4e7d-a644-d4a8b8c16127 · accepted · no current source error")
  ).toBeVisible();
  await expect(page.locator('.agentplane-last-seen[data-stale="true"]')).toHaveCount(0);
  // Sidebar and topbar watches retry independently after the outage.
  const badges = page.locator(".agentplane-sidebar-list-row-notices");
  const sidebar = page.getByRole("navigation").locator(".agentplane-sidebar-list-row-notices");
  await expect(sidebar.and(page.locator('[data-state="pending"]'))).toHaveCount(4, { timeout: 30000 });
  await expect(sidebar.and(page.locator('[data-state="error"]'))).toHaveCount(2, { timeout: 30000 });
  for (const badge of await sidebar.all()) {
    await expect(badge).toBeVisible();
    await expect(badge).toHaveCSS("opacity", "1");
  }
  await expect(badges).toHaveCount(7, { timeout: 30000 });
  await capture({ checkpoint: "notification_status_reconnected" });
});
