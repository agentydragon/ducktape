import "@mantine/core/styles.css";

import { registerRoutes } from "../../testing/fetch_mock";
import { autosuspendBusy, autosuspendCountdown, autosuspendStarting } from "../../testing/session_environment_fixtures";
import { mountSessionScreen, sessionScreenRoutes } from "../../sessions/testing/session_screen";

registerRoutes(...sessionScreenRoutes);

declare global {
  interface Window {
    composerVisual: {
      mountSessionScreen: typeof mountSessionScreen;
      autosuspendBusy: typeof autosuspendBusy;
      autosuspendCountdown: typeof autosuspendCountdown;
      autosuspendStarting: typeof autosuspendStarting;
    };
  }
}
window.composerVisual = { mountSessionScreen, autosuspendBusy, autosuspendCountdown, autosuspendStarting };
