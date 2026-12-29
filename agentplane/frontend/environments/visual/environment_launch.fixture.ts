import { addSuspendedEnvironments } from "../testing/environment_inventory";
import { IDLE_SESSION } from "../../sessions/testing/session_ids";
import { queueCreateResponse, projectQueuedSession } from "../../testing/dispatcher_inventory_fixtures";
import { mountApp, setFlag } from "../../testing/visual_app";

declare global {
  interface Window {
    launch: {
      addSuspendedEnvironments: typeof addSuspendedEnvironments;
      IDLE_SESSION: typeof IDLE_SESSION;
      queueCreateResponse: typeof queueCreateResponse;
      projectQueuedSession: typeof projectQueuedSession;
      mountApp: typeof mountApp;
      setFlag: typeof setFlag;
    };
  }
}
window.launch = {
  addSuspendedEnvironments,
  IDLE_SESSION,
  queueCreateResponse,
  projectQueuedSession,
  mountApp,
  setFlag,
};
