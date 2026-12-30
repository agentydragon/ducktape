import "@mantine/core/styles.css";

import { Paper, SimpleGrid } from "@mantine/core";
import type { ReactNode } from "react";

import type { SustainabilityView } from "../schema";
import { DrawGauge, PortfolioDetails, SpendingComposition, SustainabilityPage } from "../sustainability";
import { mount } from "./mount";

const mountPage = (search?: string) => mount(<SustainabilityPage />, search);

/** The column that the page gives the gauge and the spending breakdown. */
function mountColumn(panel: ReactNode): void {
  mount(
    <Paper withBorder radius="lg" p="lg">
      <SimpleGrid cols={{ base: 1, md: 2 }} spacing="lg">
        <div data-testid="panel">{panel}</div>
      </SimpleGrid>
    </Paper>
  );
}
const mountGauge = (view: SustainabilityView) => mountColumn(<DrawGauge view={view} />);
const mountSpending = (view: SustainabilityView) => mountColumn(<SpendingComposition view={view} />);

function mountPortfolio(view: SustainabilityView): void {
  mount(
    <div data-testid="panel">
      <PortfolioDetails portfolio={view.portfolio} generatedAt={view.generated_at} currency={view.currency} />
    </div>
  );
}

const mounts = { mountPage, mountGauge, mountSpending, mountPortfolio };

declare global {
  interface Window {
    sustainability: typeof mounts;
  }
}
window.sustainability = mounts;
