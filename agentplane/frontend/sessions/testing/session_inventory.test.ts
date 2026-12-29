import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { visual, desktop, mobile, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./session_inventory_controls";

declare global {
  interface Window {
    inventory: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.inventory.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}

visual("test_sessions", desktop, async (page, capture) => {
  await mount(page, "/");
  await expect(
    page.locator("a.agentplane-sidebar-list-group-link .agentplane-sidebar-list-group-name").first()
  ).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_sessions_phone", mobile, async (page, capture) => {
  await mount(page, "/");
  const home = page.getByRole("region", { name: "Environments and sessions" });
  await expect(home.locator(".agentplane-sidebar-list-row-detail time").first()).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_sessions_failed_turn", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.failedTurn(false));
  await mount(page, "/");
  await expect(page.locator(".agentplane-session-status-indicator[data-status='turn_error']").first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_sessions_provisioning", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.addProvisioningEnvironment());
  await mount(page, "/");
  await expect(page.locator('a[href="#/environments/test-provisioning"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_sessions_updates_disconnected", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.setFlag("sessionDatabaseDisconnected"));
  await mount(page, "/");
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_sessions_watch_stale", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.setFlag("watchStale"));
  await page.evaluate(() => window.inventory.ageOutage(90000));
  await mount(page, "/");
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_session_list_waiting", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.setFlag("sessionsWaiting"));
  await page.evaluate(() => window.inventory.ageOutage(6000));
  await mount(page, "/");
  const sessionList = page.getByRole("region", { name: "Environments and sessions" });
  await expect(sessionList.getByText(/^Waiting for Sessions · \d+ s$/)).toBeVisible();
  await capture({ target: sessionList });
});

visual("test_environment_sessions_waiting", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.setFlag("sessionsWaiting"));
  await page.evaluate(() => window.inventory.ageOutage(6000));
  await mount(page, "/environments/ready-environment");
  const panel = page.getByRole("tabpanel", { name: "Sessions" });
  await expect(panel.getByText(/^Waiting for Sessions · \d+ s$/)).toBeVisible();
  await capture({ target: panel });
});

visual("test_session_list_waits_for_environments", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.setFlag("inventoryWaiting"));
  await page.evaluate(() => window.inventory.ageOutage(6000));
  await mount(page, "/");
  const sessionList = page.getByRole("region", { name: "Environments and sessions" });
  await expect(sessionList.getByRole("status", { name: "Waiting for Environments" }).first()).toBeVisible();
  await expect(sessionList.getByText("Idle session", { exact: true })).toBeVisible();
  await capture({ target: sessionList });
});

visual("test_session_deleted_environment", "both", async (page, capture) => {
  await mount(page, "/sessions/" + (await page.evaluate(() => window.inventory.DELETED_ENVIRONMENT_SESSION)));
  await expect(page.getByRole("button", { name: "Attach and resume" })).toBeVisible();
  await expect(page.locator('[aria-label="Session detached · previous Environment deleted"]').first()).toBeAttached();
  await expect(page.getByText("Session detached. Messages queue until you attach", { exact: false })).toBeVisible();
  await capture();
});

visual("test_session_suspended_environment", "both", async (page, capture) => {
  await mount(page, "/sessions/" + (await page.evaluate(() => window.inventory.SUSPENDED_SESSION)));
  await expect(page.locator('[aria-label="Environment suspended"]').first()).toBeAttached();
  const field = page.getByRole("textbox", { name: "Message" });
  await expect(field).toBeEditable();
  await expect(field).toHaveAttribute(
    "placeholder",
    "Environment is suspended. Wake on message is off; submitted commands stay queued until you resume it manually."
  );
  await expect(page.getByText("Environment is suspended.", { exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Interrupt" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Send" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Resume Environment" })).toBeVisible();
  await expect(page.locator('[data-session-anchor="34"]').first()).toBeAttached();
  await field.fill("Pick up the rollout review after resuming.");
  await field.press("Enter");
  await expect(field).toHaveValue("Pick up the rollout review after resuming.");
  await capture();
});

visual("test_session_inventory_stale", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.setFlag("watchStale"));
  await page.evaluate(() => window.inventory.ageOutage(90000));
  await mount(page, "/sessions/" + (await page.evaluate(() => window.inventory.IDLE_SESSION)));
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await expect(page.locator('[data-session-anchor="34"]').first()).toBeAttached();
  await capture();
});

visual("test_session_inventory_stale_phone", mobile, async (page, capture) => {
  await page.evaluate(() => window.inventory.setFlag("watchStale"));
  await page.evaluate(() => window.inventory.ageOutage(90000));
  await mount(page, "/sessions/" + (await page.evaluate(() => window.inventory.DELETED_ENVIRONMENT_SESSION)));
  await expect(page.locator(':text("Current availability unknown")').first()).toBeAttached();
  await expect(page.locator('[data-session-anchor="34"]').first()).toBeAttached();
  await capture();
});

visual("test_session_inventory_dropped", "both", async (page, capture) => {
  await page.evaluate(() => window.inventory.setFlag("inventoryStreamDropped"));
  await page.evaluate(() => window.inventory.ageOutage(90000));
  await mount(page, "/sessions/" + (await page.evaluate(() => window.inventory.IDLE_SESSION)));
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await expect(page.locator('[data-session-anchor="34"]').first()).toBeAttached();
  await capture();
});

for (const [id, size, flag, route, waiting, header] of [
  ["session-list", desktop, "sessionsWaiting", "/", "Sessions", null],
  ["environments", desktop, "inventoryWaiting", "/environments", "Environments", "Name"],
  ["environments-mobile", mobile, "inventoryWaiting", "/environments", "Environments", "Name"],
  ["health", desktop, "healthChecksWaiting", "/system", "Health checks", "Component"],
] as const) {
  visual(`test_skeleton_rows_are_as_tall_as_loaded_rows[${id}]`, size, async (page) => {
    await page.evaluate((flag) => {
      window.inventory.setFlag(flag);
      window.inventory.ageOutage(1000);
    }, flag);
    await mount(page, route);
    await expect(page.getByRole("status", { name: "Waiting for " + waiting, exact: true }).first()).toBeVisible();
    const rows = header
      ? page
          .locator("table")
          .filter({ has: page.getByRole("columnheader", { name: header, exact: true }) })
          .locator("tbody > tr")
      : page.getByRole("region", { name: "Environments and sessions" }).locator(".agentplane-sidebar-list-row");
    async function heights() {
      await waitForStable(page);
      return rows.evaluateAll((rows) => rows.map((row) => row.getBoundingClientRect().height));
    }
    const skeleton = await heights();
    await page.reload();
    await mount(page, route);
    await expect(rows.first()).toBeVisible();
    const loaded = await heights();
    // Exclude the borderless last row from both measurements.
    const plainest = Math.min(...loaded.slice(0, -1));
    expect(skeleton.length).toBeGreaterThan(1);
    for (const height of skeleton.slice(0, -1)) expect(Math.abs(height - plainest)).toBeLessThanOrEqual(1);
  });
}
