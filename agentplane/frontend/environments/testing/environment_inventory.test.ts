import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { visual, desktop } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./environment_inventory_controls";

declare global {
  interface Window {
    environments: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.environments.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}

visual("test_environments_waiting", desktop, async (page, capture) => {
  await page.evaluate(() => window.environments.setFlag("inventoryWaiting"));
  await page.evaluate(() => window.environments.ageOutage(6000));
  await mount(page, "/environments");
  const rows = page.locator('tbody[role="status"][aria-label="Waiting for Environments"]');
  await expect(rows).toHaveText(/^Waiting for Environments · \d+ s$/);
  const table = page.locator("table").filter({ has: rows });
  await table.scrollIntoViewIfNeeded();
  await capture({ target: table });
});

visual("test_environments", "both", async (page, capture) => {
  await page.evaluate(() => window.environments.addSuspendedEnvironments());
  await mount(page, "/environments");
  await expect(page.locator('[aria-label="Wake on message for ready-environment"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_environment_setting_change_in_flight", desktop, async (page, capture) => {
  await page.evaluate(() => window.environments.ageOutage(2000));
  await mount(page, "/environments");
  const checkbox = page.locator('input[aria-label="Wake on message for ready-environment"]:visible');
  await checkbox.click();
  await expect(checkbox).toBeDisabled();
  await page.locator('[role="status"][aria-label="Change wake on message for ready-environment"]:visible').hover();
  await expect(page.getByText("Change wake on message for ready-environment · 2 s", { exact: true })).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_runtime_assignment_inventory", "both", async (page, capture) => {
  await page.evaluate(() => window.environments.addSuspendedEnvironments());
  await mount(page, "/environments");
  const section = page.locator('[aria-labelledby="runtime-assignments-title"]');
  const table = section.getByRole("table", { name: "Runtime assignments" });
  await expect(table).toContainText("ready-environment");
  await expect(table).toContainText("10.42.0.18:7443");
  await expect(table).toContainText("SERVING");
  await expect(table).toContainText("runtime-boot-12");
  await section.scrollIntoViewIfNeeded();
  await capture({ target: section });
});

visual("test_environments_stale", desktop, async (page, capture) => {
  await page.evaluate(() => window.environments.setFlag("watchStale"));
  await page.evaluate(() => window.environments.ageOutage(90000));
  await mount(page, "/environments");
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});
