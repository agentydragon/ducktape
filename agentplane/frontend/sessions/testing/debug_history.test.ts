import type { Locator } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { desktop, mobile, visual } from "../../../../testing/frontend_visual/visual_page";
import type { mountDebugHistory } from "./debug_history_entry";

declare global {
  interface Window {
    mountDebugHistory: typeof mountDebugHistory;
  }
}
vi.setConfig({ testTimeout: 30000 });
async function expandObservation(drawer: Locator, cursor: number, kind: string, content: string) {
  const row = drawer.locator(`[data-debug-observation="${cursor}"]`);
  const summary = row.locator(".ui-disclosure-summary");
  await expect(summary).toHaveText(`Observation ${cursor} · ${kind}`);
  await summary.click();
  await expect(row.locator(".ui-code-block")).toContainText(content);
}

function drawerTest(
  name: string,
  viewport: typeof desktop | "both",
  height: number,
  scene: Parameters<typeof mountDebugHistory>[0],
  check: (drawer: Locator) => Promise<void>
) {
  visual("test_debug_history_" + name, viewport, async (page, capture, { width }) => {
    await page.setViewportSize({ width, height });
    await page.evaluate((scene) => window.mountDebugHistory(scene), scene);
    await page.getByRole("button", { name: "Debug history" }).click();
    await page.mouse.move(0, 0);
    const drawer = page.getByRole("dialog", { name: "Chronological debug" });
    await check(drawer);
    await expect(drawer.locator("[data-debug-observation]").last()).toBeInViewport({ ratio: 1 });
    await capture({ target: drawer });
  });
}
drawerTest("latest_session_error_raw", desktop, 520, "failedAfterContent", async (drawer) => {
  await expect(drawer.locator("[data-debug-observation]").first()).toContainText("Observation 6 · item_started");
  await expandObservation(drawer, 8, "turn_completed", "HTTP 429");
});
drawerTest("latest_session_error_raw_phone", mobile, 560, "failed", (drawer) =>
  expandObservation(drawer, 6, "turn_completed", "HTTP 429")
);
drawerTest("latest_session_interleaved_raw", "both", 800, "interleaved", async (drawer) => {
  await expect(drawer.locator(".ui-disclosure-summary")).toHaveText([
    "Observation 8 · item_started",
    "Observation 10 · harness_user_message_confirmed",
    "Observation 15 · item_started",
    "Observation 18 · turn_completed",
  ]);
  await expandObservation(drawer, 10, "harness_user_message_confirmed", "Also inspect tests.");
});
drawerTest("latest_session_raw", "both", 340, "stderr", async (drawer) => {
  await expect(drawer.locator(".ui-disclosure-summary")).toHaveText([
    "Observation 31 · harness_stderr",
    "Observation 34 · item_started",
  ]);
});
drawerTest("stderr_disclosure", desktop, 540, "stderr", async (drawer) => {
  await expandObservation(drawer, 31, "harness_stderr", "harnessStderr");
  await expect(drawer.getByText("warning: fixture stderr", { exact: true })).toBeVisible();
});
