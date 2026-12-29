import * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    startSwitchProbe(): () => Record<string, number>[];
    sessionHistoryVisual: typeof fixtures;
  }
}
window.sessionHistoryVisual = fixtures;
