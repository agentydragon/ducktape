import type { PaceHistory, SpendView } from "../schema";
import scenarios from "./spending.json";

export type Scenario = keyof typeof scenarios;

/** The view and the time of its oldest reading. */
export function spendView(scenario: Scenario): [SpendView, string | null] {
  const { view, observed_at } = scenarios[scenario];
  return [view as SpendView, observed_at];
}

/** The response to a request for `days` days of history. */
export function spendingHistory(scenario: Scenario, days: string | null): PaceHistory {
  const history = (scenarios[scenario].history as Record<string, unknown>)[days ?? ""];
  if (!history) throw new Error(`${scenario} has no ${days}-day history`);
  return history as PaceHistory;
}
