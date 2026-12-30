import { mountApp, mountIdleSession } from "../../testing/visual_app";
import { longPendingAction } from "../testing/action_fixtures";
import { actionFlags } from "../testing/action_routes";

declare global {
  interface Window {
    approvals: {
      mountIdleSession: typeof mountIdleSession;
      mountApp: typeof mountApp;
      actionFlags: typeof actionFlags;
      longPendingAction: typeof longPendingAction;
    };
  }
}
window.approvals = { mountIdleSession, mountApp, actionFlags, longPendingAction };
