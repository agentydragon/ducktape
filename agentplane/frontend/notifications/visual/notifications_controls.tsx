import { publishFlag } from "../../testing/visual_app";
import { requiredSession, sessionById } from "../../sessions/testing/session_fixtures";
import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { publishStreams } from "../../testing/network";
import { NotificationStatus } from "../notification_status";
import { mount } from "../../testing/mount";

export { ageOutage, mountApp, mountSession, setFlag } from "../../testing/visual_app";
export { setRequiredEnvironment } from "../../testing/dispatcher_inventory_fixtures";
export { DELETED_ENVIRONMENT_SESSION as deletedThread } from "../../sessions/testing/session_ids";
export { setRetainedMailbox } from "../testing/notification_fixtures";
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
