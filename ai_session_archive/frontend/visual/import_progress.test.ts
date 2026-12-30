import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual } from "../../../testing/frontend_visual/visual_page";
import type {} from "./import_progress.fixture";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

visual("import-progress-details", { width: 1440, height: 1000, scale: 1 }, async (page, capture) => {
  await page.evaluate(() => window.importProgress.mountImportProgress());
  await expect(page.getByRole("heading", { name: "Import progress details" })).toBeVisible();
  const details = page.getByRole("region", { name: "Import progress by machine" });
  for (const text of [
    "Snapshots: 3 of 5 registered complete",
    "Codex metadata: 0 pending · 0 failed · 1 partial",
    "Complete fixture machine",
    "File counts cover entries inventoried so far",
  ]) {
    await expect(details).toContainText(text);
  }
  await capture({ target: page.locator("#app") });
});
