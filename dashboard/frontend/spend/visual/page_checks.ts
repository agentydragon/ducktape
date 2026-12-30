import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";

import { inViewport, type Viewport } from "../../../../testing/frontend_visual/visual_page";

export const desktop: Viewport = { width: 1280, height: 960, scale: 1 };
export const phone: Viewport = { width: 390, height: 844, scale: 1 };
export const narrowPhone: Viewport = { width: 320, height: 720, scale: 1 };

export async function expectFitsWidth(page: Page): Promise<void> {
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
}

/** Expects a fully opaque tooltip that the viewport doesn't clip. */
export async function expectTooltip(tooltip: Locator): Promise<void> {
  await expect(tooltip).toHaveCSS("opacity", "1");
  await inViewport(tooltip);
}

/** Grows the viewport to the page before a hover opens a tooltip.
 *
 * A capture taller than the viewport resizes it, which can move the chart from under the pointer.
 */
export async function fitViewportToPage(page: Page): Promise<void> {
  const [width, height] = await page.evaluate(() => [window.innerWidth, document.documentElement.scrollHeight]);
  await page.setViewportSize({ width, height });
}

/** Opens a Mantine accordion item. The mount turns its height transition off. */
export async function openDisclosure(control: Locator): Promise<void> {
  await control.click();
  await expect(control).toHaveAttribute("aria-expanded", "true");
}
