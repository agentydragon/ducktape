import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { visual, desktop, mobile } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./session_archive_controls";

declare global {
  interface Window {
    archiveControls: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.archiveControls.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}

visual("test_archived_session_toggle", desktop, async (page, capture) => {
  await mount(page, "/");
  const sidebar = page.getByRole("navigation");
  const filters = sidebar.getByRole("button", { name: "Session filters" });
  const panel = sidebar.getByRole("region", { name: "Session filters" });
  const showArchived = panel.getByRole("switch", { name: "Show archived sessions", exact: true });
  const toggleLabel = panel.locator(".agentplane-sidebar-list-archived-toggle label");
  const archivedRow = sidebar.locator('.agentplane-session-status-indicator[data-status="archived"]');
  await expect(showArchived).toBeHidden();
  await filters.click();
  await expect(showArchived).toBeVisible();
  await expect(showArchived).not.toBeChecked();
  await capture({ checkpoint: "session-filters-expanded" });
  await toggleLabel.click();
  await expect(showArchived).toBeChecked();
  await expect(archivedRow).toBeVisible();
  await page.mouse.move(0, 0);
  await expect(page.getByRole("tooltip")).toHaveCount(0);
  await capture({ target: page.locator("#app") });
  await toggleLabel.click();
  await expect(showArchived).not.toBeChecked();
  await expect(archivedRow).toHaveCount(0);
  await filters.click();
  await expect(showArchived).toBeHidden();
});

visual("test_session_row_archive_button_on_hover_or_keyboard_focus", desktop, async (page, capture) => {
  await mount(page, "/sessions/" + (await page.evaluate(() => window.archiveControls.IDLE_SESSION)));
  const sidebar = page.getByRole("navigation");
  const environmentLink = sidebar.getByRole("link", { name: "ready-environment", exact: true });
  await environmentLink.hover();
  await capture({ target: sidebar, checkpoint: "environment-row-hover" });
  const row = sidebar
    .locator(".agentplane-sidebar-list-row")
    .filter({ has: page.getByText("Idle session", { exact: true }) });
  const archive = row.getByRole("button", { name: "Archive Idle session", exact: true });
  const text = row.locator(".agentplane-sidebar-list-row-text");
  await page.mouse.move(0, 0);
  await expect(archive).toHaveCSS("opacity", "0");
  const fullWidth = await text.evaluate((node) => node.getBoundingClientRect().width);
  const height = await row.evaluate((node) => node.getBoundingClientRect().height);
  await row.hover();
  await expect(archive).toHaveCSS("opacity", "1");
  expect(await text.evaluate((node) => node.getBoundingClientRect().width)).toBeLessThan(fullWidth);
  expect(await row.evaluate((node) => node.getBoundingClientRect().height)).toBe(height);
  await capture({ target: sidebar });
  await row.click();
  await page.mouse.move(0, 0);
  await expect(row).toBeFocused();
  await expect(archive).toHaveCSS("opacity", "0");
  const inbox = row.getByRole("button", { name: /Open inbox:/ });
  for (let i = 0; i < 2; i++) {
    await page.keyboard.press("Tab");
  }
  await expect(inbox).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(archive).toBeFocused();
  await expect(archive).toHaveCSS("opacity", "1");
  await capture({ target: sidebar, checkpoint: "keyboard-focus" });
  await page.keyboard.press("Shift+Tab");
  await expect(inbox).toBeFocused();
  for (let i = 0; i < 2; i++) {
    await page.keyboard.press("Shift+Tab");
  }
  await expect(row).toBeFocused();
  await expect(archive).toHaveCSS("opacity", "1");
});

visual("test_session_row_archive_button_without_hover", { ...mobile, hasTouch: true }, async (page, capture) => {
  await mount(page, "/");
  const home = page.getByRole("region", { name: "Environments and sessions" });
  const archive = home.getByRole("button", { name: "Archive Idle session", exact: true });
  await expect(archive).toHaveCSS("opacity", "1");
  await expect(archive).not.toHaveCSS("position", "absolute");
  await capture({ target: home });
});

visual("test_historical_session_row_and_read_only_detail", desktop, async (page, capture) => {
  await page.evaluate(() =>
    window.archiveControls.setHistoricalSession(window.archiveControls.DELETED_ENVIRONMENT_SESSION, false)
  );
  await mount(page, "/");
  const sessionList = page.getByRole("region", { name: "Environments and sessions" });
  await sessionList.getByRole("textbox", { name: "Search sessions" }).fill("Retained session");
  await expect(sessionList.getByText("Idle session", { exact: true })).toHaveCount(0);
  const row = sessionList.locator(".agentplane-sidebar-list-row.readonly").filter({ hasText: "Retained session" });
  await expect(row).toBeVisible();
  const group = row.locator("xpath=..");
  await expect(group.locator(".agentplane-sidebar-list-group-name")).toHaveText("Historical · deleted-environment");
  await expect(group.locator(".agentplane-sidebar-list-state-icon[data-status='historical']")).toHaveCount(1);
  await expect(group.getByRole("link")).toHaveCount(0);
  await expect(row.getByRole("button", { name: "Archive Retained session" })).toBeEnabled();
  await capture({ target: page.locator("#app"), checkpoint: "historical_session_row" });
  await row.locator(".agentplane-sidebar-list-row-name").click();
  await expect(page.getByRole("textbox", { name: "Session name" })).toHaveValue("Retained session");
  await expect(page.getByRole("textbox", { name: "Session name" })).toBeDisabled();
  await expect(page.getByText("Historical transcript · read only", { exact: true })).toBeVisible();
  await expect(
    page.getByText("Historical transcript. Showing retained history in read-only mode", { exact: false })
  ).toBeVisible();
  await expect(page.getByText("List the repository files.", { exact: true })).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Message" })).toHaveAttribute("placeholder", "Write a draft…");
  await expect(page.getByRole("button", { name: "Send", exact: true })).toBeDisabled();
  await page.getByRole("button", { name: "More", exact: true }).click();
  const menu = page.getByRole("menu");
  await expect(menu).toContainText("Historical record · no live Session");
  await expect(menu.getByText("Environment:", { exact: false })).toHaveCount(0);
  await expect(menu.getByText("Harness:", { exact: false })).toHaveCount(0);
  await expect(menu.getByRole("menuitem", { name: "Delivery history", exact: true })).toHaveCount(0);
  await expect(menu.getByRole("menuitem", { name: "Close Session", exact: true })).toHaveCount(0);
  await capture({ target: page.locator("#app"), checkpoint: "historical_session_read_only_detail" });
});
visual("test_off_screen_change_in_topbar", desktop, async (page, capture) => {
  await page.evaluate(() => window.archiveControls.ageOutage(2000));
  await mount(page, "/sessions/" + (await page.evaluate(() => window.archiveControls.IDLE_SESSION)));
  const sidebar = page.getByRole("navigation");
  const row = sidebar
    .locator(".agentplane-sidebar-list-row")
    .filter({ has: page.getByText("Idle session", { exact: true }) });
  await row.hover();
  await row.getByRole("button", { name: "Archive Idle session", exact: true }).click();
  await page.getByRole("button", { name: "Toggle navigation" }).click();
  await expect(page.locator(".agentplane-sidebar-open")).toHaveCount(0);
  await page.locator('[data-connection="changing"]').hover();
  await expect(page.getByText("Archive Idle session · 2 s", { exact: true })).toBeVisible();
  await capture();
});
