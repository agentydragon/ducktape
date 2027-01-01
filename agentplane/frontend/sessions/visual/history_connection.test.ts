import { desktop, mobile, visual } from "../../../../testing/frontend_visual/visual_page";
import { vi } from "vitest";
import { expect } from "playwright/test";
import type {} from "./history_connection.fixture";

import type { Page } from "playwright";
import type { FixtureSyncState } from "../../testing/fixture_history_sync";

vi.setConfig({ testTimeout: 30000 });

function mountHistory(page: Page, session: "idle" | "running", state: FixtureSyncState, age = 0) {
  return page.evaluateHandle(
    ({ session, state, age }) => {
      const h = window.historyControls;
      h.setState(state);
      if (age) h.ageOutage(age);
      h.mountSession(session);
      return h;
    },
    { session, state, age }
  );
}

visual("test_session_waiting_with_composer_at_bottom", "both", async (page, capture) => {
  const history = await mountHistory(page, "running", "waiting");
  const waiting = page.getByRole("status", { name: "Waiting for Session", exact: true });
  const transcript = page.getByRole("region", { name: "Session history" });
  const message = page.getByRole("textbox", { name: "Message" });
  const send = page.getByRole("button", { name: "Send", exact: true });
  await expect(waiting).toBeAttached();
  await expect(message).toBeVisible();
  await expect(send).toBeDisabled();
  const bottomGap = await send.evaluate((button) => window.innerHeight - button.getBoundingClientRect().bottom);
  expect(bottomGap).toBeGreaterThanOrEqual(0);
  expect(bottomGap).toBeLessThanOrEqual(16);

  await history.evaluate((h) => h.ageOutage(6000));
  await expect(waiting).toContainText(/^Waiting for Session · \d+ s$/);
  await expect(transcript).toHaveCount(0);
  await expect(page.locator('[data-connection="degraded"]')).toHaveCount(1);
  await capture();

  await history.evaluate((h) => h.setState("live"));
  await expect(transcript).toBeVisible();
  await expect(message).toBeVisible();
});

visual("test_history_sync_unavailable", "both", async (page, capture) => {
  const history = await mountHistory(page, "running", "reconnecting", 90000);
  const stale = page.locator('.agentplane-last-seen[data-stale="true"]');
  await stale.getByRole("region", { name: "Session history" }).waitFor();
  await stale.getByText("Last seen").first().waitFor();
  await capture();
  await history.evaluate((h) => h.setState("live"));
  await expect(stale).toHaveCount(0, { timeout: 15000 });
  await page.getByRole("region", { name: "Session history" }).waitFor();
});

visual("test_session_catching_up", desktop, async (page, capture) => {
  await mountHistory(page, "idle", "catchingUp", 6000);
  await page.locator('[data-session-catchup="true"]').waitFor({ state: "attached" });
  const status = page.getByRole("status", { name: "Waiting for Session", exact: true });
  await expect(status.filter({ hasText: "Waiting for Session · 6 s" })).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_session_saved_rows_catching_up", desktop, async (page, capture) => {
  await mountHistory(page, "idle", "savedCatchingUp", 6000);
  await page.locator('[data-session-catchup="true"]').waitFor({ state: "attached" });
  await page.locator('[data-session-anchor="34"]').waitFor({ state: "attached" });
  const label = page.locator('.agentplane-last-seen[data-stale="true"] .agentplane-last-seen-label');
  await expect(label).toHaveText("Last seen");
  await capture({ target: page.locator("#app") });
});

visual("test_session_sync_unavailable", desktop, async (page, capture) => {
  await mountHistory(page, "idle", "unavailable");
  await expect(page.getByRole("alert").first()).toBeVisible();
  await capture({ target: page.locator("#app") });
});

for (const { id, viewport, age, standing } of [
  { id: "test_session_sync_reconnecting", viewport: desktop, age: 10000, standing: "degraded" },
  { id: "test_session_sync_reconnecting_phone[mobile]", viewport: mobile, age: 90000, standing: "stale" },
]) {
  visual(id, viewport, async (page, capture) => {
    await mountHistory(page, "idle", "reconnecting", age);
    await page
      .locator(".agentplane-shell-main")
      .getByRole("img", { name: "Harness attached · ready for input", exact: true })
      .waitFor({ state: "attached" });
    await page.locator('[data-session-anchor="34"]').waitFor({ state: "attached" });
    await expect(page.locator(`[data-connection="${standing}"]`)).toHaveCount(1);
    await capture();
  });
}

visual("test_dispatcher_workset", "both", async (page, capture) => {
  const ids = await page.evaluate(() => window.historyControls.dispatchWorkset());
  const controls = await mountHistory(page, "running", "unavailable");
  const command = (commandId: string) => page.locator(`[data-command-id="${commandId}"]`);
  const queued = command(ids.queued);
  const unknown = command(ids.unknown);
  const cancelled = command(ids.cancelled);
  const history = page.getByRole("region", { name: "Session history" });
  await expect(queued).toContainText("Continue when the Environment is ready.");
  expect(await history.count()).toBe(0);
  await capture({ checkpoint: "pending_before_history" });

  await controls.evaluate((h) => h.setState("live"));
  await history.waitFor();
  await expect(queued).toHaveCount(1);
  await expect(unknown).toContainText("Outcome unknown");
  await expect(cancelled).toHaveCount(0);
  await page.getByRole("button", { name: "Older delivery issues" }).waitFor();
  await expect(page.getByRole("region", { name: "Dispatcher delivery" })).toHaveCount(0);
  await unknown.scrollIntoViewIfNeeded();
  await capture({ clearHover: true, checkpoint: "workset", target: unknown });

  await unknown.getByRole("button", { name: "Outcome unknown · delivery details" }).click();
  const details = page.getByRole("dialog", { name: "Delivery details" });
  const expand = details.getByRole("button", { name: "Show full reason" });
  await expand.click();
  await expect(details).toContainText("disconnected execution stream.");
  await expect(expand).toHaveCount(0);
  await capture({ clearHover: true, checkpoint: "workset_full_reason" });
});
