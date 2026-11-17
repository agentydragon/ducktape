/**
 * Sessions grouped by their Environment, including empty Environments and retained Sessions whose
 * Environment no longer exists: the sidebar's navigation and the landing page's whole content.
 */
import { EnvironmentStatusTrigger } from "../environments/status_tooltip";
import { ActionIcon, Button, Menu, Skeleton, Switch, Text, TextInput, Tooltip } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { useIdentityResolution } from "../references/directory";
import { environmentPath, identityPath, sessionPath } from "../references/paths";
import { IconArchive, IconArchiveOff, IconChevronDown, IconHistory, IconSearch, IdentityIcon } from "../ui/icons";
import { type JSX, useEffect, useId, useRef, useState } from "react";
import { Link, useLocation, useMatch, useNavigate } from "react-router";

import { type SessionListItem } from "./inventory";
import { archiveSession } from "./dispatcher_client";
import { type Live } from "../transport/live";
import { useMutationProgress } from "../transport/query";
import { Placeholder, SkeletonText } from "../ui/placeholder";
import { ChangeFailure } from "../ui/change_failure";
import { harnessLabel } from "./model_catalog";
import { attachedHarness } from "./harness_behavior";
import { SESSION_PAGE, useRequiredSessionsLive, useSessionListing } from "./live";
import { environmentInventoryFresh, useRequiredEnvironmentsLive } from "../environments/live";
import { IconWithBadges } from "../ui/icon_with_badges";
import { MarkGlyph } from "../ui/mark_glyph";
import { environmentSummary } from "../environments/environment_status";
import { ENVIRONMENT_STATUS_MARKS } from "../ui/status_mark";
import "./session_list.css";
import { groupSessions, type SessionGroup } from "./session_groups";
import { type SessionNotices, useSessionNotices } from "../notifications/session_notices";
import { SessionStatusIndicator } from "./session_status_indicator";
import { TimeAgo } from "../ui/time_ago";
import {
  archiveBlockReason,
  sessionArchiveChange,
  sessionMaterializationLabel,
  sessionActivityFresh,
  sessionDisplayStatus,
} from "./session_status";
import { timestampLabel } from "./session_presentation";
import { sessionEnvironmentUid } from "./placement";
import { SessionMenuItems } from "./session_menu";

type SessionPanel = "notifications" | "delivery" | "debug";
type OpenSession = (sessionItem: SessionListItem, panel?: SessionPanel) => void;
type MenuPoint = { x: number; y: number };
const LONG_PRESS_MS = 500;
const TOUCH_SLOP_PX = 10;

function GroupStateIcon({
  inventory,
  environment,
  historical,
}: {
  inventory: Live<EnvironmentDescriptor[]>;
  environment: EnvironmentDescriptor | null;
  historical: boolean;
}): JSX.Element {
  const inventoryFresh = environmentInventoryFresh(inventory);
  if (historical) {
    return (
      <Tooltip label="Retained history; no live Session" withArrow>
        <span
          className="agentplane-sidebar-list-state-icon agentplane-mark agentplane-mark-small"
          data-status="historical"
        >
          <IconHistory />
        </span>
      </Tooltip>
    );
  }
  if (environment === null && !inventoryFresh)
    return <Placeholder waitingFor={inventory.stream.name} since={inventory.stream.connection.since} shape="dot" />;
  if (environment === null) {
    return (
      <Tooltip label="Environment deleted" withArrow>
        <span className="agentplane-sidebar-list-state-icon" data-status="gone">
          <IconWithBadges>
            <MarkGlyph mark={ENVIRONMENT_STATUS_MARKS.gone} size="small" />
          </IconWithBadges>
        </span>
      </Tooltip>
    );
  }
  return (
    <EnvironmentStatusTrigger
      stale={!inventoryFresh}
      environment={environment}
      className="agentplane-sidebar-list-state-icon"
    />
  );
}

/** The Environment's Identity, once its UID resolves; its name only where it differs from the Environment's. */
function GroupIdentity({
  uid,
  environmentName,
  onNavigate,
}: {
  uid: string;
  environmentName: string;
  onNavigate: () => void;
}): JSX.Element | null {
  const resolution = useIdentityResolution(uid);
  if (resolution.kind !== "found" || !resolution.name) return null;
  const name = resolution.name;
  return (
    <Link
      className="agentplane-session-identity-link"
      to={identityPath(name)}
      title={`Identity: ${name}`}
      aria-label={`Identity: ${name}`}
      onClick={onNavigate}
    >
      <span className="agentplane-session-identity-content">
        <IdentityIcon />
        {name !== environmentName && <span>{name}</span>}
      </span>
    </Link>
  );
}

function SessionRow({
  sessionItem,
  environment,
  fresh,
  current,
  detailed,
  notices,
  onOpen,
  setArchived,
}: {
  sessionItem: SessionListItem;
  environment: EnvironmentDescriptor | null;
  fresh: boolean;
  current: boolean;
  detailed: boolean;
  notices: SessionNotices;
  onOpen: OpenSession;
  setArchived: (sessionItem: SessionListItem, archived: boolean) => Promise<void>;
}): JSX.Element {
  const sessionId = sessionItem.metadata.sessionId;
  const change = sessionArchiveChange(sessionItem);
  const archive = useMutation({ ...change, mutationFn: (archived: boolean) => setArchived(sessionItem, archived) });
  const archiving = useMutationProgress(change.mutationKey);
  const label = sessionItem.metadata.name ?? sessionId;
  const archived = sessionItem.metadata.archived;
  const summary = sessionItem.summary;
  const harness = attachedHarness(summary.attached);
  const model = summary.attached?.spec?.model;
  const lastEventAt = timestampLabel(summary.lastEventAt);
  const historical = sessionItem.historical === true;
  const readonly = historical || (environment === null && !sessionItem.session?.status?.acceptsDetachedInput);
  const status = sessionDisplayStatus(sessionItem, fresh);
  const archiveBlock = archiveBlockReason(sessionItem, fresh);
  const [menuPoint, setMenuPoint] = useState<MenuPoint | null>(null);
  const press = useRef<{ id: number; point: MenuPoint; timer: number } | null>(null);
  const suppressClick = useRef(false);
  const cancelPress = () => {
    if (press.current !== null) window.clearTimeout(press.current.timer);
    press.current = null;
  };
  useEffect(
    () => () => {
      if (press.current !== null) window.clearTimeout(press.current.timer);
    },
    []
  );
  const openPanel = (panel: SessionPanel) => {
    setMenuPoint(null);
    onOpen(sessionItem, panel);
  };
  const className = [
    "agentplane-sidebar-list-row",
    current ? "current" : "",
    readonly ? "readonly" : "",
    archived ? "archived" : "",
    status.kind === "stopped" ? "stopped" : "",
  ]
    .filter(Boolean)
    .join(" ");
  // The Archive button is inside the keyboard-activated row, so only the row itself should navigate.
  return (
    <>
      <div
        className={className}
        role="button"
        tabIndex={0}
        aria-haspopup="menu"
        aria-expanded={menuPoint !== null}
        title={
          historical ? "Historical transcript — read only" : readonly ? "Environment deleted — read only" : undefined
        }
        onClick={() => {
          if (suppressClick.current || menuPoint !== null) {
            suppressClick.current = false;
            return;
          }
          onOpen(sessionItem);
        }}
        onContextMenu={(event) => {
          event.preventDefault();
          cancelPress();
          setMenuPoint({ x: event.clientX, y: event.clientY });
        }}
        onPointerDown={(event) => {
          suppressClick.current = false;
          if (
            event.pointerType !== "touch" ||
            !event.isPrimary ||
            (event.target instanceof Element && event.target.closest("button, a"))
          )
            return;
          const point = { x: event.clientX, y: event.clientY };
          const timer = window.setTimeout(() => {
            press.current = null;
            suppressClick.current = true;
            setMenuPoint(point);
          }, LONG_PRESS_MS);
          press.current = { id: event.pointerId, point, timer };
        }}
        onPointerMove={(event) => {
          const active = press.current;
          if (
            active?.id === event.pointerId &&
            Math.hypot(event.clientX - active.point.x, event.clientY - active.point.y) > TOUCH_SLOP_PX
          )
            cancelPress();
        }}
        onPointerUp={cancelPress}
        onPointerCancel={cancelPress}
        onKeyDown={(event) => {
          if (event.target !== event.currentTarget) return;
          if (event.key === "ContextMenu" || (event.shiftKey && event.key === "F10")) {
            event.preventDefault();
            const { left, bottom } = event.currentTarget.getBoundingClientRect();
            setMenuPoint({ x: left, y: bottom });
            return;
          }
          if (event.key === "Enter" || event.key === " ") {
            event.preventDefault();
            onOpen(sessionItem);
          }
        }}
      >
        <SessionStatusIndicator
          sessionId={sessionId}
          kind={status.kind}
          label={status.label}
          stale={status.stale}
          closed={status.closed}
          status={notices.bySession.get(sessionId)}
          live={notices.live.has(sessionId)}
        />
        <span className="agentplane-sidebar-list-row-text">
          <span className="agentplane-sidebar-list-row-name">{label}</span>
          {sessionMaterializationLabel(sessionItem) && (
            <span className="agentplane-sidebar-list-row-detail">{sessionMaterializationLabel(sessionItem)}</span>
          )}
          {detailed && (
            <span className="agentplane-sidebar-list-row-detail agentplane-session-metadata">
              <span>{harnessLabel(harness)}</span>
              <span title={model}>{model}</span>
              <span>{lastEventAt ? <TimeAgo value={lastEventAt} /> : "no events yet"}</span>
            </span>
          )}
          <ChangeFailure error={archiving.error} span size="xs" className="agentplane-sidebar-list-row-failure" />
        </span>
        <Tooltip label={archived ? "Unarchive" : (archiveBlock ?? "Archive")} withArrow>
          <ActionIcon
            ref={archiving.shownBy}
            className="agentplane-sidebar-list-row-action"
            size="xs"
            variant="subtle"
            loading={archiving.pending}
            disabled={!archiving.pending && !archived && archiveBlock !== null}
            aria-label={
              archived ? `Unarchive ${label}` : archiveBlock ? `${archiveBlock} · ${label}` : `Archive ${label}`
            }
            title={!archived ? (archiveBlock ?? undefined) : undefined}
            onClick={(event) => {
              event.stopPropagation();
              archive.mutate(!archived);
            }}
          >
            {archived ? <IconArchiveOff /> : <IconArchive />}
          </ActionIcon>
        </Tooltip>
      </div>
      <Menu opened={menuPoint !== null} onClose={() => setMenuPoint(null)} position="bottom-start" shadow="md">
        <Menu.Target>
          <div
            aria-hidden="true"
            style={{
              position: "fixed",
              left: menuPoint?.x,
              top: menuPoint?.y,
              width: 1,
              height: 1,
              pointerEvents: "none",
            }}
          />
        </Menu.Target>
        <Menu.Dropdown>
          {menuPoint !== null && (
            <SessionMenuItems
              sessionItem={sessionItem}
              environment={environment ?? undefined}
              environmentUid={
                (sessionItem.session && sessionEnvironmentUid(sessionItem.session)) || summary.environmentUid
              }
              harness={harness}
              onNotifications={() => openPanel("notifications")}
              onDeliveryHistory={() => openPanel("delivery")}
              onDebug={() => openPanel("debug")}
            />
          )}
        </Menu.Dropdown>
      </Menu>
    </>
  );
}

function SessionGroupSection({
  inventory,
  group,
  fresh,
  current,
  currentEnvironment,
  detailed,
  notices,
  onNavigate,
  onOpen,
  setArchived,
}: {
  inventory: Live<EnvironmentDescriptor[]>;
  group: SessionGroup;
  fresh: boolean;
  current: string | null;
  currentEnvironment: boolean;
  detailed: boolean;
  notices: SessionNotices;
  onNavigate: () => void;
  onOpen: OpenSession;
  setArchived: (sessionItem: SessionListItem, archived: boolean) => Promise<void>;
}): JSX.Element {
  const deleted = environmentInventoryFresh(inventory) && !group.historical && group.environment === null;
  const suspended = group.environment !== null && environmentSummary(group.environment).kind === "suspended";
  const groupNameStyle = deleted
    ? { textDecoration: "line-through", textDecorationColor: "var(--mantine-color-dimmed)" }
    : undefined;
  const groupLabel = (
    <>
      <span className="agentplane-sidebar-list-group-name" style={groupNameStyle}>
        {group.environmentName}
      </span>
    </>
  );
  return (
    <div>
      <div className="agentplane-session-group-links">
        <div className={`agentplane-sidebar-list-group-label${currentEnvironment ? " current" : ""}`}>
          <GroupStateIcon inventory={inventory} environment={group.environment} historical={group.historical} />
          {group.environment === null ? (
            groupLabel
          ) : (
            <Link
              className="agentplane-sidebar-list-group-link"
              aria-current={currentEnvironment ? "page" : undefined}
              // A suspended Environment's name is the gray of its icon rather than the link blue.
              style={suspended ? { color: ENVIRONMENT_STATUS_MARKS.suspended.color } : undefined}
              to={environmentPath(group.environmentName)}
              onClick={onNavigate}
            >
              {groupLabel}
            </Link>
          )}
        </div>
        {group.environment?.identityUid && (
          <GroupIdentity
            uid={group.environment.identityUid}
            environmentName={group.environmentName}
            onNavigate={onNavigate}
          />
        )}
      </div>
      {group.sessionItems.map((sessionItem) => (
        <SessionRow
          key={sessionItem.metadata.sessionId}
          sessionItem={sessionItem}
          environment={group.environment}
          fresh={fresh}
          current={current === sessionItem.metadata.sessionId}
          detailed={detailed}
          notices={notices}
          onOpen={onOpen}
          setArchived={setArchived}
        />
      ))}
    </div>
  );
}

/** The shell's one Session listing, with search, paging and an archive filter; every
 * `SessionList` shows and edits the same listing. */
export function SessionList({
  detailed,
  onNavigate,
  onOpenSession,
}: {
  /** Rows add the harness, model and last activity, for a pane wide enough to hold them. */
  detailed: boolean;
  /** Runs before each navigation the list starts. */
  onNavigate: () => void;
  /** A docked workspace opens a Session in a pane of its own instead of navigating to its route. */
  onOpenSession?: (session: SessionListItem) => void;
}): JSX.Element {
  const navigate = useNavigate();
  const location = useLocation();
  const sessionRoute = useMatch("/sessions/:sessionId");
  const threadRoute = useMatch("/threads/:threadId");
  const environmentRoute = useMatch("/environments/:name");
  const live = useRequiredSessionsLive();
  const environmentsLive = useRequiredEnvironmentsLive();
  const { listing, setListing, searchInput, setSearchInput, setHistoricalArchived } = useSessionListing();
  const data = live.snapshot;
  const fresh = sessionActivityFresh(live);
  const filtersId = useId();
  const [filtersExpanded, setFiltersExpanded] = useState(false);

  const sessionItems = data?.sessionItems ?? [];
  const current =
    sessionRoute?.params.sessionId ?? (threadRoute ? new URLSearchParams(location.search).get("session") : null);
  const groups = groupSessions(
    sessionItems,
    Object.fromEntries((environmentsLive.snapshot ?? []).map((environment) => [environment.name, environment])),
    listing.includeArchived,
    current
  );
  const archived = data?.archived_count ?? 0;
  const hasArchiveFilter = archived > 0 || listing.includeArchived;
  const notices = useSessionNotices(
    sessionItems.filter((sessionItem) => !sessionItem.historical).map((sessionItem) => sessionItem.metadata.sessionId)
  );

  // No refresh after an archive: the live stream carries the Session's new state back, and a historical Session's
  // comes in the answer.
  async function setArchived(sessionItem: SessionListItem, archived: boolean): Promise<void> {
    const updated = await archiveSession(sessionItem.metadata.sessionId, archived, sessionItem.historical);
    if (updated) setHistoricalArchived(updated.sessionId, updated.archived);
  }

  function openSession(sessionItem: SessionListItem, panel?: SessionPanel): void {
    if (onOpenSession !== undefined) {
      onOpenSession(sessionItem);
      return;
    }
    onNavigate();
    const path = sessionPath(sessionItem.metadata.sessionId);
    void navigate(panel ? path + "?sessionPanel=" + panel : path);
  }

  const archiveFilter = (
    <div className="agentplane-sidebar-list-archived-toggle">
      <Text size="xs">Show archived ({archived})</Text>
      <Switch
        size="xs"
        checked={listing.includeArchived}
        onChange={(event) =>
          setListing({ ...listing, includeArchived: event.currentTarget.checked, limit: SESSION_PAGE })
        }
        aria-label="Show archived sessions"
      />
    </div>
  );

  return (
    <div className="agentplane-sidebar-list">
      <div className="agentplane-sidebar-list-filters">
        <div className="agentplane-sidebar-list-search-row">
          <TextInput
            className="agentplane-sidebar-list-search"
            size="xs"
            placeholder="Search sessions"
            aria-label="Search sessions"
            leftSection={<IconSearch />}
            value={searchInput}
            onChange={(event) => setSearchInput(event.currentTarget.value)}
          />
          {!detailed && hasArchiveFilter && (
            <ActionIcon
              size="input-xs"
              variant="subtle"
              color="gray"
              aria-label="Session filters"
              aria-expanded={filtersExpanded}
              aria-controls={filtersId}
              onClick={() => setFiltersExpanded((expanded) => !expanded)}
            >
              <IconChevronDown style={{ rotate: filtersExpanded ? "180deg" : undefined }} />
            </ActionIcon>
          )}
        </div>
        {hasArchiveFilter &&
          (detailed ? (
            archiveFilter
          ) : (
            <section id={filtersId} aria-label="Session filters" hidden={!filtersExpanded}>
              {filtersExpanded && archiveFilter}
            </section>
          ))}
      </div>
      <div className="agentplane-sidebar-list-results">
        {data === null && (
          <Placeholder
            waitingFor={live.stream.name}
            since={live.stream.connection.since}
            shape="items"
            count={4}
            item={(width) => (
              <div className="agentplane-sidebar-list-row">
                <Skeleton circle height="var(--agentplane-icon-size)" />
                <span className="agentplane-sidebar-list-row-text">
                  <span className="agentplane-sidebar-list-row-name">
                    <SkeletonText width={width} />
                  </span>
                </span>
              </div>
            )}
          />
        )}
        {data !== null && groups.length === 0 && (
          <Text c="dimmed" size="xs" px={4}>
            {listing.search === null ? "No sessions yet." : "No matching sessions."}
          </Text>
        )}
        {groups.map((group) => (
          <SessionGroupSection
            inventory={environmentsLive}
            key={group.identity}
            group={group}
            fresh={fresh}
            current={current}
            currentEnvironment={group.environment !== null && environmentRoute?.params.name === group.environmentName}
            detailed={detailed}
            notices={notices}
            onNavigate={onNavigate}
            onOpen={openSession}
            setArchived={setArchived}
          />
        ))}
        {data?.more && (
          <Button
            variant="subtle"
            size="compact-xs"
            onClick={() => setListing({ ...listing, limit: listing.limit + SESSION_PAGE })}
          >
            Show more sessions
          </Button>
        )}
      </div>
    </div>
  );
}
