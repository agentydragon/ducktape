import * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    historyLayoutVisual: typeof fixtures;
  }
}
window.historyLayoutVisual = fixtures;
