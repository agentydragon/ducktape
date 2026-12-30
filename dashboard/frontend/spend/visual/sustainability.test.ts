import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual } from "../../../../testing/frontend_visual/visual_page";
import { deferred } from "../../../../util/frontend/testing/deferred";
import { desktop, expectFitsWidth, expectTooltip, fitViewportToPage, phone } from "./page_checks";
import type {} from "./sustainability.fixture";
import { onlyWindow, serveWindows, type Scenario } from "./sustainability_data";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

const WITH_TAXES = "Annual funding including taxes by day";
const WITHOUT_TAXES = "Annual spending excluding taxes by day";
const viewports = [desktop, phone];

const mountPage = (page: Page, search?: string) =>
  page.evaluate((search) => window.sustainability.mountPage(search), search);
async function openPage(page: Page, scenario: Scenario, search?: string): Promise<string[]> {
  const requests = await serveWindows(page, scenario);
  await mountPage(page, search);
  return requests;
}
const historyOf = (page: Page) => page.getByRole("region", { name: "Spending and funding history" });
const gaugeOf = (page: Page) => page.getByRole("region", { name: "Tax-adjusted implied draw rate" });
const coverageOf = (page: Page) => page.getByRole("region", { name: "Account history coverage" });
const text = (scope: Page | Locator, value: string) => scope.getByText(value, { exact: true });

async function hoverCenter(canvas: Locator): Promise<void> {
  await expect(canvas).toBeVisible();
  await canvas.hover();
}

for (const viewport of viewports) {
  const { width } = viewport;
  const wholePage = (page: Page) => page.locator("#app");

  visual(`sustainability-ready-${width}`, viewport, async (page, capture) => {
    const requests = await openPage(page, "all_windows");
    const history = historyOf(page);
    await expect(history.getByRole("img", { name: WITH_TAXES })).toBeVisible();
    await expect(text(page, "Experimental")).toBeVisible();
    await expect(page.getByText("TODAY'S portfolio valuation")).toBeVisible();
    await expect(text(page, "Scenario 4: 4.5%")).toBeVisible();
    await expect(coverageOf(page)).toHaveCount(0);
    await expect(text(page, "$2,750")).toBeVisible();
    for (const label of ["MANDATORY", "FLEXIBLE", "PROVISIONAL"]) await expect(text(page, label)).toHaveCount(1);
    await expect(page.getByText("No other income is modeled.")).toBeVisible();
    const sources = page.locator("details").filter({ hasText: "Synthetic investment source" });
    await expect(text(page, "Synthetic investment source")).toBeHidden();
    await sources.locator("summary").click();
    await expect(text(page, "Synthetic investment source")).toBeVisible();
    await sources.locator("summary").click();
    await expectFitsWidth(page);
    await capture({ label: `${width}px synthetic ready estimate`, target: wholePage(page) });

    await expect(history.getByLabel("Show 90-day average")).toBeChecked();
    await expect(text(history, "Spending-only draw rate")).toHaveCount(0);
    const includeTaxes = history.getByLabel("Include withdrawal taxes in dollar amounts");
    await expect(includeTaxes).toBeChecked();
    await includeTaxes.uncheck();
    await expect(text(history, "Annual spending excluding taxes")).toBeVisible();
    await expect(history.getByRole("img", { name: WITHOUT_TAXES })).toBeVisible();
    await capture({
      checkpoint: "excluding-taxes",
      label: `${width}px spending dollars excluding taxes with tax-inclusive withdrawal percentages`,
      target: history,
    });
    await includeTaxes.check();
    await expect(history.getByRole("img", { name: WITH_TAXES })).toBeVisible();

    await text(page, "30 days").click();
    await expect(page.getByText("30 of 30 days covered")).toBeVisible();
    await expect(history.getByLabel("Show 90-day average")).toBeChecked();
    expect(requests).toHaveLength(1);
  });

  visual(`sustainability-scenario-tooltip-${width}`, viewport, async (page, capture) => {
    await page.evaluate((view) => window.sustainability.mountGauge(view), onlyWindow("ready"));
    const marker = page.getByRole("button", { name: "Scenario 1: 3% draw rate" });
    await expect(marker).toHaveText("3%");
    await marker.hover();
    const tooltip = page.getByRole("tooltip").filter({ hasText: "Scenario 1: 3% draw rate" });
    await expectTooltip(tooltip);
    await expect(tooltip).toContainText("Supported monthly spending (USD/month):");
    await expect(tooltip).toContainText("$2,750");
    await expect(tooltip).toContainText("1.5 percentage points above this scenario");
    await expect(tooltip).toContainText("After 12% modeled withdrawal tax.");
    await page.mouse.move(0, 0);
    await expect(tooltip).toBeHidden();
    await marker.focus();
    await page.keyboard.press("Tab");
    await page.keyboard.press("Shift+Tab");
    await expect(marker).toBeFocused();
    await expectTooltip(tooltip);
    await capture({
      label: `${width}px scenario details opened from the 3% marker`,
      target: gaugeOf(page),
      include: tooltip,
    });
    await page.keyboard.press("Escape");
    await expect(tooltip).toBeHidden();
  });

  for (const [panel, topic, explanation] of [
    ["mountPortfolio", "portfolio value", "Current net value is the denominator"],
    ["mountSpending", "spending annualization", "Annualized from 90 covered complete days"],
    ["mountGauge", "scenario 1 comparison", "Current implied draw is 1.5 percentage points above this scenario."],
    ["mountGauge", "draw gauge scale", "Reference marks are comparisons, not safety thresholds or guarantees."],
  ] as const) {
    visual(`sustainability-help-${topic.replaceAll(" ", "-")}-${width}`, viewport, async (page, capture) => {
      await page.evaluate(([panel, view]) => window.sustainability[panel](view), [panel, onlyWindow("ready")] as const);
      const section = page.getByTestId("panel");
      await section.getByRole("button", { name: `About ${topic}`, exact: true }).focus();
      const tooltip = page.getByRole("tooltip").filter({ hasText: explanation });
      await expectTooltip(tooltip);
      await capture({ label: `${width}px ${topic} help`, target: section, include: tooltip });
      await page.keyboard.press("Escape");
      await expect(tooltip).toBeHidden();
    });
  }

  visual(`sustainability-independent-window-controls-${width}`, viewport, async (page, capture) => {
    const requests = await openPage(page, "all_windows");
    const history = historyOf(page);
    const details = page.getByRole("region", { name: "Spending details", exact: true });
    const canvas = history.getByRole("img");
    await expect(canvas).toBeVisible();
    const original = await canvas.elementHandle();
    await history.getByLabel("Show 90-day average").uncheck();
    await expect(details.getByRole("heading", { name: "90-day estimate", exact: true })).toBeVisible();
    await text(details, "30 days").click();
    await expect(details.getByRole("heading", { name: "30-day estimate", exact: true })).toBeVisible();
    await expect(text(details, "$2,000")).toBeVisible();
    await expect(history.getByLabel("Show 90-day average")).not.toBeChecked();
    const refresh = page.getByRole("button", { name: "Refresh", exact: true });
    await refresh.click();
    await expect.poll(() => requests.length).toBe(2);
    await expect(refresh).toBeEnabled();
    await expect(history.getByLabel("Show 90-day average")).not.toBeChecked();
    // Refreshing keeps the chart rather than drawing a new one.
    expect(await canvas.evaluate((current, original) => current === original, original)).toBe(true);
    await expect(page.getByRole("region", { name: "Portfolio used in the estimate" })).toHaveCount(1);
    await expectFitsWidth(page);
    await capture({
      label: `${width}px 30-day details with the 90-day graph curve hidden`,
      target: wholePage(page),
    });
    await history.getByLabel("Show 30-day average").uncheck();
    await history.getByLabel("Show 365-day average").uncheck();
    await expect(canvas).toHaveCount(0);
    await expect(details.getByRole("heading", { name: "30-day estimate", exact: true })).toBeVisible();
    await history.getByLabel("Show 90-day average").check();
    await expect(canvas).toBeVisible();
  });

  visual(`sustainability-missing-yearly-history-${width}`, viewport, async (page, capture) => {
    await openPage(page, "missing_yearly_history", "?window_days=365");
    const history = historyOf(page);
    await expect(history.getByRole("img")).toBeVisible();
    await expect(text(page, "Partial window · 90/365 days")).toBeVisible();
    await expect(history.getByText("History requires at least 365 consecutive days")).toBeVisible();
    await capture({
      label: `${width}px shorter moving averages remain available with missing yearly history`,
      target: wholePage(page),
    });
  });

  visual(`sustainability-window-in-url-${width}`, viewport, async (page) => {
    await openPage(page, "all_windows", "?window_days=30");
    await expect(page.getByText("30 of 30 days covered")).toBeVisible();
    await text(page, "90 days").click();
    await expect(page).toHaveURL(/\?window_days=90$/);
    await expect(page.getByText("90 of 90 days covered")).toBeVisible();
    await page.reload();
    await mountPage(page);
    await expect(page.getByText("90 of 90 days covered")).toBeVisible();
    await page.goBack();
    await expect(page.getByText("30 of 30 days covered")).toBeVisible();
    await expect(page).toHaveURL(/\?window_days=30$/);
    await page.goForward();
    await expect(page.getByText("90 of 90 days covered")).toBeVisible();
    await expect(page).toHaveURL(/\?window_days=90$/);
  });

  visual(`sustainability-initial-loading-${width}`, viewport, async (page, capture) => {
    let release = deferred<void>();
    const requests = await serveWindows(page, "all_windows");
    await page.route("**/api/spend/v1/sustainability/windows", async (route) => {
      await release.promise;
      await route.fallback();
    });
    const requested = page.waitForRequest("**/sustainability/windows");
    await mountPage(page);
    await requested;
    const skeleton = page.getByRole("status", { name: "Loading sustainability estimate" });
    await expect(skeleton).toBeVisible();
    await expect(text(page, "Loading estimate…")).toHaveCount(0);
    await expectFitsWidth(page);
    await capture({ label: `${width}px initial loading skeleton`, target: wholePage(page) });
    release.resolve();
    await expect(skeleton).toBeHidden();
    await expect(page.getByText("90 of 90 days covered")).toBeVisible();
    await text(page, "30 days").click();
    await expect(page.getByText("30 of 30 days covered")).toBeVisible();
    expect(requests).toHaveLength(1);

    // A refresh keeps the previous estimate on screen.
    release = deferred<void>();
    const refreshed = page.waitForRequest("**/sustainability/windows");
    const refresh = page.getByRole("button", { name: "Refresh", exact: true });
    await refresh.click();
    await refreshed;
    await expect(skeleton).toBeHidden();
    await expect(page.getByText("30 of 30 days covered")).toBeVisible();
    await expect(page.getByRole("img", { name: WITH_TAXES })).toBeVisible();
    release.resolve();
    await expect(refresh).toBeEnabled();
  });

  visual(`sustainability-partial-window-${width}`, viewport, async (page, capture) => {
    await openPage(page, "partial_window");
    await expect(text(page, "Partial window · 45/90 days")).toBeVisible();
    await expect(page.getByText("History requires at least 90 consecutive days")).toBeVisible();
    await expect(page.locator("canvas")).toHaveCount(0);
    await expectFitsWidth(page);
    await capture({
      label: `${width}px partial headline with no incomplete rolling-window chart`,
      target: wholePage(page),
    });
  });

  visual(`sustainability-account-history-coverage-${width}`, viewport, async (page, capture) => {
    await openPage(page, "partial_account_history");
    await expect(text(page, "Partial window · 44/90 days")).toBeVisible();
    await expect(page.locator("canvas")).toHaveCount(0);
    const coverage = coverageOf(page);
    const alert = coverage.getByRole("alert");
    await expect(alert).toContainText("Missing history stays unknown");
    await expect(alert).toContainText("Example checking (43 days unavailable)");
    await expect(alert).toContainText("Example card (29 days unavailable)");
    await expect(text(coverage, "Coverage evidence for 2 accounts")).toBeVisible();
    const openingRange = text(coverage, "Approximate opening range: 2026-07-20 to 2026-07-27");
    await expect(openingRange).toBeHidden();
    await coverage.locator("details").first().locator(":scope > summary").click();
    const accounts = coverage.locator("details details");
    const checking = accounts.filter({ hasText: "Example checking" });
    await checking.locator("summary").click();
    await expect(openingRange).toBeVisible();
    await expect(checking.getByText("Evidence: Synthetic account archive · as of 2026-10-14.")).toBeVisible();
    await expect(text(checking, "Inferred history boundary from first recorded transaction: 2026-09-01")).toBeVisible();
    const card = accounts.filter({ hasText: "Example card" });
    await card.locator("summary").click();
    await expect(text(card, "Documented complete history from 2026-08-15")).toBeVisible();
    await expect(card.getByText("Evidence: Synthetic statement archive · as of 2026-10-14.")).toBeVisible();
    await expect(text(card, "First recorded transaction: 2026-08-15.")).toBeVisible();
    await expectFitsWidth(page);
    await capture({
      label: `${width}px partial requested window with inferred and documented account history`,
      target: wholePage(page),
    });
  });

  visual(`sustainability-history-current-coverage-gap-${width}`, viewport, async (page, capture) => {
    await openPage(page, "historical_coverage_gap");
    await expect(page.getByRole("alert").getByText("Estimate unavailable")).toBeVisible();
    await expect(page.getByText("0 of 90 days covered · 2026-07-17 through 2026-10-14")).toBeVisible();
    await expect(text(page, "Valuation available")).toBeVisible();
    await expect(text(page, "Withdrawal taxes: 12% modeled")).toBeVisible();
    await expect(coverageOf(page).getByRole("alert")).toContainText("Example new account (5 days unavailable)");
    const history = historyOf(page);
    await expect(history.getByLabel("Show 90-day average")).toBeChecked();
    await expect(history.getByRole("img", { name: WITH_TAXES })).toBeVisible();
    await expectFitsWidth(page);
    await capture({
      label: `${width}px older complete history with a current unavailable coverage gap`,
      target: wholePage(page),
    });
  });

  visual(`sustainability-provisional-reversal-${width}`, viewport, async (page, capture) => {
    await openPage(page, "provisional");
    await expect(text(page, "Provisional").first()).toBeVisible();
    await expect(
      page.getByRole("alert").filter({ hasText: "Ordinary accounting remains in this estimate" })
    ).toContainText("while a reversal is unverified");
    await expect(page.getByRole("alert").filter({ hasText: "Review the unverified reversal" })).toBeVisible();
    await expect(gaugeOf(page)).toContainText("4.5%");
    await expect(gaugeOf(page)).toContainText("$56,262");
    await expect(text(page.getByRole("region", { name: "Spending in this window" }), "$12,200")).toBeVisible();
    await fitViewportToPage(page);
    await hoverCenter(historyOf(page).getByRole("img", { name: WITH_TAXES }));
    await expect(page.getByRole("tooltip", { name: "History ending October 14, 2026" })).toContainText(
      "Provisional point: a reversal is unverified"
    );
    await expectFitsWidth(page);
    await capture({
      label: `${width}px provisional reversal estimate with retained funding and marked history`,
      target: wholePage(page),
    });
  });

  visual(`sustainability-provisional-history-point-${width}`, viewport, async (page) => {
    await openPage(page, "provisional_history_point");
    await expect(
      page.getByRole("alert").filter({ hasText: "Historical chart: Review the unverified reversal" })
    ).toBeVisible();
    await expect(text(page, "Provisional")).toHaveCount(0);
    await expect(gaugeOf(page)).toContainText("$56,262");
    await hoverCenter(historyOf(page).getByRole("img", { name: WITH_TAXES }));
    await expect(page.getByRole("tooltip", { name: "History ending October 14, 2026" })).toContainText(
      "Provisional point: a reversal is unverified"
    );
    await expectFitsWidth(page);
  });

  for (const scenario of ["stale", "unavailable"] as const) {
    visual(`sustainability-${scenario}-${width}`, viewport, async (page, capture) => {
      await openPage(page, scenario);
      await expect(page.getByRole("alert").getByText("Withdrawal rate unavailable")).toBeVisible();
      await expect(text(page, "Portfolio used in the estimate")).toBeVisible();
      await expect(text(page, "Valuation unavailable")).toBeVisible();
      await expect(text(page, "ANNUALIZED SPENDING")).toBeVisible();
      await expect(text(page, "$49,511")).toBeVisible();
      await expect(page.locator('[role="img"][aria-label*="gauge"]')).toHaveCount(0);
      const history = historyOf(page);
      const canvas = history.getByRole("img", { name: WITH_TAXES });
      await expect(canvas).toBeVisible();
      await expect(history.getByText("Portfolio value is unavailable or non-positive")).toBeVisible();
      await expect(text(history, "Reference withdrawal scenarios")).toHaveCount(0);
      const includeTaxes = history.getByLabel("Include withdrawal taxes in dollar amounts");
      await includeTaxes.uncheck();
      await expect(history.getByRole("img", { name: WITHOUT_TAXES })).toBeVisible();
      await includeTaxes.check();
      if (viewport === desktop) {
        await hoverCenter(canvas);
        const tooltip = page.getByRole("tooltip", { name: "History ending October 13, 2026" });
        await expect(tooltip).toContainText("Spending (excl. tax): $48,500");
        await expect(tooltip).toContainText("Funding (incl. tax): $55,114");
        await expect(tooltip).toContainText("Withdrawal rate: unavailable");
        await page.mouse.move(0, 0);
        await expect(tooltip).toBeHidden();
      }
      if (scenario === "stale") {
        await expect(text(page, "Synthetic valuation has not refreshed recently.")).toBeVisible();
        await expect(page.getByText("46 days old")).toBeVisible();
        await expect(text(page, "90-day estimate issues")).toBeVisible();
      } else {
        await expect(text(page, "Synthetic investment source")).toBeVisible();
        await expect(text(page, "Synthetic cash source")).toBeVisible();
      }
      await expectFitsWidth(page);
      await capture({ label: `${width}px synthetic ${scenario} data`, target: wholePage(page) });
    });
  }
}

for (const value of ["", "garbage", "-30", "1.5", "7", "9007199254740992"]) {
  visual(`sustainability-invalid-url-window-${value || "empty"}`, desktop, async (page) => {
    await openPage(page, "all_windows", `?window_days=${value}`);
    await expect(page.getByText("90 of 90 days covered")).toBeVisible();
    await expect(page).toHaveURL(/\?window_days=90$/);
  });
}

visual("sustainability-scenario-touch-tooltip", { ...phone, hasTouch: true }, async (page, capture) => {
  await openPage(page, "ready");
  const marker = page.getByRole("button", { name: "Scenario 1: 3% draw rate" });
  await marker.tap();
  const tooltip = page.getByRole("tooltip");
  await expectTooltip(tooltip);
  await expect(tooltip).toContainText("Scenario 1: 3% draw rate");
  await expect(tooltip).toContainText("Supported monthly spending (USD/month):");
  await expect(tooltip).toContainText("After 12% modeled withdrawal tax.");
  await capture({
    label: "Scenario details opened by tapping the 3% marker",
    target: gaugeOf(page),
    include: tooltip,
  });
  await page.getByRole("heading", { name: "Spending and funding history", exact: true }).tap();
  await expect(tooltip).toBeHidden();
  await marker.tap();
  await expectTooltip(tooltip);
  await marker.tap();
  await expect(tooltip).toBeHidden();
  await marker.tap();
  await expectTooltip(tooltip);
  await page.keyboard.press("Escape");
  await expect(tooltip).toBeHidden();
});

visual("sustainability-short-gauge-fill", desktop, async (page, capture) => {
  await page.evaluate((view) => window.sustainability.mountGauge(view), onlyWindow("low_draw"));
  const gauge = gaugeOf(page);
  await expect(text(gauge, "0.5%")).toBeVisible();
  await expect(gauge.getByRole("button", { name: "Scenario 1: 3% draw rate" })).toBeVisible();
  await capture({ label: "Short implied draw gauge in its production desktop column", target: gauge });
});

visual("sustainability-spending-without-tax-model", desktop, async (page, capture) => {
  await openPage(page, "tax_unmodeled");
  await expect(text(gaugeOf(page), "Unavailable").first()).toBeVisible();
  await expect(page.getByText("Spending-only implied draw rate")).toHaveCount(0);
  await page.getByRole("button", { name: "Scenario 1: 3% draw rate" }).hover();
  const tooltip = page.getByRole("tooltip");
  await expect(tooltip).toContainText("Supported monthly spending (USD/month):");
  await expect(tooltip).toContainText("Unavailable");
  await expect(tooltip).toContainText("Current draw rate is unavailable.");
  await expect(tooltip).toContainText("Spending comparison unavailable; withdrawal taxes are not modeled.");
  await page.mouse.move(0, 0);
  await expect(tooltip).toBeHidden();
  const history = historyOf(page);
  const includeTaxes = history.getByLabel("Include withdrawal taxes in dollar amounts");
  await expect(includeTaxes).toBeDisabled();
  await expect(includeTaxes).not.toBeChecked();
  await expect(history.getByRole("img", { name: WITHOUT_TAXES })).toBeVisible();
  await expect(text(history, "Reference withdrawal scenarios")).toHaveCount(0);
  await capture({
    label: "Consumption dollars available while tax-inclusive funding rates remain unavailable",
    target: page.locator("#app"),
  });
});
