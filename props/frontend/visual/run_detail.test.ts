import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../testing/frontend_visual/visual_page";
import type {} from "./run_detail.fixture";
import { VIEWPORT } from "./viewport";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

visual("RunDetailCritic", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.runDetail.mountCriticRun());
  await expect(page.getByText("exited (0)", { exact: true })).toBeVisible();
  await capture({ target: page.locator("#shot") });
});
