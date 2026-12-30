import "@mantine/core/styles.css";

import { useState } from "react";

import type { SpendView } from "../schema";
import { SpendingPage } from "../spending";
import type { EstimatePeriodId } from "../types";
import { mount } from "./mount";

function Page({ view, observedAt }: { view: SpendView; observedAt: string | null }) {
  const [purchase, setPurchase] = useState<number | string>("");
  const [estimatePeriodId, setEstimatePeriodId] = useState<EstimatePeriodId>("rolling_7d");
  return (
    <SpendingPage
      view={view}
      observedAt={observedAt}
      error={null}
      estimatePeriodId={estimatePeriodId}
      estimatePending={false}
      purchase={purchase}
      onPurchaseChange={setPurchase}
      onEstimatePeriodChange={setEstimatePeriodId}
    />
  );
}

function mountSpending(view: SpendView, observedAt: string | null): void {
  mount(<Page view={view} observedAt={observedAt} />);
}

declare global {
  interface Window {
    spending: { mountSpending: typeof mountSpending };
  }
}
window.spending = { mountSpending };
