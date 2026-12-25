import React, { useEffect, useMemo, useRef, useState } from "react";
import { axisCoordinate, fanChartAxis, fanChartYearTicks, fmtAxisMetricValue } from "./lib/chart";
import { fmtQuanta } from "./lib/format";
import {
  SELECTED_ROLLOUT_COLOR,
  FAILED_ROLLOUT_COLOR,
  EVENT_MARKER_STACK_PITCH_PX,
  EVENT_MARKER_STACK_BASE_OFFSET_PX,
  eventMonthIndex,
  eventColor,
  eventTitle,
  type metricFanRows,
  type selectedRolloutMetricRows,
} from "./data_helpers";
import type { useEventSelection } from "./hooks";

type ProductFanRow = ReturnType<typeof metricFanRows>[number];
type FanRow = Pick<ProductFanRow, "monthIndex" | "year" | "values"> &
  Partial<Pick<ProductFanRow, "displayValues" | "currency">>;
type SelectedRow = ReturnType<typeof selectedRolloutMetricRows>[number];
type Metric = { chartValue: string; label: string };
type RolloutEvent = Parameters<typeof eventTitle>[0];
type EventSelection = Pick<
  ReturnType<typeof useEventSelection>,
  "selectedEventMonthIndex" | "hoveredEventMonthIndex" | "onSelectEventMonth" | "onHoverEventMonth"
>;
type XCoordinate = (row: { year: number }) => number;
type YCoordinate = (value: number | undefined) => number;
export type FanSeries = { id: string; label: string; color: string; rows: FanRow[]; isActive: boolean };
type RowsBySeries = ReadonlyMap<string, ReadonlyMap<number, FanRow>>;
type EventMarker = {
  event: RolloutEvent;
  index: number;
  monthIndex: number;
  row: SelectedRow;
  color: string;
  stackIndex: number;
  stackCount: number;
};
type FanEventMarkerProps = EventMarker &
  EventSelection & { x: XCoordinate; y: YCoordinate; top: number; plotHeight: number };
type MetricFanChartProps = EventSelection & {
  series: readonly FanSeries[];
  metric: Metric;
  percentiles: readonly number[];
  selectedRows: readonly SelectedRow[];
  selectedEvents: readonly RolloutEvent[];
  selectedSeed: number | null;
  selectedFailed: boolean;
  visibleEventKinds: ReadonlySet<RolloutEvent["kind"]>;
  metricScale?: ReturnType<typeof fanChartAxis>["scale"];
  mode?: "fan" | "candles";
  candleBucketMonths?: number;
  horizonMonths?: number | null;
  onChangeHorizonMonths?: ((months: number) => void) | null;
  maxHorizonMonths?: number | null;
};

function FanAxes({
  left,
  top,
  plotWidth,
  plotHeight,
  height,
  y,
  yAxis,
  maxYear,
  metric,
  currency,
}: {
  left: number;
  top: number;
  plotWidth: number;
  plotHeight: number;
  height: number;
  y: YCoordinate;
  yAxis: ReturnType<typeof fanChartAxis>;
  maxYear: number;
  metric: Metric;
  currency: FanRow["currency"] | undefined;
}) {
  return (
    <>
      {yAxis.ticks.map((value) => {
        const yPos = y(value);
        return (
          <g key={value}>
            <line x1={left} x2={left + plotWidth} y1={yPos} y2={yPos} stroke="var(--augur-chart-grid)" />
            <text x={left - 8} y={yPos + 4} textAnchor="end" className="fill-slate-500 text-[11px] augur-tabular">
              {fmtAxisMetricValue(metric.chartValue, value, currency)}
            </text>
          </g>
        );
      })}
      {fanChartYearTicks(maxYear).map((year) => {
        const xPos = left + (year / maxYear) * plotWidth;
        return (
          <g key={year}>
            <line x1={xPos} x2={xPos} y1={top} y2={top + plotHeight} stroke="var(--augur-chart-grid-subtle)" />
            <text x={xPos} y={height - 15} textAnchor="middle" className="fill-slate-500 text-[11px]">
              {year} yr
            </text>
          </g>
        );
      })}
    </>
  );
}

function FanEventMarker({
  event,
  index,
  monthIndex,
  row,
  color,
  stackIndex,
  stackCount,
  x,
  y,
  top,
  plotHeight,
  selectedEventMonthIndex,
  hoveredEventMonthIndex,
  onSelectEventMonth,
  onHoverEventMonth,
}: FanEventMarkerProps) {
  const title = eventTitle(event);
  const isSelected = selectedEventMonthIndex === monthIndex;
  const isHovered = hoveredEventMonthIndex === monthIndex;
  const isActive = isSelected || isHovered;
  const markerX = x(row);
  // Stack the dots vertically *above* the rollout line, in the order the events arrive
  // (which `product/projection.py:project_product_rollout` sorts by `priority[kind]`). The vertical
  // guide line still anchors at the row's value so the user can read the month at a glance.
  const stackOffset = EVENT_MARKER_STACK_BASE_OFFSET_PX - stackIndex * EVENT_MARKER_STACK_PITCH_PX;
  const markerY = Math.max(top + 6, Math.min(top + plotHeight - 6, y(row.value) + stackOffset));
  const baseRadius = 4.5;
  const radius = isActive ? baseRadius + 2.2 : baseRadius;
  // Only the top-most marker in a stack draws the vertical guide line; otherwise every event
  // would render an overlapping line at the same x. The line still appears whenever any
  // member of the stack is hovered/selected because the activeness propagates per-month.
  const drawsGuideLine = stackIndex === stackCount - 1;
  return (
    <g
      key={`${event.kind}-${event.month_index}-${index}`}
      role="button"
      tabIndex={0}
      aria-label={title}
      data-product-rollout-event-marker={event.kind}
      data-product-rollout-event-marker-month={monthIndex}
      data-product-rollout-event-marker-selected={isSelected ? "true" : "false"}
      data-product-rollout-event-marker-hovered={isHovered ? "true" : "false"}
      onMouseDown={() => onSelectEventMonth?.(monthIndex)}
      onKeyDown={(keyboardEvent) => {
        if (keyboardEvent.key !== "Enter" && keyboardEvent.key !== " ") return;
        keyboardEvent.preventDefault();
        onSelectEventMonth?.(monthIndex);
      }}
      onMouseEnter={() => onHoverEventMonth?.(monthIndex)}
      onMouseLeave={() => onHoverEventMonth?.(null)}
      onFocus={() => onHoverEventMonth?.(monthIndex)}
      onBlur={() => onHoverEventMonth?.(null)}
      style={{ cursor: "pointer" }}
    >
      {drawsGuideLine && (
        <line
          x1={markerX}
          x2={markerX}
          y1={top}
          y2={top + plotHeight}
          stroke="var(--augur-chart-grid)"
          opacity={isActive ? 0.46 : 0.2}
          strokeWidth={isActive ? 1.6 : 1}
        />
      )}
      {isActive && (
        <circle
          cx={markerX}
          cy={markerY}
          r={radius + 3}
          fill="none"
          stroke={isSelected ? SELECTED_ROLLOUT_COLOR : "#0891b2"}
          strokeWidth="2"
          opacity="0.72"
        />
      )}
      <circle
        cx={markerX}
        cy={markerY}
        r={radius}
        fill={color}
        opacity={0.98}
        stroke="white"
        strokeWidth={isActive ? 2 : 1.25}
      >
        <title>{title}</title>
      </circle>
    </g>
  );
}

// Checkpoint rows for the candle view: one every `bucketMonths` months (mapped to the nearest
// actual row), always including the horizon end. Deduped so a coarse bucket on a short horizon
// doesn't draw two candles on the same month.
function buildCandleCheckpoints(rows: readonly FanRow[], maxMonth: number, bucketMonths: number): FanRow[] {
  const targets = [];
  for (let month = bucketMonths; month <= maxMonth; month += bucketMonths) targets.push(month);
  if (targets.length === 0 || targets[targets.length - 1] !== maxMonth) targets.push(maxMonth);
  const seen = new Set<number>();
  const checkpoints: FanRow[] = [];
  for (const target of targets) {
    let best: FanRow | null = null;
    let bestDist = Infinity;
    for (const row of rows) {
      const dist = Math.abs(row.monthIndex - target);
      if (dist < bestDist) {
        bestDist = dist;
        best = row;
      }
    }
    if (best && !seen.has(best.monthIndex)) {
      seen.add(best.monthIndex);
      checkpoints.push(best);
    }
  }
  return checkpoints;
}

// Candle (box-and-whisker) view: at each checkpoint every scenario draws a candle — a thin P5–P95
// wick, a translucent P25–P75 box, and a median tick — offset side-by-side so scenarios don't
// overlap. Candles sit at their true x; their width adapts to the bucket spacing and how many
// scenarios share each checkpoint, so finer buckets / more scenarios render proportionally thinner.
function CandleLayer({
  series,
  checkpointRows,
  rowByMonthBySeries,
  x,
  y,
  bucketMonths,
  maxMonth,
  plotWidth,
  pcts,
}: {
  series: readonly FanSeries[];
  checkpointRows: readonly FanRow[];
  rowByMonthBySeries: RowsBySeries;
  x: XCoordinate;
  y: YCoordinate;
  bucketMonths: number;
  maxMonth: number;
  plotWidth: number;
  pcts: { outerLow: number; innerLow: number; median: number; innerHigh: number; outerHigh: number };
}) {
  const { outerLow, innerLow, median, innerHigh, outerHigh } = pcts;
  const spacingPx = (bucketMonths / Math.max(1, maxMonth)) * plotWidth;
  // One scenario's candle width: capped at 16px and never wider than its share of the checkpoint
  // spacing, so candle groups never overlap. No lower floor — extreme density (e.g. 1mo buckets over
  // a 20y horizon) yields hairline candles rather than overlapping ones, and the wick stroke shrinks
  // with the candle so adjacent wicks don't merge either.
  const cw = Math.min(16, spacingPx / (series.length + 0.5));
  const half = cw * 0.4;
  const wickWidth = Math.min(1.4, cw);
  return (
    <>
      {checkpointRows.map((checkpointRow) => {
        const gx = x(checkpointRow);
        return (
          <g key={checkpointRow.monthIndex}>
            {series.map((entry, seriesIndex) => {
              const row = rowByMonthBySeries.get(entry.id)?.get(checkpointRow.monthIndex);
              if (!row) return null;
              const yLow = y(row.values.get(outerLow));
              const yQ1 = y(row.values.get(innerLow));
              const yMid = y(row.values.get(median));
              const yQ3 = y(row.values.get(innerHigh));
              const yHigh = y(row.values.get(outerHigh));
              if (![yLow, yQ1, yMid, yQ3, yHigh].every(Number.isFinite)) return null;
              const cx = gx + (seriesIndex - (series.length - 1) / 2) * cw;
              return (
                <g key={entry.id} data-product-candle-series={entry.id}>
                  <line
                    x1={cx}
                    x2={cx}
                    y1={yHigh}
                    y2={yLow}
                    stroke={entry.color}
                    strokeWidth={wickWidth}
                    opacity={entry.isActive ? 1 : 0.75}
                  />
                  <rect
                    x={cx - half}
                    y={Math.min(yQ1, yQ3)}
                    width={half * 2}
                    height={Math.max(1, Math.abs(yQ1 - yQ3))}
                    fill={entry.color}
                    opacity={entry.isActive ? 0.34 : 0.22}
                    stroke={entry.color}
                    strokeWidth={1}
                  />
                  <line
                    x1={cx - cw * 0.46}
                    x2={cx + cw * 0.46}
                    y1={yMid}
                    y2={yMid}
                    stroke={entry.color}
                    strokeWidth={entry.isActive ? 2.5 : 2}
                  />
                </g>
              );
            })}
          </g>
        );
      })}
    </>
  );
}

// `series` is one entry per scenario: `{ id, label, color, rows, isActive }` where `rows` is the
// metric fan (`{ monthIndex, year, values: Map<percentile, value> }[]`). The selected-rollout
// overlay and event markers always belong to the active scenario (the caller passes its
// `selectedRows`/`selectedEvents`) and render over both fan and candle chart modes.
export function MetricFanChart({
  series,
  metric,
  percentiles,
  selectedRows,
  selectedEvents,
  selectedSeed,
  selectedFailed,
  visibleEventKinds,
  selectedEventMonthIndex,
  hoveredEventMonthIndex,
  onSelectEventMonth,
  onHoverEventMonth,
  metricScale = "linear",
  mode = "fan",
  candleBucketMonths = 6,
  // Optional: when wired, scrolling the wheel over the plot changes the requested rollout horizon
  // (the chart's time range). Wheel down lengthens, wheel up shortens. This replaces the old
  // explicit horizon control; charts without a time axis (e.g. histograms) simply don't pass these.
  horizonMonths = null,
  onChangeHorizonMonths = null,
  maxHorizonMonths = null,
}: MetricFanChartProps) {
  const [hoveredMonth, setHoveredMonth] = useState<FanRow | null>(null);
  const svgRef = useRef<SVGSVGElement | null>(null);
  const [svgWidth, setSvgWidth] = useState(760);
  useEffect(() => {
    const svg = svgRef.current;
    if (!svg) return;
    const update = () => setSvgWidth(svg.clientWidth || 760);
    update();
    const ro = new ResizeObserver(update);
    ro.observe(svg);
    return () => ro.disconnect();
  }, []);

  // Latest horizon, mirrored into a ref so the wheel handler reads live state without re-attaching.
  // The handler also writes the dispatched value back here, so a burst of wheel events that fire
  // before React re-renders (high-rate trackpads) compounds step-by-step instead of all reusing the
  // same stale base and collapsing to a single step.
  const horizonRef = useRef(horizonMonths);
  horizonRef.current = horizonMonths;

  // Wheel-to-rescale the time axis. Attached as a non-passive listener so it can `preventDefault`
  // the page scroll while the pointer is over the chart. Multiplicative steps keep one notch a
  // constant fraction of the current horizon, so zooming feels even across the whole 1..max range.
  useEffect(() => {
    const svg = svgRef.current;
    if (!svg || !onChangeHorizonMonths || maxHorizonMonths == null) return undefined;
    const onWheel = (event: WheelEvent) => {
      event.preventDefault();
      const base = horizonRef.current;
      if (base == null) return;
      const factor = event.deltaY > 0 ? 1.15 : 1 / 1.15; // wheel down → longer horizon
      let next = Math.round(base * factor);
      if (next === base) next += event.deltaY > 0 ? 1 : -1;
      next = Math.max(1, Math.min(maxHorizonMonths, next));
      if (next !== base) {
        horizonRef.current = next; // compound within a burst before the prop round-trips
        onChangeHorizonMonths(next);
      }
    };
    svg.addEventListener("wheel", onWheel, { passive: false });
    return () => svg.removeEventListener("wheel", onWheel);
  }, [onChangeHorizonMonths, maxHorizonMonths]);

  // Memoized on `series` so the frequent hover re-renders (`setHoveredMonth` on mouse-move) don't
  // rebuild these per-series structures over potentially many rows.
  // Inactive scenarios render first so the active scenario's band + median sit on top.
  const orderedSeries = useMemo(
    () => [...series.filter((entry) => !entry.isActive), ...series.filter((entry) => entry.isActive)],
    [series]
  );
  // Per-scenario month→row lookup for the comparison tooltip (each scenario's median at the hovered month).
  const rowByMonthBySeries = useMemo(() => {
    const map = new Map<string, Map<number, FanRow>>();
    for (const entry of series) map.set(entry.id, new Map(entry.rows.map((row) => [row.monthIndex, row])));
    return map;
  }, [series]);

  // A lone scenario renders exactly like the pre-comparison chart: outer + inner band, median, and
  // P5/P95 edge lines, all in blue. Two or more switch to one P5–P95 band + median per scenario,
  // each in its own color, dropping the inner band and edge lines so the overlay stays readable.
  const single = series.length <= 1;
  const allRows = series.flatMap((entry) => entry.rows);
  if (allRows.length === 0) return null;
  const activeSeries = series.find((entry) => entry.isActive) ?? series[0];

  const sortedPercentiles = percentiles.slice().sort((left, right) => left - right);
  const outerLow = sortedPercentiles[0];
  const outerHigh = sortedPercentiles[sortedPercentiles.length - 1];
  const innerLow = sortedPercentiles[Math.min(1, sortedPercentiles.length - 1)];
  const innerHigh = sortedPercentiles[Math.max(0, sortedPercentiles.length - 2)];
  const median = sortedPercentiles.includes(50) ? 50 : sortedPercentiles[Math.floor(sortedPercentiles.length / 2)];
  const maxYear = Math.max(...allRows.map((row) => row.year), 1);
  const values = allRows
    .flatMap((row) => sortedPercentiles.map((pct) => row.values.get(pct)))
    .concat(selectedRows.map((row) => row.value))
    .filter((value): value is number => Number.isFinite(value));
  const chartCurrency = activeSeries.rows[0]?.currency ?? selectedRows[0]?.currency;
  const yAxis = fanChartAxis(metric.chartValue, values, metricScale);
  const svgHeight = 300;
  const margin = { left: 82, right: 24, top: 18, bottom: 42 };
  const plotHeight = svgHeight - margin.top - margin.bottom;
  const plotWidth = svgWidth - margin.left - margin.right;
  const x: XCoordinate = (row) => margin.left + (row.year / maxYear) * plotWidth;
  const y: YCoordinate = (value) =>
    margin.top + (1 - (axisCoordinate(yAxis, value ?? NaN) - yAxis.min) / yAxis.range) * plotHeight;
  const valueAt = (row: FanRow, pct: number) => row.values.get(pct);
  const line = (rows: readonly FanRow[], pct: number) =>
    rows.map((row) => `${x(row)},${y(valueAt(row, pct))}`).join(" ");
  const band = (rows: readonly FanRow[], upperPct: number, lowerPct: number) => {
    const upper = rows.map((row) => `${x(row)},${y(valueAt(row, upperPct))}`).join(" ");
    const lower = rows
      .slice()
      .reverse()
      .map((row) => `${x(row)},${y(valueAt(row, lowerPct))}`)
      .join(" ");
    return `${upper} ${lower}`;
  };
  const selectedLine = selectedRows.map((row) => `${x(row)},${y(row.value)}`).join(" ");
  const selectedColor = selectedFailed ? FAILED_ROLLOUT_COLOR : SELECTED_ROLLOUT_COLOR;
  const selectedRowByMonth = new Map(selectedRows.map((row) => [row.monthIndex, row]));

  // Candle view shares the fan's axes + scales; it just renders box-and-whisker candles at
  // `bucketMonths`-spaced checkpoints instead of continuous bands. The selected rollout and events
  // stay continuous monthly overlays in both modes, while the percentile hover tooltip stays fan-only.
  const candleMode = mode === "candles";
  const maxMonth = Math.max(...allRows.map((row) => row.monthIndex), 0);
  const candleCheckpointRows = candleMode
    ? buildCandleCheckpoints(activeSeries.rows, maxMonth, candleBucketMonths)
    : [];

  const monthBuckets = new Map<number, { event: RolloutEvent; index: number; row: SelectedRow }[]>();
  for (let index = 0; index < selectedEvents.length; index += 1) {
    const event = selectedEvents[index];
    if (!visibleEventKinds.has(event.kind)) continue;
    const monthIndex = eventMonthIndex(event);
    if (monthIndex == null) continue;
    const row = selectedRowByMonth.get(monthIndex);
    if (!row) continue;
    let bucket = monthBuckets.get(monthIndex);
    if (bucket == null) {
      bucket = [];
      monthBuckets.set(monthIndex, bucket);
    }
    bucket.push({ event, index, row });
  }
  const eventMarkers: EventMarker[] = [];
  for (const [monthIndex, bucket] of monthBuckets) {
    for (let stackIndex = 0; stackIndex < bucket.length; stackIndex += 1) {
      const { event, index, row } = bucket[stackIndex];
      eventMarkers.push({
        event,
        index,
        monthIndex,
        row,
        color: eventColor(event),
        stackIndex,
        stackCount: bucket.length,
      });
    }
  }

  // Plain handlers (not useCallback): they sit after the early return above, and as DOM event
  // handlers gain nothing from memoization.
  const handleMouseMove = (event: React.MouseEvent<SVGSVGElement>) => {
    const svg = svgRef.current;
    if (!svg) return;
    const rect = svg.getBoundingClientRect();
    const svgX = event.clientX - rect.left;
    if (svgX < margin.left || svgX > margin.left + plotWidth) {
      setHoveredMonth(null);
      return;
    }
    const targetYear = ((svgX - margin.left) / plotWidth) * maxYear;
    let closest: FanRow | null = null;
    let closestDist = Infinity;
    for (const row of activeSeries.rows) {
      const dist = Math.abs(row.year - targetYear);
      if (dist < closestDist) {
        closestDist = dist;
        closest = row;
      }
    }
    setHoveredMonth(closest);
  };

  const handleMouseLeave = () => setHoveredMonth(null);

  const hoveredRow = hoveredMonth;

  return (
    <div
      className="overflow-x-auto p-4"
      data-product-fan-chart={metric.chartValue}
      data-product-scale={metricScale}
      data-product-chart-mode={mode}
    >
      {!single && (
        <div className="mb-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs" data-product-fan-legend="">
          {series.map((entry) => (
            <span key={entry.id} className="inline-flex items-center gap-1.5" data-product-fan-legend-item={entry.id}>
              <span className="h-2.5 w-2.5 rounded-full" style={{ backgroundColor: entry.color }} />
              <span
                className={
                  entry.isActive
                    ? "font-semibold text-slate-700 dark:text-slate-200"
                    : "text-slate-500 dark:text-slate-400"
                }
              >
                {entry.label}
              </span>
            </span>
          ))}
        </div>
      )}
      <svg
        ref={svgRef}
        role="img"
        aria-label={`${metric.label} probability fan chart`}
        height={svgHeight}
        className="w-full"
        onMouseMove={candleMode ? undefined : handleMouseMove}
        onMouseLeave={candleMode ? undefined : handleMouseLeave}
      >
        <rect x={margin.left} y={margin.top} width={plotWidth} height={plotHeight} fill="transparent" />
        <FanAxes
          left={margin.left}
          top={margin.top}
          plotWidth={plotWidth}
          plotHeight={plotHeight}
          height={svgHeight}
          y={y}
          yAxis={yAxis}
          maxYear={maxYear}
          metric={metric}
          currency={chartCurrency}
        />
        {candleMode && (
          <CandleLayer
            series={series}
            checkpointRows={candleCheckpointRows}
            rowByMonthBySeries={rowByMonthBySeries}
            x={x}
            y={y}
            bucketMonths={candleBucketMonths}
            maxMonth={maxMonth}
            plotWidth={plotWidth}
            pcts={{ outerLow, innerLow, median, innerHigh, outerHigh }}
          />
        )}
        {!candleMode &&
          (single ? (
            <>
              <polygon points={band(activeSeries.rows, outerHigh, outerLow)} fill={activeSeries.color} opacity="0.14" />
              <polygon points={band(activeSeries.rows, innerHigh, innerLow)} fill={activeSeries.color} opacity="0.22" />
              <polyline
                points={line(activeSeries.rows, median)}
                fill="none"
                stroke={activeSeries.color}
                strokeWidth="2.75"
              />
              <polyline
                points={line(activeSeries.rows, outerLow)}
                fill="none"
                stroke={activeSeries.color}
                strokeWidth="1"
                opacity="0.45"
              />
              <polyline
                points={line(activeSeries.rows, outerHigh)}
                fill="none"
                stroke={activeSeries.color}
                strokeWidth="1"
                opacity="0.45"
              />
            </>
          ) : (
            <>
              {orderedSeries.map((entry) => (
                <React.Fragment key={`bounds-${entry.id}`}>
                  <polyline
                    points={line(entry.rows, outerLow)}
                    fill="none"
                    stroke={entry.color}
                    strokeWidth={entry.isActive ? 1.25 : 1}
                    strokeDasharray="4 3"
                    opacity={entry.isActive ? 0.6 : 0.4}
                  />
                  <polyline
                    points={line(entry.rows, outerHigh)}
                    fill="none"
                    stroke={entry.color}
                    strokeWidth={entry.isActive ? 1.25 : 1}
                    strokeDasharray="4 3"
                    opacity={entry.isActive ? 0.6 : 0.4}
                  />
                </React.Fragment>
              ))}
              {orderedSeries.map((entry) => (
                <polyline
                  key={`median-${entry.id}`}
                  data-product-fan-series={entry.id}
                  points={line(entry.rows, median)}
                  fill="none"
                  stroke={entry.color}
                  strokeWidth={entry.isActive ? 2.75 : 2}
                  opacity={entry.isActive ? 1 : 0.85}
                />
              ))}
            </>
          ))}
        {selectedRows.length > 0 && (
          <>
            <polyline
              points={selectedLine}
              fill="none"
              stroke={selectedColor}
              strokeLinecap="round"
              strokeLinejoin="round"
              strokeWidth="3"
              data-product-selected-rollout-line={selectedSeed}
            />
            <circle
              cx={x(selectedRows[selectedRows.length - 1])}
              cy={y(selectedRows[selectedRows.length - 1].value)}
              r="4"
              fill={selectedColor}
              stroke="white"
              strokeWidth="1.5"
            />
          </>
        )}
        {eventMarkers.map((markerProps) => (
          <FanEventMarker
            key={`${markerProps.event.kind}-${markerProps.event.month_index}-${markerProps.index}`}
            {...markerProps}
            x={x}
            y={y}
            top={margin.top}
            plotHeight={plotHeight}
            selectedEventMonthIndex={selectedEventMonthIndex}
            hoveredEventMonthIndex={hoveredEventMonthIndex}
            onSelectEventMonth={onSelectEventMonth}
            onHoverEventMonth={onHoverEventMonth}
          />
        ))}
        {!candleMode &&
          hoveredRow &&
          (() => {
            // Single: the one scenario's percentiles. Multi: each scenario's median at this month.
            const tipLines = single
              ? sortedPercentiles.map((pct) => ({
                  key: `p${pct}`,
                  label: `P${pct}`,
                  color: null,
                  value: hoveredRow.values.get(pct),
                  currencyQuanta: hoveredRow.displayValues?.get(pct),
                  currency: hoveredRow.currency,
                }))
              : series.map((entry) => ({
                  key: entry.id,
                  label: entry.label,
                  color: entry.color,
                  value: rowByMonthBySeries.get(entry.id)?.get(hoveredRow.monthIndex)?.values.get(median),
                  currencyQuanta: rowByMonthBySeries
                    .get(entry.id)
                    ?.get(hoveredRow.monthIndex)
                    ?.displayValues?.get(median),
                  currency: rowByMonthBySeries.get(entry.id)?.get(hoveredRow.monthIndex)?.currency,
                }));
            const tipW = single ? 140 : 168;
            const tipH = 26 + tipLines.length * 14;
            const tipPad = 8;
            const tipX =
              x(hoveredRow) + tipPad + tipW <= svgWidth
                ? tipPad
                : x(hoveredRow) - tipPad - tipW >= 0
                  ? -tipPad - tipW
                  : Math.max(0, svgWidth - tipW - x(hoveredRow));
            const tipY = margin.top + plotHeight - tipH >= 0 ? 0 : margin.top + plotHeight - tipH;
            return (
              // Drawn over the event markers, so it must let clicks through to them.
              <g className="pointer-events-none" data-product-fan-hover-month={hoveredRow.monthIndex}>
                <line
                  x1={x(hoveredRow)}
                  y1={margin.top}
                  x2={x(hoveredRow)}
                  y2={margin.top + plotHeight}
                  stroke="rgba(100,116,139,0.5)"
                  strokeWidth="1"
                  strokeDasharray="3 2"
                />
                <g transform={`translate(${x(hoveredRow) + tipX}, ${margin.top + tipY})`}>
                  <rect
                    x={0}
                    y={0}
                    width={tipW}
                    height={tipH}
                    rx={4}
                    fill="white"
                    fillOpacity="0.92"
                    stroke="rgba(15,23,42,0.15)"
                    strokeWidth="1"
                  />
                  <text x={8} y={14} fontSize="10" fontWeight="600" fill="#334155">
                    Month {hoveredRow.monthIndex}
                    {single ? "" : " · median"}
                  </text>
                  {tipLines.map((tipLine, i) => (
                    <text key={tipLine.key} x={8} y={28 + i * 14} fontSize="10" fill="#64748b">
                      {tipLine.color != null && (
                        <tspan fill={tipLine.color} fontWeight="700">
                          ●{" "}
                        </tspan>
                      )}
                      {tipLine.label}:{" "}
                      {tipLine.currencyQuanta != null ? fmtQuanta(tipLine.currencyQuanta, tipLine.currency) : "n/a"}
                    </text>
                  ))}
                </g>
              </g>
            );
          })()}
      </svg>
    </div>
  );
}
