import { expect } from "playwright/test";
import { vi } from "vitest";
import { appMount, visual, desktop } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./environment_inventory.fixture";

vi.setConfig({ testTimeout: 60000 });

const mount = appMount((route) => window.environments.mountRoute(route));

visual("test_environment_title_bar_desktop_and_phone", "both", async (page, capture) => {
  await mount(page, "/environments/ready-environment");
  const title = page.locator(".agentplane-page-title-bar");
  await expect(title.getByRole("button", { name: "Environments" })).toBeVisible();
  await expect(title.getByText("ready-environment", { exact: true })).toBeVisible();
  await capture({ target: page.locator(".agentplane-topbar") });
});

visual("test_environments_waiting", desktop, async (page, capture) => {
  await page.evaluate(() => window.environments.environmentFlags.set("inventoryWaiting"));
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
  await expect(table.getByRole("link", { name: "ready-environment" })).toHaveAttribute(
    "href",
    "#/environments/ready-environment"
  );
  await expect(table).toContainText("10.42.0.18:7443");
  await expect(table).toContainText("SERVING");
  await expect(table).toContainText("runtime-boot-12");
  await section.scrollIntoViewIfNeeded();
  await capture({ target: section });
});

visual("test_environments_stale", desktop, async (page, capture) => {
  await page.evaluate(() => window.environments.environmentFlags.set("watchStale"));
  await page.evaluate(() => window.environments.ageOutage(90000));
  await mount(page, "/environments");
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_environment_row_context_menu", "touch", async (page, capture) => {
  await mount(page, "/environments");
  const link = page.getByRole("link", { name: "suspended-environment", exact: true }).first();
  await expect(link).toBeVisible();
  if (page.viewportSize()!.width >= 560) {
    await link.click({ button: "right" });
  } else {
    await link.scrollIntoViewIfNeeded();
    const box = (await link.boundingBox())!;
    const touch = { pointerType: "touch", pointerId: 1, isPrimary: true, clientX: box.x + 10, clientY: box.y + 10 };
    await page.clock.install({ time: await page.evaluate(() => Date.now()) });
    await link.dispatchEvent("pointerdown", touch);
    await page.clock.fastForward(600);
    await link.dispatchEvent("pointerup", touch);
    await link.dispatchEvent("click");
    await page.clock.fastForward(250);
  }
  const menu = page.getByRole("menu");
  await expect(menu.getByRole("menuitem", { name: "Resume" })).toBeVisible();
  await expect(menu.getByRole("menuitem", { name: "Copy link" })).toBeVisible();
  await capture();
  await menu.getByRole("menuitem", { name: "Delete" }).click();
  await expect(page.getByRole("dialog", { name: "Delete suspended-environment?" })).toBeVisible();
});
