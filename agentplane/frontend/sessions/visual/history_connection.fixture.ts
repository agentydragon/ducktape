import "@mantine/core/styles.css";

import { registerRoutes } from "../../testing/fetch_mock";
import { ageOutage } from "../../testing/outage";
import { setHistoryState as setState } from "../testing/session_history_routes";
import { mountSession, sessionScreenRoutes } from "../testing/session_screen";
import { dispatchWorkset } from "./dispatch_workset";

registerRoutes(...sessionScreenRoutes);

declare global {
  interface Window {
    historyControls: {
      ageOutage: typeof ageOutage;
      mountSession: typeof mountSession;
      setState: typeof setState;
      dispatchWorkset: typeof dispatchWorkset;
    };
  }
}
window.historyControls = { ageOutage, mountSession, setState, dispatchWorkset };
