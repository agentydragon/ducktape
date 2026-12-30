import { setHistoricalSession } from "../../testing/dispatcher_inventory_fixtures";
import { IDLE_SESSION, DELETED_ENVIRONMENT_SESSION } from "../testing/session_ids";
import { ageOutage } from "../../testing/outage";
import { mountApp } from "../../testing/visual_app";

declare global {
  interface Window {
    archiveControls: {
      setHistoricalSession: typeof setHistoricalSession;
      IDLE_SESSION: typeof IDLE_SESSION;
      DELETED_ENVIRONMENT_SESSION: typeof DELETED_ENVIRONMENT_SESSION;
      ageOutage: typeof ageOutage;
      mountApp: typeof mountApp;
    };
  }
}
window.archiveControls = { setHistoricalSession, IDLE_SESSION, DELETED_ENVIRONMENT_SESSION, ageOutage, mountApp };
