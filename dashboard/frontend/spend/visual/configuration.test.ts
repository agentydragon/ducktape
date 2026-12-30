import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual } from "../../../../testing/frontend_visual/visual_page";
import type { SpendConfigurationView } from "../schema";
import type {} from "./configuration.fixture";
import configuration from "./configuration.json";
import { desktop, phone } from "./page_checks";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

for (const viewport of [desktop, phone]) {
  visual(`configuration-review-${viewport.width}`, viewport, async (page, capture) => {
    await page.evaluate(
      (configuration) => window.configuration.mountConfiguration(configuration),
      configuration as SpendConfigurationView
    );
    const text = (value: string) => page.getByText(value, { exact: true });
    const note = page.getByText("Unverified credit; inspect the earlier purchase before netting it.");
    await page.locator("details").filter({ has: note }).locator("summary").click();
    await expect(note).toBeVisible();
    await expect(text("Review")).toHaveCount(2);
    await expect(page.getByText('amount < 0 && (starts_with(name, "EXAMPLE") ||')).toHaveCount(1);
    await expect(text("One-off")).toHaveCount(2);
    // Long selectors need a readable column even when the badges wrap on mobile.
    expect((await text("example-funding-transfer").boundingBox())!.width).toBeGreaterThanOrEqual(160);
    await expect(text("Own-account funding leg, confirmed by the owner 2026-10-04.")).toHaveCount(1);
    await expect(page.getByText('date == "2026-10-03"')).toHaveCount(1);
    await expect(text("Full reversal pairs")).toBeVisible();
    await expect(text("example-full-reversal")).toBeVisible();
    await expect(text("example-reversal-needs-review")).toBeVisible();
    await expect(text("Original debit")).toHaveCount(2);
    await expect(text("Reversal credit")).toHaveCount(2);
    await capture({ label: `${viewport.width}px review rule`, target: page.locator("#app") });
  });
}
