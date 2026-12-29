/// <reference types="node" />
import type {} from "./dock.fixture";
import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { appMount, desktop, visual } from "../../../../testing/frontend_visual/visual_page";

vi.setConfig({ testTimeout: 90000 });
const mount = appMount((route) => window.dockVisual.mountApp(route));

async function openSession(page: Page, name: string) {
  await page.locator(".agentplane-sidebar-list-row", { hasText: name }).click();
}

// Desktop docks the Session browser, the Actions queue and an opened Session side by side; a phone
// shows the opened Session alone, the other panes one pick away.
visual("test_dock_opens_session_beside_browser", "both", async (page, capture) => {
  await mount(page, "/dock");
  await openSession(page, "Idle session");
  await expect(page.getByRole("textbox", { name: "Session name", exact: true })).toHaveValue("Idle session");
  await capture({ target: page.locator("#app") });
});

visual("test_dock_restores_saved_workspace", desktop, async (page, capture) => {
  await mount(page, "/dock");
  await openSession(page, "Idle session");
  await expect(page.locator(".dv-tab", { hasText: "Idle session" })).toBeVisible();
  await openSession(page, "Running session");
  await expect(page.locator(".dv-tab", { hasText: "Running session" })).toBeVisible();
  // The fixture bundle clears localStorage when it loads, so leave the dock and come back instead of reloading.
  await page.evaluate(() => (window.location.hash = "/environments"));
  await expect(page.locator(".dv-tab")).toHaveCount(0);
  await page.evaluate(() => (window.location.hash = "/dock"));
  await expect(page.locator(".dv-tab", { hasText: "Idle session" })).toBeVisible();
  await expect(page.locator(".dv-tab", { hasText: "Running session" })).toBeVisible();
  await capture({ target: page.locator("#app") });
});
