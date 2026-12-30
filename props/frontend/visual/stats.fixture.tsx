import "../src/app.css";

import CoverageHeatmap from "../src/components/stats/CoverageHeatmap";
import DistributionChart from "../src/components/stats/DistributionChart";
import OccurrenceStats from "../src/components/stats/OccurrenceStats";
import {
  coverageCells,
  coverageDefinitions,
  coverageExamples,
  occurrenceStats,
  recallDistribution,
  tpCountDistribution,
} from "./fixtures/stats";
import { mount } from "./mount";

// The overview page shows its charts two to a row, so this gives a chart its real width.
const OVERVIEW_GRID = "grid grid-cols-2 gap-4";

function mountRecallDistribution(): void {
  mount(
    <DistributionChart
      values={recallDistribution}
      title="Max Recall Distribution (Valid Examples)"
      numBuckets={10}
      valueFormat={(value) => `${(value * 100).toFixed(1)}%`}
      color="rgb(59, 130, 246)"
    />,
    OVERVIEW_GRID
  );
}
function mountTruePositiveDistribution(): void {
  mount(
    <DistributionChart
      values={tpCountDistribution}
      title="True Positive Count Distribution (Valid Examples)"
      numBuckets={8}
      valueFormat={(value) => value.toFixed(0)}
      color="rgb(34, 197, 94)"
    />,
    OVERVIEW_GRID
  );
}
function mountCoverageHeatmap(): void {
  mount(<CoverageHeatmap definitions={coverageDefinitions} examples={coverageExamples} cells={coverageCells} />);
}
function mountOccurrenceStats(): void {
  mount(<OccurrenceStats occurrences={occurrenceStats} />);
}

declare global {
  interface Window {
    stats: {
      mountRecallDistribution: typeof mountRecallDistribution;
      mountTruePositiveDistribution: typeof mountTruePositiveDistribution;
      mountCoverageHeatmap: typeof mountCoverageHeatmap;
      mountOccurrenceStats: typeof mountOccurrenceStats;
    };
  }
}
window.stats = { mountRecallDistribution, mountTruePositiveDistribution, mountCoverageHeatmap, mountOccurrenceStats };
