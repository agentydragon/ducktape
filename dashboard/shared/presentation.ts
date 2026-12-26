export type Tint = "cool" | "ok" | "warn" | "hot" | "unknown" | "stale";

export function roundHalfToEven(value: number): number {
  const floor = Math.floor(value);
  const fraction = value - floor;
  if (fraction > 0.5) return floor + 1;
  if (fraction < 0.5) return floor;
  return floor % 2 === 0 ? floor : floor + 1;
}

export function quotaMeterText(used: number, elapsed: number | null): string {
  const usage = `${used}% used`;
  return elapsed === null ? usage : `${usage}, ${roundHalfToEven(elapsed * 100)}% of the window elapsed`;
}

export function formatDuration(seconds: number): string {
  const total = Math.max(0, roundHalfToEven(seconds));
  const days = Math.floor(total / 86400);
  const hours = Math.floor((total % 86400) / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  if (days > 0) return `${days}d${hours ? ` ${hours}h` : ""}`;
  if (hours > 0) return `${hours}h${minutes ? ` ${minutes}m` : ""}`;
  return `${minutes}m`;
}

export function formatAge(seconds: number): string {
  const total = Math.max(0, roundHalfToEven(seconds));
  return total < 60 ? `${total}s` : formatDuration(total);
}

export function formatClock(instant: Date): string {
  return instant.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
}

export function formatPeakInterval(interval: { start: string; end: string }): string {
  const start = new Date(interval.start);
  const weekday = start.toLocaleDateString("en-US", { weekday: "short" });
  return `${weekday} ${formatClock(start)}-${formatClock(new Date(interval.end))}`;
}

const DEADLINE_DATE_ONLY_AFTER_MS = 14 * 24 * 60 * 60 * 1000;

export function formatDeadline(expiry: string | Date, now: Date, details = false): string | null {
  const date = expiry instanceof Date ? expiry : new Date(expiry);
  if (Number.isNaN(date.getTime())) return null;
  const clock = date.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  if (details) {
    const zone =
      new Intl.DateTimeFormat("en-US", { timeZoneName: "short" })
        .formatToParts(date)
        .find((part) => part.type === "timeZoneName")?.value ?? "";
    const year = date.getFullYear();
    const month = String(date.getMonth() + 1).padStart(2, "0");
    const day = String(date.getDate()).padStart(2, "0");
    return `${year}-${month}-${day} ${clock} ${zone}`;
  }
  const label = date.toLocaleDateString("en-US", {
    month: "short",
    day: "numeric",
    ...(date.getFullYear() !== now.getFullYear() ? { year: "numeric" } : {}),
  });
  return Math.abs(date.getTime() - now.getTime()) > DEADLINE_DATE_ONLY_AFTER_MS ? label : `${label}, ${clock}`;
}

// Keep the default visibility rule in sync with render/view_model.py.
export function showResetCredits(
  count: number | null,
  windows: { exhausted: boolean; resetPending: boolean }[],
  details = false
): boolean {
  return (
    count !== null &&
    (count > 0 ||
      details ||
      (windows.some((window) => window.exhausted) && !windows.some((window) => window.resetPending)))
  );
}

export function formatResetCreditSummary(
  count: number,
  expiries: (string | Date)[],
  expiryLookupFailed: boolean,
  now: Date,
  details = false
): string {
  if (count === 0) return "0";
  const parts = [String(count)];
  const known = expiries
    .map((expiry) => new Date(expiry))
    .filter((date) => !Number.isNaN(date.getTime()))
    .sort((a, b) => a.getTime() - b.getTime());
  if (known.length && !details && !expiryLookupFailed && count > known.length) {
    return `${count} · expiry: next known ${formatDeadline(known[0], now)}, ${count - known.length} unknown`;
  }
  if (known.length) {
    const shown = details ? known : known.slice(0, 1);
    const complete = !expiryLookupFailed && known.length === count;
    parts.push(
      `${details ? "known expiries" : complete ? "next expiry" : "next known expiry"} ${shown.map((date) => formatDeadline(date, now, details)).join(", ")}`
    );
  }
  if (expiryLookupFailed) parts.push("expiry lookup failed");
  else if (count > known.length) {
    const missing = count - known.length;
    parts.push(`${missing} ${missing === 1 ? "expiry" : "expiries"} unknown`);
  }
  return parts.join(" · ");
}

/** Exact known expiries for the reset row's disclosure; count and unknowns stay in its summary. */
export function formatKnownResetExpiries(expiries: (string | Date)[], now: Date): string | null {
  const known = expiries
    .map((expiry) => new Date(expiry))
    .filter((date) => !Number.isNaN(date.getTime()))
    .sort((a, b) => a.getTime() - b.getTime());
  return known.length ? `Known expiries: ${known.map((date) => formatDeadline(date, now, true)).join(", ")}` : null;
}

export function formatMultiplier(value: number): string {
  return `${value}x`;
}

function currencyPrecision(amount: number): number {
  const [mantissa, exponent] = Math.abs(amount).toString().split("e-");
  const fraction = (mantissa.split(".")[1] ?? "").length;
  return Math.max(2, Math.min(20, fraction + (exponent ? Number(exponent) : 0)));
}

export function formatUsd(amount: number): string {
  if (amount !== 0 && Math.abs(amount) < 1e-20) return `${amount < 0 ? "-" : ""}$${Math.abs(amount).toExponential()}`;
  const precision = currencyPrecision(amount);
  return `${amount < 0 ? "-" : ""}$${Math.abs(amount).toLocaleString("en-US", { minimumFractionDigits: precision, maximumFractionDigits: precision })}`;
}

export function formatUsdWhole(amount: number): string {
  return `${amount < 0 ? "-" : ""}$${Math.round(Math.abs(amount)).toLocaleString("en-US")}`;
}

function formatUsdCents(amount: number): string {
  return `${amount < 0 ? "-" : ""}$${Math.abs(amount).toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}

function sameToCents(first: number, second: number): boolean {
  return formatUsdCents(first) === formatUsdCents(second);
}

function summaryHidesCents(amount: number): boolean {
  return Math.abs(amount) >= 10 && formatUsdCents(amount).replace(/\.00$/, "") !== formatUsdWhole(amount);
}

export function formatExtraSpend(usedUsd: number, limitUsd: number, enabled = false): string {
  let used = formatSummaryUsd(usedUsd);
  let limit = formatSummaryUsd(limitUsd);
  let qualifier = "";
  if (!sameToCents(usedUsd, limitUsd) && used === limit) {
    used = formatUsdCents(usedUsd);
    limit = formatUsdCents(limitUsd);
  } else if (usedUsd !== limitUsd && used === limit) {
    qualifier = ` · ${usedUsd > limitUsd ? "over" : "under"} by <$0.01`;
  }
  return `Extra spend this month: ${used} of ${limit} limit${qualifier}${enabled ? " · extra usage enabled" : ""}`;
}

export function formatExtraSpendExact(usedUsd: number, limitUsd: number): string {
  return `${formatUsd(usedUsd)} of ${formatUsd(limitUsd)} limit`;
}

export function extraSpendHasHiddenFraction(usedUsd: number, limitUsd: number): boolean {
  const used = formatSummaryUsd(usedUsd);
  const limit = formatSummaryUsd(limitUsd);
  if (!sameToCents(usedUsd, limitUsd) && used === limit) return false; // The summary expands cent-level collisions.
  return [usedUsd, limitUsd].some(summaryHidesCents);
}

export function formatSummaryUsd(amount: number): string {
  if (amount === 0) return "$0";
  if (Math.abs(amount) < 0.005) return `${amount < 0 ? "-" : ""}<$0.01`;
  if (Math.abs(amount) < 10) {
    return formatUsdCents(amount).replace(/\.00$/, "");
  }
  return `${amount < 0 ? "-" : ""}${formatUsdWhole(Math.abs(amount))}`;
}

export function staleObservationAt(
  observedAt: number | null,
  staleSince: number | null,
  staleAt: number | null,
  now: number
): number | null {
  return staleSince ?? (staleAt !== null && now >= staleAt ? observedAt : null);
}

export type WindowTiming = {
  resetAtMs: number | null;
  resetSeconds: number | null;
  resetPending: boolean;
  reset: string;
  pace: string | null;
  forecast: string | null;
};

/** Advance deadlines without replacing provider-reported usage or inferring a refilled bucket. */
export function refreshWindowTiming<T extends WindowTiming>(window: T, now: number, stale = false): T {
  const deadline = window.resetAtMs;
  const hasDeadline = deadline !== null && Number.isFinite(deadline);
  const resetSeconds = hasDeadline ? Math.max(0, (deadline - now) / 1000) : window.resetSeconds;
  const resetPending = window.resetPending || (hasDeadline && now >= deadline);
  return {
    ...window,
    resetSeconds,
    resetPending,
    reset: resetPending
      ? "awaiting update"
      : hasDeadline && resetSeconds !== null
        ? formatDuration(resetSeconds)
        : window.reset,
    pace: resetPending || stale ? null : window.pace,
    forecast: resetPending || stale ? null : window.forecast,
  };
}

/** Recheck current quota signals against live freshness and every displayed reset deadline. */
export function quotaActivity(
  windows: { exhausted: boolean; resetPending: boolean }[],
  stale: boolean,
  overPlan: boolean,
  paidCredits: boolean,
  hasMonthlySpendRow = false
): { resetPending: boolean; overPlan: boolean; paidCredits: boolean; status: string | null } {
  const resetPending = windows.some((window) => window.resetPending);
  const current = !stale && !resetPending;
  const activity = { resetPending, overPlan: current && overPlan, paidCredits: current && paidCredits };
  const exhausted = windows.some((window) => window.exhausted);
  const status = resetPending
    ? "Reset time passed · awaiting updated usage"
    : exhausted && activity.overPlan && !hasMonthlySpendRow
      ? "Extra usage enabled"
      : null;
  return { ...activity, status };
}
