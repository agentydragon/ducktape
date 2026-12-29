import * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    authoredThreadsVisual: typeof fixtures;
  }
}
window.authoredThreadsVisual = fixtures;
