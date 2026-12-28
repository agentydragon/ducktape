import { ageOutage, mountSession, pendingCommands, rememberPendingInput, setFlag, threadState } from "./visual_app";
import {
  dispatchWorkset,
  rememberDispatch,
  rememberShortRefusedWake,
  rememberFailedAndUnknownDispatches,
  savedDeliveryIssueOutsideWorkset,
  outstandingCommandConversation,
} from "./dispatch_fixtures";
import { enableSuspendedSandboxWakeOnMessage } from "./environment_fixtures";
import { RUNNING_THREAD, SUSPENDED_THREAD } from "./thread_ids";
import { commandProgressRows } from "./thread_rows";

export interface DeliveryControls {
  mountSession: typeof mountSession;
  ageOutage: typeof ageOutage;
  dispatchWorkset: typeof dispatchWorkset;
  pendingCommands: typeof pendingCommands;
  rememberPendingInput: typeof rememberPendingInput;
  rememberDispatch(suspended?: boolean): Promise<void>;
  enableSuspendedSandboxWakeOnMessage: typeof enableSuspendedSandboxWakeOnMessage;
  rememberShortRefusedWake: typeof rememberShortRefusedWake;
  rememberFailedAndUnknownDispatches: typeof rememberFailedAndUnknownDispatches;
  savedDeliveryIssueOutsideWorkset: typeof savedDeliveryIssueOutsideWorkset;
  outstandingCommandConversation(): ReturnType<typeof outstandingCommandConversation>;
  setWatchUnavailable(on: boolean): void;
  commandProgress(): void;
}
const deliveryControls: DeliveryControls = {
  mountSession,
  ageOutage,
  dispatchWorkset,
  pendingCommands,
  rememberPendingInput,
  rememberDispatch: (suspended = false) => rememberDispatch(suspended ? SUSPENDED_THREAD : RUNNING_THREAD),
  enableSuspendedSandboxWakeOnMessage,
  rememberShortRefusedWake,
  rememberFailedAndUnknownDispatches,
  savedDeliveryIssueOutsideWorkset,
  outstandingCommandConversation: () => outstandingCommandConversation(threadState),
  setWatchUnavailable: (on) => setFlag("dispatchWatchUnavailable", on),
  commandProgress() {
    threadState.threadEntityRows = commandProgressRows;
  },
};
Object.assign(window, { deliveryControls });
