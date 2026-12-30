import type { Page } from "playwright";

import type { SustainabilityDashboard, SustainabilityView } from "../schema";
import scenarios from "./sustainability.json";

export type Scenario = keyof typeof scenarios;

export function dashboard(scenario: Scenario): SustainabilityDashboard {
  return scenarios[scenario] as SustainabilityDashboard;
}

/** The only window of `scenario`. */
export function onlyWindow(scenario: Scenario): SustainabilityView {
  const { windows } = dashboard(scenario);
  if (windows.length !== 1) throw new Error(`${scenario} has ${windows.length} windows`);
  return windows[0];
}

/** Answers the page's data requests and returns them. */
export async function serveWindows(page: Page, scenario: Scenario): Promise<string[]> {
  const requests: string[] = [];
  await page.route("**/api/spend/v1/sustainability/windows", async (route) => {
    requests.push(route.request().url());
    await route.fulfill({ json: dashboard(scenario) });
  });
  return requests;
}
