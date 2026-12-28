import { ageOutage, mountSession, setHistoryState } from "./visual_app";
import { dispatchWorkset } from "./dispatch_fixtures";

export interface HistoryControls {
  mountSession: typeof mountSession;
  ageOutage: typeof ageOutage;
  setState: typeof setHistoryState;
  dispatchWorkset: typeof dispatchWorkset;
}

const historyControls: HistoryControls = { mountSession, ageOutage, setState: setHistoryState, dispatchWorkset };
Object.assign(window, { historyControls });
