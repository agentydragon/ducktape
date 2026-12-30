import "@mantine/core/styles.css";

import { registerRoutes } from "../../testing/fetch_mock";
import {
  lifecycleGroup,
  longStandaloneReasoning,
  nameSession,
  recovery,
  sessionSetup,
  sessionSetupRunning,
  shellCalls,
} from "../../testing/session_scenes";
import { mountSessionScreen, sessionScreenRoutes } from "../testing/session_screen";

registerRoutes(...sessionScreenRoutes);

declare global {
  interface Window {
    sessionHistoryVisual: {
      mountSessionScreen: typeof mountSessionScreen;
      lifecycleGroup: typeof lifecycleGroup;
      longStandaloneReasoning: typeof longStandaloneReasoning;
      nameSession: typeof nameSession;
      recovery: typeof recovery;
      sessionSetup: typeof sessionSetup;
      sessionSetupRunning: typeof sessionSetupRunning;
      shellCalls: typeof shellCalls;
    };
  }
}
window.sessionHistoryVisual = {
  mountSessionScreen,
  lifecycleGroup,
  longStandaloneReasoning,
  nameSession,
  recovery,
  sessionSetup,
  sessionSetupRunning,
  shellCalls,
};
