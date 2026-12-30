import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../../../testing/frontend_visual/visual_page";
import type {} from "./sync.fixture";
import { captureApp, DESKTOP, PHONE } from "./viewports";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

for (const [id, credential, viewport] of [
  ["unpaired-desktop", "unpaired", DESKTOP],
  ["paired-desktop-dark", "paired", { ...DESKTOP, colorScheme: "dark" }],
  ["paired-mobile", "paired", PHONE],
] as const) {
  visual(`test_sync[${id}]`, viewport, async (page, capture) => {
    await page.evaluate((credential) => window.sync.mountSync(credential), credential);
    await expect(page.locator("#overview-heading")).toBeVisible();
    await expect(page.locator("#pairing-heading")).toBeVisible();
    await captureApp(page, capture);
  });
}
