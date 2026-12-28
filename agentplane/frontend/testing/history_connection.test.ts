import { desktop, mobile, run } from "./visual_page";
import { expect, it } from "vitest";
import type { HistoryControls } from "./visual_entry";

declare global {
  interface Window {
    historyControls: HistoryControls;
  }
}

it("shows elapsed time while waiting for Session history", async () => {
  await run("test_thread_waiting[mobile]", mobile, async (page, capture) => {
    const history = await page.evaluateHandle(() => window.historyControls);
    await history.evaluate((h) => {
      h.setState("waiting");
      h.mountSession("running");
    });
    await page.getByRole("status", { name: "Waiting for Session", exact: true }).waitFor({ state: "attached" });
    await history.evaluate((h) => h.ageOutage(6000));
    await page.getByText(/^Waiting for Session · \d+ s$/).waitFor();
    expect(await page.getByRole("status", { name: "Waiting for Session", exact: true }).isVisible()).toBe(true);
    await capture();
  });
}, 30000);

it.each([
  { name: "desktop", viewport: desktop },
  { name: "mobile", viewport: mobile },
])(
  "keeps history visible through reconnect ($name)",
  async ({ name, viewport }) => {
    await run(`test_history_sync_unavailable[${name}]`, viewport, async (page, capture) => {
      const history = await page.evaluateHandle(() => window.historyControls);
      await history.evaluate((h) => {
        h.setState("reconnecting");
        h.ageOutage(90000);
        h.mountSession("running");
      });
      const stale = page.locator('.agentplane-last-seen[data-stale="true"]');
      await stale.getByRole("region", { name: "Session history" }).waitFor();
      await stale.getByText("Last seen").first().waitFor();
      await capture();
      await history.evaluate((h) => h.setState("live"));
      await expect.poll(() => stale.count(), { timeout: 15000 }).toBe(0);
      await page.getByRole("region", { name: "Session history" }).waitFor();
    });
  },
  30000
);

it("shows a named skeleton when catching up without saved history", async () => {
  await run("test_session_catching_up", desktop, async (page, capture) => {
    await page.evaluate(() => {
      const h = window.historyControls;
      h.setState("catchingUp");
      h.ageOutage(6000);
      h.mountSession("idle");
    });
    await page.locator('[data-thread-catchup="true"]').waitFor({ state: "attached" });
    const status = page.getByRole("status", { name: "Waiting for Session", exact: true });
    await expect.poll(() => status.filter({ hasText: "Waiting for Session · 6 s" }).isVisible()).toBe(true);
    await capture({ target: page.locator("#app") });
  });
}, 30000);

it("marks saved rows last seen while catching up", async () => {
  await run("test_session_saved_rows_catching_up", desktop, async (page, capture) => {
    await page.evaluate(() => {
      const h = window.historyControls;
      h.setState("savedCatchingUp");
      h.ageOutage(6000);
      h.mountSession("idle");
    });
    await page.locator('[data-thread-catchup="true"]').waitFor({ state: "attached" });
    await page.locator('[data-thread-anchor="34"]').waitFor({ state: "attached" });
    const label = page.locator('.agentplane-last-seen[data-stale="true"] .agentplane-last-seen-label');
    await expect.poll(() => label.textContent()).toBe("Last seen");
    await capture({ target: page.locator("#app") });
  });
}, 30000);

it("reports unavailable history on initial load", async () => {
  await run("test_session_sync_unavailable", desktop, async (page, capture) => {
    await page.evaluate(() => {
      window.historyControls.setState("unavailable");
      window.historyControls.mountSession("idle");
    });
    await expect.poll(() => page.getByRole("alert").first().isVisible()).toBe(true);
    await capture({ target: page.locator("#app") });
  });
}, 30000);

it.each([
  { id: "test_session_sync_reconnecting", viewport: desktop, age: 10000, standing: "degraded" },
  { id: "test_session_sync_reconnecting_phone[mobile]", viewport: mobile, age: 90000, standing: "stale" },
])(
  "retains idle history when the connection is $standing",
  async ({ id, viewport, age, standing }) => {
    await run(id, viewport, async (page, capture) => {
      await page.evaluate((ms) => {
        const h = window.historyControls;
        h.setState("reconnecting");
        h.ageOutage(ms);
        h.mountSession("idle");
      }, age);
      await page
        .locator(".agentplane-shell-main")
        .getByRole("img", { name: "Harness attached · ready for input", exact: true })
        .waitFor({ state: "attached" });
      await page.locator('[data-thread-anchor="34"]').waitFor({ state: "attached" });
      await expect.poll(() => page.locator(`[data-connection="${standing}"]`).count()).toBe(1);
      await capture();
    });
  },
  30000
);

it.each([
  { name: "desktop", viewport: desktop },
  { name: "mobile", viewport: mobile },
])(
  "reconciles Dispatcher commands when history arrives ($name)",
  async ({ name, viewport }) => {
    await run(`test_dispatcher_workset[${name}]`, viewport, async (page, capture) => {
      const controls = await page.evaluateHandle(() => window.historyControls);
      await controls.evaluate((h) => {
        h.dispatchWorkset();
        h.setState("unavailable");
        h.mountSession("running");
      });
      const queued = page.locator('[data-command-id="7988d401-0000-4000-8000-000000000002"]');
      const unknown = page.locator('[data-command-id="5034baaf-0000-4000-8000-000000000001"]');
      const cancelled = page.locator('[data-command-id="2e08b63a-0000-4000-8000-000000000003"]');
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
  },
  30000
);
