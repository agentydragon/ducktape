import * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    composerVisual: typeof fixtures;
  }
}
window.composerVisual = fixtures;
