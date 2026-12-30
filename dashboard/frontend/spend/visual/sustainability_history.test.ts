import type { Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual } from "../../../../testing/frontend_visual/visual_page";
import { desktop, expectFitsWidth, expectTooltip, fitViewportToPage, narrowPhone, phone } from "./page_checks";
import { dashboard, type Scenario } from "./sustainability_data";
import type {} from "./sustainability_history.fixture";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

async function openHistory(page: Page, scenario: Scenario) {
  await page.evaluate((data) => window.sustainabilityHistory.mountHistory(data), dashboard(scenario));
  const history = page.getByRole("region", { name: "Spending and funding history" });
  const canvas = history.getByRole("img", { name: "Annual funding including taxes by day" });
  await expect(canvas).toBeVisible();
  return { history, canvas };
}

for (const colorScheme of ["light", "dark"] as const) {
  visual(`sustainability-history-colors-${colorScheme}`, { ...desktop, colorScheme }, async (page, capture) => {
    const { history, canvas } = await openHistory(page, "all_windows");
    const swatches = history
      .getByRole("group", { name: "Visible history windows" })
      .locator('label span[aria-hidden="true"]');
    await expect(swatches).toHaveCount(3);
    const colors = await swatches.evaluateAll((elements) =>
      elements.map((element) => (getComputedStyle(element).borderTopColor.match(/[0-9]+/g) ?? []).map(Number))
    );
    // Each average has a different dominant color channel, in window order.
    expect(colors.map((color) => color.indexOf(Math.max(...color)))).toEqual([2, 0, 1]);
    await expect
      .poll(() =>
        canvas.evaluate((element, colors) => {
          const canvas = element as HTMLCanvasElement;
          const pixels = canvas.getContext("2d")!.getImageData(0, 0, canvas.width, canvas.height).data;
          const missing = new Set(colors.map(String));
          for (let i = 0; i < pixels.length && missing.size > 0; i += 4) {
            if (pixels[i + 3] === 255) missing.delete(String([pixels[i], pixels[i + 1], pixels[i + 2]]));
          }
          return [...missing];
        }, colors)
      )
      .toEqual([]);
    await capture({ target: history });
  });
}

for (const viewport of [desktop, phone, narrowPhone]) {
  visual(`sustainability-shared-history-tooltip-${viewport.width}`, viewport, async (page, capture) => {
    const { history, canvas } = await openHistory(page, "single_point");
    const tooltip = page.getByRole("tooltip", { name: "History ending October 14, 2026" });
    await fitViewportToPage(page);
    await canvas.hover();
    await expectTooltip(tooltip);
    for (const [xFraction, yFraction] of [
      [0.2, 0.25],
      [0.5, 0.5],
      [0.8, 0.75],
    ]) {
      const size = (await canvas.boundingBox())!;
      const position = { x: size.width * xFraction, y: size.height * yFraction };
      await canvas.hover({ position });
      await expectTooltip(tooltip);
      // Hovering can scroll the canvas into view.
      const bounds = (await canvas.boundingBox())!;
      const box = (await tooltip.boundingBox())!;
      const [x, y] = [bounds.x + position.x, bounds.y + position.y];
      expect(
        box.x <= x && x <= box.x + box.width && box.y <= y && y <= box.y + box.height,
        "history tooltip covers the pointer"
      ).toBe(false);
    }
    await expect(tooltip).toContainText("30-day average · from Sep 15, 2026");
    await expect(tooltip).toContainText("90-day average · from Jul 17, 2026");
    await expect(tooltip).toContainText("365-day average · from Oct 15, 2025");
    await expect(tooltip).not.toContainText("day window");
    await expectFitsWidth(page);
    await capture({
      label: `${viewport.width}px common endpoint and each average's inclusive start date`,
      target: history,
      include: tooltip,
    });
  });
}

visual("sustainability-history-tooltip-on-touch", { ...phone, hasTouch: true }, async (page) => {
  const { canvas } = await openHistory(page, "single_point");
  // After a tap, headless shell sends a mouse-leave that full Chromium doesn't. The chart would close its tooltip.
  await canvas.evaluate((element) =>
    element.addEventListener("mouseout", (event) => event.stopImmediatePropagation(), { capture: true })
  );
  await canvas.tap();
  await expectTooltip(page.getByRole("tooltip", { name: "History ending October 14, 2026" }));
});
