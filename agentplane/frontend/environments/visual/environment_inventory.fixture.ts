import { addSuspendedEnvironments } from "../testing/environment_inventory";
import { mountApp, setFlag, ageOutage } from "../../testing/visual_app";

declare global {
  interface Window {
    environments: {
      addSuspendedEnvironments: typeof addSuspendedEnvironments;
      mountApp: typeof mountApp;
      setFlag: typeof setFlag;
      ageOutage: typeof ageOutage;
    };
  }
}
window.environments = { addSuspendedEnvironments, mountApp, setFlag, ageOutage };
