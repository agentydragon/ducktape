/**
 * Threads grouped by their Sandbox, including threadless Sandboxes and retained Threads whose
 * Sandbox no longer exists: the sidebar's navigation and the landing page's whole content.
 */
import { SandboxStatusTrigger } from "../sandboxes/status_tooltip";
import { ActionIcon, Button, Skeleton, Switch, Text, TextInput, Tooltip } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { IconArchive, IconArchiveOff, IconChevronDown, IconFingerprint, IconHistory, IconSearch } from "../ui/icons";
import { type JSX, useId, useLayoutEffect, useRef, useState } from "react";
import { Link, useLocation, useMatch, useNavigate } from "react-router";

import { type ThreadView, archiveThread } from "./client";
import { attachedID, attachments, currentAttachment, pendingThread, threadPath } from "./authored_client";
import { type Live } from "../transport/live";
import { useMutationProgress } from "../transport/query";
import { Placeholder, SkeletonText } from "../ui/placeholder";
import { ChangeFailure } from "../ui/change_failure";
import { harnessLabel } from "./model_catalog";
import { attachedHarness } from "./harness_behavior";
import { THREAD_PAGE, useRequiredThreadsLive, useThreadListing } from "./live";
import { sandboxInventoryFresh, useRequiredSandboxesLive } from "../sandboxes/live";
import { IconWithBadges } from "../ui/icon_with_badges";
import { MarkGlyph } from "../ui/mark_glyph";
import { sandboxSummary } from "../sandboxes/sandbox_status";
import { SANDBOX_STATUS_MARKS } from "../ui/status_mark";
import "./thread_list.css";
import { groupThreads, type ThreadGroup } from "./thread_groups";
import { type ThreadNotices, useThreadNotices } from "../notifications/thread_notices";
import { ThreadStatusIndicator } from "./thread_status_indicator";
import { TimeAgo } from "../ui/time_ago";
import {
  archiveBlockReason,
  threadArchiveChange,
  sessionMaterializationLabel,
  sessionActivityFresh,
  threadDisplayStatus,
} from "./thread_status";
import { timestampLabel } from "./thread_presentation";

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
          className="agentplane-thread-list-state-icon agentplane-mark agentplane-mark-small"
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
      <Tooltip label="Sandbox deleted" withArrow>
        <span className="agentplane-thread-list-state-icon" data-status="gone">
          <IconWithBadges>
            <MarkGlyph mark={SANDBOX_STATUS_MARKS.gone} size="small" />
          </IconWithBadges>
        </span>
      </Tooltip>
    );
  }
  return (
    <SandboxStatusTrigger stale={!inventoryFresh} sandbox={sandbox} className="agentplane-thread-list-state-icon" />
  );
}

function ThreadRow({
  thread,
  sandbox,
  fresh,
  current,
  detailed,
  notices,
  onOpen,
  setArchived,
}: {
  thread: ThreadView;
  sandbox: EnvironmentDescriptor | null;
  fresh: boolean;
  current: boolean;
  detailed: boolean;
  notices: ThreadNotices;
  onOpen: (thread: ThreadView) => void;
  setArchived: (thread: ThreadView, archived: boolean) => Promise<void>;
}): JSX.Element {
  const threadId = thread.metadata.threadId;
  const change = threadArchiveChange(thread);
  const archive = useMutation({ ...change, mutationFn: (archived: boolean) => setArchived(thread, archived) });
  const archiving = useMutationProgress(change.mutationKey);
  const label = thread.metadata.name ?? threadId;
  const archived = thread.metadata.archived;
  const summary = thread.summary;
  const harness = attachedHarness(summary.attached);
  const model = summary.attached?.spec?.model;
  const lastEventAt = timestampLabel(summary.lastEventAt);
  const historical = thread.historical === true;
  const readonly = historical || (sandbox === null && !thread.session?.status?.acceptsDetachedInput);
  const status = threadDisplayStatus(thread, fresh);
  const archiveBlock = archiveBlockReason(thread, fresh);
  const className = [
    "agentplane-thread-list-row",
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
      title={historical ? "Historical Thread — read only" : readonly ? "Sandbox deleted — read only" : undefined}
      onClick={() => onOpen(thread)}
      onKeyDown={(event) => {
        if (event.target !== event.currentTarget) return;
        if (event.key === "Enter" || event.key === " ") {
          event.preventDefault();
          onOpen(thread);
        }
      }}
    >
      <ThreadStatusIndicator
        threadId={threadId}
        kind={status.kind}
        label={status.label}
        stale={status.stale}
        closed={status.closed}
        status={notices.bySession.get(threadId)}
        live={notices.live.has(threadId)}
      />
      <span className="agentplane-thread-list-row-text">
        <span className="agentplane-thread-list-row-name">{label}</span>
        {sessionMaterializationLabel(thread) && (
          <span className="agentplane-thread-list-row-detail">{sessionMaterializationLabel(thread)}</span>
        )}
        {detailed && (
          <span className="agentplane-thread-list-row-detail agentplane-thread-metadata">
            <span>{harnessLabel(harness)}</span>
            <span title={model}>{model}</span>
            <span>{lastEventAt ? <TimeAgo value={lastEventAt} /> : "no events yet"}</span>
          </span>
        )}
        <ChangeFailure error={archiving.error} span size="xs" className="agentplane-thread-list-row-failure" />
      </span>
      <Tooltip label={archived ? "Unarchive" : (archiveBlock ?? "Archive")} withArrow>
        <ActionIcon
          ref={archiving.shownBy}
          className="agentplane-thread-list-row-action"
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

function ThreadGroupSection({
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
  group: ThreadGroup;
  fresh: boolean;
  current: string | null;
  currentSandbox: boolean;
  detailed: boolean;
  notices: ThreadNotices;
  onNavigate: () => void;
  onOpen: (thread: ThreadView) => void;
  setArchived: (thread: ThreadView, archived: boolean) => Promise<void>;
}): JSX.Element {
  const deleted = sandboxInventoryFresh(inventory) && !group.historical && group.sandbox === null;
  const suspended = group.sandbox !== null && sandboxSummary(group.sandbox).kind === "suspended";
  const groupNameStyle = deleted
    ? { textDecoration: "line-through", textDecorationColor: "var(--mantine-color-dimmed)" }
    : undefined;
  const groupLabel = (
    <>
      <span className="agentplane-thread-list-group-name" style={groupNameStyle}>
        {group.sandboxName}
      </span>
    </>
  );
  return (
    <div>
      <div className="agentplane-thread-group-links">
        <div className={`agentplane-thread-list-group-label${currentSandbox ? " current" : ""}`}>
          <GroupStateIcon inventory={inventory} sandbox={group.sandbox} historical={group.historical} />
          {group.sandbox === null ? (
            groupLabel
          ) : (
            <Link
              className="agentplane-thread-list-group-link"
              aria-current={currentSandbox ? "page" : undefined}
              // A suspended Sandbox's name is the gray of its icon rather than the link blue.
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
            className="agentplane-thread-identity-link"
            to={`/identities/${encodeURIComponent(group.sandbox.identityName)}`}
            title={`Identity: ${group.sandbox.identityName}`}
            aria-label={`Identity: ${group.sandbox.identityName}`}
            onClick={onNavigate}
          >
            <span className="agentplane-thread-identity-content">
              <IconFingerprint />
              {group.sandbox.identityName !== group.sandboxName && <span>{group.sandbox.identityName}</span>}
            </span>
          </Link>
        )}
      </div>
      {group.threads.map((thread) => (
        <ThreadRow
          key={thread.metadata.threadId}
          thread={thread}
          sandbox={group.sandbox}
          fresh={fresh}
          current={current === thread.metadata.threadId}
          detailed={detailed}
          notices={notices}
          onOpen={onOpen}
          setArchived={setArchived}
        />
      ))}
    </div>
  );
}

/** The shell's one thread listing, with search, paging and an archive filter; every
 * `ThreadList` shows and edits the same listing. */
export function ThreadList({
  detailed,
  onNavigate,
  onOpenThread,
}: {
  /** Rows add the harness, model and last activity, for a pane wide enough to hold them. */
  detailed: boolean;
  /** Runs before each navigation the list starts. */
  onNavigate: () => void;
  /** A docked workspace opens a Thread in a pane of its own instead of navigating to its route. */
  onOpenThread?: (thread: ThreadView) => void;
}): JSX.Element {
  const navigate = useNavigate();
  const location = useLocation();
  const opening = useRef<AbortController | null>(null);
  useLayoutEffect(() => () => opening.current?.abort(), [location]);
  const threadRoute = useMatch("/threads/:threadId");
  const authoredRoute = useMatch("/t/:id");
  const sandboxRoute = useMatch("/sandboxes/:name");
  const live = useRequiredThreadsLive();
  const sandboxesLive = useRequiredSandboxesLive();
  const { listing, setListing, searchInput, setSearchInput, setHistoricalArchived } = useThreadListing();
  const data = live.snapshot;
  const fresh = sessionActivityFresh(live);
  const filtersId = useId();
  const [filtersExpanded, setFiltersExpanded] = useState(false);

  const threads = data?.threads ?? [];
  const current =
    threadRoute?.params.threadId ?? (authoredRoute ? new URLSearchParams(location.search).get("session") : null);
  const groups = groupThreads(
    threads,
    Object.fromEntries((sandboxesLive.snapshot ?? []).map((sandbox) => [sandbox.name, sandbox])),
    listing.includeArchived,
    current
  );
  const archived = data?.archived_count ?? 0;
  const hasArchiveFilter = archived > 0 || listing.includeArchived;
  const notices = useThreadNotices(
    threads.filter((thread) => !thread.historical).map((thread) => thread.metadata.threadId)
  );

  // No refresh after an archive: the live stream carries the Thread's new state back, and a historical Thread's
  // comes in the answer.
  async function setArchived(thread: ThreadView, archived: boolean): Promise<void> {
    const updated = await archiveThread(thread.metadata.threadId, archived, thread.historical);
    if (updated) setHistoricalArchived(updated.sessionId, updated.archived);
  }

  async function openThread(thread: ThreadView): Promise<void> {
    if (onOpenThread !== undefined) {
      onOpenThread(thread);
      return;
    }
    onNavigate();
    opening.current?.abort();
    opening.current = new AbortController();
    const { signal } = opening.current;
    const session = thread.metadata.threadId;
    let id = sessionStorage.getItem(pendingThread(session));
    if (!id && !thread.historical) {
      try {
        const item = currentAttachment(
          await attachments(session, AbortSignal.any([signal, AbortSignal.timeout(5000)]))
        );
        if (item) id = attachedID(item) ?? null;
      } catch {
        // The transcript remains available when Dispatcher can't list subscriptions.
      }
    }
    if (!signal.aborted) void navigate(id ? threadPath(id, session) : `/threads/${encodeURIComponent(session)}`);
  }

  const archiveFilter = (
    <div className="agentplane-thread-list-archived-toggle">
      <Text size="xs">Show archived ({archived})</Text>
      <Switch
        size="xs"
        checked={listing.includeArchived}
        onChange={(event) =>
          setListing({ ...listing, includeArchived: event.currentTarget.checked, limit: THREAD_PAGE })
        }
        aria-label="Show archived threads"
      />
    </div>
  );

  return (
    <div className="agentplane-thread-list">
      <div className="agentplane-thread-list-filters">
        <div className="agentplane-thread-list-search-row">
          <TextInput
            className="agentplane-thread-list-search"
            size="xs"
            placeholder="Search threads"
            aria-label="Search threads"
            leftSection={<IconSearch />}
            value={searchInput}
            onChange={(event) => setSearchInput(event.currentTarget.value)}
          />
          {!detailed && hasArchiveFilter && (
            <ActionIcon
              size="input-xs"
              variant="subtle"
              color="gray"
              aria-label="Thread filters"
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
            <section id={filtersId} aria-label="Thread filters" hidden={!filtersExpanded}>
              {filtersExpanded && archiveFilter}
            </section>
          ))}
      </div>
      <div className="agentplane-thread-list-results">
        {data === null && (
          <Placeholder
            waitingFor={live.stream.name}
            since={live.stream.connection.since}
            shape="items"
            count={4}
            item={(width) => (
              <div className="agentplane-thread-list-row">
                <Skeleton circle height="var(--agentplane-icon-size)" />
                <span className="agentplane-thread-list-row-text">
                  <span className="agentplane-thread-list-row-name">
                    <SkeletonText width={width} />
                  </span>
                </span>
              </div>
            )}
          />
        )}
        {data !== null && groups.length === 0 && (
          <Text c="dimmed" size="xs" px={4}>
            {listing.search === null ? "No threads yet." : "No matching threads."}
          </Text>
        )}
        {groups.map((group) => (
          <ThreadGroupSection
            inventory={sandboxesLive}
            key={group.identity}
            group={group}
            fresh={fresh}
            current={current}
            currentSandbox={group.sandbox !== null && sandboxRoute?.params.name === group.sandboxName}
            detailed={detailed}
            notices={notices}
            onNavigate={onNavigate}
            onOpen={(thread) => void openThread(thread)}
            setArchived={setArchived}
          />
        ))}
        {data?.more && (
          <Button
            variant="subtle"
            size="compact-xs"
            onClick={() => setListing({ ...listing, limit: listing.limit + THREAD_PAGE })}
          >
            Show more threads
          </Button>
        )}
      </div>
    </div>
  );
}
