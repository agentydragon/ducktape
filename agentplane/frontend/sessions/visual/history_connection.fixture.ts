import { ageOutage, mountSession, setHistoryState as setState } from "../../testing/visual_app";
import { dispatchWorkset } from "./dispatch_workset";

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
