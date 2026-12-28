import { requiredThread, threadById } from "./threads";
import { SessionDispatcherService } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { publishStreams } from "./network";
import { NotificationStatus } from "../notifications/notification_status";
import { mount } from "./mount";

import { publishFlag } from "./visual_app";

export { ageOutage, mountApp, mountSession, setFlag } from "./visual_app";
export { setRequiredEnvironment } from "./dispatcher_inventory_fixtures";
export { DELETED_SANDBOX_THREAD as deletedThread } from "./thread_ids";
export { setRetainedMailbox } from "../notifications/testing/notification_fixtures";
export function publish(flag: "notificationExtraEntry" | "pushBrowserAdded"): void {
  publishFlag(flag);
}

export function setThreadArchived(threadId: string, archived: boolean): void {
  const thread = requiredThread(threadId);
  thread.metadata.archived = archived;
  publishStreams(SessionDispatcherService.method.watchSessions);
}

export function mountNotificationStatus(threadId: string, deleted: boolean): void {
  const sandbox = threadById(threadId)?.summary.environmentName;
  if (sandbox === undefined) throw new Error(`Missing Environment for Thread ${threadId}`);
  mount(
    <NotificationStatus
      sandbox={sandbox}
      sessionIds={[threadId]}
      deletedEnvironmentSessionIds={deleted ? [threadId] : []}
      opened
      onClose={() => undefined}
    />
  );
}
