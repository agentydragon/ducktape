import { mountApp, ageOutage, setFlag } from "../../testing/visual_app";
import { setEnvironmentIdentity } from "../client";
import { bindEnvironmentIdentity } from "../../testing/environment_fixtures";
import { addIdentity } from "../../identities/testing/identities";

declare global {
  interface Window {
    identityControls: {
      mountApp: typeof mountApp;
      ageOutage: typeof ageOutage;
      setFlag: typeof setFlag;
      setEnvironmentIdentity: typeof setEnvironmentIdentity;
      bindEnvironmentIdentity: typeof bindEnvironmentIdentity;
      addIdentity: typeof addIdentity;
    };
  }
}
window.identityControls = {
  mountApp,
  ageOutage,
  setFlag,
  setEnvironmentIdentity,
  bindEnvironmentIdentity,
  addIdentity,
};
