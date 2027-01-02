import { ThreadIndex } from "../threads/index";
import { ThreadIndexProvider } from "../threads/index_provider";
import { ActionRenderingChunk, ActionRenderingContext } from "../actions/rendering/dispatch";
import { ActionIcon, Modal } from "@mantine/core";
import { QueryClientProvider } from "@tanstack/react-query";
import { EnvironmentLink, SessionLink } from "../references/links";
import { ReferenceDirectoryProvider } from "../references/directory";
import { environmentPath, identityPath } from "../references/paths";
import { IconMenu2 } from "../ui/icons";
import { type JSX, Suspense, useCallback, useEffect, useMemo, useState } from "react";
import { HashRouter, Route, Routes, useLocation, useMatch, useNavigate, useParams } from "react-router";

import { ActionsPage } from "../actions/page";
import { ActionRequestsProvider } from "../actions/requests";
import { ActionsAttentionBar } from "../actions/sidebar";
import { Home } from "../sessions/home";
import { SessionStatus_RequiredEnvironment } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { NotificationStatus } from "../notifications/notification_status";
import { OpenInbox } from "../notifications/session_notices";
import { useRequiredSessionsLive, RoutedSessionsLiveProvider } from "../sessions/live";
import { EnvironmentsLiveProvider } from "../environments/live";
import { sessionEnvironmentUid } from "../sessions/placement";
import type { SettingsTab } from "../settings/dialog";
import { Sidebar } from "./sidebar";
import { useOffScreenChanges } from "../transport/change_views";
import { ConnectionIndicator } from "./connection_indicator";
import { ThreadInventoryProvider } from "../threads/inventory";
import { OperatorThreadStatesProvider } from "../threads/operator_thread_states";
import { DraftPresenceProvider } from "../composer/draft_presence";
import { SessionHistorySyncContext, type SessionHistorySync } from "../sessions/history/sync_context";
import { createAppQueryClient } from "../transport/query";
import { TopbarContext, type TopbarSlots } from "./topbar";
import { NewVersionNotice } from "./new_version";
import { appDocumentTitle } from "./tab_metadata";
import { lazyChunk, lazyScreen, ScreenBoundary } from "./lazy_screen";
import { SuspensePlaceholder } from "../ui/placeholder";
import "./shell.css";

// Every screen but Home comes in its own chunk: Home needs little that the sidebar does not.
const ActionHistory = lazyScreen("Action history page", async () => (await import("../actions/history")).ActionHistory);
const ActionRequestDetail = lazyScreen(
  "Action page",
  async () => (await import("../actions/detail")).ActionRequestDetail
);
const ThreadRoute = lazyScreen("authored thread page", async () => (await import("../threads/messenger")).ThreadRoute);
const ConnectionConsent = lazyScreen(
  "consent page",
  async () => (await import("../connections/consent")).ConnectionConsent
);
const DockView = lazyScreen("dockable workspace", async () => (await import("./dock")).DockView);
const IdentityList = lazyScreen("Identities page", async () => (await import("../identities/list")).IdentityList);
const IdentityPage = lazyScreen(
  "Identity page",
  async () => (await import("../identities/identity_page")).IdentityPage
);
const EnvironmentList = lazyScreen(
  "Environments page",
  async () => (await import("../environments/list")).EnvironmentList
);
const EnvironmentRoute = lazyScreen(
  "Environment page",
  async () => (await import("../environments/environment_page")).EnvironmentRoute
);
// A dialog: until its chunk arrives, nothing opens.
const Settings = lazyChunk(async () => (await import("../settings/dialog")).Settings);

/** The Settings dialog while its code loads: the same frame, its content a placeholder. */
function SettingsPlaceholder({ opened, onClose }: { opened: boolean; onClose: () => void }): JSX.Element {
  return (
    <Modal opened={opened} onClose={onClose} title="Settings" size="xl">
      <SuspensePlaceholder waitingFor="Settings" shape="lines" count={4} />
    </Modal>
  );
}
const SystemStatus = lazyScreen("System page", async () => (await import("../system/system")).SystemStatus);
const NewSessionPage = lazyScreen(
  "New Session page",
  async () => (await import("../sessions/new_session_page")).NewSessionPage
);
const SessionPage = lazyScreen("session page", async () => (await import("../sessions/page")).SessionPage);
const VolumesPage = lazyScreen("Volumes page", async () => (await import("../environments/volumes")).VolumesPage);

// Most of what Action views weigh, so the first load leaves them out; one with no Action to show never fetches them.
const APP_ACTION_RENDERING = new ActionRenderingChunk(
  async () => (await import("../actions/rendering/index")).appActionRendering
);

function required(value: string | undefined, name: string): string {
  if (value === undefined) throw new Error(`route parameter ${name} is missing`);
  return value;
}

function EnvironmentListRoute(): JSX.Element {
  const navigate = useNavigate();
  return <EnvironmentList onOpen={(name) => void navigate(environmentPath(name))} />;
}

function IdentityListRoute(): JSX.Element {
  const navigate = useNavigate();
  return <IdentityList onOpen={(name) => void navigate(identityPath(name))} />;
}

function IdentityRoute(): JSX.Element {
  const name = required(useParams().name, "name");
  const navigate = useNavigate();
  return (
    <IdentityPage
      key={name}
      name={name}
      onBack={() => void navigate("/identities")}
      onDeleted={() => void navigate("/identities")}
    />
  );
}

function ConsentRoute(): JSX.Element {
  const handle = required(useParams().handle, "handle");
  return <ConnectionConsent key={handle} handle={handle} />;
}

function ActionRequestRoute(): JSX.Element {
  return <ActionRequestDetail requestId={required(useParams().requestId, "requestId")} />;
}

function SessionRoute({ settingsOpen }: { settingsOpen: boolean }): JSX.Element {
  const sessionId = required(useParams().sessionId, "sessionId");
  return <SessionPage key={sessionId} sessionId={sessionId} settingsOpen={settingsOpen} />;
}

// Matches sidebar.css's phone breakpoint (max-width: 560px) from the other side.
const DESKTOP_SIDEBAR_QUERY = "(min-width: 561px)";

function AppRoutes(): JSX.Element {
  const location = useLocation();
  const sessionRoute = useMatch("/sessions/:sessionId");
  const creatingSession = sessionRoute?.params.sessionId === "new";
  const actionsRoute = useMatch("/actions/*");
  const dockRoute = useMatch("/dock");
  // Not legacy-path compatibility: the MCP-linkage OAuth callback (agentplane/app/internal/httpapi/operator/routes.go)
  // redirects the browser here on completion, and it needs to land showing the result rather than the Environments list.
  const [settingsTab, setSettingsTab] = useState<SettingsTab | null>(() =>
    location.pathname === "/mcp-servers" ? "mcp-servers" : null
  );
  // Settings stays mounted once opened, so that closing it can animate.
  const [settingsLoaded, setSettingsLoaded] = useState(settingsTab !== null);
  if (settingsTab !== null && !settingsLoaded) setSettingsLoaded(true);
  const routeTitle =
    settingsTab !== null
      ? appDocumentTitle(location.pathname, true)
      : sessionRoute === null
        ? appDocumentTitle(location.pathname, false)
        : null;
  useEffect(() => {
    if (routeTitle !== null) document.title = routeTitle;
  }, [routeTitle]);
  // Open by default at desktop width, closed at phone width; the CSS media query then decides
  // whether "closed" means a collapsed-to-nothing column or a fully hidden overlay. Crossing the
  // breakpoint resets to that side's default -- an "open" docked column left over from a resize
  // would otherwise render, at phone width, as a full-screen overlay intercepting the whole page.
  const [sidebarOpen, setSidebarOpen] = useState(() => window.matchMedia(DESKTOP_SIDEBAR_QUERY).matches);
  useEffect(() => {
    const query = window.matchMedia(DESKTOP_SIDEBAR_QUERY);
    const onChange = (event: MediaQueryListEvent): void => setSidebarOpen(event.matches);
    query.addEventListener("change", onChange);
    return () => query.removeEventListener("change", onChange);
  }, []);
  const [titleNode, setTitleNode] = useState<HTMLDivElement | null>(null);
  const [actionsNode, setActionsNode] = useState<HTMLDivElement | null>(null);
  // Stable identities so React attaches each ref once instead of on every render.
  const titleRef = useCallback((node: HTMLDivElement | null) => setTitleNode(node), []);
  const actionsRef = useCallback((node: HTMLDivElement | null) => setActionsNode(node), []);
  const topbarSlots = useMemo<TopbarSlots>(
    () => ({ title: titleNode, actions: actionsNode }),
    [titleNode, actionsNode]
  );
  const threadRoute = useMatch("/threads/:threadId");
  const fullBleed = (sessionRoute !== null && !creatingSession) || threadRoute !== null || dockRoute !== null;
  const routes = (
    <Routes>
      <Route path="/" element={<Home />} />
      <Route path="/sessions" element={<Home />} />
      <Route path="/volumes" element={<VolumesPage />} />
      <Route path="/environments" element={<EnvironmentListRoute />} />
      <Route path="/system" element={<SystemStatus />} />
      <Route path="/identities" element={<IdentityListRoute />} />
      <Route path="/identities/:name" element={<IdentityRoute />} />
      <Route path="/dock" element={<DockView onOpenSettings={() => setSettingsTab("oauth-clients")} />} />
      <Route path="/actions" element={<ActionsPage history={<ActionHistory />} />} />
      <Route path="/actions/:requestId" element={<ActionRequestRoute />} />
      <Route path="/connection-enrollments/:handle" element={<ConsentRoute />} />
      <Route path="/environments/:name" element={<EnvironmentRoute />} />
      <Route path="/threads" element={<ThreadIndex />} />
      <Route path="/threads/:threadId" element={<ThreadRoute />} />
      <Route path="/sessions/new" element={<NewSessionPage />} />
      <Route path="/sessions/:sessionId" element={<SessionRoute settingsOpen={settingsTab !== null} />} />
      <Route path="*" element={<Home />} />
    </Routes>
  );
  return (
    <TopbarContext.Provider value={topbarSlots}>
      <ActionRequestsProvider>
        <div className="agentplane-shell">
          {dockRoute === null && (
            <Sidebar
              settingsOpen={settingsTab !== null}
              onOpenSettings={() => setSettingsTab("oauth-clients")}
              open={sidebarOpen}
              onClose={() => setSidebarOpen(false)}
            />
          )}
          <div className={`agentplane-shell-main${fullBleed ? " agentplane-shell-fullbleed" : ""}`}>
            <div className="agentplane-topbar">
              {dockRoute === null && (
                <ActionIcon
                  variant="subtle"
                  aria-label="Toggle navigation"
                  onClick={() => setSidebarOpen((open) => !open)}
                >
                  <IconMenu2 />
                </ActionIcon>
              )}
              <div className="agentplane-topbar-title" ref={titleRef} />
              <div className="agentplane-topbar-trailing">
                <TopbarSpinner />
                <div className="agentplane-topbar-actions" ref={actionsRef} />
              </div>
            </div>
            <NewVersionNotice />
            {/* The sidebar carries the queue while it is open, the Actions pages are the queue, and
                the dock shows it itself unless an Actions pane is open. */}
            <ActionsAttentionBar visible={!sidebarOpen && actionsRoute === null && dockRoute === null} />
            <div
              className={`agentplane-shell-main-content${fullBleed ? " agentplane-shell-fullbleed" : ""}${dockRoute !== null ? " agentplane-shell-dock" : ""}`}
            >
              <ScreenBoundary path={location.pathname}>
                {routes}
                {settingsLoaded && (
                  // A portal: its place here only puts its load failure in the content area.
                  <Suspense
                    fallback={
                      <SettingsPlaceholder opened={settingsTab !== null} onClose={() => setSettingsTab(null)} />
                    }
                  >
                    <Settings
                      opened={settingsTab !== null}
                      tab={settingsTab ?? "oauth-clients"}
                      onTabChange={setSettingsTab}
                      onClose={() => setSettingsTab(null)}
                    />
                  </Suspense>
                )}
              </ScreenBoundary>
            </div>
          </div>
        </div>
      </ActionRequestsProvider>
    </TopbarContext.Provider>
  );
}

/** The topbar's spinner, on its own so that the ages it shows re-render only it. */
function TopbarSpinner(): JSX.Element | null {
  return <ConnectionIndicator changes={useOffScreenChanges()} />;
}

// Keep the drawer open even when the Session acknowledges the last entry and its badge disappears.
function SessionInbox({ sessionId, onClose }: { sessionId: string; onClose: () => void }): JSX.Element {
  const thread = useRequiredSessionsLive().snapshot?.sessionItems.find((t) => t.metadata.sessionId === sessionId);
  const deleted = thread?.session?.status?.requiredEnvironment === SessionStatus_RequiredEnvironment.DELETED;
  const uid = thread?.session ? sessionEnvironmentUid(thread.session) : thread?.summary.environmentUid;
  return (
    <NotificationStatus
      environment={uid ? <EnvironmentLink uid={uid} /> : <SessionLink id={sessionId} />}
      sessionIds={[sessionId]}
      deletedEnvironmentSessionIds={deleted ? [sessionId] : []}
      opened
      onClose={onClose}
    />
  );
}

/** The app, keeping threads in sync with `sessionHistorySync`. */
export default function App({ sessionHistorySync }: { sessionHistorySync: SessionHistorySync }): JSX.Element {
  const [inbox, setInbox] = useState<string>();
  // The app's one QueryClient: its mutation cache holds every change in flight, whichever screen started it.
  const [queryClient] = useState(createAppQueryClient);
  return (
    <QueryClientProvider client={queryClient}>
      <ActionRenderingContext.Provider value={APP_ACTION_RENDERING}>
        <SessionHistorySyncContext.Provider value={sessionHistorySync}>
          {/* Hash routing: the API serves the bundle at "/" only, so no path has to reach the server. */}
          <HashRouter>
            <EnvironmentsLiveProvider>
              <RoutedSessionsLiveProvider>
                <ReferenceDirectoryProvider>
                  <DraftPresenceProvider>
                    <OperatorThreadStatesProvider>
                      <ThreadInventoryProvider>
                        <ThreadIndexProvider>
                          <OpenInbox.Provider value={setInbox}>
                            <AppRoutes />
                            {inbox && <SessionInbox sessionId={inbox} onClose={() => setInbox(undefined)} />}
                          </OpenInbox.Provider>
                        </ThreadIndexProvider>
                      </ThreadInventoryProvider>
                    </OperatorThreadStatesProvider>
                  </DraftPresenceProvider>
                </ReferenceDirectoryProvider>
              </RoutedSessionsLiveProvider>
            </EnvironmentsLiveProvider>
          </HashRouter>
        </SessionHistorySyncContext.Provider>
      </ActionRenderingContext.Provider>
    </QueryClientProvider>
  );
}
