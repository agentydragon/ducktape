import { failedTurn } from "../testing/failed_turn";
import { addProvisioningEnvironment } from "../../environments/testing/environment_inventory";
import { IDLE_SESSION, DELETED_ENVIRONMENT_SESSION, SUSPENDED_SESSION } from "../testing/session_ids";
import { mountApp, setFlag, ageOutage } from "../../testing/visual_app";

declare global {
  interface Window {
    inventory: {
      failedTurn: typeof failedTurn;
      addProvisioningEnvironment: typeof addProvisioningEnvironment;
      IDLE_SESSION: typeof IDLE_SESSION;
      DELETED_ENVIRONMENT_SESSION: typeof DELETED_ENVIRONMENT_SESSION;
      SUSPENDED_SESSION: typeof SUSPENDED_SESSION;
      mountApp: typeof mountApp;
      setFlag: typeof setFlag;
      ageOutage: typeof ageOutage;
    };
  }
}
window.inventory = {
  failedTurn,
  addProvisioningEnvironment,
  IDLE_SESSION,
  DELETED_ENVIRONMENT_SESSION,
  SUSPENDED_SESSION,
  mountApp,
  setFlag,
  ageOutage,
};
