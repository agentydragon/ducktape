import { mountApp, setFlag, ageOutage } from "../../testing/visual_app";

declare global {
  interface Window {
    volumes: { mountApp: typeof mountApp; setFlag: typeof setFlag; ageOutage: typeof ageOutage };
  }
}
window.volumes = { mountApp, setFlag, ageOutage };
