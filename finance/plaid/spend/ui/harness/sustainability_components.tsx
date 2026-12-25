import { createRoot } from "react-dom/client";
import { Container, MantineProvider, Paper, SimpleGrid } from "@mantine/core";
import "@mantine/core/styles.css";

import type { SustainabilityDashboard } from "../schema";
import { SustainabilityHistoryChart } from "../SustainabilityHistoryChart";
import { DrawGauge, PortfolioDetails, SpendingComposition } from "../sustainability";

const root = createRoot(document.getElementById("root")!);

async function renderComponent(): Promise<void> {
  const response = await fetch("/api/spend/v1/sustainability/windows", { cache: "no-store" });
  if (!response.ok) throw new Error(`Sustainability request returned ${response.status}`);
  const dashboard = (await response.json()) as SustainabilityDashboard;
  const view =
    dashboard.windows.find((window) => window.window_days === dashboard.default_window_days) ?? dashboard.windows[0];
  if (!view) throw new Error("The sustainability fixture has no windows");

  const component = window.location.search.slice(1);
  const body =
    component === "portfolio" ? (
      <PortfolioDetails portfolio={view.portfolio} generatedAt={view.generated_at} currency={view.currency} />
    ) : component === "spending" ? (
      <SpendingComposition view={view} />
    ) : component === "gauge" ? (
      <DrawGauge view={view} />
    ) : component === "history" ? (
      <SustainabilityHistoryChart
        windows={dashboard.windows}
        selectedWindowDays={view.window_days}
        referenceDrawRates={view.reference_draw_rates}
        currency={view.currency}
        portfolioMinorUnits={view.portfolio.net_minor_units}
        effectiveTaxRate={view.effective_tax_rate}
      />
    ) : null;

  if (!body) throw new Error(`Unknown sustainability component: ${component}`);
  const componentSlot = <div data-testid="component">{body}</div>;
  root.render(
    <MantineProvider defaultColorScheme="auto">
      <Container size="lg" py="xl">
        {component === "gauge" || component === "spending" ? (
          <Paper withBorder radius="lg" p="lg">
            <SimpleGrid cols={{ base: 1, md: 2 }} spacing="lg">
              {componentSlot}
            </SimpleGrid>
          </Paper>
        ) : (
          componentSlot
        )}
      </Container>
    </MantineProvider>
  );
}

void renderComponent();
