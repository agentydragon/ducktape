import "@mantine/core/styles.css";

import { registerRoutes } from "../../testing/fetch_mock";
import {
  collapsibleCommandHistory,
  midSessionCommandHistory,
  wrappedOutputHistory,
} from "../../testing/session_scenes";
import { mountSessionScreen, sessionScreenRoutes } from "../testing/session_screen";

registerRoutes(...sessionScreenRoutes);

declare global {
  interface Window {
    historyLayoutVisual: {
      mountSessionScreen: typeof mountSessionScreen;
      collapsibleCommandHistory: typeof collapsibleCommandHistory;
      midSessionCommandHistory: typeof midSessionCommandHistory;
      wrappedOutputHistory: typeof wrappedOutputHistory;
    };
  }
}
window.historyLayoutVisual = {
  mountSessionScreen,
  collapsibleCommandHistory,
  midSessionCommandHistory,
  wrappedOutputHistory,
};
