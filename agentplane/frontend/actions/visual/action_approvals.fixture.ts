import { mountApp, mountIdleSession } from "../../testing/visual_app";
import { addIdentity } from "../../identities/testing/identities";
import { longPendingAction, NAMED_OPERATOR_IDENTITY } from "../testing/action_fixtures";
import { actionFlags } from "../testing/action_routes";

function mountNamedOperatorAction(read = false): void {
  addIdentity(NAMED_OPERATOR_IDENTITY);
  actionFlags.set(read ? "namedOperatorRead" : "namedOperatorAction");
  mountIdleSession();
}

declare global {
  interface Window {
    approvals: {
      mountIdleSession: typeof mountIdleSession;
      mountApp: typeof mountApp;
      actionFlags: typeof actionFlags;
      longPendingAction: typeof longPendingAction;
      mountNamedOperatorAction: typeof mountNamedOperatorAction;
    };
  }
}
window.approvals = { mountIdleSession, mountApp, actionFlags, longPendingAction, mountNamedOperatorAction };
