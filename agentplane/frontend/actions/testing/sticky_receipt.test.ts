import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual, mobile, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import { manageUpdates as example } from "./manage_updates";
import { mountExample } from "./presentation_cases";

vi.setConfig({ testTimeout: 60000 });
visual("test_sticky_receipt_scroll_round_trip", mobile, async (page, capture) => {
  const result = {
    content: [{ type: "text", text: JSON.stringify(example.result) }],
    structuredContent: example.result,
    isError: false,
  };
  await mountExample(page, mobile.width, "home_assistant", example.name, example.arguments, result, null);
  const sidebar = page.locator("[data-action-visual=sidebar]");
  await sidebar.locator(".agentplane-actions-sidebar-summary").click({ position: { x: 25, y: 8 } });
  await expect(sidebar.getByRole("button", { name: "Collapse ", exact: false })).toBeVisible();
  const history = page.locator("[data-action-visual=history]");
  const details = history.getByRole("button", { name: "Receipt details", exact: true });
  const align = (element: Element) => element.scrollIntoView({ block: "end" });
  await history.evaluate(align);
  await details.click();
  await expect(details).toHaveAttribute("aria-expanded", "true");
  await history.evaluate(align);
  await expect(history).toContainText(example.resultText);
  await expect(history.locator(".ui-code-block-placeholder")).toHaveCount(0);
  const reference = await capture({ checkpoint: "expanded", target: history });
  const position = await page.evaluate(() => window.scrollY);
  const bounds = await details.boundingBox();
  expect(bounds).not.toBeNull();
  for (const offset of [1, 2]) {
    await page.evaluate((offset) => window.scrollBy(0, -offset), offset);
    await waitForStable(page);
    expect(await page.evaluate(() => window.scrollY)).toBeLessThan(position);
    await history.evaluate(align);
    const restored = await capture({ checkpoint: "returned-from-" + offset + "px", target: history });
    expect(await page.evaluate(() => window.scrollY)).toBe(position);
    expect(await details.boundingBox()).toEqual(bounds);
    expect(restored.equals(reference)).toBe(true);
  }
});
