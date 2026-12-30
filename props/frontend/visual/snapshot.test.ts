import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../testing/frontend_visual/visual_page";
import type {} from "./snapshot.fixture";
import { VIEWPORT } from "./viewport";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

visual("SnapshotDetail", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.snapshot.mountSnapshot());
  await expect(page.getByRole("heading", { name: "vuln-app-v1" })).toBeVisible();
  await capture({ target: page.locator("#shot") });
});

visual("SnapshotClusterRunLink", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.snapshot.mountClusters());
  const shot = page.locator("#shot");
  await shot.getByRole("tab", { name: /Clusters/ }).click();
  await shot.getByRole("button", { name: /hashing-issues/ }).click();
  const runLink = shot.getByRole("link", { name: "12345678" });
  await expect(runLink).toHaveAttribute("href", "#/runs/12345678-90ab-cdef-1234-567890abcdef");
  await expect(runLink).toHaveAttribute("title", "12345678-90ab-cdef-1234-567890abcdef");
  await expect(runLink).toHaveClass(/font-mono.*underline/);
  await capture({ target: shot });
});
