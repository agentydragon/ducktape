import { useEffect, useMemo, useState } from "react";
import { NativeSelect } from "@mantine/core";
import Decimal from "decimal.js";
import {
  fetchBudgetSnapshot,
  fetchBudgetSummaryCsv,
  fetchBudgetTransactions,
  fetchBudgetTransactionsCsv,
} from "../client";
import {
  type Adjustments,
  parseAdjustments,
  adjustmentsToParams,
  adjustmentsToRequest,
  effectiveSignedAvg,
  computeTotals,
} from "../budget_adjustments";
import { errorMessage, isAbortError } from "../lib/errors";
import { fmtUsd } from "../lib/format";
import { toastFetchError } from "../lib/toast";
import { replaceSearchParams } from "../url_state";
import { AdjustmentsBar, FamilyPanel, HeadlineCards, LumpyPanel, TransactionsPanel } from "./panels";
import { UNGROUPED_FAMILY } from "./format";
import { StackedMonthlyChart } from "./chart";
import type { AdjustedBucketSeries, AdjustmentHandler, BudgetBucket, BudgetSnapshot, BudgetTransaction } from "./types";

// Window selector options. Trailing-N options send a `trailing_months` window spec;
// "max" sends a `since_coverage_start` window, asking the server for the full available
// gap-free history (anchored at the deployment's `coverage_starts` config). The latter
// only appears in the dropdown once we know `coverage_starts` from a snapshot response.
const TRAILING_CHOICES = [
  { value: "trailing:3", label: "Trailing 3 months" },
  { value: "trailing:6", label: "Trailing 6 months" },
  { value: "trailing:12", label: "Trailing 12 months" },
  { value: "trailing:24", label: "Trailing 24 months" },
];

const MAX_CHOICE_VALUE = "max";

function windowSpecFromChoice(value: string): Parameters<typeof fetchBudgetSnapshot>[0]["window"] {
  if (value === MAX_CHOICE_VALUE) return { kind: "since_coverage_start" };
  const months = Number(value.split(":")[1]);
  return { kind: "trailing_months", months };
}

function maxChoiceLabel(coverageStarts: string) {
  return `Max (since ${coverageStarts})`;
}

// `windowChoice` values are "trailing:N" / "max"; the colon is awkward in a download filename.
function windowSlug(windowChoice: string) {
  return windowChoice.replace(":", "-");
}

function downloadBlob(filename: string, blob: Blob) {
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  // Defer cleanup: revoking the blob URL synchronously after click() can cancel the download in
  // some browsers before it starts. Release on the next macrotask, once the download has begun.
  setTimeout(() => {
    anchor.remove();
    URL.revokeObjectURL(url);
  }, 0);
}

const EXPORT_BUTTON_CLASS = "augur-icon-button gap-1.5 px-2.5 py-1.5 text-xs font-medium";

// Mirror the product/calibration shell's URL-state pattern: rewrite only our two budget params
// (preserving everything else) so a hidden-rent / overridden view round-trips through the URL.
function writeAdjustmentsToSearch(adjustments: Adjustments) {
  const { bhide, bset } = adjustmentsToParams(adjustments);
  replaceSearchParams({ bhide, bset });
}

export function BudgetWorkspace() {
  // Default to full coverage history. When `coverage_starts` is unset on the deployment
  // the server 400s; switch the default to a trailing window if that's ever a concern.
  const [windowChoice, setWindowChoice] = useState(MAX_CHOICE_VALUE);
  const [snapshot, setSnapshot] = useState<BudgetSnapshot | null>(null);
  const [snapshotError, setSnapshotError] = useState<string | null>(null);
  const [selectedBucketId, setSelectedBucketId] = useState<string | null>(null);
  const [bucketTx, setBucketTx] = useState<BudgetTransaction[] | null>(null);
  const [bucketTxError, setBucketTxError] = useState<string | null>(null);
  // Planning adjustments (hidden buckets / per-bucket overrides) initialized from the URL so a
  // shared link reopens the same tweaked view.
  const [adjustments, setAdjustments] = useState<Adjustments>(() => parseAdjustments(window.location.search));

  // Mirror adjustments to the URL whenever they change (replaceState; preserves other params). On
  // mount this re-emits the params just parsed in, so the no-change guard makes it a no-op.
  useEffect(() => {
    writeAdjustmentsToSearch(adjustments);
  }, [adjustments]);

  const windowSpec = useMemo(() => windowSpecFromChoice(windowChoice), [windowChoice]);

  useEffect(() => {
    const controller = new AbortController();
    setSnapshot(null);
    setSnapshotError(null);
    fetchBudgetSnapshot({ window: windowSpec }, { signal: controller.signal })
      .then((payload) => setSnapshot(payload))
      .catch((error) => {
        if (isAbortError(error)) return;
        setSnapshotError(errorMessage(error));
        toastFetchError("budget-snapshot", "Budget snapshot failed", error);
      });
    return () => controller.abort();
  }, [windowSpec]);

  useEffect(() => {
    if (!selectedBucketId) return undefined;
    const controller = new AbortController();
    setBucketTx(null);
    setBucketTxError(null);
    fetchBudgetTransactions({ bucket_id: selectedBucketId, window: windowSpec }, { signal: controller.signal })
      .then((payload) => setBucketTx(payload.transactions))
      .catch((error) => {
        if (isAbortError(error)) return;
        setBucketTxError(errorMessage(error));
        toastFetchError("budget-transactions", "Transactions failed", error);
      });
    return () => controller.abort();
  }, [selectedBucketId, windowSpec]);

  const bucketsById = useMemo(() => {
    const out = new Map<string, BudgetBucket>();
    if (snapshot) for (const bucket of snapshot.buckets) out.set(bucket.id, bucket);
    return out;
  }, [snapshot]);

  const rows = useMemo(() => {
    if (!snapshot) return [];
    return snapshot.monthly_by_bucket.map((series) => {
      const bucket = bucketsById.get(series.bucket_id);
      return {
        bucketId: series.bucket_id,
        label: bucket?.label ?? series.bucket_id,
        kind: bucket?.kind ?? "expense",
        family: bucket?.family ?? null,
        monthlyAmounts: series.monthly_amounts.map((amount) => new Decimal(amount)),
        // Day-normalized $/mo from the backend (signed window total / days covered × avg
        // days/mo). Not sum/months, which counted a partial current month as a full one.
        windowAvg: new Decimal(series.window_monthly_avg),
        transactionCount: series.transaction_count,
      };
    });
  }, [snapshot, bucketsById]);

  // Overlay the planning adjustments onto each row: `hidden`/`overridden` flags + the `effectiveAvg`
  // (override re-signed into the bucket's direction, else the historical window average) the
  // headline, family rollups, and per-row display all read from.
  const adjustedRows = useMemo(
    () =>
      rows.map((row) => {
        const adjustment = adjustments.get(row.bucketId);
        return {
          ...row,
          adjustment,
          hidden: adjustment?.kind === "hidden",
          overridden: adjustment?.kind === "override",
          effectiveAvg: effectiveSignedAvg(row.kind, row.windowAvg, adjustment),
        };
      }),
    [rows, adjustments]
  );

  const rowsByFamily = useMemo(() => {
    // Group rows by family. Buckets without a declared family share a synthetic
    // "_ungrouped" key so they still render -- just below the named families.
    const grouped = new Map<string, AdjustedBucketSeries[]>();
    for (const row of adjustedRows) {
      const key = row.family ?? UNGROUPED_FAMILY;
      const familyRows = grouped.get(key) ?? [];
      familyRows.push(row);
      grouped.set(key, familyRows);
    }
    // Stable ordering: named families first, alphabetically; ungrouped last.
    const families = Array.from(grouped.keys()).sort((l, r) => {
      if (l === UNGROUPED_FAMILY) return 1;
      if (r === UNGROUPED_FAMILY) return -1;
      return l.localeCompare(r);
    });
    return families.map((family) => ({ family, rows: grouped.get(family) ?? [] }));
  }, [adjustedRows]);

  // Adjusted totals power the headline cards; the unadjusted version anchors the "Historical: …"
  // note so the effect of hiding/overriding is legible. With no adjustments the two coincide.
  const totals = useMemo(() => computeTotals(rows, adjustments), [rows, adjustments]);
  const historicalTotals = useMemo(() => computeTotals(rows, new Map()), [rows]);

  const exportSummary = async () => {
    if (!snapshot) return;
    try {
      const blob = await fetchBudgetSummaryCsv({
        window: windowSpec,
        adjustments: adjustmentsToRequest(adjustments),
      });
      downloadBlob(`budget-summary-${windowSlug(windowChoice)}.csv`, blob);
    } catch (error) {
      toastFetchError("budget-summary-csv", "Budget CSV export failed", error);
    }
  };

  const exportTransactions = async () => {
    if (!selectedBucketId) return;
    try {
      const blob = await fetchBudgetTransactionsCsv({ bucket_id: selectedBucketId, window: windowSpec });
      downloadBlob(`budget-transactions-${selectedBucketId}.csv`, blob);
    } catch (error) {
      toastFetchError("budget-transactions-csv", "Transactions CSV export failed", error);
    }
  };

  // null clears the bucket back to "actual"; otherwise set hidden / override. One adjustment per
  // bucket (hide and override are mutually exclusive). Functional update so rapid successive
  // changes each compose on the latest state; the effect above mirrors the result to the URL.
  const applyAdjustment: AdjustmentHandler = (bucketId, adjustment) => {
    setAdjustments((previous) => {
      const next = new Map(previous);
      if (adjustment) next.set(bucketId, adjustment);
      else next.delete(bucketId);
      return next;
    });
  };

  const resetAdjustments = () => setAdjustments(new Map());
  const toggleBucketVisibility = (series: AdjustedBucketSeries) => {
    applyAdjustment(series.bucketId, series.hidden ? null : { kind: "hidden" });
  };

  return (
    <main className="px-4 py-6 sm:px-6 lg:px-8 space-y-5">
      <section className="augur-panel p-4">
        <div className="flex items-center justify-between gap-3 flex-wrap">
          <div>
            <div className="augur-eyebrow">Budget planner</div>
            <div className="mt-1 text-xs augur-muted">
              Live spend from Plaid mirror. Buckets are grouped by family (medical, etc.); the family panel shows gross
              expense, gross inflow, and net separately rather than auto-netting per bucket -- reimbursement timing is
              too lumpy and (for some providers) actually arrives before the matching charge.
            </div>
          </div>
          <div className="flex items-center gap-2">
            {snapshot && (
              <button
                type="button"
                className={EXPORT_BUTTON_CLASS}
                onClick={() => void exportSummary()}
                data-budget-export="summary"
              >
                ↓ Export CSV
              </button>
            )}
            <NativeSelect
              aria-label="Window"
              data={
                snapshot?.coverage_starts
                  ? [...TRAILING_CHOICES, { value: MAX_CHOICE_VALUE, label: maxChoiceLabel(snapshot.coverage_starts) }]
                  : TRAILING_CHOICES
              }
              value={windowChoice}
              onChange={(event) => setWindowChoice(event.target.value)}
              classNames={{ input: "augur-tabular min-w-[12rem]" }}
            />
          </div>
        </div>
        {snapshot?.coverage_starts && (
          <div className="mt-2 text-[11px] augur-muted">
            Spend before <span className="font-semibold">{snapshot.coverage_starts}</span> is partial -- one or more
            linked accounts didn&apos;t return earlier transactions. The selected window is clamped to that date for
            consistency.
          </div>
        )}
      </section>

      {snapshotError && <div className="augur-note-danger p-4 text-sm">Budget snapshot failed: {snapshotError}</div>}

      {!snapshot && !snapshotError && (
        <div className="augur-panel p-8 text-center text-sm augur-muted">Loading budget snapshot…</div>
      )}

      {snapshot && (
        <>
          <HeadlineCards
            totals={totals}
            historical={historicalTotals}
            windowMonths={snapshot.months.length}
            adjustmentsActive={adjustments.size > 0}
          />

          <AdjustmentsBar rows={adjustedRows} onReset={resetAdjustments} />

          <section className="augur-panel overflow-hidden">
            <div className="border-b border-slate-200 px-4 py-3 dark:border-slate-700">
              <div className="augur-eyebrow">Monthly spend by bucket</div>
              <div className="mt-1 text-[11px] augur-muted">
                Stacked expense outflows only. Inflows are shown per-family below, not netted here. Hidden buckets are
                excluded.
              </div>
            </div>
            <div className="p-4">
              <StackedMonthlyChart
                months={snapshot.months}
                bucketSeries={adjustedRows}
                onToggleBucket={toggleBucketVisibility}
              />
            </div>
          </section>

          {rowsByFamily.map(({ family, rows: familyRows }) => (
            <FamilyPanel
              key={family}
              family={family}
              rows={familyRows}
              onSelectBucket={setSelectedBucketId}
              selectedBucketId={selectedBucketId}
              onAdjust={applyAdjustment}
              windowMonths={snapshot.months.length}
            />
          ))}

          {selectedBucketId && (
            <section className="augur-panel overflow-hidden">
              <div className="flex items-start justify-between gap-3 border-b border-slate-200 px-4 py-3 dark:border-slate-700">
                <div>
                  <div className="augur-eyebrow">Transactions — {bucketsById.get(selectedBucketId)?.label}</div>
                  <div className="mt-1 text-xs augur-muted">All transactions in the window for this bucket.</div>
                </div>
                <div className="flex items-center gap-3">
                  {bucketTx && bucketTx.length > 0 && (
                    <button
                      type="button"
                      className={EXPORT_BUTTON_CLASS}
                      onClick={() => void exportTransactions()}
                      data-budget-export="transactions"
                    >
                      ↓ Export CSV
                    </button>
                  )}
                  <button type="button" className="text-xs augur-link" onClick={() => setSelectedBucketId(null)}>
                    Close
                  </button>
                </div>
              </div>
              {bucketTxError ? (
                <div className="augur-note-danger p-4 text-sm">Transactions failed: {bucketTxError}</div>
              ) : (
                <TransactionsPanel transactions={bucketTx} />
              )}
            </section>
          )}

          <section className="augur-panel overflow-hidden">
            <div className="border-b border-slate-200 px-4 py-3 dark:border-slate-700">
              <div className="augur-eyebrow">Lumpy spends (≥ {fmtUsd(snapshot.lumpy_threshold_usd)})</div>
              <div className="mt-1 text-xs augur-muted">
                Single large outflows in the window. Click into a row above to see the full transaction list for that
                bucket; this panel surfaces just the headline-grabbing items.
              </div>
            </div>
            <LumpyPanel items={snapshot.lumpy} bucketsById={bucketsById} />
          </section>
        </>
      )}
    </main>
  );
}
