import "../../../app/testing/session_view_marks.js";
import "../testing/session_page.js";
import * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    historyPaginationVisual: typeof fixtures;
  }
}
window.historyPaginationVisual = fixtures;
