import { timestampDate } from "@bufbuild/protobuf/wkt";
import { TimeAgo } from "../ui/time_ago";
import { Anchor, Group, Switch, Paper, Stack, Text } from "@mantine/core";
import { useContext, type JSX, useState, useEffect, useRef } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import { Markdown } from "../../../util/frontend/markdown";
import type { Thread } from "../../thread_service/api/threads_pb";
import { streamRegistry } from "../transport/stream_status";
import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { sessionListItem } from "../sessions/inventory";
import { IconWithBadges } from "../ui/icon_with_badges";
import { IconMessageCircle } from "../ui/icons";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonText } from "../ui/placeholder";
import { useThreadInventory } from "./inventory";
import { useOperatorThreadStates } from "./operator_thread_states";
import { useRequiredSessionsLive } from "../sessions/live";
import { sessionDisplayStatus, sessionActivityFresh } from "../sessions/session_status";
import { AuthoredDraftBadge, SessionStatusIndicator } from "../sessions/session_status_indicator";
import { threadPath } from "../thread_sessions/attachments";
import type { ThreadAttachmentSelection } from "./attachment_selection";
import { IndexDetails } from "./index_provider";
import { ReadProgress, ReadFailure } from "./read_state";
import { ThreadActions, LifecycleFailure } from "./lifecycle";
import "./messenger.css";
import "../sessions/session_title.css";

export function ThreadIndex({ onNavigate, active = true }: { onNavigate?: () => void; active?: boolean }): JSX.Element {
  const location = useLocation();
  const navigate = useNavigate();
  const compact = !!onNavigate;
  const [waitingSince] = useState(() => streamRegistry.now());
  const inventory = useThreadInventory();
  const details = useContext(IndexDetails);
  if (!details) throw new Error("Thread index requires ThreadIndexProvider");
  const { subscribe, items, notices } = details;
  useEffect(() => (active ? subscribe() : undefined), [subscribe, active]);
  const live = useRequiredSessionsLive();
  const hasNextPage = inventory?.more;
  const expand = inventory?.expand;
  const { rows: threadStates, status } = useOperatorThreadStates();
  function unread(thread: Thread) {
    const change = threadStates?.get(thread.threadId)?.seenChange ?? 0n;
    return threadStates !== null && change < thread.lastChange ? (
      <svg role="img" aria-label="Unread changes" width="8" height="8" fill="var(--mantine-primary-color-filled)">
        <circle cx="4" cy="4" r="4" />
      </svg>
    ) : null;
  }
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!active || !end.current || !hasNextPage || !expand) return;
    const observer = new IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting) expand();
    });
    observer.observe(end.current);
    return () => observer.disconnect();
  }, [active, hasNextPage, expand, items.length]);

  function indicators(thread: Thread, { current, indicator }: ThreadAttachmentSelection) {
    const badge = unread(thread);
    if (indicator !== "sessions") {
      if (indicator === "archived") {
        return [
          <SessionStatusIndicator
            key="archived"
            threadId={thread.threadId}
            kind="archived"
            label="Previous session archived"
            unreadBadge={badge}
          />,
        ];
      }
      const label = indicator === "inactive" ? "Session link inactive" : "No confirmed session link";
      return [
        <IconWithBadges key="unlinked" upperStart={badge} upperEnd={<AuthoredDraftBadge id={thread.threadId} />}>
          <span
            role="img"
            aria-label={label}
            title={label}
            style={{ display: "inline-flex", color: "var(--mantine-color-dimmed)" }}
          >
            <IconMessageCircle aria-hidden="true" />
          </span>
        </IconWithBadges>,
      ];
    }
    return current.map((session, index) => {
      const view =
        live.snapshot?.sessionItems.find((t) => t.metadata.sessionId === session.sessionId) ?? sessionListItem(session);
      return (
        <span
          key={session.sessionId}
          title={view.metadata.name || session.sessionId}
          style={{ display: "inline-flex" }}
        >
          <SessionStatusIndicator
            threadId={index === 0 ? thread.threadId : undefined}
            unreadBadge={index === 0 ? badge : null}
            status={notices.bySession.get(session.sessionId)}
            live={notices.live.has(session.sessionId)}
            {...sessionDisplayStatus(view, sessionActivityFresh(live))}
          />
        </span>
      );
    });
  }
  const showClosed = inventory && (
    <Switch
      size="xs"
      label="Show closed"
      checked={inventory.includeClosed}
      onChange={(e) => inventory.setIncludeClosed(e.currentTarget.checked)}
    />
  );
  const rows = (
    <>
      {items.map(({ thread, preview, attachments }) => {
        const path = threadPath(thread.threadId);
        const [leading, ...more] = indicators(thread, attachments);
        const at = thread.lastActivityAt ?? thread.createdAt;
        const activity = at && (
          <Text component="span" size="xs" c="dimmed" style={{ whiteSpace: "nowrap" }}>
            <TimeAgo value={timestampDate(at)} showDirection={false} />
          </Text>
        );
        const progress = <ReadProgress id={thread.threadId} />;
        const rowName =
          threadStates?.get(thread.threadId)?.title ||
          `${thread.agent?.name ?? "Thread"} · ${thread.threadId.slice(0, 8)}`;
        const closed = thread.closedAt && (
          <Text component="span" size="xs" fw={600}>
            Closed
          </Text>
        );
        return (
          <ThreadActions
            placement="row"
            rowName={rowName}
            key={thread.threadId}
            thread={thread}
            current={inventory?.current === true}
            rowContent={(trigger, actions) =>
              compact ? (
                <div>
                  <div
                    {...trigger}
                    className={"agentplane-sidebar-list-row" + (location.pathname === path ? " current" : "")}
                    onClick={({ target, currentTarget }) => {
                      // Leave the link, buttons and portaled confirmation dialog to their own handlers.
                      if (
                        !(target instanceof Element) ||
                        !currentTarget.contains(target) ||
                        target.closest("a, button")
                      )
                        return;
                      onNavigate();
                      void navigate(path);
                    }}
                  >
                    {leading}
                    <Anchor
                      component={Link}
                      className="agentplane-sidebar-list-row-text"
                      to={path}
                      onClick={onNavigate}
                      c="inherit"
                      size="xs"
                      underline="never"
                    >
                      <Group wrap="nowrap" gap="xs" w="100%">
                        <span className="agentplane-sidebar-list-row-name">{rowName}</span>
                        {closed}
                        {progress}
                        {activity}
                      </Group>
                      <ReadFailure id={thread.threadId} />
                      <Text component="div" c="dimmed" w="100%">
                        <Markdown singleLine size="xs" source={preview} />
                      </Text>
                    </Anchor>
                    {more}
                    {actions}
                  </div>
                  <LifecycleFailure id={thread.threadId} />
                </div>
              ) : (
                <Paper {...trigger} className="authored-thread-row" p="md" withBorder>
                  <Group gap="xs">
                    {leading}
                    <Anchor component={Link} to={path}>
                      {rowName}
                    </Anchor>
                    {closed}
                    {progress}
                    {activity}
                    {actions}
                    {more}
                  </Group>
                  <LifecycleFailure id={thread.threadId} />
                  <ReadFailure id={thread.threadId} />
                  <Markdown singleLine source={preview} />
                </Paper>
              )
            }
          />
        );
      })}
      {!inventory?.items ? (
        <Placeholder
          waitingFor="Authored Threads"
          since={waitingSince}
          shape="items"
          count={3}
          gap="md"
          item={(width) => (
            <Paper p="md" withBorder>
              <SkeletonText size="md" width={width} />
              <SkeletonText size="md" width="100%" />
            </Paper>
          )}
        />
      ) : !items.length ? (
        <Text>No authored Threads yet.</Text>
      ) : (
        hasNextPage && <div ref={end} style={{ minHeight: 1, flexShrink: 0 }}></div>
      )}
    </>
  );
  const stale =
    inventory?.items && inventory.status.standing !== "current"
      ? inventory.status
      : status && threadStates && status.standing !== "current"
        ? status
        : null;
  const results = stale ? <LastSeen status={stale}>{rows}</LastSeen> : rows;
  return compact ? (
    <div className="agentplane-sidebar-list">
      <div className="agentplane-sidebar-list-filters">{showClosed}</div>
      <div className="agentplane-sidebar-list-results">{results}</div>
    </div>
  ) : (
    <Stack w="100%">
      <TopbarTitle>
        <PageTitleBar name="Authored Threads" />
      </TopbarTitle>
      {showClosed}
      {results}
    </Stack>
  );
}
