import { notificationFlags } from "../../notifications/testing/notification_fixtures";
import "../../sessions/testing/switch_probe";
import { projectQueuedSession, queueCreateResponse } from "../../testing/dispatcher_inventory_fixtures";
import { ageOutage } from "../../testing/outage";
import { shortSessionSwitchHistory } from "../../testing/session_scenes";
import { mountApp } from "../../testing/visual_app";
import { rememberRowHeight } from "../../../../util/frontend/transcript/history_sizes";

declare global {
  interface Window {
    startSwitchProbe(): () => Record<string, number>[];
    sidebarVisual: {
      mountApp: typeof mountApp;
      ageOutage: typeof ageOutage;
      notificationFlags: typeof notificationFlags;
      projectQueuedSession: typeof projectQueuedSession;
      queueCreateResponse: typeof queueCreateResponse;
      rememberRowHeight: typeof rememberRowHeight;
      shortSessionSwitchHistory: typeof shortSessionSwitchHistory;
    };
  }
}
window.sidebarVisual = {
  mountApp,
  ageOutage,
  notificationFlags,
  projectQueuedSession,
  queueCreateResponse,
  rememberRowHeight,
  shortSessionSwitchHistory,
};
