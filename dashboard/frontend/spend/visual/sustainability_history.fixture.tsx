import "@mantine/core/styles.css";

import type { SustainabilityDashboard } from "../schema";
import { SustainabilityHistoryChart } from "../SustainabilityHistoryChart";
import { mount } from "./mount";

function mountHistory(dashboard: SustainabilityDashboard): void {
  const view = dashboard.windows.find((window) => window.window_days === dashboard.default_window_days);
  if (!view) throw new Error("The default window is missing");
  mount(
    <SustainabilityHistoryChart
      windows={dashboard.windows}
      selectedWindowDays={view.window_days}
      referenceDrawRates={view.reference_draw_rates}
      currency={view.currency}
      portfolioMinorUnits={view.portfolio.net_minor_units}
      effectiveTaxRate={view.effective_tax_rate}
    />
  );
}

declare global {
  interface Window {
    sustainabilityHistory: { mountHistory: typeof mountHistory };
  }
}
window.sustainabilityHistory = { mountHistory };
