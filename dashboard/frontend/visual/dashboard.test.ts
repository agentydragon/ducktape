import type { Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual } from "../../../testing/frontend_visual/visual_page";
import type { StreamHealth } from "../event_stream";
import { desktop, expectFitsWidth, phone } from "../spend/visual/page_checks";
import quota from "../spend/visual/quota.json";
import { spendingHistory, spendView } from "../spend/visual/spending_data";
import { ledger, type Ledger } from "../spend/visual/transactions_data";
import type { Updates } from "./dashboard.fixture";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

const ORIGIN = "https://dashboard.test";
const QUOTA_EVENTS = "/api/quota/v1/events";
const SPEND_EVENTS = "/api/spend/v2/events";

const healthy = (source: string, observedAt: string | null): StreamHealth => ({
  source,
  status: "healthy",
  detail: "",
  observed_at: observedAt,
  freshness: "current",
  waiting: false,
});
const [spend, spendObservedAt] = spendView("ready");
const updates: Updates = {
  [QUOTA_EVENTS]: { view: quota, health: healthy("quota", quota.fetched_at) },
  [SPEND_EVENTS]: { view: spend, health: healthy("spend", spendObservedAt) },
};

async function routeApi(page: Page): Promise<void> {
  await page.route("**/api/session", (route) => route.fulfill());
  await page.route("**/api/spend/v1/spending-history?*", async (route) => {
    const days = new URL(route.request().url()).searchParams.get("history_days");
    await route.fulfill({ json: spendingHistory("ready", days) });
  });
  await page.route("**/api/spend/v2/transactions?*", async (route) => {
    const period = new URL(route.request().url()).searchParams.get("period") as keyof Ledger;
    await route.fulfill({ json: ledger("all")[period] });
  });
}

async function openDashboard(page: Page, path: string): Promise<void> {
  await routeApi(page);
  await page.evaluate((path) => window.dashboard.mountWithOpenStreams(path), path);
  await page.evaluate((updates) => window.dashboard.sendUpdates(updates), updates);
}

/** Has the server end both event streams for good, which makes the page check its session. */
const closeStreams = (page: Page) => page.route("**/events", (route) => route.fulfill({ status: 204 }));

const connections = (page: Page) => page.evaluate(() => window.dashboard.connections());
const navigation = (page: Page) => page.getByRole("navigation", { name: "Dashboard" });

async function expectHealthyOverview(page: Page): Promise<void> {
  await expect(page.getByText("Quota source healthy", { exact: true })).toBeVisible();
  // The Spending page stays mounted and hidden, with its own badge.
  await expect(page.getByRole("region", { name: "Spending" }).getByText("Spend source healthy")).toBeVisible();
}

visual("dashboard-overview", desktop, async (page, capture) => {
  await openDashboard(page, "/");
  const overview = page.getByRole("heading", { name: "Overview" });
  await expect(overview).toBeVisible();
  await expectHealthyOverview(page);
  await expect(page.getByRole("heading", { name: "Codex" })).toBeVisible();
  await expect(page.getByText("Available allowance", { exact: true })).toBeVisible();
  await expect(page.getByText("Allowance needs review. These figures are provisional.")).toBeVisible();
  await capture();

  await page.getByRole("link", { name: "Open AI quota" }).click();
  await expect(page.getByRole("heading", { name: "AI quota" })).toBeVisible();
  await expect(page).toHaveURL(`${ORIGIN}/aiquota`);
  await navigation(page).getByRole("link", { name: "Overview" }).click();
  await expect(overview).toBeVisible();
  await navigation(page).getByRole("link", { name: "Spending" }).click();
  await expect(page.getByRole("navigation", { name: "Spending navigation" })).toBeVisible();
  await page.getByRole("tab", { name: "Transactions" }).click();
  await expect(page).toHaveURL(`${ORIGIN}/spending/transactions`);
  await page.goBack();
  await expect(page).toHaveURL(`${ORIGIN}/spending`);
  await page.goBack();
  await expect(page).toHaveURL(`${ORIGIN}/`);
  await page.goForward();
  await expect(page).toHaveURL(`${ORIGIN}/spending`);

  const purchase = page.getByLabel("Hypothetical flexible purchase");
  await purchase.fill("125");
  await page.getByRole("link", { name: "Dashboard" }).click();
  await expect(overview).toBeVisible();
  await navigation(page).getByRole("link", { name: "Spending" }).click();
  await expect(purchase).toHaveValue("$125");
  expect((await connections(page)).sort()).toEqual([QUOTA_EVENTS, SPEND_EVENTS]);
});

visual("dashboard-overview-offline", desktop, async (page, capture) => {
  await openDashboard(page, "/");
  await expectHealthyOverview(page);
  const spendCard = page.getByRole("region", { name: "Spending" });
  const quotaCard = page.getByRole("region", { name: "AI quota" });
  const [observed, generated] = await page.evaluate(
    (times) => times.map((time) => new Date(time).toLocaleString()),
    [spendObservedAt!, spend.generated_at]
  );
  await page.evaluate(() => window.dispatchEvent(new Event("offline")));
  for (const card of [spendCard, quotaCard]) {
    await expect(card.getByText("Browser offline · latest received view retained")).toBeVisible();
    await expect(card.getByText("Oldest reading")).toBeVisible();
  }
  await expect(quotaCard.getByText("Quotas fetched")).toHaveCount(0);
  await expect(spendCard.getByText(`Oldest reading ${observed}`, { exact: true })).toBeVisible();
  await expect(spendCard.getByText(`View generated ${generated}`, { exact: true })).toBeVisible();
  await capture();
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await expectHealthyOverview(page);
});

visual("dashboard-overview-mobile-dark", { ...phone, colorScheme: "dark" }, async (page, capture) => {
  await openDashboard(page, "/");
  await expectHealthyOverview(page);
  await expect(page.locator("html")).toHaveAttribute("data-mantine-color-scheme", "dark");
  await expectFitsWidth(page);
  await capture({ label: "390px dark overview" });
});

visual("expired-session-restores-deep-link", desktop, async (page) => {
  const deepLink = "/spending/transactions?period=rolling_7d";
  await routeApi(page);
  await closeStreams(page);
  let sessionChecks = 0;
  await page.route("**/api/session", async (route) => {
    sessionChecks += 1;
    await route.fulfill({ status: sessionChecks === 2 ? 401 : 200 });
  });
  await page.route("**/auth/login", (route) =>
    route.fulfill({ contentType: "text/html", body: '<script>location.replace("/")</script>' })
  );
  await page.evaluate((path) => window.dashboard.mountDashboard(path), deepLink);
  // The page may first retry its streams, which takes five seconds.
  await page.waitForURL(`${ORIGIN}/`, { timeout: 12000 });
  await page.evaluate(() => window.dashboard.mountDashboard());
  await expect(page).toHaveURL(`${ORIGIN}${deepLink}`);
  await expect(page.getByRole("tab", { name: "Transactions" })).toHaveAttribute("aria-selected", "true");
  await expect.poll(() => sessionChecks).toBeGreaterThanOrEqual(3);
});

visual("spending-fragment-keeps-route", desktop, async (page) => {
  await routeApi(page);
  await closeStreams(page);
  await page.evaluate(() => window.dashboard.mountDashboard("/spending#/transactions"));
  await expect(page.getByRole("tab", { name: "Spending" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("tab", { name: "Transactions" })).toHaveAttribute("aria-selected", "false");
  await expect(page).toHaveURL(`${ORIGIN}/spending#/transactions`);
});

for (const { width, inlineTabs } of [
  { width: 320, inlineTabs: false },
  { width: 390, inlineTabs: false },
  { width: 1024, inlineTabs: false },
  { width: 1200, inlineTabs: true },
  { width: 1280, inlineTabs: true },
]) {
  visual(`header-navigation-${width}`, { ...phone, width }, async (page) => {
    await openDashboard(page, "/spending");
    const menuButton = page.getByRole("button", { name: "Open page navigation" });
    const tabs = page.getByRole("tablist", { name: "Spend pages" });
    await expect(menuButton).toBeVisible({ visible: !inlineTabs });
    await expect(tabs).toBeVisible({ visible: inlineTabs });
    await expect(navigation(page).getByRole("link", { name: "Spending" })).toHaveAttribute("aria-current", "page");
    const spendingNavigation = page.getByRole("navigation", { name: "Spending navigation" });
    await expect(spendingNavigation.getByText("Spend source healthy", { exact: true })).toBeVisible();
    const signOut = page.getByRole("button", { name: "Sign out" });
    await expect(signOut).toBeVisible();
    const form = page.locator("form").filter({ has: signOut });
    await expect(form).toHaveAttribute("action", "/auth/logout");
    await expect(form).toHaveAttribute("method", "post");
    if (!inlineTabs) {
      await menuButton.click();
      await expect(page.getByRole("menuitem", { name: "Net Worth" })).toBeVisible();
    }
    if (width === 1024) {
      await page.setViewportSize({ width: 1200, height: phone.height });
      await expect(menuButton).toBeHidden();
      await expect(tabs).toBeVisible();
    }
  });
}

visual("history-waits-for-first-update", desktop, async (page) => {
  await routeApi(page);
  const requests: string[] = [];
  page.on("request", (request) => requests.push(new URL(request.url()).pathname));
  await page.evaluate(() => window.dashboard.mountWithOpenStreams("/spending"));
  await expect.poll(() => connections(page)).toContain(SPEND_EVENTS);
  await expect(page.getByText("Loading your spending picture…")).toBeVisible();
  expect(requests).toEqual(["/api/session"]);
  const history = page.waitForRequest("**/api/spend/v1/spending-history?history_days=30");
  await page.evaluate((updates) => window.dashboard.sendUpdates(updates), updates);
  await history;
  await expect(page.locator("canvas[aria-label]")).toBeVisible();
});
