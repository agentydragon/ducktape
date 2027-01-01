import type {} from "./debug_history.fixture";
import type { Locator } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { desktop, mobile, visual } from "../../../../testing/frontend_visual/visual_page";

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
  scene: Parameters<Window["mountDebugHistory"]>[0],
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
  await expect(drawer.locator("[data-debug-observation]").first()).toContainText("Observation 6 · ITEM_STARTED");
  await expandObservation(drawer, 8, "TURN_COMPLETED", "HTTP 429");
});
drawerTest("latest_session_error_raw_phone", mobile, 560, "failed", (drawer) =>
  expandObservation(drawer, 6, "TURN_COMPLETED", "HTTP 429")
);
drawerTest("latest_session_interleaved_raw", "both", 800, "interleaved", async (drawer) => {
  await expect(drawer.locator(".ui-disclosure-summary")).toHaveText([
    "Observation 8 · ITEM_STARTED",
    "Observation 10 · HARNESS_USER_MESSAGE_CONFIRMED",
    "Observation 15 · ITEM_STARTED",
    "Observation 18 · TURN_COMPLETED",
  ]);
  await expandObservation(drawer, 10, "HARNESS_USER_MESSAGE_CONFIRMED", "Also inspect tests.");
});
drawerTest("latest_session_raw", "both", 340, "stderr", async (drawer) => {
  await expect(drawer.locator(".ui-disclosure-summary")).toHaveText([
    "Observation 31 · HARNESS_STDERR",
    "Observation 34 · ITEM_STARTED",
  ]);
});
drawerTest("stderr_disclosure", desktop, 540, "stderr", async (drawer) => {
  await expandObservation(drawer, 31, "HARNESS_STDERR", "harnessStderr");
  await expect(drawer.getByText("warning: fixture stderr", { exact: true })).toBeVisible();
});
