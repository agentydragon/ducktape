import {
  ageOutage,
  mountApp,
  mountSession,
  mountNotificationStatus,
  publish,
  setFlag,
  setThreadArchived,
} from "./visual_app";
import { setRequiredEnvironment } from "./dispatcher_inventory_fixtures";
import { DELETED_SANDBOX_THREAD } from "./thread_ids";
import { setRetainedMailbox } from "../notifications/testing/notification_fixtures";

export interface NotificationControls {
  ageOutage: typeof ageOutage;
  mountApp: typeof mountApp;
  mountSession: typeof mountSession;
  mountNotificationStatus: typeof mountNotificationStatus;
  publish: typeof publish;
  setFlag: typeof setFlag;
  setThreadArchived: typeof setThreadArchived;
  setRequiredEnvironment: typeof setRequiredEnvironment;
  setRetainedMailbox: typeof setRetainedMailbox;
  deletedThread: string;
}

const notificationControls: NotificationControls = {
  ageOutage,
  mountApp,
  mountSession,
  mountNotificationStatus,
  publish,
  setFlag,
  setThreadArchived,
  setRequiredEnvironment,
  setRetainedMailbox,
  deletedThread: DELETED_SANDBOX_THREAD,
};
Object.assign(window, { notificationControls });
