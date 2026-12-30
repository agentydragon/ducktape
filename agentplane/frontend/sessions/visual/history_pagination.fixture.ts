import "@mantine/core/styles.css";

import "../../../app/testing/session_view_marks.js";
import "../testing/session_page.js";
import { registerRoutes } from "../../testing/fetch_mock";
import { historySync, holdEarlierHistory, pagedHistory } from "../../testing/session_scenes";
import { mountSessionScreen, sessionScreenRoutes } from "../testing/session_screen";

registerRoutes(...sessionScreenRoutes);

function mountRoute(route: string): void {
  mountSessionScreen(route, historySync());
}

declare global {
  interface Window {
    historyPaginationVisual: {
      mountRoute: typeof mountRoute;
      holdEarlierHistory: typeof holdEarlierHistory;
      pagedHistory: typeof pagedHistory;
    };
  }
}
window.historyPaginationVisual = { mountRoute, holdEarlierHistory, pagedHistory };
