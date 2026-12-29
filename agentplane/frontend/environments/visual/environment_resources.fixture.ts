import { asVmEnvironment, setRunningEnvironmentConditions } from "../../testing/environment_fixtures";
import { mountApp, setFlag, ageOutage } from "../../testing/visual_app";

declare global {
  interface Window {
    resourcesControls: {
      asVmEnvironment: typeof asVmEnvironment;
      setRunningEnvironmentConditions: typeof setRunningEnvironmentConditions;
      mountApp: typeof mountApp;
      setFlag: typeof setFlag;
      ageOutage: typeof ageOutage;
    };
  }
}
window.resourcesControls = { asVmEnvironment, setRunningEnvironmentConditions, mountApp, setFlag, ageOutage };
