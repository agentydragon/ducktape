import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual, type Capture, type Viewport } from "../../../../testing/frontend_visual/visual_page";
import type { AllQuotasView } from "../schema";
import bankedResets from "./banked_resets.json";
import meterViews from "./meter.json";
import scenesJson from "./scenes.json";
// Declares `window.quota`.
import type {} from "./quota.fixture";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

type Scene = keyof typeof scenesJson;
// A JSON module widens `kind: "success"` to `string`, which the tagged union rejects.
const scenes = scenesJson as unknown as Record<Scene, AllQuotasView>;
const meters = meterViews as unknown as Record<keyof typeof meterViews, AllQuotasView>;

const desktop: Viewport = { width: 1200, height: 900, scale: 2 };
const cardOnly: Viewport = { ...desktop, width: 580 };
const narrow: Viewport = { ...desktop, width: 420 };

const card = (page: Page, provider: string) => page.getByLabel(`${provider} quota`, { exact: true });
const resets = (card: Locator) => card.locator(".aiquota-strip-resets .aiquota-strip-line");
const CONNECTED = "Quota transport connected · health pending";

type Check = (page: Page, capture: Capture) => Promise<void>;

/** Checks what each scene shows, after its own screenshot. */
const checks: Partial<Record<Scene, Check>> = {
  async reset_credit_expiry_unavailable(page) {
    await expect(resets(card(page, "Codex"))).toHaveText("Banked resets: 2 · expiry lookup failed");
  },
  async claude_reset_grants(page) {
    const claude = card(page, "Claude");
    for (const text of ["Fable resets", "2 remaining", "Full resets"]) {
      await expect(claude.getByText(text, { exact: true })).toBeVisible();
    }
    await expect(claude.getByText("paused")).toBeVisible();
  },
  async zai_peak(page, capture) {
    const zai = card(page, "z.ai");
    await expect(zai.getByText("3x burn until")).toBeVisible();
    await expect(zai.getByText("GLM-5.3, GLM-5-Turbo")).toBeVisible();
    const schedule = zai.locator(".aiquota-strip details").filter({ hasText: "Peak schedule" });
    await schedule.getByText("Peak schedule", { exact: true }).click();
    await expect(schedule.locator(".aiquota-strip-intervals")).toContainText("Thu 06:00-10:00");
    await capture({ checkpoint: "peak-schedule", target: zai });
  },
  async openai_platform_credits(page) {
    const openai = card(page, "OpenAI API");
    await expect(openai.getByRole("heading", { name: "OpenAI API" })).toBeVisible();
    for (const text of ["Balance", "$126", "$100 remaining", "$26 remaining"]) {
      await expect(openai.getByText(text, { exact: true })).toBeVisible();
    }
  },
  claude_prepaid_balance: (page) => expectPrepaidBalance(page, "$123"),
  claude_prepaid_balance_unavailable: (page) => expectPrepaidBalance(page, "unavailable"),
  async claude_prepaid_balance_stale(page) {
    const claude = card(page, "Claude");
    await expect(claude.getByRole("heading", { name: "Claude" })).toBeVisible();
    await expect(claude.getByText("Balance stale · 1h", { exact: true })).toBeVisible();
    await expect(claude.locator(".aiquota-badge-stale")).toHaveCount(0);
  },
  async stale_fallback(page) {
    const claude = card(page, "Claude");
    await expect(claude.getByRole("heading")).toHaveText("Claude");
    await expect(claude.getByText("Data stale · 1d", { exact: true })).toBeVisible();
  },
  async extra_disabled_positive(page) {
    const claude = card(page, "Claude");
    await expect(claude.getByText("Extra spend this month: $26 of $100 limit")).toBeVisible();
    await expect(claude.getByText("extra usage enabled")).toHaveCount(0);
  },
  async extra_spend_fallback(page) {
    const claude = card(page, "Claude");
    await expect(claude.getByText("Extra spend this month: $26 of $100 limit")).toBeVisible();
    await expect(claude.getByText("extra usage enabled")).toBeVisible();
    await expect(claude.locator(".aiquota-badge-stale")).toHaveCount(0);
    await expect(claude.locator(".aiquota-badge-error")).toBeVisible();
  },
  async hot(page) {
    const claude = card(page, "Claude");
    await expect(
      claude.getByText("Extra spend this month: $3,142 of $5,000 limit · extra usage enabled", { exact: true })
    ).toBeVisible();
    await expect(claude.locator(".aiquota-status-row")).toHaveCount(0);
    await expect(claude.getByText("exhausted")).toBeVisible();
  },
  async paid_credits(page) {
    const codex = card(page, "Codex");
    await expect(codex.getByText("2,746 credits", { exact: true })).toBeVisible();
    await expect(codex.locator(".aiquota-window")).toHaveCount(2);
    await expect(codex.locator(".aiquota-status-row")).toHaveCount(0);
    await expect(codex.getByText("paid credits available")).toHaveCount(0);
    await expect(codex.getByText("exhausted")).toBeVisible();
  },
  async multi_window_reset_pending(page) {
    for (const uncertain of await cardsWithoutPaidSignals(page)) {
      await expect(uncertain.getByText("Reset time passed · awaiting updated usage", { exact: true })).toBeVisible();
      await expect(uncertain.locator(".aiquota-window")).toHaveCount(2);
    }
  },
  async stale_paid_signals(page) {
    for (const uncertain of await cardsWithoutPaidSignals(page)) {
      await expect(uncertain.locator(".aiquota-badge-stale")).toBeVisible();
    }
  },
  async anthropic_platform_credits(page) {
    const anthropic = card(page, "Anthropic API");
    await expect(anthropic.getByRole("heading", { name: "Anthropic API" })).toBeVisible();
    for (const text of ["Main org", "$123", "$25 remaining"]) {
      await expect(anthropic.getByText(text, { exact: true })).toBeVisible();
    }
    await expect(anthropic.getByText("Promo grant", { exact: true }).first()).toBeVisible();
  },
  async platform_credits_with_subscription_resets(page) {
    const claude = card(page, "Claude");
    await expect(claude.getByRole("heading")).toHaveText("Claude");
    await expect(claude.getByText("$26", { exact: true })).toBeVisible();
    await expect(claude.locator(".aiquota-window")).toHaveCount(2);
    const codex = card(page, "Codex");
    await expect(codex.getByRole("heading")).toContainText("Codex");
    await expect(resets(codex)).toContainText("Banked resets: 3 · expiry: next known");
    await expect(codex.locator(".aiquota-window")).toHaveCount(2);
    const openai = card(page, "OpenAI API");
    await expect(openai.getByRole("heading", { name: "OpenAI API" })).toBeVisible();
    await expect(openai.getByText("$60", { exact: true })).toBeVisible();
    const anthropic = card(page, "Anthropic API · Shared org");
    await expect(anthropic.getByRole("heading", { name: "Anthropic API · Shared org" })).toBeVisible();
    await expect(anthropic.getByText("$75", { exact: true })).toBeVisible();
    await expect(anthropic.getByText("$25 remaining", { exact: true })).toBeVisible();
  },
  async reset_pending(page) {
    const codex = card(page, "Codex");
    await expect(codex.getByText("Reset time passed · awaiting updated usage", { exact: true })).toBeVisible();
    await expect(codex.getByText("Awaiting updated usage", { exact: true })).toBeVisible();
    await expect(codex.getByText("Numeric pace")).toHaveCount(0);
  },
  async stale_observation(page) {
    const claude = card(page, "Claude");
    await expect(claude.getByText("Data stale")).toBeVisible();
    await expect(claude.locator(".aiquota-error-details")).toHaveCount(0);
  },
  async observed_account_2026_11_04(page, capture) {
    await expect(page.locator(".aiquota-window")).toHaveCount(2);
    await expect(page.getByText("Grant details", { exact: true })).toHaveCount(5);
    const openai = card(page, "OpenAI API");
    for (const date of ["Dec 1", "Jan 1, 2027", "Feb 1, 2027"]) {
      await expect(openai.getByText(`Expires ${date}`, { exact: true })).toBeVisible();
    }
    const anthropic = page.locator('.aiquota-card[aria-label^="Anthropic API · "]');
    for (const date of ["Nov 25", "Jul 1, 2027"]) {
      await expect(anthropic.getByText(`Expires ${date}`, { exact: true })).toBeVisible();
    }
    await expect(anthropic.locator(".aiquota-reading-note").filter({ hasText: "Scope:" })).toHaveCount(0);
    const promo = anthropic
      .locator(".aiquota-reading-row")
      .filter({ has: page.getByText("Promo grant", { exact: true }) });
    await promo.getByText("Grant details", { exact: true }).click();
    await expect(promo.getByText("managed-agents-onprem")).toBeVisible();
    await capture({ checkpoint: "promo-details", target: anthropic });
  },
};

for (const [scene, { default_visible: visible, known }] of Object.entries(bankedResets)) {
  checks[scene as Scene] = async (page, capture) => {
    const codex = card(page, "Codex");
    await expect(codex.locator(".aiquota-strip-line")).toHaveCount(visible ? 1 : 0);
    const details = codex.locator(".aiquota-strip details");
    const inDetails = known && !visible;
    await expect(details).toHaveCount(inDetails ? 1 : 0);
    if (!inDetails) return;
    await details.getByText("Details", { exact: true }).click();
    await expect(details.getByText("Banked resets: 0", { exact: true })).toBeVisible();
    await capture({ checkpoint: "reset-details", target: codex });
  };
}

async function expectPrepaidBalance(page: Page, balance: string): Promise<void> {
  const claude = card(page, "Claude");
  await expect(claude.getByRole("heading", { name: "Claude" })).toBeVisible();
  for (const text of ["Balance", balance]) {
    await expect(claude.getByText(text, { exact: true })).toBeVisible();
  }
}

async function cardsWithoutPaidSignals(page: Page): Promise<Locator[]> {
  const cards = [card(page, "Claude"), card(page, "Codex")];
  for (const uncertain of cards) {
    await expect(uncertain).toBeVisible();
    await expect(uncertain.getByText("extra usage enabled")).toHaveCount(0);
    await expect(uncertain.getByText("paid credits available")).toHaveCount(0);
  }
  return cards;
}

const NARROW_SCENES: ReadonlySet<Scene> = new Set<Scene>([
  "hot",
  "paid_credits",
  "observed_account_2026_11_04",
  "banked_resets_ordinary",
  "banked_resets_pending",
  "multi_account_live_shape",
]);

function dashboardScene(name: string, scene: Scene, viewport: Viewport): void {
  visual(name, viewport, async (page, capture) => {
    await page.evaluate((quotas) => window.quota.mountDashboard(quotas), scenes[scene]);
    await expect(page.locator(".aiquota-card").first()).toBeVisible();
    await expect(page.getByRole("status")).toHaveText(CONNECTED);
    await capture({ target: page.getByRole("main") });
    await checks[scene]?.(page, capture);
  });
}

for (const scene of Object.keys(scenes) as Scene[]) {
  for (const colorScheme of ["light", "dark"] as const) {
    const name = `${scene}-${colorScheme}`;
    if (scenes[scene].providers.length > 1) {
      dashboardScene(name, scene, { ...desktop, colorScheme });
      continue;
    }
    visual(name, { ...cardOnly, colorScheme }, async (page, capture) => {
      await page.evaluate((quotas) => window.quota.mountCard(quotas), scenes[scene]);
      const only = page.locator(".aiquota-card");
      await expect(only).toBeVisible();
      await capture({ target: only });
      await checks[scene]?.(page, capture);
    });
  }
  if (NARROW_SCENES.has(scene)) dashboardScene(`${scene}-dark-narrow`, scene, { ...narrow, colorScheme: "dark" });
}

visual("system-color-preference", { ...desktop, colorScheme: "light" }, async (page) => {
  await page.evaluate((quotas) => window.quota.mountDashboard(quotas), scenes.hot);
  const html = page.locator("html");
  const first = page.locator(".aiquota-card").first();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "light");
  await expect(first).toBeVisible();
  const light = await first.evaluate((element) => getComputedStyle(element).backgroundColor);
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "dark");
  await expect(first).not.toHaveCSS("background-color", light);
});

visual("meter-over-quota", { ...desktop, scale: 1 }, async (page, capture) => {
  await page.evaluate((now) => window.quota.mountLive(now), meters["100"].fetched_at);
  const codex = card(page, "Codex");
  const meter = codex.getByRole("meter", { name: "5h quota usage", exact: true });
  for (const [usage, displayed, value] of [
    ["-5", -5, 0],
    ["0", 0, 0],
    ["99.9", 99, 99],
    ["100", 100, 100],
    ["105", 105, 100],
  ] as const) {
    await page.evaluate((quotas) => window.quota.sendView(quotas), meters[usage]);
    await expect(meter).toHaveAttribute("aria-valuetext", `${displayed}% used, 50% of the window elapsed`);
    await expect(meter).toHaveAttribute("aria-valuenow", String(value));
    await expect(meter).toHaveAttribute("aria-valuemin", "0");
    await expect(meter).toHaveAttribute("aria-valuemax", "100");
    await expect(codex.locator(".aiquota-window-used").first()).toHaveText(`${displayed}%`);
  }
  await capture({ target: page.getByRole("main") });
});

visual("live-updates", { ...desktop, scale: 1 }, async (page, capture) => {
  await page.evaluate((now) => window.quota.mountLive(now), scenes.hot.fetched_at);
  const main = page.getByRole("main");
  const status = page.getByRole("status");
  const cards = page.locator(".aiquota-card");
  await expect(page.getByText("Loading quota data…")).toBeVisible();
  await expect(status).toContainText("Connecting");

  await page.evaluate((quotas) => window.quota.sendView(quotas), scenes.hot);
  await expect(cards.first()).toBeVisible();
  await expect(status).toHaveText(CONNECTED);

  await page.evaluate(() => window.quota.interruptStream());
  await expect(page.getByText("Live updates are interrupted; the browser is retrying.")).toBeVisible();
  await expect(status).toHaveText("Reconnecting to quota updates");
  await expect(cards.first()).toBeVisible();
  await capture({ checkpoint: "live-reconnecting", target: main });

  await page.evaluate((quotas) => window.quota.sendView(quotas), scenes.paid_credits);
  await expect(page.locator(".aiquota-notice")).toHaveCount(0);
  await expect(page.getByText("2,746 credits", { exact: true }).first()).toBeVisible();
  await capture({ checkpoint: "live-recovered", target: main });
});
