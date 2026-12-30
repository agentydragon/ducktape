import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../testing/frontend_visual/visual_page";
import type {} from "./stats.fixture";
import { VIEWPORT } from "./viewport";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

visual("DistributionChartRecall", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.stats.mountRecallDistribution());
  await expect(page.locator("#shot canvas")).toBeVisible();
  await capture({ target: page.locator("#shot") });
});

visual("DistributionChartTP", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.stats.mountTruePositiveDistribution());
  await expect(page.locator("#shot canvas")).toBeVisible();
  await capture({ target: page.locator("#shot") });
});

visual("CoverageHeatmap", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.stats.mountCoverageHeatmap());
  await expect(page.locator("#shot canvas")).toBeVisible();
  await capture({ target: page.locator("#shot") });
});

visual("OccurrenceStatsTable", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.stats.mountOccurrenceStats());
  await expect(page.locator("#shot table")).toBeVisible();
  await capture({ target: page.locator("#shot") });
});
