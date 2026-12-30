import type { Locator } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./net_worth.fixture";
import history from "./net_worth.json";
import { desktop, phone } from "./page_checks";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

const dateTicks = (chart: Locator) =>
  chart.evaluate((canvas) => window.netWorth.readDateTicks(canvas as HTMLCanvasElement));

/** Expects both charts to start at `firstDate` and to place each date at the same x position. */
async function expectAlignedAxes(charts: [Locator, Locator], firstDate: string): Promise<void> {
  await expect(async () => {
    const [ticks, otherTicks] = await Promise.all(charts.map(dateTicks));
    expect(ticks[0]?.label.split(",")[0]).toBe(firstDate);
    expect(otherTicks.map(({ label }) => label)).toEqual(ticks.map(({ label }) => label));
    otherTicks.forEach(({ x }, index) => expect(Math.abs(x - ticks[index].x)).toBeLessThanOrEqual(0.5));
  }).toPass({ timeout: 15000 });
}

for (const viewport of [desktop, phone]) {
  visual(`linked-net-worth-${viewport.width}`, viewport, async (page, capture) => {
    await page.route("**/api/spend/v1/net-worth", (route) => route.fulfill({ json: history }));
    await page.evaluate(() => window.netWorth.mountNetWorth());
    await expect(page.getByText("Plaid-linked USD accounts only")).toBeVisible();
    await expect(page.getByText("$180,000", { exact: true })).toBeVisible();
    await expect(page.getByText("Gaps mark days")).toBeVisible();
    const netChart = page.getByRole("img", { name: "Net worth over time in US dollars" });
    const accountChart = page.getByRole("img", { name: "Daily changes in net worth by account in US dollars" });
    await expect(page.getByRole("radio", { name: "30 days" })).toBeChecked();
    await expectAlignedAxes([netChart, accountChart], "Sep 14");

    const accounts = page.getByRole("region", { name: "Daily change by account" });
    const brokerage = accounts.getByRole("button", { name: "Example Brokerage" });
    await expect(brokerage).toHaveAttribute("aria-pressed", "false");
    await brokerage.click();
    await expect(brokerage).toHaveAttribute("aria-pressed", "true");
    await expect(accountChart).toHaveAttribute("data-highlighted-accounts", "0");
    await brokerage.click();
    await page.mouse.move(0, 0);
    await brokerage.blur();
    await expect(brokerage).toHaveAttribute("aria-pressed", "false");
    await expect(accountChart).toHaveAttribute("data-highlighted-accounts", "");
    await capture({ target: page.locator("#app") });
    await capture({ checkpoint: "account-changes", target: accounts });

    await page.getByText("All history", { exact: true }).click();
    await expect(page.getByRole("radio", { name: "All history" })).toBeChecked();
    await expectAlignedAxes([netChart, accountChart], "Sep 10");
  });
}
