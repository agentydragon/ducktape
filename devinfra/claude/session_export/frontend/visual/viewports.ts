import type { Capture, Viewport } from "../../../../../testing/frontend_visual/visual_page";
import type { Page } from "playwright";

export const DESKTOP: Viewport = { width: 1200, height: 800, scale: 1, colorScheme: "light" };
export const PHONE: Viewport = { width: 420, height: 900, scale: 1, colorScheme: "light" };
export const BOTH: [string, Viewport][] = [
  ["desktop", DESKTOP],
  ["mobile", PHONE],
];

/** Captures the page without hover states. */
export async function captureApp(page: Page, capture: Capture): Promise<void> {
  await capture({ target: page.locator("#app"), clearHover: true });
}
