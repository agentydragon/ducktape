import { HistoryRecorder } from "../../../../util/frontend/transcript/history_recorder";

declare global {
  interface Window {
    /** Set by the Playwright init script before the app loads, not by production code. */
    __agentplaneSessionViewMarksEnabled?: boolean;
  }
}

/** One recorder across the page: it survives switching between Sessions. */
export const sessionViewRecorder: HistoryRecorder = new HistoryRecorder({
  markPrefix: "agentplane:session-view:",
  testsEnabled: () => window.__agentplaneSessionViewMarksEnabled === true,
});
