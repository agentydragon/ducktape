import "@mantine/core/styles.css";

import { registerRoutes } from "../../testing/fetch_mock";
import {
  commandOutcomes,
  dormantSession,
  interleavedEvents,
  lifecycleGroup,
  pendingCommands,
  pendingInputEcho,
  recovery,
  rememberInputEcho,
  rememberPendingInput,
  sessionSetup,
  streamingInterleaved,
  unfinishedReasoning,
} from "../../testing/session_scenes";
import { commandFlags, recordDispatchCoverageLoss, rememberSettledCommands } from "../../testing/dispatch_fixtures";
import { centralSamplerOnEnvironment } from "../../testing/session_environment_fixtures";
import { failedTurn } from "../testing/failed_turn";
import { modelFlags } from "../testing/model_routes";
import { mountSessionScreen, sessionScreenRoutes } from "../testing/session_screen";

registerRoutes(...sessionScreenRoutes);

declare global {
  interface Window {
    sessionScenesVisual: {
      mountSessionScreen: typeof mountSessionScreen;
      commandOutcomes: typeof commandOutcomes;
      dormantSession: typeof dormantSession;
      interleavedEvents: typeof interleavedEvents;
      lifecycleGroup: typeof lifecycleGroup;
      pendingCommands: typeof pendingCommands;
      pendingInputEcho: typeof pendingInputEcho;
      recovery: typeof recovery;
      rememberInputEcho: typeof rememberInputEcho;
      rememberPendingInput: typeof rememberPendingInput;
      sessionSetup: typeof sessionSetup;
      streamingInterleaved: typeof streamingInterleaved;
      unfinishedReasoning: typeof unfinishedReasoning;
      commandFlags: typeof commandFlags;
      modelFlags: typeof modelFlags;
      recordDispatchCoverageLoss: typeof recordDispatchCoverageLoss;
      rememberSettledCommands: typeof rememberSettledCommands;
      centralSamplerOnEnvironment: typeof centralSamplerOnEnvironment;
      failedTurn: typeof failedTurn;
    };
  }
}
window.sessionScenesVisual = {
  mountSessionScreen,
  commandOutcomes,
  dormantSession,
  interleavedEvents,
  lifecycleGroup,
  pendingCommands,
  pendingInputEcho,
  recovery,
  rememberInputEcho,
  rememberPendingInput,
  sessionSetup,
  streamingInterleaved,
  unfinishedReasoning,
  commandFlags,
  modelFlags,
  recordDispatchCoverageLoss,
  rememberSettledCommands,
  centralSamplerOnEnvironment,
  failedTurn,
};
