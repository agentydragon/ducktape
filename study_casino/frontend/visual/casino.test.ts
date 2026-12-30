import type { Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual, type Viewport } from "../../../testing/frontend_visual/visual_page";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

declare global {
  interface Window {
    // casino.fixture.jsx
    mountScene(scene: string): void;
  }
}

/** Mounts `scene` and waits for the casino's own font, which `fonts.css` must declare. */
async function mountScene(page: Page, scene: string): Promise<void> {
  await page.evaluate((scene) => window.mountScene(scene), scene);
  await expect(page.locator("#app > *").first()).toBeAttached();
  const outfit = () =>
    page.evaluate(() =>
      Array.from(document.fonts, ({ family, status }) => ({ family: family.replaceAll('"', ""), status }))
    );
  await expect.poll(outfit).toContainEqual({ family: "Outfit", status: "loaded" });
}

const wide: Viewport = { width: 1200, height: 1400, scale: 1 };

for (const scene of ["main_page", "active_bonus_countdown", "active_bonus_unlocked"]) {
  visual(scene, wide, async (page, capture) => {
    await mountScene(page, scene);
    await expect(page.getByTestId("sync-banner-offline")).toBeAttached();
    await capture({ target: page.locator("#app") });
  });
}

visual("streak_rest", { width: 800, height: 180, scale: 1 }, async (page, capture) => {
  await mountScene(page, "streak_rest");
  const strip = page.locator("#shot");
  await expect(strip.getByText("1 rest day banked")).toBeVisible();
  await expect(strip.getByText("daily bonus: +30 at 5 min")).toBeVisible();
  await capture({ target: strip });
});

visual("changelog", { ...wide, height: 900 }, async (page, capture) => {
  await mountScene(page, "changelog");
  await capture({ target: page.locator("#app") });
});

visual("session_award", { ...wide, height: 800 }, async (page, capture) => {
  await mountScene(page, "session_award");
  await capture({ target: page.locator("#shot") });
});
