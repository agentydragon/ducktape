import * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    navigationVisual: typeof fixtures;
  }
}
window.navigationVisual = fixtures;
