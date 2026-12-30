import type { SpendTransactionsView } from "../schema";
import type { TransactionPeriodId } from "../types";
import scenarios from "./transactions.json";

export type Ledger = Partial<Record<TransactionPeriodId, SpendTransactionsView>>;

export function ledger(scenario: keyof typeof scenarios): Ledger {
  return scenarios[scenario] as Ledger;
}
