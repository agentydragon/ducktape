import { expect } from "playwright/test";
import { vi } from "vitest";
import { appMount, visual, desktop, mobile, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./session_inventory.fixture";

vi.setConfig({ testTimeout: 60000 });

const mount = appMount((route) => window.inventory.mountRoute(route));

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

visual("test_unplaced_sampler_session_list", "both", async (page, capture) => {
  await page.evaluate(() => window.inventory.addUnplacedSamplerSession());
  await mount(page, "/");
  const home = page.getByRole("region", { name: "Environments and sessions" });
  const row = home.locator(".agentplane-sidebar-list-row").filter({ hasText: "Unplaced Sampler session" });
  await expect(row).toBeVisible();
  await capture({ checkpoint: "full" });
  await capture({ checkpoint: "group", target: row.locator("..") });
});

visual("test_unplaced_sampler_session_composer", "both", async (page, capture) => {
  const sessionId = await page.evaluate(() => window.inventory.addUnplacedSamplerSession());
  await mount(page, "/sessions/" + sessionId);
  const field = page.getByRole("textbox", { name: "Message" });
  await expect(field).toBeEditable();
  const send = page.getByRole("button", { name: "Send", exact: true });
  await expect(send).toBeVisible();
  await field.fill("Continue without an Environment");
  await capture({ checkpoint: "full" });
  await capture({
    checkpoint: "composer",
    target: field.locator("../.."),
    include: page.locator(".agentplane-composer-controls").filter({ has: send }),
  });
});

visual("test_sessions_failed_turn", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.failedTurn(false));
  await mount(page, "/");
  await expect(page.locator(".agentplane-session-status-indicator[data-status='turn_error']").first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_session_executor_environments", "both", async (page, capture) => {
  const sessionId = await page.evaluate(() => window.inventory.addSessionWithExecutorEnvironments());
  await mount(page, "/sessions/" + sessionId);
  await expect(
    page.getByRole("heading", { name: "Sampler session with recorded executor Environments" })
  ).toBeVisible();
  const header = page.locator(".agentplane-topbar");
  const more = header.getByRole("button", { name: "More", exact: true });
  const menu = page.getByRole("menu");
  const item = menu.getByRole("menuitem", { name: "Executor Environments", exact: true });
  const dialog = page.getByRole("dialog", { name: "Executor Environments", exact: true });
  await expect(more).toBeVisible();
  // The list must not take space in the Session view.
  await expect(page.getByText("Not in inventory", { exact: true })).toHaveCount(0);
  await capture({ checkpoint: "full" });

  await more.click();
  await expect(item).toBeVisible();
  await capture({ checkpoint: "executor-environments-menu", target: header, include: menu });
  await item.click();
  await expect(menu).toBeHidden();
  await expect(dialog.getByText("Not in inventory", { exact: true })).toBeVisible();
  await expect(dialog.getByRole("link", { name: "ready-environment" })).toBeVisible();
  await expect(dialog.getByRole("link", { name: "suspended-environment" })).toBeVisible();
  await capture({ checkpoint: "executor-environments-dialog-full" });
  await capture({ checkpoint: "executors", target: dialog });
  await dialog.getByRole("button", { name: "Close Executor Environments" }).click();
  await expect(dialog).toBeHidden();
});

visual("test_sessions_provisioning", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.addProvisioningEnvironment());
  await mount(page, "/");
  await expect(page.locator('a[href="#/environments/test-provisioning"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_sessions_updates_disconnected", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.sessionFlags.set("sessionDatabaseDisconnected"));
  await mount(page, "/");
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_sessions_watch_stale", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.dropEnvironmentWatches());
  await mount(page, "/");
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_session_list_waiting", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.wait("sessions"));
  await page.evaluate(() => window.inventory.ageOutage(6000));
  await mount(page, "/");
  const sessionList = page.getByRole("region", { name: "Environments and sessions" });
  await expect(sessionList.getByText(/^Waiting for Sessions · \d+ s$/)).toBeVisible();
  await capture({ target: sessionList });
});

visual("test_environment_sessions_waiting", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.wait("sessions"));
  await page.evaluate(() => window.inventory.ageOutage(6000));
  await mount(page, "/environments/ready-environment");
  const panel = page.getByRole("tabpanel", { name: "Sessions" });
  await expect(panel.getByText(/^Waiting for Sessions · \d+ s$/)).toBeVisible();
  await capture({ target: panel });
});

visual("test_environment_sessions_with_recorded_sampler_use", "both", async (page, capture) => {
  await page.evaluate(() => window.inventory.addSamplerSessionWithRecordedExecutor());
  await mount(page, "/environments/ready-environment");
  const panel = page.getByRole("tabpanel", { name: "Sessions" });
  const table = panel.getByRole("table");
  await expect(table.getByRole("button", { name: "Idle session", exact: true })).toBeVisible();
  await capture({ checkpoint: "full" });
  await capture({ checkpoint: "sessions", target: table });
});

visual("test_open_sampler_session_from_its_recorded_executor", desktop, async (page) => {
  const sessionId = await page.evaluate(() => window.inventory.addSamplerSessionWithRecordedExecutor());
  await mount(page, "/environments/ready-environment");
  const sessions = page.getByRole("tabpanel", { name: "Sessions" }).getByRole("table");
  await sessions.getByRole("button", { name: "Sampler session with recorded executor", exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`/sessions/${sessionId}$`));
  await expect(
    page.getByRole("heading", { name: "Sampler session with recorded executor", exact: true })
  ).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Message" })).toBeEditable();
});

visual("test_session_list_waits_for_environments", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.wait("environments"));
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
  // The Drafts button is marked until the typed text has synced.
  await expect(page.getByRole("button", { name: "Drafts", exact: true })).toBeVisible();
  await capture();
});

visual("test_session_inventory_stale", desktop, async (page, capture) => {
  await page.evaluate(() => window.inventory.dropEnvironmentWatches());
  await mount(page, "/sessions/" + (await page.evaluate(() => window.inventory.IDLE_SESSION)));
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await expect(page.locator('[data-session-anchor="34"]').first()).toBeAttached();
  await capture();
});

visual("test_session_inventory_stale_phone", mobile, async (page, capture) => {
  await page.evaluate(() => window.inventory.dropEnvironmentWatches());
  await mount(page, "/sessions/" + (await page.evaluate(() => window.inventory.DELETED_ENVIRONMENT_SESSION)));
  await expect(page.locator(':text("Current availability unknown")').first()).toBeAttached();
  await expect(page.locator('[data-session-anchor="34"]').first()).toBeAttached();
  await capture();
});

visual("test_session_inventory_dropped", "both", async (page, capture) => {
  await page.evaluate(() => window.inventory.environmentFlags.set("inventoryStreamDropped"));
  await page.evaluate(() => window.inventory.ageOutage(90000));
  await mount(page, "/sessions/" + (await page.evaluate(() => window.inventory.IDLE_SESSION)));
  await expect(page.locator('[data-connection="stale"]').first()).toBeAttached();
  await expect(page.locator('[data-session-anchor="34"]').first()).toBeAttached();
  await capture();
});

for (const [id, size, stream, route, waiting, header] of [
  ["session-list", desktop, "sessions", "/", "Sessions", null],
  ["environments", desktop, "environments", "/environments", "Environments", "Name"],
  ["environments-mobile", mobile, "environments", "/environments", "Environments", "Name"],
  ["health", desktop, "health", "/system", "Health checks", "Component"],
] as const) {
  visual(`test_skeleton_rows_are_as_tall_as_loaded_rows[${id}]`, size, async (page) => {
    await page.evaluate((stream) => {
      window.inventory.wait(stream);
      window.inventory.ageOutage(1000);
    }, stream);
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
