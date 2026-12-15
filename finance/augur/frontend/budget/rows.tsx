import React, { useState } from "react";
import Decimal from "decimal.js";
import { parseMonthlyAmount } from "../budget_adjustments";
import { fmtUsd, fmtNumber } from "../lib/format";
import type { AdjustedBucketSeries, AdjustmentHandler, BudgetBucket } from "./types";

function KindBadge({ kind }: { kind: BudgetBucket["kind"] }) {
  const toneByKind = {
    expense: "bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300",
    inflow: "bg-sky-50 text-sky-800 dark:bg-sky-950/40 dark:text-sky-300",
    transfer: "bg-slate-50 text-slate-500 italic dark:bg-slate-900 dark:text-slate-500",
    income: "bg-emerald-50 text-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300",
  } satisfies Record<BudgetBucket["kind"], string>;
  const tone = toneByKind[kind];
  return (
    <span
      className={`inline-flex items-center rounded-full px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wide ${tone}`}
    >
      {kind}
    </span>
  );
}

function Sparkline({ amounts }: { amounts: readonly Decimal[] }) {
  const width = 90;
  const height = 24;
  if (!amounts.length) return null;
  const max = Decimal.max(...amounts.map((value) => value.abs()));
  if (max.isZero()) return <svg width={width} height={height} aria-hidden="true" />;
  const step = width / Math.max(amounts.length - 1, 1);
  const points = amounts
    .map((value, index) => {
      const x = index * step;
      const y = height / 2 - value.div(max).toNumber() * (height / 2 - 1);
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");
  return (
    <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} aria-hidden="true">
      <line x1="0" x2={width} y1={height / 2} y2={height / 2} stroke="currentColor" strokeOpacity="0.15" />
      <polyline points={points} fill="none" stroke="currentColor" strokeWidth="1.5" />
    </svg>
  );
}

// Inline editor for a per-bucket override. Prefills with the bucket's current planned magnitude
// (the override if set, else the rounded historical average) so "Set" is a one-keystroke tweak.
function OverrideEditor({
  entry,
  onAdjust,
  onClose,
}: {
  entry: AdjustedBucketSeries;
  onAdjust: AdjustmentHandler;
  onClose: () => void;
}) {
  const [draft, setDraft] = useState(() =>
    entry.adjustment?.kind === "override"
      ? String(entry.adjustment.monthly)
      : entry.windowAvg.abs().toDecimalPlaces(0, Decimal.ROUND_HALF_UP).toFixed(0)
  );
  const commit = () => {
    const value = parseMonthlyAmount(draft.trim());
    if (value != null) {
      onAdjust(entry.bucketId, { kind: "override", monthly: value });
    }
    onClose();
  };
  return (
    <div className="flex items-center justify-end gap-1" onClick={(event) => event.stopPropagation()}>
      <input
        type="text"
        inputMode="decimal"
        autoFocus
        aria-label={`Planned monthly amount for ${entry.label}`}
        className="augur-input w-24 text-right augur-tabular"
        value={draft}
        onChange={(event) => setDraft(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === "Enter") commit();
          else if (event.key === "Escape") onClose();
        }}
      />
      <button type="button" className="text-[11px] augur-link" onClick={commit}>
        Save
      </button>
      <button type="button" className="text-[11px] augur-link" onClick={onClose}>
        Cancel
      </button>
    </div>
  );
}

export function BucketRow({
  entry,
  onSelect,
  selected,
  onAdjust,
}: {
  entry: AdjustedBucketSeries;
  onSelect: (bucketId: string) => void;
  selected: boolean;
  onAdjust: AdjustmentHandler;
}) {
  const [editing, setEditing] = useState(false);
  const stop = (event: React.MouseEvent<HTMLElement>) => event.stopPropagation();
  // Effective figure shown in the $/mo cell: the override when set, otherwise the historical
  // average. Overridden rows render in accent + carry a "was …" reset line; hidden rows are
  // dimmed and struck through (they're dropped from totals/chart but stay visible to bring back).
  const valueClass = entry.overridden
    ? "font-semibold augur-accent-text"
    : entry.hidden
      ? "line-through opacity-70"
      : "";
  return (
    <tr
      className={`cursor-pointer transition-colors ${selected ? "bg-sky-50 dark:bg-sky-950/30" : "hover:bg-slate-50 dark:hover:bg-slate-900"} ${entry.hidden ? "opacity-50" : ""}`}
      onClick={() => onSelect(entry.bucketId)}
      data-budget-bucket-row={entry.bucketId}
    >
      <th className="px-3 py-2 text-left text-sm font-semibold text-slate-700 dark:text-slate-200">
        {entry.label}
        <span className="ml-2">
          <KindBadge kind={entry.kind} />
        </span>
      </th>
      <td className="px-3 py-2 text-right text-sm augur-tabular" onClick={stop}>
        {editing ? (
          <OverrideEditor entry={entry} onAdjust={onAdjust} onClose={() => setEditing(false)} />
        ) : (
          <>
            <span className={valueClass}>{fmtUsd(entry.effectiveAvg)}</span>
            {entry.overridden && (
              <div className="text-[10px] augur-muted">
                was {fmtUsd(entry.windowAvg)} ·{" "}
                <button type="button" className="augur-link" onClick={() => onAdjust(entry.bucketId, null)}>
                  reset
                </button>
              </div>
            )}
          </>
        )}
      </td>
      <td className="px-3 py-2 text-right text-sm augur-tabular augur-muted">{fmtNumber(entry.transactionCount)}</td>
      <td className="px-3 py-2 text-right">
        <Sparkline amounts={entry.monthlyAmounts} />
      </td>
      <td
        className="px-3 py-2 text-right whitespace-nowrap text-[11px]"
        onClick={stop}
        data-budget-bucket-plan={entry.bucketId}
      >
        {!entry.hidden && !editing && (
          <button type="button" className="augur-link" onClick={() => setEditing(true)}>
            {entry.overridden ? "Edit" : "Set"}
          </button>
        )}
        <button
          type="button"
          className="ml-2 augur-link"
          onClick={() => {
            // Close the override editor first so a hidden row never keeps a stray open input.
            setEditing(false);
            onAdjust(entry.bucketId, entry.hidden ? null : { kind: "hidden" });
          }}
        >
          {entry.hidden ? "Show" : "Hide"}
        </button>
      </td>
    </tr>
  );
}
