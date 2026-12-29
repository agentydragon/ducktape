import { mountApp, ageOutage, setFlag } from "../../testing/visual_app";
import { setEnvironmentIdentity } from "../client";
import { bindEnvironmentIdentity } from "../../testing/environment_fixtures";

declare global {
  interface Window {
    identityControls: {
      mountApp: typeof mountApp;
      ageOutage: typeof ageOutage;
      setFlag: typeof setFlag;
      setEnvironmentIdentity: typeof setEnvironmentIdentity;
      bindEnvironmentIdentity: typeof bindEnvironmentIdentity;
    };
  }
}
window.identityControls = { mountApp, ageOutage, setFlag, setEnvironmentIdentity, bindEnvironmentIdentity };
