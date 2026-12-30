import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../testing/frontend_visual/visual_page";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

for (const [device, viewport] of [
  ["desktop", { width: 1200, height: 800, scale: 1 }],
  ["mobile", { width: 375, height: 812, scale: 1 }],
] as const) {
  for (const colorScheme of ["light", "dark"] as const) {
    visual(`oauth-consent[${device}-${colorScheme}]`, { ...viewport, colorScheme }, async (page, capture) => {
      await expect(page.locator('form[action^="/oauth/authorize/"] button').first()).toBeVisible();
      await expect(page.locator("footer")).toBeVisible();
      await capture({ target: page.locator("#app") });
    });
  }
}
