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
      h.mountRunningSession();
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
        h.mountRunningSession();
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
