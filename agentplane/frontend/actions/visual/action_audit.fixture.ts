import { mountApp, setFlag, ageOutage, showActionPreview } from "../../testing/visual_app";
import { hiddenCodepoints } from "../testing/action_fixtures";

declare global {
  interface Window {
    audit: {
      mountApp: typeof mountApp;
      setFlag: typeof setFlag;
      ageOutage: typeof ageOutage;
      showActionPreview: typeof showActionPreview;
      hiddenCodepoints: typeof hiddenCodepoints;
    };
  }
}
window.audit = { mountApp, setFlag, ageOutage, showActionPreview, hiddenCodepoints };
