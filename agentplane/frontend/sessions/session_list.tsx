/**
 * Sessions grouped by their Environment, including empty Environments and retained Sessions whose
 * Environment no longer exists: the sidebar's navigation and the landing page's whole content.
 */
import { SandboxStatusTrigger } from "../environments/status_tooltip";
import { ActionIcon, Button, Skeleton, Switch, Text, TextInput, Tooltip } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { IconArchive, IconArchiveOff, IconChevronDown, IconFingerprint, IconHistory, IconSearch } from "../ui/icons";
import { type JSX, useId, useState } from "react";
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
import { sandboxInventoryFresh, useRequiredSandboxesLive } from "../environments/live";
import { IconWithBadges } from "../ui/icon_with_badges";
import { MarkGlyph } from "../ui/mark_glyph";
import { sandboxSummary } from "../environments/environment_status";
import { SANDBOX_STATUS_MARKS } from "../ui/status_mark";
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

function GroupStateIcon({
  inventory,
  sandbox,
  historical,
}: {
  inventory: Live<EnvironmentDescriptor[]>;
  sandbox: EnvironmentDescriptor | null;
  historical: boolean;
}): JSX.Element {
  const inventoryFresh = sandboxInventoryFresh(inventory);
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
  if (sandbox === null && !inventoryFresh)
    return <Placeholder waitingFor={inventory.stream.name} since={inventory.stream.connection.since} shape="dot" />;
  if (sandbox === null) {
    return (
      <Tooltip label="Environment deleted" withArrow>
        <span className="agentplane-sidebar-list-state-icon" data-status="gone">
          <IconWithBadges>
            <MarkGlyph mark={SANDBOX_STATUS_MARKS.gone} size="small" />
          </IconWithBadges>
        </span>
      </Tooltip>
    );
  }
  return (
    <SandboxStatusTrigger stale={!inventoryFresh} sandbox={sandbox} className="agentplane-sidebar-list-state-icon" />
  );
}

function SessionRow({
  sessionItem,
  sandbox,
  fresh,
  current,
  detailed,
  notices,
  onOpen,
  setArchived,
}: {
  sessionItem: SessionListItem;
  sandbox: EnvironmentDescriptor | null;
  fresh: boolean;
  current: boolean;
  detailed: boolean;
  notices: SessionNotices;
  onOpen: (sessionItem: SessionListItem) => void;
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
  const readonly = historical || (sandbox === null && !sessionItem.session?.status?.acceptsDetachedInput);
  const status = sessionDisplayStatus(sessionItem, fresh);
  const archiveBlock = archiveBlockReason(sessionItem, fresh);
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
    <div
      className={className}
      role="button"
      tabIndex={0}
      title={
        historical ? "Historical transcript — read only" : readonly ? "Environment deleted — read only" : undefined
      }
      onClick={() => onOpen(sessionItem)}
      onKeyDown={(event) => {
        if (event.target !== event.currentTarget) return;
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
  );
}

function SessionGroupSection({
  inventory,
  group,
  fresh,
  current,
  currentSandbox,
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
  currentSandbox: boolean;
  detailed: boolean;
  notices: SessionNotices;
  onNavigate: () => void;
  onOpen: (sessionItem: SessionListItem) => void;
  setArchived: (sessionItem: SessionListItem, archived: boolean) => Promise<void>;
}): JSX.Element {
  const deleted = sandboxInventoryFresh(inventory) && !group.historical && group.sandbox === null;
  const suspended = group.sandbox !== null && sandboxSummary(group.sandbox).kind === "suspended";
  const groupNameStyle = deleted
    ? { textDecoration: "line-through", textDecorationColor: "var(--mantine-color-dimmed)" }
    : undefined;
  const groupLabel = (
    <>
      <span className="agentplane-sidebar-list-group-name" style={groupNameStyle}>
        {group.sandboxName}
      </span>
    </>
  );
  return (
    <div>
      <div className="agentplane-session-group-links">
        <div className={`agentplane-sidebar-list-group-label${currentSandbox ? " current" : ""}`}>
          <GroupStateIcon inventory={inventory} sandbox={group.sandbox} historical={group.historical} />
          {group.sandbox === null ? (
            groupLabel
          ) : (
            <Link
              className="agentplane-sidebar-list-group-link"
              aria-current={currentSandbox ? "page" : undefined}
              // A suspended Environment's name is the gray of its icon rather than the link blue.
              style={suspended ? { color: SANDBOX_STATUS_MARKS.suspended.color } : undefined}
              to={`/sandboxes/${encodeURIComponent(group.sandboxName)}`}
              onClick={onNavigate}
            >
              {groupLabel}
            </Link>
          )}
        </div>
        {group.sandbox?.identityName && (
          <Link
            className="agentplane-session-identity-link"
            to={`/identities/${encodeURIComponent(group.sandbox.identityName)}`}
            title={`Identity: ${group.sandbox.identityName}`}
            aria-label={`Identity: ${group.sandbox.identityName}`}
            onClick={onNavigate}
          >
            <span className="agentplane-session-identity-content">
              <IconFingerprint />
              {group.sandbox.identityName !== group.sandboxName && <span>{group.sandbox.identityName}</span>}
            </span>
          </Link>
        )}
      </div>
      {group.sessionItems.map((sessionItem) => (
        <SessionRow
          key={sessionItem.metadata.sessionId}
          sessionItem={sessionItem}
          sandbox={group.sandbox}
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
}: {
  /** Rows add the harness, model and last activity, for a pane wide enough to hold them. */
  detailed: boolean;
  /** Runs before each navigation the list starts. */
  onNavigate: () => void;
}): JSX.Element {
  const navigate = useNavigate();
  const location = useLocation();
  const sessionRoute = useMatch("/sessions/:sessionId");
  const threadRoute = useMatch("/threads/:threadId");
  const sandboxRoute = useMatch("/sandboxes/:name");
  const live = useRequiredSessionsLive();
  const sandboxesLive = useRequiredSandboxesLive();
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
    Object.fromEntries((sandboxesLive.snapshot ?? []).map((sandbox) => [sandbox.name, sandbox])),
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

  function openSession(sessionItem: SessionListItem): void {
    onNavigate();
    void navigate("/sessions/" + encodeURIComponent(sessionItem.metadata.sessionId));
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
            inventory={sandboxesLive}
            key={group.identity}
            group={group}
            fresh={fresh}
            current={current}
            currentSandbox={group.sandbox !== null && sandboxRoute?.params.name === group.sandboxName}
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
