import { appActionRendering } from "../actions/rendering/index";
import { ActionRenderingContext } from "../actions/rendering/dispatch";
import { ActionIcon, Stack, Text, Title } from "@mantine/core";
import { IconMenu2 } from "../ui/icons";
import { type JSX, useCallback, useEffect, useMemo, useState } from "react";
import { HashRouter, Route, Routes, useLocation, useMatch, useNavigate, useParams } from "react-router";

import { ActionRequestDetail } from "../actions/detail";
import { ActionHistory } from "../actions/history";
import { ActionRequests, ActionRequestsProvider } from "../actions/requests";
import { ActionsAttentionBar } from "../actions/sidebar";
import { ConnectionConsent } from "../connections/consent";
import { Home } from "../sessions/home";
import { IdentityList } from "../identities/list";
import { IdentityPage } from "../identities/identity_page";
import { SandboxPage } from "../sandboxes/sandbox_page";
import { RoutedThreadsLiveProvider } from "../sessions/live";
import { SandboxesLiveProvider } from "../sandboxes/live";
import { VolumesPage } from "../sandboxes/volumes";
import { SandboxList } from "../sandboxes/list";
import { AuthoredRoute, ThreadIndex } from "../sessions/authored";
import { pendingThread, threadPath } from "../sessions/authored_client";
import { ThreadPage } from "../sessions/page";
import { Settings, type SettingsTab } from "../settings/dialog";
import { Sidebar } from "./sidebar";
import { SystemStatus } from "../system/system";
import { ConnectionIndicator } from "../transport/stream_status";
import { threadSync } from "../sessions/electric/sync";
import { DraftPresenceProvider } from "../sessions/draft_presence";
import { ThreadSyncContext } from "../sessions/thread_sync";
import { TopbarContext, TopbarTitle, type TopbarSlots } from "./topbar";
import { NewVersionNotice } from "./new_version";
import { appDocumentTitle } from "./tab_metadata";
import "./shell.css";

// Hash routing: the API serves the bundle at "/" only, so no path has to reach the server.
function sandboxPath(name: string): string {
  return `/sandboxes/${encodeURIComponent(name)}`;
}

function required(value: string | undefined, name: string): string {
  if (value === undefined) throw new Error(`route parameter ${name} is missing`);
  return value;
}

function SandboxListRoute(): JSX.Element {
  const navigate = useNavigate();
  return <SandboxList onOpen={(name) => void navigate(sandboxPath(name))} />;
}

function IdentityListRoute(): JSX.Element {
  const navigate = useNavigate();
  return <IdentityList onOpen={(name) => void navigate(`/identities/${encodeURIComponent(name)}`)} />;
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

export function SandboxRoute(): JSX.Element {
  const name = required(useParams().name, "name");
  const navigate = useNavigate();
  return (
    <SandboxPage
      key={name}
      name={name}
      onBack={() => void navigate("/sandboxes")}
      onOpenThread={(threadId) => {
        const pending = sessionStorage.getItem(pendingThread(threadId));
        void navigate(pending ? threadPath(pending, threadId) : "/threads/" + encodeURIComponent(threadId));
      }}
    />
  );
}

function ActionsPage(): JSX.Element {
  return (
    <Stack>
      <TopbarTitle>
        <Title order={1} size="h4">
          Actions
        </Title>
      </TopbarTitle>
      <Text c="dimmed" size="sm">
        Review requests awaiting a decision, then browse their decision and execution history.
      </Text>
      <ActionRequests />
      <ActionHistory />
    </Stack>
  );
}

function ActionRequestRoute(): JSX.Element {
  return <ActionRequestDetail requestId={required(useParams().requestId, "requestId")} />;
}

function ThreadRoute({ settingsOpen }: { settingsOpen: boolean }): JSX.Element {
  const threadId = required(useParams().threadId, "threadId");
  return <ThreadPage key={threadId} threadId={threadId} settingsOpen={settingsOpen} />;
}

// Matches sidebar.css's phone breakpoint (max-width: 560px) from the other side.
const DESKTOP_SIDEBAR_QUERY = "(min-width: 561px)";

function AppRoutes(): JSX.Element {
  const location = useLocation();
  const threadRoute = useMatch("/threads/:threadId");
  const actionsRoute = useMatch("/actions/*");
  // Not legacy-path compatibility: the MCP-linkage OAuth callback (agentplane/app/internal/httpapi/operator/routes.go)
  // redirects the browser here on completion, and it needs to land showing the result rather than the Sandboxes list.
  const [settingsTab, setSettingsTab] = useState<SettingsTab | null>(() =>
    location.pathname === "/mcp-servers" ? "mcp-servers" : null
  );
  const routeTitle =
    settingsTab !== null
      ? appDocumentTitle(location.pathname, true)
      : threadRoute === null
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
  const authoredRoute = useMatch("/t/:id");
  const fullBleed = threadRoute !== null || authoredRoute !== null;
  const routes = (
    <Routes>
      <Route path="/" element={<Home />} />
      <Route path="/volumes" element={<VolumesPage />} />
      <Route path="/sandboxes" element={<SandboxListRoute />} />
      <Route path="/system" element={<SystemStatus />} />
      <Route path="/identities" element={<IdentityListRoute />} />
      <Route path="/identities/:name" element={<IdentityRoute />} />
      <Route path="/actions" element={<ActionsPage />} />
      <Route path="/actions/:requestId" element={<ActionRequestRoute />} />
      <Route path="/connection-enrollments/:handle" element={<ConsentRoute />} />
      <Route path="/sandboxes/:name" element={<SandboxRoute />} />
      <Route path="/t" element={<ThreadIndex />} />
      <Route path="/t/:id" element={<AuthoredRoute />} />
      <Route path="/threads/:threadId" element={<ThreadRoute settingsOpen={settingsTab !== null} />} />
      <Route path="*" element={<Home />} />
    </Routes>
  );
  return (
    <TopbarContext.Provider value={topbarSlots}>
      <ActionRequestsProvider>
        <div className="agentplane-shell">
          <Sidebar
            settingsOpen={settingsTab !== null}
            onOpenSettings={() => setSettingsTab("oauth-clients")}
            open={sidebarOpen}
            onClose={() => setSidebarOpen(false)}
          />
          <div className={`agentplane-shell-main${fullBleed ? " agentplane-shell-fullbleed" : ""}`}>
            <div className="agentplane-topbar">
              <ActionIcon
                variant="subtle"
                aria-label="Toggle navigation"
                onClick={() => setSidebarOpen((open) => !open)}
              >
                <IconMenu2 size={18} />
              </ActionIcon>
              <div className="agentplane-topbar-title" ref={titleRef} />
              <div className="agentplane-topbar-actions" ref={actionsRef} />
              <ConnectionIndicator />
            </div>
            <NewVersionNotice />
            {/* The sidebar carries the queue while it is open, and the Actions pages are the queue. */}
            <ActionsAttentionBar visible={!sidebarOpen && actionsRoute === null} />
            <div className={`agentplane-shell-main-content${fullBleed ? " agentplane-shell-fullbleed" : ""}`}>
              {routes}
            </div>
          </div>
          <Settings
            opened={settingsTab !== null}
            tab={settingsTab ?? "oauth-clients"}
            onTabChange={setSettingsTab}
            onClose={() => setSettingsTab(null)}
          />
        </div>
      </ActionRequestsProvider>
    </TopbarContext.Provider>
  );
}

export default function App(): JSX.Element {
  return (
    <ActionRenderingContext.Provider value={appActionRendering}>
      <ThreadSyncContext.Provider value={threadSync}>
        <HashRouter>
          <RoutedThreadsLiveProvider>
            <SandboxesLiveProvider>
              <DraftPresenceProvider>
                <AppRoutes />
              </DraftPresenceProvider>
            </SandboxesLiveProvider>
          </RoutedThreadsLiveProvider>
        </HashRouter>
      </ThreadSyncContext.Provider>
    </ActionRenderingContext.Provider>
  );
}
