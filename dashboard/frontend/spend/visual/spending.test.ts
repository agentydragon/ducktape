import type { Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import { desktop, expectFitsWidth, expectTooltip, phone } from "./page_checks";
import type {} from "./spending.fixture";
import { spendingHistory, spendView, type Scenario } from "./spending_data";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

async function openSpending(page: Page, scenario: Scenario): Promise<void> {
  await page.route("**/api/spend/v1/spending-history?*", async (route) => {
    const days = new URL(route.request().url()).searchParams.get("history_days");
    await route.fulfill({ json: spendingHistory(scenario, days) });
  });
  await page.evaluate(([view, observedAt]) => window.spending.mountSpending(view, observedAt), spendView(scenario));
  await expect(page.locator("canvas[aria-label]")).toBeVisible();
}
const text = (page: Page, value: string) => page.getByText(value, { exact: true });
const purchaseOf = (page: Page) => page.getByLabel("Hypothetical flexible purchase");

for (const viewport of [desktop, phone]) {
  const { width } = viewport;

  visual(`dashboard-${width}`, viewport, async (page, capture) => {
    await openSpending(page, "ready");
    const app = page.locator("#app");
    const chartHelp = page.getByText("Bars include recorded positive flexible purchases");
    await expect(text(page, "$200")).toBeVisible();
    await expect(chartHelp).toBeHidden();
    await text(page, "How this chart works").click();
    await expect(chartHelp).toBeVisible();
    await text(page, "How this chart works").click();
    expect(
      await page.evaluate(() => {
        const chart = document.getElementById("spending-history-title")!;
        const allowance = document.getElementById("allowance-title")!;
        return chart.compareDocumentPosition(allowance) & Node.DOCUMENT_POSITION_FOLLOWING;
      }),
      "the chart comes before the allowance"
    ).toBeTruthy();
    await expect(page.getByRole("alert").getByText("1 charge ($15) need review")).toHaveCount(1);
    await expect(page.getByRole("heading", { name: "Can I afford this?" })).toHaveCount(1);
    const pairReview = page.getByRole("alert").filter({ hasText: "Allowance needs review" });
    await expect(pairReview.getByText("example-reversal-needs-review")).toBeVisible();
    await expect(pairReview.getByText("Original selector matched 0 retained transactions")).toBeVisible();
    await expect(page.locator('span[title="$12.50"]').first()).toBeAttached();
    await expect(page.locator('span[title="$200.00"]').first()).toBeAttached();
    for (const value of ["$13 / day", "Provisional leash ~$23 / day.", "Pace ≤ provisional leash", "$75"]) {
      await expect(text(page, value)).toHaveCount(1);
    }
    for (const value of [
      "Oldest linked sync",
      "Unmatched in selected window: 1 ($15)",
      "Provisional card total since",
      "Includes purchases outside the allowance",
    ]) {
      await expect(page.getByText(value)).toHaveCount(1);
    }
    await expect(page.getByText("Oldest reading")).toContainText("View generated");
    await expectFitsWidth(page);
    await capture({ label: `${width}px available`, target: app, clearHover: true });

    const syncHelp = page.getByRole("button", { name: "About Linked sync time" });
    await syncHelp.click();
    await expect(page.getByText("The oldest successful sync of a Plaid Item")).toBeVisible();
    await syncHelp.click();

    const days = page.getByLabel("History days");
    const summary = page.locator("#spending-history-summary");
    await days.getByText("90 days", { exact: true }).click();
    await expect(summary).toContainText("over 90 days");
    await expectFitsWidth(page);
    await capture({ checkpoint: "90-days", label: `${width}px 90-day category chart`, target: app, clearHover: true });
    await days.getByText("7 days", { exact: true }).click();
    await expect(summary).toContainText("over 7 days");

    const purchase = purchaseOf(page);
    await purchase.fill("200");
    await expect(text(page, "Allowance exhausted")).toHaveCount(1);
    await purchase.fill("250");
    await expect(text(page, "Over allowance").last()).toBeVisible();
    await expect(text(page, "-$50")).toHaveCount(1);
    await expect(page.getByText("$175 short before")).toHaveCount(1);
    await purchase.fill("200.01");
    await expect(text(page, "Over allowance")).toHaveCount(1);
    await expect(text(page, "-$0.01")).toHaveCount(1);
    await expect(page.locator('span[title="-$0.01"]')).toHaveCount(1);
    await capture({
      checkpoint: "purchase",
      label: `${width}px hypothetical purchase`,
      target: app,
      clearHover: true,
    });
  });

  visual(`dashboard-dark-${width}`, { ...viewport, colorScheme: "dark" }, async (page, capture) => {
    await openSpending(page, "ready");
    await expect(page.getByRole("heading", { name: "Where you stand" })).toBeVisible();
    await expect(page.locator("html")).toHaveAttribute("data-mantine-color-scheme", "dark");
    await expectFitsWidth(page);
    await capture({ label: `${width}px dark theme`, target: page.locator("#app") });
    const check = page.getByRole("region", { name: "Can I afford this?" });
    await purchaseOf(page).fill("100");
    await expect(check.getByText("Forecast or pace warning", { exact: true })).toBeVisible();
    await capture({ checkpoint: "warning", label: `${width}px dark pace warning`, target: check });
    await purchaseOf(page).fill("250");
    await expect(check.getByText("Over allowance", { exact: true })).toBeVisible();
    await capture({ checkpoint: "exceeded", label: `${width}px dark over allowance`, target: check });
  });

  visual(`spending-help-${width}`, viewport, async (page, capture) => {
    await openSpending(page, "ready");
    const help = page.getByRole("button", { name: "About Estimate window", exact: true });
    const tooltip = page.getByRole("tooltip");
    await expect(tooltip).toBeHidden();
    await help.focus();
    await expectTooltip(tooltip);
    await expect(tooltip).toContainText("recorded spending pace and balance forecast");
    await capture({ label: `${width}px keyboard help` });
    await page.keyboard.press("Escape");
    await expect(tooltip).toBeHidden();
    await page.keyboard.press("Tab");
    await help.hover();
    await expectTooltip(tooltip);
    await page.mouse.move(0, 0);
    await expect(tooltip).toBeHidden();
  });
}

visual("spending-help-touch", { ...phone, hasTouch: true }, async (page) => {
  await openSpending(page, "ready");
  const help = page.getByRole("button", { name: "About Estimate window", exact: true });
  const tooltip = page.getByRole("tooltip");
  await help.tap();
  await expectTooltip(tooltip);
  await help.tap();
  await expect(tooltip).toBeHidden();
  await help.tap();
  await expectTooltip(tooltip);
  await page.getByRole("heading", { name: "Spending over time", exact: true }).tap();
  await expect(tooltip).toBeHidden();
});

visual("spending-history-controls", desktop, async (page, capture) => {
  await openSpending(page, "ready");
  const chart = page.getByRole("region", { name: "Spending over time" });
  const canvas = chart.locator("canvas");
  const bars = chart.getByLabel("Daily bars");
  const average7 = chart.getByLabel("7-day moving average");
  const average30 = chart.getByLabel("30-day moving average");
  for (const control of [average7, average30, bars]) await expect(control).toBeChecked();
  await waitForStable(page);
  const withBars = await canvas.screenshot();
  await bars.uncheck();
  await waitForStable(page);
  expect(withBars.equals(await canvas.screenshot()), "hiding the bars changes the chart").toBe(false);
  await expect(average7).toBeChecked();
  await expect(average30).toBeChecked();
  await capture({ checkpoint: "lines-only", label: "Moving averages without daily bars", target: chart });

  await bars.check();
  await average7.uncheck();
  await chart.getByLabel("History days").getByText("365 days", { exact: true }).click();
  await expect(chart.locator("#spending-history-summary")).toContainText("over 365 days");
  await expect(average30).toBeChecked();

  const leaveLegend = () => chart.getByText("How this chart works").hover();
  const expectHighlighted = (categories: string) =>
    expect(canvas).toHaveAttribute("data-highlighted-categories", categories);
  const unclassified = chart.getByRole("button", { name: "Unclassified" }).first();
  const travel = chart.getByRole("button", { name: "Holiday travel" });
  await unclassified.hover();
  await expectHighlighted("unclassified");
  await unclassified.click();
  await expect(unclassified).toHaveAttribute("aria-pressed", "true");
  await leaveLegend();
  await expectHighlighted("unclassified");
  await travel.click();
  await expect(travel).toHaveAttribute("aria-pressed", "true");
  await expect(unclassified).toHaveAttribute("aria-pressed", "true");
  await leaveLegend();
  await expectHighlighted("travel,unclassified");
  await capture({ checkpoint: "multiple-categories", label: "Multiple highlighted categories", target: chart });
  await unclassified.click();
  await expect(unclassified).toHaveAttribute("aria-pressed", "false");
  await expect(travel).toHaveAttribute("aria-pressed", "true");
  await travel.click();
  await leaveLegend();
  await expectHighlighted("");
});

visual("dashboard-partial-spending", desktop, async (page, capture) => {
  await openSpending(page, "partial");
  await expect(page.getByText("Recorded flexible spending · partial coverage")).toBeVisible();
  await expect(page.getByText("Example Checking is missing from the latest Plaid account list.")).toBeVisible();
  await expect(text(page, "Last 7 days")).toBeVisible();
  await expect(text(page, "Last 30 days")).toBeVisible();
  await expect(purchaseOf(page)).toHaveCount(0);
  await expect(text(page, "Card statements")).toBeVisible();
  await expect(text(page, "Incomplete history")).toBeVisible();
  await expect(page.locator("canvas[data-incomplete-days]")).toHaveAttribute("data-incomplete-days", "5");
  await capture({ label: "Recorded spending with one account detached", target: page.locator("#app") });
});

visual("dashboard-warmup", desktop, async (page, capture) => {
  await openSpending(page, "warmup");
  await expect(text(page, "Not enough data")).toBeVisible();
  await expect(text(page, "Pace warming up")).toHaveCount(1);
  await expect(text(page, "Warming up")).toHaveCount(1);
  await expect(text(page, "$700").first()).toBeAttached();
  await purchaseOf(page).fill("10");
  await expect(text(page, "$690")).toHaveCount(1);
  await expect(page.getByText("Pace estimate warming up")).toHaveCount(1);
  await capture({ label: "New allowance warming up", target: page.locator("#app") });
});
