import type { Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { type Capture, visual } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./console.fixture";
import { MOCK_HAKU_UI } from "./mock_haku_ui";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

/** Runs `body` in both color schemes, with the framed Haku UI mocked. */
function consoleCase(
  name: string,
  [width, height]: readonly [number, number],
  body: (page: Page, capture: Capture) => Promise<void>
): void {
  for (const colorScheme of ["light", "dark"] as const) {
    visual(`${name}[${colorScheme}]`, { width, height, scale: 2, colorScheme }, async (page, capture) => {
      await page.route("https://haku-ui.test/**", (route) =>
        route.fulfill({ contentType: "text/html; charset=utf-8", body: MOCK_HAKU_UI })
      );
      await body(page, capture);
    });
  }
}

const shellReady = (page: Page) =>
  expect(page.frameLocator("iframe[src^='https://haku-ui.test/']").locator("main")).toBeAttached();

for (const [device, size] of [
  ["desktop", [1200, 800]],
  ["mobile", [390, 760]],
] as const) {
  consoleCase(`console-${device}`, size, async (page, capture) => {
    await page.evaluate(() => window.hakuConsole.mountConsole("embed"));
    await shellReady(page);
    await capture();
  });
}

consoleCase("capability-request", [1200, 800], async (page, capture) => {
  await page.evaluate(() => window.hakuConsole.mountCapabilityRequests());
  const drawer = page.locator(".haku-shell-drawer");
  await expect(drawer.getByLabel("Capability requests", { exact: true })).toBeVisible();
  await expect(page.getByText("Allow screen capture for a screenshot?", { exact: true })).toBeVisible();
  await expect(drawer.locator("button:has-text('Approve'):not(:disabled)")).toHaveCount(2);
  await capture({ clearHover: true });
});

consoleCase("not-found", [900, 600], async (page, capture) => {
  await page.evaluate(() => window.hakuConsole.mountConsole("notFound"));
  await expect(page.getByText("Page not found").first()).toBeVisible();
  await shellReady(page);
  await capture();
});

async function expectSettingsTab(page: Page, tab: string, readyText: string): Promise<void> {
  await expect(page.getByRole("tab", { name: tab })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByText(readyText, { exact: true }).first()).toBeVisible();
}

async function openSettings(page: Page): Promise<void> {
  await page.evaluate(() => window.hakuConsole.mountConsole("settings"));
  await shellReady(page);
  await expect(page.getByLabel("Loading Agents")).toBeHidden();
  await expectSettingsTab(page, "Agents", "Public Coder");
}

for (const [device, size] of [
  ["desktop", [1200, 1000]],
  ["mobile", [390, 760]],
] as const) {
  consoleCase(`settings-${device}`, size, async (page, capture) => {
    await openSettings(page);
    await capture();
  });
}

consoleCase("settings-system", [1200, 1000], async (page, capture) => {
  await openSettings(page);
  await page.getByRole("tab", { name: "System" }).click();
  await expectSettingsTab(page, "System", "Mixed revisions");
  await capture({ clearHover: true });

  await page.getByRole("tab", { name: "Agents" }).click();
  await expectSettingsTab(page, "Agents", "Public Coder");
});

consoleCase("session-expiring", [600, 420], async (page, capture) => {
  await page.evaluate(() => window.hakuConsole.mountSessionExpiring());
  await page.getByLabel("Session expiring soon").click();
  await expect(page.getByLabel("Console session", { exact: true })).toBeVisible();
  await capture({ clearHover: true });
});
