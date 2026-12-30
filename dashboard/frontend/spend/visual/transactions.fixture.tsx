import "@mantine/core/styles.css";
import "../styles.css";

import { useState } from "react";

import { TransactionsPage } from "../transactions";
import type { TransactionPeriodId } from "../types";
import { mount } from "./mount";
import type { Ledger } from "./transactions_data";

function Page({ ledger, initialPeriod }: { ledger: Ledger; initialPeriod: TransactionPeriodId }) {
  const [period, setPeriod] = useState(initialPeriod);
  const view = ledger[period];
  if (!view) throw new Error(`The ledger has no ${period} view`);
  return (
    <TransactionsPage transactions={view} loading={false} error={null} periodId={period} onPeriodChange={setPeriod} />
  );
}

function mountTransactions(ledger: Ledger, initialPeriod: TransactionPeriodId): void {
  mount(<Page ledger={ledger} initialPeriod={initialPeriod} />);
}

declare global {
  interface Window {
    transactions: { mountTransactions: typeof mountTransactions };
  }
}
window.transactions = { mountTransactions };
