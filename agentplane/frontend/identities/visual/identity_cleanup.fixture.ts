import { addDispatcherSession } from "../../testing/dispatcher_inventory_fixtures";
import { mountApp } from "../../testing/visual_app";
import { bindEnvironmentIdentity } from "../../testing/environment_fixtures";

declare global {
  interface Window {
    cleanup: {
      addDispatcherSession: typeof addDispatcherSession;
      mountApp: typeof mountApp;
      bindEnvironmentIdentity: typeof bindEnvironmentIdentity;
    };
  }
}
window.cleanup = { addDispatcherSession, mountApp, bindEnvironmentIdentity };
