import type Decimal from "decimal.js";
import type { fetchBudgetSnapshot, fetchBudgetTransactions } from "../client";
import type { Adjustment } from "../budget_adjustments";

export type BudgetSnapshot = Awaited<ReturnType<typeof fetchBudgetSnapshot>>;

export type BudgetBucket = BudgetSnapshot["buckets"][number];

export type BudgetTransaction = Awaited<ReturnType<typeof fetchBudgetTransactions>>["transactions"][number];

type BucketSeries = {
  bucketId: string;
  label: string;
  kind: BudgetBucket["kind"];
  family: string | null;
  monthlyAmounts: Decimal[];
  windowAvg: Decimal;
  transactionCount: number;
};

export type AdjustedBucketSeries = BucketSeries & {
  adjustment: Adjustment | undefined;
  hidden: boolean;
  overridden: boolean;
  effectiveAvg: Decimal;
};

export type ChartTooltip = {
  bucketId: string;
  label: string;
  amount: Decimal;
  month: string;
  left: number;
  top: number;
};

export type AdjustmentHandler = (bucketId: string, adjustment: Adjustment | null) => void;

export type LumpyItem = BudgetSnapshot["lumpy"][number];
