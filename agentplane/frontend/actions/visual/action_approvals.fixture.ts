import { mountSession, mountApp, setFlag } from "../../testing/visual_app";
import { longPendingAction } from "../testing/action_fixtures";

declare global {
  interface Window {
    approvals: {
      mountSession: typeof mountSession;
      mountApp: typeof mountApp;
      setFlag: typeof setFlag;
      longPendingAction: typeof longPendingAction;
    };
  }
}
window.approvals = { mountSession, mountApp, setFlag, longPendingAction };
