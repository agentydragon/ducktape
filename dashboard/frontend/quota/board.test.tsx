// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { cleanupMounted, mountWithMantine, type Mounted } from "../../../util/frontend/testing/react";
import type { AllQuotasView, WindowView } from "./schema";
import { QuotaBoard } from "./board";

let mounted: Mounted;
let container: HTMLDivElement;

beforeEach(async () => {
  mounted = await mountWithMantine(null);
  container = mounted.container;
});

afterEach(cleanupMounted);

function render(quotas: AllQuotasView, now = Date.parse("2026-01-15T12:00:00Z")): Promise<void> {
  return mounted.rerender(<QuotaBoard quotas={quotas} now={now} />);
}

function sampleQuotas(): AllQuotasView {
  const window: WindowView = {
    name: null,
    display: true,
    used_percent: 60,
    reset_seconds: 9000,
    window_seconds: 18000,
    reset_at: "2026-01-15T14:30:00Z",
    label: "5h",
    used: 60,
    reset: "2h 30m",
    pace: "+10 pp",
    forecast: "On pace",
    tint: "warn",
    elapsed: 0.5,
    exhausted: false,
    reset_pending: false,
  };
  return {
    fetched_at: "2026-01-15T12:00:00Z",
    presentation_at: "2026-01-15T12:00:00Z",
    connection_error: "quota transport timed out",
    providers: [
      {
        provider: "codex",
        label: "Codex",
        balances: [{ label: "", value: "450 credits" }],
        grants: [
          {
            label: "Promo grant",
            remaining: "$26",
            exact_remaining: "$25.75",
            original: "$100.00",
            expires_at: "2026-02-01T10:30:00Z",
            scope: "Codex API",
            status: "scheduled",
            group: null,
          },
        ],
        stale_since: null,
        stale_at: "2026-01-15T14:45:00Z",
        status: null,
        error_summary: "Authentication failed",
        error_detail: "401 invalid_token returned from the provider",
        display: {
          source: "current",
          observed_at: "2026-01-15T12:00:00Z",
          result: {
            kind: "success",
            windows: [],
            extra_spend: { is_enabled: true, used_usd: 25.5, monthly_limit_usd: 100, utilization: 25.5 },
            available_reset_credits: 2,
            available_reset_credit_expiries: ["2026-01-20T12:00:00Z", "2026-02-01T12:00:00Z"],
            reset_credit_expiry_lookup_failed: false,
          },
        },
        last_output: {
          fetched_at: "2026-01-15T12:00:00Z",
          result: { kind: "error", error: "401 invalid_token returned from the provider" },
        },
        last_success: null,
        currently_over_plan: false,
        extra_status: "informational",
        monthly_extra_spend: { is_enabled: true, used_usd: 25.5, monthly_limit_usd: 100, utilization: 25.5 },
        paid_credits_active: false,
        burn: null,
        display_windows: [window],
        display_openai_platform_credits: null,
        display_anthropic_platform_credits: null,
        summary_tint: "hot",
        summary_index: 0,
      },
      {
        provider: "anthropic_platform",
        label: "Anthropic API",
        balances: [{ label: "Balance", value: "$75.00", group: "Research org" }],
        grants: [
          {
            label: "Promo grant",
            remaining: "$25.00",
            original: "$50.00",
            expires_at: null,
            scope: "Claude API (Sonnet)",
            status: null,
            group: "Research org",
          },
        ],
        stale_since: null,
        stale_at: null,
        status: null,
        error_summary: null,
        error_detail: null,
        display: { source: "none", observed_at: null, result: null },
        last_output: { fetched_at: "2026-01-15T12:00:00Z", result: { kind: "success", windows: [] } },
        last_success: null,
        currently_over_plan: false,
        extra_status: "none",
        paid_credits_active: false,
        burn: null,
        display_windows: [],
        display_openai_platform_credits: null,
        display_anthropic_platform_credits: null,
        summary_tint: "unknown",
        summary_index: null,
      },
    ],
  } as unknown as AllQuotasView;
}

describe("QuotaBoard", () => {
  it("renders the unused forecast with the reset countdown", async () => {
    const quotas = sampleQuotas();
    quotas.providers[0]!.display_windows[0]!.forecast = "with ~25% unused";
    await render(quotas);
    expect(Array.from(container.querySelector(".aiquota-window-meta")!.children, (node) => node.textContent)).toEqual([
      "↻ in 2h 30m",
      "with ~25% unused",
    ]);
  });

  it("keeps exhaustion visible without repeating it in status; pending resets remain warnings", async () => {
    const quotas = sampleQuotas();
    const exhausted = quotas.providers[0]!.display_windows[0]!;
    exhausted.exhausted = true;
    exhausted.used_percent = 100;
    exhausted.used = 100;
    await render(quotas);
    let card = container.querySelector('.aiquota-card[aria-label="Codex quota"]')!;
    expect(card.querySelector(".aiquota-status-row")).toBeNull();
    expect(card.textContent).toContain("100%");
    expect(card.textContent).toContain("exhausted");

    await render(quotas, Date.parse("2026-01-15T14:31:00Z"));
    card = container.querySelector('.aiquota-card[aria-label="Codex quota"]')!;
    const status = card.querySelector(".aiquota-status-row")!;
    expect(status.textContent).toContain("awaiting updated usage");
    expect(status.classList.contains("aiquota-status-urgent")).toBe(false);
  });

  it("puts current extra enablement on the monthly row instead of duplicating exhausted status", async () => {
    const quotas = sampleQuotas();
    const codex = quotas.providers[0]!;
    codex.display_windows[0]!.exhausted = true;
    codex.display_windows[0]!.used = 100;
    codex.display_windows[0]!.used_percent = 100;
    codex.currently_over_plan = true;
    codex.extra_status = "active";
    await render(quotas);

    const card = container.querySelector('.aiquota-card[aria-label="Codex quota"]')!;
    expect(card.querySelector(".aiquota-status-row")).toBeNull();
    expect(card.textContent).toContain("Extra spend this month: $26 of $100 limit · extra usage enabled");
    expect(card.querySelector(".aiquota-extra-enabled")?.textContent).toBe("extra usage enabled");
    expect(card.textContent).toContain("exhausted");
    expect(card.textContent).not.toContain("Included quota exhausted");
  });

  it("keeps a status fallback when active extra usage has no monthly-spend row", async () => {
    const quotas = sampleQuotas();
    const codex = quotas.providers[0]!;
    codex.display_windows[0]!.exhausted = true;
    codex.currently_over_plan = true;
    codex.monthly_extra_spend = null;
    await render(quotas);

    const card = container.querySelector('.aiquota-card[aria-label="Codex quota"]')!;
    expect(card.querySelector(".aiquota-status-row")?.textContent).toBe("Extra usage enabled");
    expect(card.textContent).not.toContain("Extra spend this month");
  });

  it.each([
    { raw: -5, displayed: -5, value: 0 },
    { raw: 0, displayed: 0, value: 0 },
    { raw: 99.9, displayed: 99, value: 99 },
    { raw: 100, displayed: 100, value: 100 },
    { raw: 105, displayed: 105, value: 100 },
  ])("exposes displayed usage $displayed within the meter range", async ({ raw, displayed, value }) => {
    const quotas = sampleQuotas();
    const window = quotas.providers[0]!.display_windows[0]!;
    window.used_percent = raw;
    window.used = displayed;
    await render(quotas);

    const meter = container.querySelector('[role="meter"]');
    expect(meter?.getAttribute("aria-valuenow")).toBe(String(value));
    expect(meter?.getAttribute("aria-valuemin")).toBe("0");
    expect(meter?.getAttribute("aria-valuemax")).toBe("100");
    expect(meter?.getAttribute("aria-valuetext")).toBe(`${displayed}% used, 50% of the window elapsed`);
    expect(meter?.getAttribute("aria-label")).toBe("5h quota usage");
    expect(container.querySelector(".aiquota-window-used")?.textContent).toBe(`${displayed}%`);
    expect(container.querySelector<HTMLElement>(".aiquota-meter-fill")?.style.width).toBe(
      `${Math.max(0, Math.min(100, raw))}%`
    );
  });

  it("shows usage alone when the reset time is unknown", async () => {
    const quotas = sampleQuotas();
    const window = quotas.providers[0]!.display_windows[0]!;
    Object.assign(window, {
      reset_at: null,
      reset_seconds: 0,
      reset: "unknown",
      elapsed: 0,
      pace: null,
      forecast: null,
    });
    await render(quotas);

    const meter = container.querySelector('[role="meter"]');
    expect(meter?.getAttribute("aria-valuetext")).toBe("60% used");
    expect(meter?.querySelector<HTMLElement>(".aiquota-meter-fill")?.style.width).toBe("60%");
    expect(meter?.querySelector(".aiquota-meter-deviation, .aiquota-meter-tick")).toBeNull();
    expect(container.textContent).toContain("Reset time unknown");
  });

  it("groups providers, renders normalized balances and grants, and keeps paid windows visible", async () => {
    const quotas = sampleQuotas();
    await render(quotas);

    expect(container.querySelector(".aiquota-board")?.hasAttribute("aria-live")).toBe(false);
    expect(container.querySelectorAll(".aiquota-provider-group")).toHaveLength(2);
    expect(container.querySelectorAll(".aiquota-card")).toHaveLength(2);
    expect(container.textContent).toContain("Meter: fill = quota used; tick = time elapsed.");
    expect(container.textContent).toContain("Forecasts use average usage since the window started.");
    expect(container.querySelector(".aiquota-board-help")?.hasAttribute("open")).toBe(false);
    expect(container.textContent).toContain("450 credits");
    expect(container.textContent).toContain("5h");
    expect(container.textContent).toContain("On pace");
    expect(container.textContent).toContain("Numeric pace: +10 pp");
    expect(container.textContent).toContain("$26 remaining");
    expect(container.textContent).toContain("Scope: Codex API");
    expect(container.textContent).toContain("scheduled");
    expect(container.textContent).toContain("Extra spend this month: $26 of $100 limit");
    expect(container.textContent).toContain("Research org");

    const grantDetails = container.querySelector(".aiquota-reading-row .aiquota-details");
    expect(grantDetails?.hasAttribute("open")).toBe(false);
    expect(grantDetails?.textContent).toContain("Original amount");
    expect(grantDetails?.textContent).toContain("$100.00");
    expect(grantDetails?.textContent).toContain("Exact remaining$25.75");
    expect(container.querySelector(".aiquota-source-error")?.textContent).toContain("quota transport timed out");
    expect(container.querySelector(".aiquota-card .aiquota-error-details pre")?.textContent).toBe(
      "401 invalid_token returned from the provider"
    );
  });

  it("places subscription usage before balances and reset details", async () => {
    await render(sampleQuotas());
    const card = container.querySelector('.aiquota-card[aria-label="Codex quota"]')!;
    const window = card.querySelector(".aiquota-window")!;
    const readings = card.querySelector(".aiquota-readings")!;
    const resets = card.querySelector(".aiquota-strip")!;
    expect(window.compareDocumentPosition(readings) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(window.compareDocumentPosition(resets) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("uses the optional grant hint while keeping older payloads compatible", async () => {
    const quotas = sampleQuotas();
    const grant = quotas.providers[0]!.grants![0]!;
    grant.remaining = "$100";
    grant.original = "$100.00";
    await render(quotas);
    expect(container.querySelector(".aiquota-reading-row .aiquota-details")?.textContent).toContain("Original amount");

    grant.original_repeats_remaining = true;
    await render(quotas);
    expect(container.querySelector(".aiquota-reading-row .aiquota-details")?.textContent).not.toContain(
      "Original amount"
    );
  });

  it("does not add exact spend details when whole-dollar values are already exact", async () => {
    const quotas = sampleQuotas();
    quotas.providers[0]!.monthly_extra_spend!.used_usd = 20;
    quotas.providers[0]!.monthly_extra_spend!.monthly_limit_usd = 100;
    await render(quotas);
    expect(container.textContent).toContain("Extra spend this month: $20 of $100 limit");
    expect(container.textContent).not.toContain("Extra spend details");
  });

  it("updates only reset countdown and pending state as time advances without a new payload", async () => {
    const quotas = sampleQuotas();
    await render(quotas, Date.parse("2026-01-15T12:00:00Z"));
    expect(container.querySelector('.aiquota-card[aria-label="Codex quota"]')?.textContent).toContain("↻ in 2h 30m");
    expect(container.querySelector('.aiquota-card[aria-label="Codex quota"]')?.textContent).toContain("On pace");

    await render(quotas, Date.parse("2026-01-15T14:31:00Z"));

    const codex = container.querySelector('.aiquota-card[aria-label="Codex quota"]');
    expect(codex?.textContent).not.toContain("paid credits available");
    expect(codex?.textContent).not.toContain("extra usage enabled");
    expect(codex?.textContent).toContain("Awaiting updated usage");
    expect(codex?.textContent).toContain("Reset time passed · awaiting updated usage");
    expect(codex?.textContent).not.toContain("Numeric pace: +10 pp");
    expect(codex?.textContent).not.toContain("On pace");
    expect(codex?.querySelector(".aiquota-badge-stale")).toBeNull();
  });

  it("uses observation age for a failed refresh and for a separately fetched balance", async () => {
    const quotas = sampleQuotas();
    const codex = quotas.providers[0]!;
    codex.display.source = "last_success";
    codex.stale_at = "2026-01-15T12:10:00Z";
    codex.balances = [
      {
        label: "Balance",
        value: "$12",
        observed_at: "2026-01-15T11:55:00Z",
        stale_at: "2026-01-15T12:05:00Z",
      },
    ];
    await render(quotas);
    expect(container.querySelector(".aiquota-badge-error")).not.toBeNull();
    expect(container.querySelector(".aiquota-badge-stale")).toBeNull();
    expect(container.textContent).not.toContain("Balance stale");
    await render(quotas, Date.parse("2026-01-15T12:05:00Z"));
    expect(container.querySelector(".aiquota-badge-stale")).toBeNull();
    expect(container.textContent).toContain("Balance stale · 10m");
    await render(quotas, Date.parse("2026-01-15T12:10:00Z"));
    expect(container.querySelector(".aiquota-badge-stale")?.textContent).toContain("10m");
  });

  it("renders an explicitly stale observation even with no provider fetch error", async () => {
    const quotas = sampleQuotas();
    const codex = quotas.providers[0]!;
    codex.display_windows[0]!.exhausted = true;
    codex.paid_credits_active = true;
    codex.stale_at = "2026-01-15T12:10:00Z";
    codex.stale_since = null;
    codex.error_summary = null;
    codex.error_detail = null;
    codex.last_output = {
      fetched_at: "2026-01-15T12:00:00Z",
      result: { kind: "success", windows: [], reset_credit_expiry_lookup_failed: false },
    };
    await render(quotas);
    expect(container.textContent).not.toContain("Included quota exhausted");
    expect(container.textContent).not.toContain("paid credits available");
    expect(container.textContent).toContain("450 credits");
    expect(container.textContent).toContain("exhausted");
    await render(quotas, Date.parse("2026-01-15T12:11:00Z"));

    expect(container.querySelector('.aiquota-card[aria-label="Codex quota"] .aiquota-badge-stale')?.textContent).toBe(
      "Data stale · 11m"
    );
    const card = container.querySelector('.aiquota-card[aria-label="Codex quota"]');
    expect(card?.querySelector(".aiquota-error-details")).toBeNull();
    expect(card?.textContent).not.toContain("paid credits available");
    expect(card?.textContent).not.toContain("extra usage enabled");
    expect(card?.textContent).toContain("Extra spend this month: $26");
    expect(card?.textContent).not.toContain("On pace");
    expect(card?.textContent).not.toContain("Numeric pace");
  });

  it("moves known zero resets into details after any displayed reset deadline passes", async () => {
    const quotas = sampleQuotas();
    const codex = quotas.providers[0]!;
    const exhausted = codex.display_windows[0]!;
    exhausted.exhausted = true;
    const other = { ...exhausted, exhausted: false, reset_at: "2026-01-15T12:01:00Z" };
    codex.display_windows.push(other);
    const result = codex.display.result!;
    result.available_reset_credits = 0;
    await render(quotas);
    const card = container.querySelector('.aiquota-card[aria-label="Codex quota"]')!;
    expect(card.querySelector(".aiquota-strip-line")?.textContent).toBe("Banked resets: 0");

    await render(quotas, Date.parse("2026-01-15T12:01:00Z"));
    expect(card.querySelector(".aiquota-strip-line")).toBeNull();
    expect(card.querySelector(".aiquota-strip details p")?.textContent).toBe("Banked resets: 0");

    await render(quotas, Date.parse("2026-01-15T14:45:00Z"));
    expect(card.querySelector(".aiquota-badge-stale")).not.toBeNull();
    expect(card.querySelector(".aiquota-strip details p")?.textContent).toBe("Banked resets: 0");
  });
});
