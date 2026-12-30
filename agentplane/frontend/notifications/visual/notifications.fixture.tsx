import "@mantine/core/styles.css";

import { Routes } from "react-router";

import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { PushSettings } from "../../actions/push/settings";
import { addPushBrowser, pushRoutes } from "../../actions/testing/push_routes";
import { credentialRoutes } from "../../connections/testing/connection_fixtures";
import { environmentByUid } from "../../environments/testing/environment_inventory";
import { environmentScreens } from "../../environments/testing/environment_screens";
import { launchRoutes } from "../../environments/testing/launch_routes";
import { volumeRoutes } from "../../environments/testing/volume_routes";
import { requiredSession, sessionById } from "../../sessions/testing/session_fixtures";
import { DELETED_ENVIRONMENT_SESSION as deletedThread } from "../../sessions/testing/session_ids";
import { mountSession, mountSessionScreen, sessionScreenRoutes } from "../../sessions/testing/session_screen";
import { setRequiredEnvironment } from "../../testing/dispatcher_inventory_fixtures";
import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { mount } from "../../testing/mount";
import { publishStreams } from "../../testing/network";
import { mountPage, mountSettingsTab } from "../../testing/page_frame";
import { NotificationStatus } from "../notification_status";
import { addNotificationEntry, setRetainedMailbox } from "../testing/notification_fixtures";

registerRoutes(...sessionScreenRoutes, ...credentialRoutes, ...launchRoutes, ...volumeRoutes, ...pushRoutes);

function setSessionArchived(sessionId: string, archived: boolean): void {
  const session = requiredSession(sessionId);
  session.metadata.archived = archived;
  publishStreams(SessionDispatcherService.method.watchSessions);
}

function mountNotificationStatus(sessionId: string, deleted: boolean): void {
  const session = sessionById(sessionId);
  if (session === undefined) throw new Error(`Missing Session fixture ${sessionId}`);
  // As in the app: the live Environment's name, else its short UID.
  const uid = session.summary.environmentUid;
  mount(
    <NotificationStatus
      environment={(uid && environmentByUid(uid)?.name) || uid?.slice(0, 8) || sessionId}
      sessionIds={[sessionId]}
      deletedEnvironmentSessionIds={deleted ? [sessionId] : []}
      opened
      onClose={() => undefined}
    />
  );
}

function mountPushSettings(): void {
  mountSettingsTab(<PushSettings />);
}

function mountEnvironment(name: string): void {
  mountPage(
    `/environments/${name}`,
    <LiveProviders>
      <Routes>{environmentScreens}</Routes>
    </LiveProviders>
  );
}

declare global {
  interface Window {
    notificationControls: {
      addNotificationEntry: typeof addNotificationEntry;
      addPushBrowser: typeof addPushBrowser;
      setSessionArchived: typeof setSessionArchived;
      mountNotificationStatus: typeof mountNotificationStatus;
      mountPushSettings: typeof mountPushSettings;
      mountEnvironment: typeof mountEnvironment;
      mountSessionScreen: typeof mountSessionScreen;
      mountSession: typeof mountSession;
      setRequiredEnvironment: typeof setRequiredEnvironment;
      deletedThread: typeof deletedThread;
      setRetainedMailbox: typeof setRetainedMailbox;
    };
  }
}
window.notificationControls = {
  addNotificationEntry,
  addPushBrowser,
  setSessionArchived,
  mountNotificationStatus,
  mountPushSettings,
  mountEnvironment,
  mountSessionScreen,
  mountSession,
  setRequiredEnvironment,
  deletedThread,
  setRetainedMailbox,
};
