import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../testing/frontend_visual/visual_page";
import type {} from "./runs.fixture";
import { VIEWPORT } from "./viewport";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

visual("RunsBrowser", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.runs.mountRunsBrowser());
  await expect(page.getByText("exited (0)", { exact: true })).toBeVisible();
  await capture({ target: page.locator("#shot") });
});

visual("DefinitionDetail", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.runs.mountDefinitionDetail());
  await expect(page.getByRole("heading", { name: "Definition Detail" })).toBeVisible();
  await capture({ target: page.locator("#shot") });
});
