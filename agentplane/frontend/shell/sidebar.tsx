/** The persistent left sidebar: the Thread and Session lists, the Actions queue, and the footer's page links. */
import { ActionIcon, Button, Modal, Stack, Tabs, Tooltip } from "@mantine/core";
import {
  EnvironmentIcon,
  IconHeartbeat,
  IconListCheck,
  IconMessages,
  IconPlus,
  IconSettings,
  IconX,
  IdentityIcon,
  SessionIcon,
  VolumeIcon,
} from "../ui/icons";
import { environmentPath } from "../references/paths";
import { type JSX, useEffect, useState } from "react";
import { useLocation, useMatch, useNavigate } from "react-router";

import { ActionsSidebarSection } from "../actions/sidebar";
import { HistoryRecorderTools } from "../../../util/frontend/transcript/history_recorder_tools";
import { ResizeHandle, usePaneSize } from "../../../util/frontend/resize_handle";
import "./sidebar.css";
import { EnvironmentActions } from "../environments/environment_menu";
import { environmentInventoryFresh, useRequiredEnvironmentsLive } from "../environments/live";
import { useFrontendConfig } from "../app_config/frontend_config";
import { useSessionInventory } from "../sessions/live";
import { ThreadIndex } from "../threads/index";
import { SessionList } from "../sessions/session_list";
import { sessionViewRecorder } from "../sessions/history/view_recorder";
import { IconCountBadge, IconWithBadges } from "../ui/icon_with_badges";

// Matches sidebar.css's own phone breakpoint.
const PHONE_QUERY = "(max-width: 560px)";

/** Whether the sidebar is currently rendering as the phone-width full-screen overlay rather than a
 * docked desktop column -- the two need different close-on-navigate behavior below. */
function usePhoneWidth(): boolean {
  const [phone, setPhone] = useState(() => window.matchMedia(PHONE_QUERY).matches);
  useEffect(() => {
    const query = window.matchMedia(PHONE_QUERY);
    const onChange = (event: MediaQueryListEvent): void => setPhone(event.matches);
    query.addEventListener("change", onChange);
    return () => query.removeEventListener("change", onChange);
  }, []);
  return phone;
}

type SidebarProps = {
  settingsOpen: boolean;
  onOpenSettings: () => void;
  /** A phone-width overlay, or a docked column on desktop. */
  open: boolean;
  onClose: () => void;
};

export function Sidebar({ settingsOpen, onOpenSettings, open, onClose }: SidebarProps): JSX.Element {
  const navigate = useNavigate();
  const location = useLocation();
  const pane = usePaneSize("agentplane-sidebar-width", 240, 180, 480);
  const phone = usePhoneWidth();
  const enabled = useFrontendConfig()?.authoredThreads === true;
  const [selected, setSelected] = useState<string | null>(null);
  const sessionRoute = useMatch("/sessions/*");
  const threadRoute = useMatch("/threads/*");
  useEffect(() => {
    if (sessionRoute) setSelected("sessions");
    if (threadRoute) setSelected("threads");
  }, [location.pathname, sessionRoute, threadRoute]);
  const showThreads = enabled && (selected ?? (sessionRoute ? "sessions" : "threads")) === "threads";
  const running = useSessionInventory()?.sessions?.filter((session) => {
    const activity = session.status?.activity?.kind;
    return (
      activity?.case === "observed" &&
      activity.value.sessionId === session.sessionId &&
      activity.value.host.case !== undefined &&
      activity.value.host.case === session.placement?.kind.case &&
      activity.value.activeTurnId
    );
  }).length;
  const environmentInventory = useRequiredEnvironmentsLive();
  const environments = environmentInventory.snapshot;
  const [picking, setPicking] = useState(false);
  const launchLabel = showThreads ? "New thread" : "New session";
  const actionsPage = useMatch("/actions");

  useEffect(() => {
    // Escape dismisses the phone-width overlay, the way it would any other full-screen modal.
    // At desktop width there's nothing modal to dismiss -- collapsing the persistent column would
    // just be a surprising side effect of a keypress unrelated to the sidebar.
    if (!open || !phone) return;
    function onKeyDown(event: KeyboardEvent): void {
      if (event.key === "Escape") onClose();
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, phone, onClose]);

  /** Every navigation out of the sidebar also closes it, but only at phone width, where it's a
   * full-screen overlay standing in the way of the page it just navigated to. At desktop width
   * this is a no-op: collapsing the persistent column on every click would undo the reader's own
   * choice to keep it open just because they used it. */
  function closeIfPhone(): void {
    if (phone) onClose();
  }

  function goTo(path: string): void {
    closeIfPhone();
    void navigate(path);
  }

  return (
    <nav className={`agentplane-sidebar${open ? " agentplane-sidebar-open" : ""}`} style={{ width: `${pane.size}px` }}>
      <ResizeHandle pane={pane} axis="x" className="agentplane-sidebar-resize-handle" aria-label="Resize sidebar" />
      <div className="agentplane-sidebar-header">
        {/* On phones this occupies the same position as the covered topbar toggle. */}
        <ActionIcon
          className="agentplane-sidebar-close"
          variant="subtle"
          aria-label="Close navigation"
          onClick={onClose}
        >
          <IconX />
        </ActionIcon>
        <Tooltip label={enabled ? launchLabel : "New session (via Environments)"} withArrow>
          <ActionIcon
            className="agentplane-sidebar-new"
            variant="light"
            aria-label={enabled ? launchLabel : "New session (via Environments)"}
            onClick={() => (enabled ? setPicking(true) : goTo("/environments"))}
          >
            <IconPlus />
          </ActionIcon>
        </Tooltip>
        {picking && (
          <Modal opened onClose={() => setPicking(false)} title={launchLabel + " · Choose an Environment"}>
            <Stack gap="xs">
              {environments?.map((environment) => (
                <EnvironmentActions<HTMLButtonElement>
                  key={environment.uid}
                  environment={environment}
                  fresh={environmentInventoryFresh(environmentInventory)}
                >
                  {(trigger) => (
                    <Button
                      {...trigger}
                      variant="light"
                      onClick={() => {
                        setPicking(false);
                        goTo(environmentPath(environment.name) + "?launch=" + (showThreads ? "thread" : "session"));
                      }}
                    >
                      {environment.name}
                    </Button>
                  )}
                </EnvironmentActions>
              ))}
              <Button
                variant="subtle"
                onClick={() => {
                  setPicking(false);
                  goTo("/environments");
                }}
              >
                Manage Environments
              </Button>
            </Stack>
          </Modal>
        )}
      </div>
      <div className="agentplane-sidebar-body">
        {enabled && (
          <Tabs
            value={showThreads ? "threads" : "sessions"}
            onChange={setSelected}
            className="agentplane-navigation-tabs"
          >
            <Tabs.List grow aria-label="Conversations and execution">
              <Tabs.Tab value="threads" title="Experimental">
                <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                  <IconMessages aria-hidden="true" />
                  Threads
                </span>
              </Tabs.Tab>
              <Tabs.Tab
                value="sessions"
                aria-label={running === undefined ? undefined : `Sessions · ${running} running`}
              >
                <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                  <IconWithBadges
                    lowerEnd={running !== undefined && <IconCountBadge count={running} title={`${running} running`} />}
                  >
                    <SessionIcon aria-hidden="true" />
                  </IconWithBadges>
                  Sessions
                </span>
              </Tabs.Tab>
            </Tabs.List>
            <Tabs.Panel value="threads">
              <ThreadIndex onNavigate={closeIfPhone} active={showThreads} />
            </Tabs.Panel>
            <Tabs.Panel value="sessions">
              <SessionList detailed={false} onNavigate={closeIfPhone} />
            </Tabs.Panel>
          </Tabs>
        )}
        {!enabled && <SessionList detailed={false} onNavigate={closeIfPhone} />}
        {/* The Actions page is the queue, so the section would only repeat it there. */}
        {actionsPage === null && <ActionsSidebarSection onNavigate={closeIfPhone} />}
      </div>
      <div className="agentplane-sidebar-footer">
        <div className="agentplane-sidebar-recorder">
          <HistoryRecorderTools
            recorder={sessionViewRecorder}
            label="Session view recorder"
            downloadPrefix="agentplane-session-view-recording"
            position="top-start"
          />
        </div>
        <Tooltip label="Environments" withArrow>
          <ActionIcon
            variant={location.pathname === "/environments" ? "light" : "subtle"}
            aria-label="Environments"
            onClick={() => goTo("/environments")}
          >
            <EnvironmentIcon />
          </ActionIcon>
        </Tooltip>
        <Tooltip label="Volumes" withArrow>
          <ActionIcon
            variant={location.pathname === "/volumes" ? "light" : "subtle"}
            aria-label="Volumes"
            onClick={() => goTo("/volumes")}
          >
            <VolumeIcon />
          </ActionIcon>
        </Tooltip>
        <Tooltip label="Identities" withArrow>
          <ActionIcon
            variant={location.pathname.startsWith("/identities") ? "light" : "subtle"}
            aria-label="Identities"
            onClick={() => goTo("/identities")}
          >
            <IdentityIcon />
          </ActionIcon>
        </Tooltip>
        <Tooltip label="All actions" withArrow>
          <ActionIcon
            variant={location.pathname.startsWith("/actions") ? "light" : "subtle"}
            aria-label="All actions"
            onClick={() => goTo("/actions")}
          >
            <IconListCheck />
          </ActionIcon>
        </Tooltip>
        <Tooltip label="System status" withArrow>
          <ActionIcon
            variant={location.pathname === "/system" ? "light" : "subtle"}
            aria-label="System status"
            onClick={() => goTo("/system")}
          >
            <IconHeartbeat />
          </ActionIcon>
        </Tooltip>
        <Tooltip label="Settings" withArrow>
          <ActionIcon
            variant={settingsOpen ? "light" : "subtle"}
            aria-label="Settings"
            onClick={() => {
              closeIfPhone();
              onOpenSettings();
            }}
          >
            <IconSettings />
          </ActionIcon>
        </Tooltip>
      </div>
    </nav>
  );
}
