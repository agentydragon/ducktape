import { refreshWindowTiming, staleObservationAt } from "../../shared/presentation.js";
import type { BalanceView, ProviderView, WindowView } from "./schema";

export function presentWindow(
  window: WindowView,
  now: number,
  stale = false
): { window: WindowView; resetPending: boolean } {
  const timing = refreshWindowTiming(
    {
      resetAtMs: window.reset_at ? Date.parse(window.reset_at) : null,
      resetSeconds: window.reset_seconds,
      resetPending: window.reset_pending ?? false,
      reset: window.reset,
      pace: window.pace,
      forecast: window.forecast,
    },
    now,
    stale
  );
  return {
    window: {
      ...window,
      reset: timing.reset,
      pace: timing.pace,
      forecast: timing.forecast,
      tint: timing.resetPending || stale ? "stale" : window.tint,
    },
    resetPending: timing.resetPending,
  };
}

export function providerStaleSince(provider: ProviderView, now: number): number | null {
  return observationStaleSince(provider.display.observed_at, provider.stale_since, provider.stale_at, now);
}

export function balanceStaleSince(balance: BalanceView, now: number): number | null {
  return observationStaleSince(balance.observed_at, balance.stale_since, balance.stale_at, now);
}

function observationStaleSince(
  observedAt: string | null | undefined,
  staleSince: string | null | undefined,
  staleAt: string | null | undefined,
  now: number
): number | null {
  return staleObservationAt(
    observedAt ? Date.parse(observedAt) : null,
    staleSince ? Date.parse(staleSince) : null,
    staleAt ? Date.parse(staleAt) : null,
    now
  );
}
