import * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    sessionScenesVisual: typeof fixtures;
  }
}
window.sessionScenesVisual = fixtures;
