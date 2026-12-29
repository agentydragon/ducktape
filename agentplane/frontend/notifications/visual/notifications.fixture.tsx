import { publishFlag, ageOutage, mountApp, mountSession, setFlag } from "../../testing/visual_app";
import { requiredSession, sessionById } from "../../sessions/testing/session_fixtures";
import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { publishStreams } from "../../testing/network";
import { NotificationStatus } from "../notification_status";
import { mount } from "../../testing/mount";
import { setRequiredEnvironment } from "../../testing/dispatcher_inventory_fixtures";
import { DELETED_ENVIRONMENT_SESSION as deletedThread } from "../../sessions/testing/session_ids";
import { setRetainedMailbox } from "../testing/notification_fixtures";

function publish(flag: "notificationExtraEntry" | "pushBrowserAdded"): void {
  publishFlag(flag);
}

function setSessionArchived(sessionId: string, archived: boolean): void {
  const session = requiredSession(sessionId);
  session.metadata.archived = archived;
  publishStreams(SessionDispatcherService.method.watchSessions);
}

function mountNotificationStatus(sessionId: string, deleted: boolean): void {
  const environment = sessionById(sessionId)?.summary.environmentName;
  if (environment === undefined) throw new Error(`Missing Environment for Thread ${sessionId}`);
  mount(
    <NotificationStatus
      environment={environment}
      sessionIds={[sessionId]}
      deletedEnvironmentSessionIds={deleted ? [sessionId] : []}
      opened
      onClose={() => undefined}
    />
  );
}

declare global {
  interface Window {
    notificationControls: {
      publish: typeof publish;
      setSessionArchived: typeof setSessionArchived;
      mountNotificationStatus: typeof mountNotificationStatus;
      ageOutage: typeof ageOutage;
      mountApp: typeof mountApp;
      mountSession: typeof mountSession;
      setFlag: typeof setFlag;
      setRequiredEnvironment: typeof setRequiredEnvironment;
      deletedThread: typeof deletedThread;
      setRetainedMailbox: typeof setRetainedMailbox;
    };
  }
}
window.notificationControls = {
  publish,
  setSessionArchived,
  mountNotificationStatus,
  ageOutage,
  mountApp,
  mountSession,
  setFlag,
  setRequiredEnvironment,
  deletedThread,
  setRetainedMailbox,
};
