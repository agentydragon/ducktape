import { desktop, mobile, run } from "./visual_page";
import { expect, it, vi } from "vitest";
import type { HistoryControls } from "./visual_entry";

import type { Page } from "playwright-core";
import type { FixtureSyncState } from "./fixture_history_sync";

vi.setConfig({ testTimeout: 30000 });

function variants(name: string) {
  return [
    { id: `${name}[desktop]`, viewport: desktop },
    { id: `${name}[mobile]`, viewport: mobile },
  ];
}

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

declare global {
  interface Window {
    historyControls: HistoryControls;
  }
}

it("shows elapsed time while waiting for Session history", async () => {
  await run("test_thread_waiting[mobile]", mobile, async (page, capture) => {
    const history = await mountHistory(page, "running", "waiting");
    await page.getByRole("status", { name: "Waiting for Session", exact: true }).waitFor({ state: "attached" });
    await history.evaluate((h) => h.ageOutage(6000));
    await page.getByText(/^Waiting for Session · \d+ s$/).waitFor();
    expect(await page.getByRole("status", { name: "Waiting for Session", exact: true }).isVisible()).toBe(true);
    await capture();
  });
});

it.each(variants("test_history_sync_unavailable"))(
  "keeps history visible through reconnect ($id)",
  async ({ id, viewport }) => {
    await run(id, viewport, async (page, capture) => {
      const history = await mountHistory(page, "running", "reconnecting", 90000);
      const stale = page.locator('.agentplane-last-seen[data-stale="true"]');
      await stale.getByRole("region", { name: "Session history" }).waitFor();
      await stale.getByText("Last seen").first().waitFor();
      await capture();
      await history.evaluate((h) => h.setState("live"));
      await expect.poll(() => stale.count(), { timeout: 15000 }).toBe(0);
      await page.getByRole("region", { name: "Session history" }).waitFor();
    });
  }
);

it("shows a named skeleton when catching up without saved history", async () => {
  await run("test_session_catching_up", desktop, async (page, capture) => {
    await mountHistory(page, "idle", "catchingUp", 6000);
    await page.locator('[data-thread-catchup="true"]').waitFor({ state: "attached" });
    const status = page.getByRole("status", { name: "Waiting for Session", exact: true });
    await expect.poll(() => status.filter({ hasText: "Waiting for Session · 6 s" }).isVisible()).toBe(true);
    await capture({ target: page.locator("#app") });
  });
});

it("marks saved rows last seen while catching up", async () => {
  await run("test_session_saved_rows_catching_up", desktop, async (page, capture) => {
    await mountHistory(page, "idle", "savedCatchingUp", 6000);
    await page.locator('[data-thread-catchup="true"]').waitFor({ state: "attached" });
    await page.locator('[data-thread-anchor="34"]').waitFor({ state: "attached" });
    const label = page.locator('.agentplane-last-seen[data-stale="true"] .agentplane-last-seen-label');
    await expect.poll(() => label.textContent()).toBe("Last seen");
    await capture({ target: page.locator("#app") });
  });
});

it("reports unavailable history on initial load", async () => {
  await run("test_session_sync_unavailable", desktop, async (page, capture) => {
    await mountHistory(page, "idle", "unavailable");
    await expect.poll(() => page.getByRole("alert").first().isVisible()).toBe(true);
    await capture({ target: page.locator("#app") });
  });
});

it.each([
  { id: "test_session_sync_reconnecting", viewport: desktop, age: 10000, standing: "degraded" },
  { id: "test_session_sync_reconnecting_phone[mobile]", viewport: mobile, age: 90000, standing: "stale" },
])("retains idle history when the connection is $standing", async ({ id, viewport, age, standing }) => {
  await run(id, viewport, async (page, capture) => {
    await mountHistory(page, "idle", "reconnecting", age);
    await page
      .locator(".agentplane-shell-main")
      .getByRole("img", { name: "Harness attached · ready for input", exact: true })
      .waitFor({ state: "attached" });
    await page.locator('[data-thread-anchor="34"]').waitFor({ state: "attached" });
    await expect.poll(() => page.locator(`[data-connection="${standing}"]`).count()).toBe(1);
    await capture();
  });
});

it.each(variants("test_dispatcher_workset"))(
  "reconciles Dispatcher commands when history arrives ($id)",
  async ({ id, viewport }) => {
    await run(id, viewport, async (page, capture) => {
      const ids = await page.evaluate(() => window.historyControls.dispatchWorkset());
      const controls = await mountHistory(page, "running", "unavailable");
      const command = (commandId: string) => page.locator(`[data-command-id="${commandId}"]`);
      const queued = command(ids.queued);
      const unknown = command(ids.unknown);
      const cancelled = command(ids.cancelled);
      const history = page.getByRole("region", { name: "Session history" });
      await expect.poll(() => queued.textContent()).toContain("Continue when the Environment is ready.");
      expect(await history.count()).toBe(0);
      await capture({ checkpoint: "pending_before_history" });

      await controls.evaluate((h) => h.setState("live"));
      await history.waitFor();
      await expect.poll(() => queued.count()).toBe(1);
      await expect.poll(() => unknown.textContent()).toContain("Outcome unknown");
      await expect.poll(() => cancelled.count()).toBe(0);
      await page.getByRole("button", { name: "Older delivery issues" }).waitFor();
      await expect.poll(() => page.getByRole("region", { name: "Dispatcher delivery" }).count()).toBe(0);
      await unknown.scrollIntoViewIfNeeded();
      await page.mouse.move(0, 0);
      await capture({ checkpoint: "workset", target: unknown });

      await unknown.getByRole("button", { name: "Outcome unknown · delivery details" }).click();
      const details = page.getByRole("dialog", { name: "Delivery details" });
      const expand = details.getByRole("button", { name: "Show full reason" });
      await expand.click();
      await expect.poll(() => details.textContent()).toContain("disconnected execution stream.");
      await expect.poll(() => expand.count()).toBe(0);
      await page.mouse.move(0, 0);
      await capture({ checkpoint: "workset_full_reason" });
    });
  }
);
