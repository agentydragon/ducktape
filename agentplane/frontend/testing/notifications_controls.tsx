import { publishFlag } from "./visual_app";
import { requiredSession, sessionById } from "./session_fixtures";
import { SessionDispatcherService } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { publishStreams } from "./network";
import { NotificationStatus } from "../notifications/notification_status";
import { mount } from "./mount";

export { ageOutage, mountApp, mountSession, setFlag } from "./visual_app";
export { setRequiredEnvironment } from "./dispatcher_inventory_fixtures";
export { DELETED_ENVIRONMENT_SESSION as deletedThread } from "./session_ids";
export { setRetainedMailbox } from "../notifications/testing/notification_fixtures";
export function publish(flag: "notificationExtraEntry" | "pushBrowserAdded"): void {
  publishFlag(flag);
}

export function setSessionArchived(sessionId: string, archived: boolean): void {
  const session = requiredSession(sessionId);
  session.metadata.archived = archived;
  publishStreams(SessionDispatcherService.method.watchSessions);
}

export function mountNotificationStatus(sessionId: string, deleted: boolean): void {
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
