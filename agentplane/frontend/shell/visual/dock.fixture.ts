import * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    dockVisual: typeof fixtures;
  }
}
window.dockVisual = fixtures;
