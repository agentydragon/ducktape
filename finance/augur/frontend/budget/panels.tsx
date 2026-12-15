import Decimal from "decimal.js";
import type { BudgetTotals } from "../budget_adjustments";
import { fmtUsd } from "../lib/format";
import { BucketRow } from "./rows";
import { fmtFamily } from "./format";
import type { AdjustedBucketSeries, AdjustmentHandler, BudgetBucket, BudgetTransaction, LumpyItem } from "./types";

export function HeadlineCards({
  totals,
  historical,
  windowMonths,
  adjustmentsActive,
}: {
  totals: BudgetTotals;
  historical: BudgetTotals;
  windowMonths: number;
  adjustmentsActive: boolean;
}) {
  // Always show "Monthly burn" (net of inflows + income). Show "Inflows" / "Income"
  // cards only when nonzero so we don't render a wall of $0 cards on simple flows.
  // When inflows == income == 0, "spend" and "netBurn" are identical -- skip the
  // duplicate card. With planning adjustments active the figures are the *adjusted*
  // totals (hidden buckets dropped, overrides applied); the burn card then anchors
  // them against the unadjusted history so the tweak's effect is legible.
  const subtitle = adjustmentsActive ? "planned $/mo" : `${windowMonths}-month average`;
  const cards: { label: string; value: Decimal; note?: string; tone?: string }[] = [];
  const hasOffsets = totals.inflow.greaterThan(0) || totals.income.greaterThan(0);
  if (hasOffsets) {
    cards.push({ label: "Gross spend", value: totals.spend, note: "All expense buckets, before inflows." });
  }
  if (totals.inflow.greaterThan(0)) {
    cards.push({
      label: "Inflows",
      value: totals.inflow,
      note: "Refunds, insurance, etc.",
      tone: "text-sky-700 dark:text-sky-400",
    });
  }
  if (totals.income.greaterThan(0)) {
    cards.push({
      label: "Income",
      value: totals.income,
      tone: "text-emerald-700 dark:text-emerald-400",
    });
  }
  cards.push({
    label: adjustmentsActive ? "Planned monthly burn" : hasOffsets ? "Net monthly burn" : "Monthly burn",
    value: totals.netBurn,
    note: adjustmentsActive
      ? `Historical: ${fmtUsd(historical.netBurn)}/mo. Positive = drawing down savings.`
      : "Positive = drawing down savings.",
  });
  const cols = cards.length === 4 ? "sm:grid-cols-4" : cards.length === 3 ? "sm:grid-cols-3" : "sm:grid-cols-2";
  return (
    <section className={`grid gap-3 ${cols}`}>
      {cards.map((card) => (
        <div key={card.label} className="augur-card p-4">
          <div className="augur-eyebrow">
            {card.label} <span className="font-normal opacity-60">({subtitle})</span>
          </div>
          <div className={`mt-2 text-2xl font-semibold augur-tabular ${card.tone || ""}`}>{fmtUsd(card.value)}</div>
          {card.note && <div className="text-[11px] augur-muted">{card.note}</div>}
        </div>
      ))}
    </section>
  );
}

// A running summary of the active planning adjustments with a one-click reset. Renders nothing
// until something is hidden or overridden, so the default view stays uncluttered.
export function AdjustmentsBar({ rows, onReset }: { rows: readonly AdjustedBucketSeries[]; onReset: () => void }) {
  const hidden = rows.filter((row) => row.hidden);
  const overridden = rows.filter((row) => row.overridden);
  if (!hidden.length && !overridden.length) return null;
  return (
    <section
      className="augur-note-info flex flex-wrap items-center gap-x-4 gap-y-1 rounded-lg p-3 text-xs"
      data-budget-adjustments=""
    >
      <span className="augur-eyebrow text-[10px]">Planning adjustments</span>
      {hidden.length > 0 && (
        <span>
          <span className="font-semibold">Hidden:</span> {hidden.map((row) => row.label).join(", ")}
        </span>
      )}
      {overridden.length > 0 && (
        <span>
          <span className="font-semibold">Set:</span>{" "}
          {overridden.map((row) => `${row.label} → ${fmtUsd(row.effectiveAvg.abs())}/mo`).join(", ")}
        </span>
      )}
      <button type="button" className="augur-link ml-auto" onClick={onReset}>
        Reset all
      </button>
    </section>
  );
}

export function FamilyPanel({
  family,
  rows,
  onSelectBucket,
  selectedBucketId,
  onAdjust,
  windowMonths,
}: {
  family: string;
  rows: readonly AdjustedBucketSeries[];
  onSelectBucket: (bucketId: string) => void;
  selectedBucketId: string | null;
  onAdjust: AdjustmentHandler;
  windowMonths: number;
}) {
  // Roll up the family-level totals from each row's effective average (override when set, else
  // historical) so the summary lines up with the row figures. Hidden buckets are excluded -- the
  // panel total tracks the same adjusted view the headline cards show.
  let grossOut = new Decimal(0);
  let grossIn = new Decimal(0);
  for (const row of rows) {
    if (row.hidden) continue;
    if (row.kind === "expense") grossOut = grossOut.plus(row.effectiveAvg);
    else if (row.kind === "inflow") grossIn = grossIn.plus(row.effectiveAvg.abs());
    else if (row.kind === "income") grossIn = grossIn.plus(row.effectiveAvg.abs());
  }
  // `transfer` buckets are direction-agnostic -- their sign is real (negative = net inflow).
  // Add their signed average to the relevant side so net stays honest.
  for (const row of rows) {
    if (row.hidden || row.kind !== "transfer") continue;
    if (row.effectiveAvg.greaterThanOrEqualTo(0)) grossOut = grossOut.plus(row.effectiveAvg);
    else grossIn = grossIn.plus(row.effectiveAvg.abs());
  }
  const net = grossOut.minus(grossIn);
  // Hide the In/Net columns when the family is purely expense-side -- no signal there.
  const hasInflowSide = grossIn.greaterThan(0);
  const sortedRows = rows.slice().sort((l, r) => r.effectiveAvg.abs().comparedTo(l.effectiveAvg.abs()));
  return (
    <section className="augur-panel overflow-hidden" data-budget-family={family}>
      <div className="border-b border-slate-200 px-4 py-3 dark:border-slate-700">
        <div className="flex items-baseline justify-between gap-3 flex-wrap">
          <div>
            <div className="augur-eyebrow">{fmtFamily(family)}</div>
            <div className="mt-1 text-[11px] augur-muted">
              {rows.length} bucket{rows.length === 1 ? "" : "s"} · {windowMonths}-month average shown for each side.
            </div>
          </div>
          <div className="flex gap-4 text-right">
            <div>
              <div className="augur-eyebrow text-[10px]">{hasInflowSide ? "Out" : "Spend"}</div>
              <div className="augur-tabular text-sm font-semibold">{fmtUsd(grossOut)}</div>
            </div>
            {hasInflowSide && (
              <>
                <div>
                  <div className="augur-eyebrow text-[10px]">In</div>
                  <div className="augur-tabular text-sm font-semibold text-emerald-700 dark:text-emerald-400">
                    −{fmtUsd(grossIn)}
                  </div>
                </div>
                <div>
                  <div className="augur-eyebrow text-[10px]">Net</div>
                  <div className="augur-tabular text-sm font-semibold">{fmtUsd(net)}</div>
                </div>
              </>
            )}
          </div>
        </div>
      </div>
      <div className="overflow-x-auto">
        <table className="min-w-full text-sm">
          <thead>
            <tr className="bg-slate-50 text-left text-[11px] uppercase tracking-wide text-slate-500 dark:bg-slate-900 dark:text-slate-400">
              <th className="px-3 py-2 font-semibold">Bucket</th>
              <th className="px-3 py-2 text-right font-semibold">{windowMonths}-month avg $/mo</th>
              <th className="px-3 py-2 text-right font-semibold">Tx count</th>
              <th className="px-3 py-2 text-right font-semibold">Trend</th>
              <th className="px-3 py-2 text-right font-semibold">Plan</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
            {sortedRows.map((row) => (
              <BucketRow
                key={row.bucketId}
                entry={row}
                onSelect={onSelectBucket}
                selected={selectedBucketId === row.bucketId}
                onAdjust={onAdjust}
              />
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

export function LumpyPanel({
  items,
  bucketsById,
}: {
  items: readonly LumpyItem[];
  bucketsById: ReadonlyMap<string, BudgetBucket>;
}) {
  if (!items.length) {
    return <div className="px-4 py-6 text-sm augur-muted">No lumpy spends in window above threshold.</div>;
  }
  return (
    <div className="overflow-x-auto">
      <table className="min-w-full border-t border-slate-200 text-sm dark:border-slate-700">
        <thead>
          <tr className="bg-slate-50 text-left text-[11px] uppercase tracking-wide text-slate-500 dark:bg-slate-900 dark:text-slate-400">
            <th className="px-3 py-2 font-semibold">Date</th>
            <th className="px-3 py-2 font-semibold">Merchant</th>
            <th className="px-3 py-2 font-semibold">Bucket</th>
            <th className="px-3 py-2 text-right font-semibold">Amount</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
          {items.map((item) => (
            <tr key={item.transaction_id} data-budget-lumpy-row={item.transaction_id}>
              <td className="px-3 py-2 augur-tabular text-xs">{item.date}</td>
              <th className="px-3 py-2 text-left font-medium text-slate-700 dark:text-slate-200">
                {item.merchant_name || item.name}
              </th>
              <td className="px-3 py-2 text-xs">{bucketsById.get(item.bucket_id)?.label || item.bucket_id}</td>
              <td className="px-3 py-2 text-right augur-tabular">{fmtUsd(item.amount)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function TransactionsPanel({ transactions }: { transactions: readonly BudgetTransaction[] | null }) {
  if (!transactions) return <div className="px-4 py-6 text-sm augur-muted">Loading…</div>;
  if (!transactions.length) {
    return <div className="px-4 py-6 text-sm augur-muted">No transactions in this bucket.</div>;
  }
  return (
    <div className="overflow-x-auto">
      <table className="min-w-full text-sm">
        <thead>
          <tr className="bg-slate-50 text-left text-[11px] uppercase tracking-wide text-slate-500 dark:bg-slate-900 dark:text-slate-400">
            <th className="px-3 py-2 font-semibold">Date</th>
            <th className="px-3 py-2 font-semibold">Merchant / Descriptor</th>
            <th className="px-3 py-2 font-semibold">Plaid PFC</th>
            <th className="px-3 py-2 font-semibold">Account</th>
            <th className="px-3 py-2 text-right font-semibold">Amount</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
          {transactions.map((tx) => (
            <tr key={tx.transaction_id}>
              <td className="px-3 py-2 augur-tabular text-xs">{tx.date}</td>
              <th className="px-3 py-2 text-left text-slate-700 dark:text-slate-200">
                <div className="font-medium">{tx.merchant_name || tx.name}</div>
                {tx.merchant_name && tx.merchant_name !== tx.name && (
                  <div className="text-[10px] augur-muted truncate max-w-md">{tx.name}</div>
                )}
              </th>
              <td className="px-3 py-2 text-[11px] augur-muted">{tx.pfc_detailed || tx.pfc_primary || "—"}</td>
              <td className="px-3 py-2 text-xs">{tx.account_name}</td>
              <td className="px-3 py-2 text-right augur-tabular">{fmtUsd(tx.amount)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
