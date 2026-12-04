import React, { useRef, useState } from "react";
import Decimal from "decimal.js";
import { fmtUsd } from "../lib/format";
import { fmtMonth } from "./format";
import type { AdjustedBucketSeries, ChartTooltip } from "./types";

// Only expense buckets stack into the "monthly spend" outflow chart. Inflow / transfer /
// income render in their own panels (or, for inflow, alongside their family's expenses).
const STACKABLE_SPEND_KIND = "expense";

// "Nice" tick values: 1/2/5 × 10^n bracketing the data so axis labels read $5k/$10k/$15k.
function niceTicks(max: number, target = 5) {
  if (max <= 0) return { ticks: [0], ceiling: 1 };
  const rawStep = max / target;
  const magnitude = 10 ** Math.floor(Math.log10(rawStep));
  const candidates = [1, 2, 5, 10].map((m) => m * magnitude);
  const step = candidates.find((c) => c >= rawStep) ?? candidates[candidates.length - 1];
  const ceiling = Math.ceil(max / step) * step;
  const ticks = [];
  for (let t = 0; t <= ceiling + 1e-9; t += step) ticks.push(t);
  return { ticks, ceiling };
}

export function StackedMonthlyChart({
  months,
  bucketSeries,
  onToggleBucket,
}: {
  months: readonly string[];
  bucketSeries: readonly AdjustedBucketSeries[];
  onToggleBucket: (series: AdjustedBucketSeries) => void;
}) {
  const chartRef = useRef<HTMLDivElement | null>(null);
  const [tooltip, setTooltip] = useState<ChartTooltip | null>(null);
  const spendSeries = bucketSeries.filter((series) => series.kind === STACKABLE_SPEND_KIND);
  const spendSeriesWithIndex = spendSeries.map((series, originalIndex) => ({ series, originalIndex }));
  const visibleSpendSeries = spendSeriesWithIndex.filter(({ series }) => !series.hidden);
  if (!months.length || !spendSeries.length) {
    return <div className="px-4 py-6 text-sm augur-muted">No spend data in window.</div>;
  }
  const monthlyTotals = months.map((_, i) =>
    visibleSpendSeries.reduce(
      (total, { series }) => total.plus(Decimal.max(series.monthlyAmounts[i] ?? 0, 0)),
      new Decimal(0)
    )
  );
  const max = Decimal.max(...monthlyTotals).toNumber();
  const { ticks, ceiling } = niceTicks(max);
  const palette = [
    "#0ea5e9",
    "#f97316",
    "#10b981",
    "#a855f7",
    "#ef4444",
    "#eab308",
    "#06b6d4",
    "#ec4899",
    "#84cc16",
    "#6366f1",
    "#14b8a6",
    "#f43f5e",
    "#22d3ee",
    "#fb923c",
    "#a3e635",
    "#c084fc",
    "#fbbf24",
    "#94a3b8",
  ];
  const colorByBucketId = new Map(
    spendSeriesWithIndex.map(({ series, originalIndex }) => [series.bucketId, palette[originalIndex % palette.length]])
  );
  const colorForBucket = (bucketId: string) => String(colorByBucketId.get(bucketId) ?? palette[0]);
  const legendRows = spendSeriesWithIndex
    .map(({ series, originalIndex }) => ({
      series,
      originalIndex,
      amount: Decimal.max(series.effectiveAvg, 0),
    }))
    .sort((left, right) => right.amount.comparedTo(left.amount) || left.originalIndex - right.originalIndex);
  const yAxisWidthPx = 56;
  const innerHeightPx = 220;
  const showSegmentTooltip = (
    event: Pick<React.MouseEvent<SVGRectElement>, "clientX" | "clientY">,
    series: AdjustedBucketSeries,
    value: Decimal,
    monthIso: string
  ) => {
    const bounds = chartRef.current?.getBoundingClientRect();
    const left = bounds ? event.clientX - bounds.left : 0;
    const top = bounds ? event.clientY - bounds.top : 0;
    setTooltip({
      bucketId: series.bucketId,
      label: series.label,
      amount: value,
      month: fmtMonth(monthIso),
      left,
      top,
    });
  };
  const showFocusedSegmentTooltip = (
    event: { currentTarget: SVGRectElement },
    series: AdjustedBucketSeries,
    value: Decimal,
    monthIso: string
  ) => {
    const chartBounds = chartRef.current?.getBoundingClientRect();
    const segmentBounds = event.currentTarget.getBoundingClientRect();
    setTooltip({
      bucketId: series.bucketId,
      label: series.label,
      amount: value,
      month: fmtMonth(monthIso),
      left: chartBounds ? segmentBounds.left + segmentBounds.width / 2 - chartBounds.left : 0,
      top: chartBounds ? segmentBounds.top - chartBounds.top : 0,
    });
  };
  return (
    <div className="overflow-hidden">
      <div className="flex" style={{ height: innerHeightPx }}>
        <div
          className="flex flex-col justify-between text-right text-[10px] augur-muted"
          style={{ width: yAxisWidthPx, paddingRight: 6 }}
        >
          {ticks
            .slice()
            .reverse()
            .map((value) => (
              <span key={value} className="leading-none augur-tabular">
                {fmtUsd(value)}
              </span>
            ))}
        </div>
        <div ref={chartRef} className="relative flex-1">
          <div className="pointer-events-none absolute inset-0 z-0 flex flex-col justify-between">
            {ticks
              .slice()
              .reverse()
              .map((value) => (
                <div key={value} className="border-t border-slate-200 dark:border-slate-700/60" style={{ height: 0 }} />
              ))}
          </div>
          <svg
            viewBox={`0 0 100 ${ceiling}`}
            preserveAspectRatio="none"
            width="100%"
            height={innerHeightPx}
            className="relative z-10 block"
            role="img"
            aria-label="Monthly stacked spend"
            onPointerLeave={() => setTooltip(null)}
            onBlur={(event) => {
              if (!event.currentTarget.contains(event.relatedTarget)) setTooltip(null);
            }}
          >
            {months.map((monthIso, monthIdx) => {
              const barWidth = 100 / months.length;
              let cursor = ceiling;
              const segments = visibleSpendSeries
                .map(({ series, originalIndex }) => ({
                  series,
                  originalIndex,
                  value: Decimal.max(series.monthlyAmounts[monthIdx] ?? 0, 0),
                }))
                .filter(({ value }) => value.greaterThan(0))
                .sort((left, right) => right.value.comparedTo(left.value) || left.originalIndex - right.originalIndex)
                .map(({ series, value }) => {
                  const chartValue = value.toNumber();
                  const y = cursor - chartValue;
                  cursor = y;
                  return (
                    <rect
                      key={series.bucketId}
                      x={monthIdx * barWidth + barWidth * 0.1}
                      y={y}
                      width={barWidth * 0.8}
                      height={chartValue}
                      fill={colorForBucket(series.bucketId)}
                      opacity="0.9"
                      className="cursor-pointer outline-none focus:opacity-100"
                      tabIndex={0}
                      role="button"
                      aria-label={`${series.label}, ${fmtUsd(value)}, ${fmtMonth(monthIso)}`}
                      onPointerEnter={(event) => showSegmentTooltip(event, series, value, monthIso)}
                      onPointerMove={(event) => showSegmentTooltip(event, series, value, monthIso)}
                      onFocus={(event) => showFocusedSegmentTooltip(event, series, value, monthIso)}
                      onClick={(event) => showSegmentTooltip(event, series, value, monthIso)}
                      onKeyDown={(event) => {
                        if (event.key === "Enter" || event.key === " ") {
                          event.preventDefault();
                          showFocusedSegmentTooltip(event, series, value, monthIso);
                        }
                      }}
                    />
                  );
                });
              return <g key={monthIso}>{segments}</g>;
            })}
          </svg>
          {tooltip && (
            <div
              className="pointer-events-none absolute z-20 max-w-56 rounded-md border border-slate-200 bg-white px-2.5 py-2 text-xs shadow-lg dark:border-slate-700 dark:bg-slate-950"
              style={{
                left: Math.min(Math.max(tooltip.left + 10, 0), Math.max((chartRef.current?.clientWidth ?? 0) - 190, 0)),
                top: Math.max(tooltip.top - 12, 0),
              }}
              data-budget-chart-tooltip={tooltip.bucketId}
            >
              <div className="font-semibold augur-strong">{tooltip.label}</div>
              <div className="mt-0.5 augur-tabular">{fmtUsd(tooltip.amount)}</div>
              <div className="mt-0.5 augur-muted">{tooltip.month}</div>
            </div>
          )}
        </div>
      </div>
      <div className="flex text-[10px] augur-muted" style={{ paddingLeft: yAxisWidthPx }}>
        {months.map((monthIso) => (
          <span key={monthIso} className="flex-1 text-center">
            {fmtMonth(monthIso)}
          </span>
        ))}
      </div>
      <div
        className="mt-3 grid grid-cols-1 gap-x-4 gap-y-1 text-[11px] sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4"
        style={{ paddingLeft: yAxisWidthPx }}
        role="group"
        aria-label="Monthly spend bucket visibility"
      >
        {legendRows.map(({ series, amount }) => (
          <button
            key={series.bucketId}
            type="button"
            className={`grid min-w-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-2 border-t border-slate-100 py-1.5 text-left transition hover:bg-slate-50 focus:outline-none focus:ring-2 focus:ring-blue-500 dark:border-slate-800 dark:hover:bg-slate-800/60 ${series.hidden ? "opacity-45" : ""}`}
            onClick={() => onToggleBucket(series)}
            aria-pressed={!series.hidden}
            aria-label={series.hidden ? `Show ${series.label}` : `Hide ${series.label}`}
            title={series.hidden ? `Show ${series.label}` : `Hide ${series.label}`}
          >
            <span
              className={`inline-block h-2.5 w-2.5 rounded-sm ${series.hidden ? "opacity-60" : ""}`}
              style={{ background: colorForBucket(series.bucketId) }}
              aria-hidden="true"
            />
            <span className={`min-w-0 truncate ${series.hidden ? "line-through" : ""}`}>{series.label}</span>
            <span className={`augur-tabular ${series.hidden ? "line-through" : ""}`}>{fmtUsd(amount)}</span>
          </button>
        ))}
      </div>
    </div>
  );
}
