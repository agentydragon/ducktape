import "@mantine/core/styles.css";

import "../../../app/testing/session_view_marks.js";
import "../testing/session_page.js";
import { registerRoutes } from "../../testing/fetch_mock";
import { live, liveSession, startItem } from "../../testing/session_scenes";
import { commandFlags } from "../../testing/dispatch_fixtures";
import { mountSessionScreen, sessionScreenRoutes } from "../testing/session_screen";

registerRoutes(...sessionScreenRoutes);

declare global {
  interface Window {
    liveHistoryVisual: {
      mountSessionScreen: typeof mountSessionScreen;
      live: typeof live;
      liveSession: typeof liveSession;
      startItem: typeof startItem;
      commandFlags: typeof commandFlags;
    };
  }
}
window.liveHistoryVisual = { mountSessionScreen, live, liveSession, startItem, commandFlags };
