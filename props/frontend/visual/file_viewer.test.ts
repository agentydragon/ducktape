import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../testing/frontend_visual/visual_page";
import type {} from "./file_viewer.fixture";
import { VIEWPORT } from "./viewport";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

visual("FileViewerAnnotated", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.fileViewer.mountAnnotated());
  await expect(page.getByText("def hash_password")).toBeVisible();
  await capture({ target: page.locator("#shot") });
});

visual("FileViewerGroundTruth", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.fileViewer.mountGroundTruth());
  await expect(page.getByText("def hash_password")).toBeVisible();
  await capture({ target: page.locator("#shot") });
});
