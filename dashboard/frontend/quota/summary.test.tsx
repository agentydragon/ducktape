// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../../util/frontend/testing/react";
import type { AllQuotasView } from "./schema";
import { QuotaSummary } from "./summary";

const START = Date.parse("2026-12-25T12:00:00Z");

function quotaView(): AllQuotasView {
  return {
    providers: [
      {
        provider: "codex",
        label: "Codex primary",
        account_id: "primary",
        display: { source: "current", observed_at: new Date(START).toISOString() },
        display_windows: [
          {
            label: "5h",
            used: 80,
            reset: "1m",
            reset_seconds: 60,
            reset_at: new Date(START + 60_000).toISOString(),
            reset_pending: false,
          },
        ],
        summary_index: 0,
        stale_since: null,
        stale_at: new Date(START + 120_000).toISOString(),
        balances: [],
      },
      {
        provider: "anthropic_platform",
        label: "Anthropic API",
        account_id: "billing",
        display: { source: "none", observed_at: null },
        display_windows: [],
        summary_index: null,
        stale_since: null,
        stale_at: null,
        balances: [
          {
            label: "Balance",
            value: "$12",
            observed_at: new Date(START).toISOString(),
            stale_since: null,
            stale_at: new Date(START + 120_000).toISOString(),
          },
        ],
      },
    ],
  } as unknown as AllQuotasView;
}

let container: HTMLDivElement;

beforeEach(async () => {
  vi.useFakeTimers();
  vi.setSystemTime(START);
  container = await renderWithMantine(<QuotaSummary view={quotaView()} />);
});

afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
});

describe("quota overview timing", () => {
  it("updates reset and freshness from the retained payload without changing reported usage", async () => {
    expect(container.textContent).toContain("resets in 1m");
    expect(container.textContent).toContain("Codex primary");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(container.textContent).toContain("awaiting updated usage");
    expect(container.textContent).toContain("80% used");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(container.textContent).toContain("Data stale · 2m");
    expect(container.textContent).toContain("awaiting updated usage");
    expect(container.textContent).toContain("80% used");
    expect(container.textContent).toContain("Anthropic API");
    expect(container.textContent).toContain("Balance stale · 2m");
  });
});
