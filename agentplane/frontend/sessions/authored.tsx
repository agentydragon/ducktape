import { Code, ConnectError } from "@connectrpc/connect";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { TimeAgo } from "../ui/time_ago";
import {
  ActionIcon,
  Anchor,
  Button,
  Group,
  Menu,
  Modal,
  Switch,
  Paper,
  Stack,
  Text,
  Title,
  Tooltip,
  VisuallyHidden,
} from "@mantine/core";
import { useMutation, useQueries, useQueryClient } from "@tanstack/react-query";
import { createContext, useContext, type ReactNode, type JSX, useCallback, useState, useEffect, useRef } from "react";
import { Link, useLocation, useNavigate, useParams, useSearchParams } from "react-router";
import { Markdown } from "../../../util/frontend/markdown";
import { VirtualizedHistory } from "../../../util/frontend/transcript/virtualized_history";
import type { Message, Thread } from "../../thread_service/api/threads_pb";
import { useThreadNotices } from "../notifications/thread_notices";
import { followDispatcherSubscriptions } from "../notifications/dispatcher_subscriptions";
import { followConnect } from "../transport/connect";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import {
  type MailboxSubscription,
  SessionStatus_Admission as Admission,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { streamRegistry, useOptionalStreamStatus } from "../transport/stream_status";
import type { StreamConnection } from "../transport/stream_reader";
import { displayableError } from "../transport/client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { TopbarActions, TopbarTitle } from "../shell/topbar";
import { interruptTurn, sessionThreadView } from "./client";
import { UserMessage } from "../../../util/frontend/transcript/message";
import "./authored.css";
import "./thread_title.css";
import { appServiceClient } from "../transport/app_service_client";
import { InlineName } from "../ui/inline_name";
import { PendingMark } from "../ui/pending_mark";
import { ChangeFailure } from "../ui/change_failure";
import { IconWithBadges } from "../ui/icon_with_badges";
import {
  IconArchive,
  IconArchiveOff,
  IconArrowLeft,
  IconArrowRight,
  IconDotsVertical,
  IconLogs,
  IconMessageCircle,
  IconMessages,
  IconPencil,
} from "../ui/icons";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonText } from "../ui/placeholder";
import { Composer } from "./composer";
import { useComposerDrafts, type ComposerDraftState } from "./composer_drafts";
import { useThreadInventory } from "./thread_inventory";
import { useOperatorThreadStates } from "./operator_thread_states";
import { useRequiredSessionsLive, useSessionInventory } from "./live";
import { threadDisplayStatus, sessionActivityFresh, observedSession } from "./thread_status";
import { AuthoredDraftBadge, ThreadStatusIndicator } from "./thread_status_indicator";
import {
  attachedID,
  attachments,
  currentAttachment,
  deliveryStopped,
  followMessages,
  pendingThread,
  publish,
  readThread,
  revision,
  setupThread,
  threadPath,
  threads,
} from "./authored_client";

interface ThreadAttachment {
  id?: string;
  guarded: boolean;
  failed?: boolean;
}

export function useThreadAttachment(session: string): ThreadAttachment | undefined {
  const pending = sessionStorage.getItem(pendingThread(session));
  const { state } = useLocation() as { state: { fromThread?: string } | null };
  const fallback = pending ?? state?.fromThread;
  const [attachment, setAttachment] = useState<ThreadAttachment>();
  useEffect(() => {
    const controller = new AbortController();
    void attachments(session, controller.signal)
      .then((items) => {
        if (controller.signal.aborted) return;
        const current = currentAttachment(items);
        const item = current ?? items[0];
        setAttachment({ id: pending ?? (item && attachedID(item)), guarded: !!pending || !!current });
      })
      .catch(() => {
        // Standalone Sessions may have no mailbox or subscription service. Preserve the
        // guard when Inspect Session already established the link before navigating.
        if (!controller.signal.aborted) setAttachment({ id: fallback, guarded: !!fallback, failed: true });
      });
    return () => controller.abort();
  }, [session, pending, fallback]);
  return attachment;
}

export function BackToThread({ session, id }: { session: string; id: string }): JSX.Element {
  const { rows } = useOperatorThreadStates();
  const title = rows?.get(id)?.title || id;
  return (
    <Anchor
      size="sm"
      component={Link}
      to={threadPath(id, session)}
      aria-label="Back to Thread"
      title="Back to Thread"
      style={{ display: "inline-flex", alignItems: "center", gap: 4 }}
    >
      <IconMessages aria-hidden="true" />
      <Text component="span" c="dimmed">
        {title}
      </Text>
      <IconArrowLeft aria-hidden="true" />
    </Anchor>
  );
}

// One watch per candidate Session, independent of how many loaded Threads share its Identity.
function SessionLinks({
  session,
  report,
}: {
  session: string;
  report: (session: string, items: MailboxSubscription[] | null) => void;
}): null {
  const [connection, setConnection] = useState<StreamConnection | null>(null);
  useEffect(() => {
    const subscriptions = new Map<string, MailboxSubscription>();
    let timer: number | undefined;
    function publishLinks() {
      window.clearTimeout(timer);
      let next = Infinity;
      for (const sub of subscriptions.values()) {
        if (sub.expiresAt && !deliveryStopped(sub)) next = Math.min(next, Number(sub.expiresAt.seconds) * 1000);
      }
      report(session, [...subscriptions.values()]);
      if (Number.isFinite(next)) timer = window.setTimeout(publishLinks, Math.min(2147483647, next - Date.now()));
    }
    const stop = followDispatcherSubscriptions(
      session,
      (sub) => {
        if (!attachedID(sub)) return;
        subscriptions.set(sub.subscriptionId, sub);
        publishLinks();
      },
      () => {
        subscriptions.clear();
        publishLinks();
      },
      setConnection
    );
    return () => {
      stop();
      window.clearTimeout(timer);
      report(session, null);
    };
  }, [session, report]);
  useOptionalStreamStatus("Thread attachments", connection);
  return null;
}

// Both the sidebar and /threads can be mounted. Keep a single set of attachment watches
// and a single preview budget, released when neither list is active.
function useIndexDetails() {
  const [readers, setReaders] = useState(0);
  const subscribe = useCallback(() => {
    setReaders((n) => n + 1);
    return () => setReaders((n) => n - 1);
  }, []);
  const active = readers > 0;
  const inventory = useThreadInventory();
  const threads = inventory?.items ?? [];
  const [readPreview] = useState(previewReader);
  const previews = useQueries({
    queries: threads.map((thread) => ({
      queryKey: ["thread-preview", thread.threadId, thread.lastChange.toString()],
      enabled: active && thread.lastChange > 0n,
      staleTime: Infinity,
      gcTime: 60_000,
      queryFn: ({ signal }: { signal: AbortSignal }) => readPreview(thread.threadId, signal),
    })),
  });
  const items = threads.map((thread, i) => ({
    thread,
    preview:
      thread.lastChange === 0n
        ? "No messages yet"
        : (previews[i]?.data ?? (previews[i]?.error ? "Preview unavailable" : "")),
  }));

  // A direct URL may open a Thread outside the loaded index pages.
  const [openThread, setOpenThread] = useState<{ id: string; uid: string }>();
  const [linkedSession, setLinkedSession] = useState<string>();
  const identities = new Set(active ? items.map(({ thread }) => thread.agent?.uid).filter(Boolean) : []);
  if (openThread) identities.add(openThread.uid);
  const sessions = useSessionInventory();
  const candidates = (sessions?.sessions ?? []).filter((s) => identities.has(s.identity?.uid));
  const [subscriptions, setSubscriptions] = useState(new Map<string, MailboxSubscription[]>());
  const report = useCallback((session: string, items: MailboxSubscription[] | null) => {
    setSubscriptions((old) => {
      const next = new Map(old);
      if (items) next.set(session, items);
      else next.delete(session);
      return next;
    });
  }, []);
  // One mailbox watch per linked Session across both lists and the open conversation.
  const visible = new Set(active ? threads.map((thread) => thread.threadId) : []);
  if (openThread) visible.add(openThread.id);
  const linked = new Set<string>();
  const confirmClose = new Set<string>();
  for (const { sessionId, status } of candidates) {
    for (const sub of subscriptions.get(sessionId) ?? []) {
      const id = attachedID(sub);
      if (!id || !visible.has(id) || deliveryStopped(sub) || sub.accepted === false) continue;
      linked.add(sessionId);
      if (status?.admission !== Admission.CLOSED) confirmClose.add(id);
    }
  }
  if (linkedSession) {
    linked.add(linkedSession);
    if (
      openThread &&
      sessions?.sessions?.find((s) => s.sessionId === linkedSession)?.status?.admission !== Admission.CLOSED
    )
      confirmClose.add(openThread.id);
  }
  const notices = useThreadNotices([...linked]);
  return {
    subscribe,
    confirmClose,
    setOpenThread,
    setLinkedSession,
    notices,
    candidates,
    items,
    subscriptions,
    report,
  };
}

function previewReader() {
  let free = 4;
  const waiting: Array<() => void> = [];
  return async (id: string, signal: AbortSignal) => {
    if (free) free--;
    else await new Promise<void>((resolve) => waiting.push(resolve));
    try {
      signal.throwIfAborted();
      return (await readThread(id, undefined, 1, signal)).messages[0]?.body ?? "No messages yet";
    } finally {
      const next = waiting.shift();
      if (next) next();
      else free++;
    }
  };
}

const IndexDetails = createContext<ReturnType<typeof useIndexDetails> | null>(null);

export function ThreadIndexProvider({ children }: { children: ReactNode }): JSX.Element {
  const details = useIndexDetails();
  const { candidates, report } = details;
  return (
    <IndexDetails.Provider value={details}>
      {candidates.map(({ sessionId }) => (
        <SessionLinks key={sessionId} session={sessionId} report={report} />
      ))}
      {children}
    </IndexDetails.Provider>
  );
}

function lifecycleChange(id: string, closed: boolean) {
  return itemMutation("authored-thread", id, "lifecycle", `${closed ? "Reopen" : "Close"} Thread ${id.slice(0, 8)}`);
}

function LifecycleFailure({ id }: { id: string }): JSX.Element | null {
  const { error } = useMutationProgress(lifecycleChange(id, false).mutationKey);
  return <ChangeFailure size="xs" error={error} />;
}

function ThreadActions({
  thread,
  current,
  placement,
  rowName,
}: {
  thread: Thread;
  current: boolean;
  placement: "row" | "title" | "inline";
  rowName?: string;
}): JSX.Element {
  const details = useContext(IndexDetails);
  const [confirming, setConfirming] = useState(false);
  const closed = !!thread.closedAt;
  const change = lifecycleChange(thread.threadId, closed);
  const { pending, shownBy } = useMutationProgress(change.mutationKey);
  const { mutate } = useMutation({
    ...change,
    mutationFn: () =>
      threads.setThreadClosed({
        threadId: thread.threadId,
        closed: !closed,
        expectedLifecycleVersion: thread.lifecycleVersion,
      }),
  });
  const disabled = !current || pending;
  const label = closed ? "Reopen Thread" : "Close Thread";
  const activate = () => (!closed && details?.confirmClose.has(thread.threadId) ? setConfirming(true) : mutate());
  if (placement === "inline")
    return (
      <Button variant="light" size="xs" ref={shownBy} disabled={disabled} loading={pending} onClick={() => mutate()}>
        Reopen Thread
      </Button>
    );
  return (
    <>
      {placement === "row" ? (
        <Tooltip label={label} withArrow>
          <ActionIcon
            ref={shownBy}
            className="agentplane-thread-list-row-action"
            size="xs"
            variant="subtle"
            aria-label={`${label}: ${rowName}`}
            disabled={disabled}
            loading={pending}
            onClick={activate}
          >
            {closed ? <IconArchiveOff /> : <IconArchive />}
          </ActionIcon>
        </Tooltip>
      ) : (
        <Menu position="bottom-end">
          <Menu.Target>
            <ActionIcon
              ref={shownBy}
              size="sm"
              variant="subtle"
              color="gray"
              aria-label="Thread actions"
              disabled={disabled}
              loading={pending}
            >
              <IconDotsVertical size={16} />
            </ActionIcon>
          </Menu.Target>
          <Menu.Dropdown>
            <Menu.Item
              disabled={disabled}
              leftSection={closed ? <IconArchiveOff /> : <IconArchive />}
              onClick={activate}
            >
              {label}
            </Menu.Item>
          </Menu.Dropdown>
        </Menu>
      )}
      <Modal opened={confirming && !closed} onClose={() => setConfirming(false)} title="Close Thread?" size="sm">
        <Text size="sm">
          This makes the conversation read-only for everyone. Any attached Session keeps running, but cannot post a
          reply until you reopen the Thread.
        </Text>
        <Group justify="flex-end" mt="md">
          <Button variant="default" onClick={() => setConfirming(false)}>
            Cancel
          </Button>
          <Button
            disabled={disabled}
            onClick={() => {
              setConfirming(false);
              mutate();
            }}
          >
            Close Thread
          </Button>
        </Group>
      </Modal>
    </>
  );
}

export function ThreadIndex({ onNavigate, active = true }: { onNavigate?: () => void; active?: boolean }): JSX.Element {
  const location = useLocation();
  const navigate = useNavigate();
  const compact = !!onNavigate;
  const [waitingSince] = useState(() => streamRegistry.now());
  const inventory = useThreadInventory();
  const details = useContext(IndexDetails);
  if (!details) throw new Error("Thread index requires ThreadIndexProvider");
  const { subscribe, candidates, items, subscriptions, notices } = details;
  useEffect(() => (active ? subscribe() : undefined), [subscribe, active]);
  const live = useRequiredSessionsLive();
  const hasNextPage = inventory?.more;
  const expand = inventory?.expand;
  const { rows: threadStates, status } = useOperatorThreadStates();
  function unread(thread: Thread) {
    const change = threadStates?.get(thread.threadId)?.seenChange ?? 0n;
    return threadStates !== null && change < thread.lastChange ? (
      <span role="img" aria-label="Unread changes" className="authored-unread" />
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

  function indicators(thread: Thread) {
    const matching = (past: boolean) =>
      candidates.filter(({ sessionId }) =>
        subscriptions
          .get(sessionId)
          ?.some(
            (sub) =>
              attachedID(sub) === thread.threadId &&
              (past ? sub.accepted && deliveryStopped(sub) : sub.accepted !== false && !deliveryStopped(sub))
          )
      );
    const current = matching(false);
    const badge = unread(thread);
    if (!current.length) {
      const past = matching(true);
      if (past.length && past.every((s) => s.status?.archived)) {
        return [
          <ThreadStatusIndicator
            key="archived"
            authoredId={thread.threadId}
            kind="archived"
            label="Previous session archived"
            unreadBadge={badge}
          />,
        ];
      }
      const label = past.length ? "Session link inactive" : "No confirmed session link";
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
        live.snapshot?.threads.find((t) => t.metadata.threadId === session.sessionId) ?? sessionThreadView(session);
      return (
        <span
          key={session.sessionId}
          title={view.metadata.name || session.sessionId}
          style={{ display: "inline-flex" }}
        >
          <ThreadStatusIndicator
            authoredId={index === 0 ? thread.threadId : undefined}
            unreadBadge={index === 0 ? badge : null}
            status={notices.bySession.get(session.sessionId)}
            live={notices.live.has(session.sessionId)}
            {...threadDisplayStatus(view, sessionActivityFresh(live))}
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
      {items.map(({ thread, preview }) => {
        const path = "/threads/" + encodeURIComponent(thread.threadId);
        const [leading, ...more] = indicators(thread);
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
        const actions = (
          <ThreadActions
            placement="row"
            rowName={rowName}
            key={thread.lifecycleVersion.toString()}
            thread={thread}
            current={inventory?.current === true}
          />
        );
        const closed = thread.closedAt && (
          <Text component="span" size="xs" fw={600}>
            Closed
          </Text>
        );
        return compact ? (
          <div key={thread.threadId}>
            <div
              className={"agentplane-thread-list-row" + (location.pathname === path ? " current" : "")}
              onClick={({ target, currentTarget }) => {
                // Leave the link, buttons and portaled confirmation dialog to their own handlers.
                if (!(target instanceof Element) || !currentTarget.contains(target) || target.closest("a, button"))
                  return;
                onNavigate();
                void navigate(path);
              }}
            >
              {leading}
              <span className="agentplane-concept-icon">
                <IconMessages aria-hidden="true" />
              </span>
              <Anchor
                component={Link}
                className="agentplane-thread-list-row-text"
                to={path}
                onClick={onNavigate}
                c="inherit"
                size="xs"
                underline="never"
              >
                <Group wrap="nowrap" gap="xs" w="100%">
                  <span className="agentplane-thread-list-row-name">{rowName}</span>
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
          <Paper className="authored-thread-row" key={thread.threadId} p="md" withBorder>
            <Group gap="xs">
              {leading}
              <span className="agentplane-concept-icon">
                <IconMessages aria-hidden="true" />
              </span>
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
    <div className="agentplane-thread-list">
      <div className="agentplane-thread-list-filters">{showClosed}</div>
      <div className="agentplane-thread-list-results">{results}</div>
    </div>
  ) : (
    <Stack w="100%">
      <TopbarTitle>Authored Threads</TopbarTitle>
      <Title order={2}>Authored Threads</Title>
      {showClosed}
      {results}
    </Stack>
  );
}

function InspectLink({
  session,
  id,
  label = "Inspect Session",
  titleText,
}: {
  session: string;
  id: string;
  label?: string;
  /** The Session's title, shown dimmed beside the icon; falls back to the id. */
  titleText?: string;
}): JSX.Element {
  return (
    <Anchor
      component={Link}
      to={"/sessions/" + encodeURIComponent(session)}
      state={{ fromThread: id }}
      size="sm"
      aria-label={label}
      title={label}
      style={{ display: "inline-flex", alignItems: "center", gap: 4, whiteSpace: "nowrap" }}
    >
      <IconLogs aria-hidden="true" />
      <Text component="span" c="dimmed">
        {titleText ?? session}
      </Text>
      <IconArrowRight aria-hidden="true" />
    </Anchor>
  );
}

function DiscoverSessions({ id, uid }: { id: string; uid: string }): JSX.Element {
  const details = useContext(IndexDetails);
  const live = useRequiredSessionsLive();
  if (!details) return <></>;
  const { candidates, subscriptions, notices } = details;
  const current = candidates.filter(
    ({ sessionId, identity }) =>
      identity?.uid === uid &&
      subscriptions
        .get(sessionId)
        ?.some((sub) => attachedID(sub) === id && !deliveryStopped(sub) && sub.accepted !== false)
  );
  return (
    <>
      {current.map((session, index) => {
        const { sessionId } = session;
        const view =
          live.snapshot?.threads.find((t) => t.metadata.threadId === sessionId) ?? sessionThreadView(session);
        return (
          <Group key={sessionId} gap="xs" wrap="nowrap">
            <ThreadStatusIndicator
              authoredId={index === 0 ? id : undefined}
              status={notices.bySession.get(sessionId)}
              live={notices.live.has(sessionId)}
              {...threadDisplayStatus(view, sessionActivityFresh(live))}
            />
            <InspectLink
              session={sessionId}
              id={id}
              titleText={view.metadata.name ?? sessionId}
              label={current.length > 1 ? "Inspect " + sessionId.slice(0, 8) : undefined}
            />
          </Group>
        );
      })}
    </>
  );
}

export function AuthoredRoute(): JSX.Element {
  const { id = "" } = useParams();
  const [params] = useSearchParams();
  const session = params.get("session") ?? sessionStorage.getItem("agentplane:authored:session:" + id) ?? "";
  const drafts = useComposerDrafts(id, "authored");
  return <Messenger key={id + ":" + session} id={id} session={session} drafts={drafts} />;
}

function useDelivery(id: string, session: string) {
  const [connection, setConnection] = useState<StreamConnection | null>(null);
  // This Thread's subscription as the watch last caught up on it: "" while it delivers, else what holds it up;
  // undefined if there is none, or before the watch first catches up.
  const [delivery, setDelivery] = useState<string>();
  const [currentSession, setCurrentSession] = useState<string>();
  const [observed, setObserved] = useState(false);
  const [caughtUp, setCaughtUp] = useState(false);
  const status = useOptionalStreamStatus("Thread delivery", connection);
  useEffect(() => {
    if (!session) return;
    let expiry: number | undefined;
    let current: MailboxSubscription | undefined;
    let ready = false;
    function publish() {
      window.clearTimeout(expiry);
      setObserved(true);
      if (!current) {
        setCurrentSession(undefined);
        setDelivery(undefined);
        return;
      }
      sessionStorage.setItem("agentplane:authored:session:" + id, session);
      const stopped = deliveryStopped(current);
      setCurrentSession(!stopped && current.accepted !== false ? session : undefined);
      setDelivery(
        stopped
          ? "Delivery stopped"
          : current.accepted === false
            ? "Subscription declined"
            : current.accepted
              ? ""
              : "Waiting for notifications"
      );
      if (!stopped && current.expiresAt)
        expiry = window.setTimeout(
          publish,
          Math.min(2147483647, Number(current.expiresAt.seconds) * 1000 - Date.now())
        );
    }
    const stop = followConnect(
      (options) => sessionDispatcherClient.watchSubscriptions({ sessionId: session }, options),
      {
        onOpen: () => {
          current = undefined;
          ready = false;
          setCaughtUp(false);
          window.clearTimeout(expiry);
        },
        onConnection: setConnection,
        onFrame: ({ frame }) => {
          if (frame.case === "upsert" && attachedID(frame.value) === id) {
            current = frame.value;
            if (ready) publish();
          } else if (frame.case === "caughtUp") {
            ready = true;
            publish();
            setCaughtUp(true);
          }
        },
      }
    );
    return () => {
      stop();
      window.clearTimeout(expiry);
    };
  }, [session, id]);
  return { delivery, currentSession, observed, status, stale: !caughtUp || connection?.phase !== "live" };
}

// Only the end of the actual conversation acknowledges a checkpoint. Virtualization
// may mount an overscan row before it scrolls into view.
function readChange(id: string): ReturnType<typeof itemMutation> {
  return itemMutation("authored-thread", id, "seen", `Mark Thread ${id.slice(0, 8)} read`);
}

function ReadProgress({ id }: { id: string }): JSX.Element | null {
  const { mutationKey } = readChange(id);
  const { pending, shownBy } = useMutationProgress(mutationKey);
  return pending ? (
    <span ref={shownBy}>
      <PendingMark mutationKey={mutationKey} />
    </span>
  ) : null;
}

function ReadFailure({ id }: { id: string }): JSX.Element | null {
  const { error } = useMutationProgress(readChange(id).mutationKey);
  return <ChangeFailure size="xs" error={error && `Could not mark read: ${error}`} />;
}

function ThreadReadMarker({ id, change }: { id: string; change: bigint }): JSX.Element {
  const { mutate } = useMutation({
    ...readChange(id),
    mutationFn: (seenChange: bigint) => appServiceClient.markThreadSeen({ threadId: id, seenChange }),
    retry: (attempt, error) =>
      attempt < 3 &&
      error instanceof ConnectError &&
      [Code.Unavailable, Code.DeadlineExceeded, Code.ResourceExhausted].includes(error.code),
  });
  const target = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!target.current || !change) return;
    let visible = false;
    let timer: number | undefined;
    let sent = false;
    function schedule() {
      window.clearTimeout(timer);
      if (!sent && visible && document.visibilityState === "visible" && document.hasFocus())
        timer = window.setTimeout(() => {
          sent = true;
          mutate(change, {
            onError: () => {
              sent = false;
            },
          });
        }, 400);
    }
    const observer = new IntersectionObserver(([entry]) => {
      visible = !!entry?.isIntersecting;
      schedule();
    });
    observer.observe(target.current);
    window.addEventListener("focus", schedule);
    window.addEventListener("blur", schedule);
    window.addEventListener("online", schedule);
    document.addEventListener("visibilitychange", schedule);
    return () => {
      observer.disconnect();
      window.clearTimeout(timer);
      window.removeEventListener("focus", schedule);
      window.removeEventListener("blur", schedule);
      window.removeEventListener("online", schedule);
      document.removeEventListener("visibilitychange", schedule);
    };
  }, [id, change, mutate]);
  return <div ref={target} aria-hidden="true" style={{ height: 1 }} />;
}

function Messenger({ id, session, drafts }: { id: string; session: string; drafts: ComposerDraftState }): JSX.Element {
  const client = useQueryClient();
  const [ready, setReady] = useState(() => sessionStorage.getItem(pendingThread(session)) !== id);
  const { delivery, currentSession, observed, status: deliveryStatus, stale } = useDelivery(id, ready ? session : "");
  const linked = delivery !== undefined;
  const details = useContext(IndexDetails);
  const setLinkedSession = details?.setLinkedSession;
  useEffect(() => {
    setLinkedSession?.(currentSession);
    return () => setLinkedSession?.(undefined);
  }, [currentSession, setLinkedSession]);
  const liveThreads = useRequiredSessionsLive();
  const attached = linked ? liveThreads.snapshot?.threads.find((t) => t.metadata.threadId === session) : undefined;
  const fresh = !stale && sessionActivityFresh(liveThreads);
  const status = threadDisplayStatus(attached, fresh);
  const activeTurn = observedSession(attached, fresh)?.activeTurnId || null;
  const [retry, setRetry] = useState(0);
  const [setupError, setSetupError] = useState("");
  // When the reader began waiting for the Thread: its setup, then its first messages and subscription.
  const [waitingSince, setWaitingSince] = useState(() => streamRegistry.now());
  const [thread, setThread] = useState<Thread>();
  // Even a direct Session link may have other attached Sessions outside the visible list.
  const setOpenThread = details?.setOpenThread;
  const uid = thread?.agent?.uid;
  useEffect(() => {
    if (!uid) return;
    setOpenThread?.({ id, uid });
    return () => setOpenThread?.(undefined);
  }, [id, uid, setOpenThread]);
  const [messages, setMessages] = useState<Message[]>([]);
  const [limit, setLimit] = useState(50);
  // When the reader last asked for earlier messages. Asking reopens the watch for more of them: until it sends
  // them, it is loading that page, not reconnecting.
  const [olderSince, setOlderSince] = useState<number | null>(null);
  const loadingOlder =
    olderSince !== null && messages.length > 0 && messages.length < limit && messages[0].position > 1n;
  const [connection, setConnection] = useState<StreamConnection | null>(null);
  const messagesStatus = useOptionalStreamStatus("Thread messages", connection);
  // Sending and editing wait for a current read of the messages.
  const unavailable =
    connection?.phase === "reconnecting" || (!!thread && connection?.phase !== "live" && !loadingOlder);
  const [editBody, setEditBody] = useState("");
  const [edit, setEdit] = useState<Message | null>(null);
  const [prior, setPrior] = useState<Message | null>(null);
  const editChange = itemMutation("authored-message", edit?.messageId ?? "", "edit", "Save message edit");
  const saveEdit = useMutation({
    ...editChange,
    mutationFn: ({ key, text, target }: { key: string; text: string; target: Message }) =>
      publish(id, key, text, target),
  });
  const editProgress = useMutationProgress(editChange.mutationKey);
  const sending = drafts.posting || editProgress.pending;
  const [error, setError] = useState("");
  const editKey = useRef("");
  const body = edit ? editBody : (drafts.editor?.text ?? "");
  useEffect(() => {
    if (ready) return;
    let live = true;
    void setupThread(id, session).then(
      () => {
        if (live) {
          setReady(true);
          void client.invalidateQueries({ queryKey: ["authored-links", session] });
        }
      },
      (e) => {
        if (live) setSetupError(displayableError(e));
      }
    );
    return () => {
      live = false;
    };
  }, [id, session, ready, retry, client]);

  useEffect(() => {
    if (!ready) return;
    setConnection({ phase: "connecting", since: Date.now() });
    return followMessages(id, limit, {
      onConnection: setConnection,
      onFrame: ({ thread, messages }) => {
        setThread(thread);
        setMessages(messages);
      },
    });
  }, [id, limit, ready]);

  const threadStates = useOperatorThreadStates();
  const changeTitle = itemMutation("authored-thread", id, "rename", "Rename Thread");
  const rename = useMutation({
    ...changeTitle,
    mutationFn: (name: string | null) => appServiceClient.setThreadTitle({ threadId: id, title: name ?? "" }),
  });
  const lastChange = thread?.lastChange;

  function updateEdit(text: string, target: Message | null) {
    editKey.current = "";
    setEditBody(text);
    setEdit(target);
    setError("");
  }
  async function send() {
    setError("");
    try {
      if (edit) {
        editKey.current ||= crypto.randomUUID();
        await saveEdit.mutateAsync({ key: editKey.current, text: body, target: edit });
        updateEdit("", null);
      } else {
        await drafts.post((revisionId, text) => publish(id, revisionId, text, null));
      }
    } catch (e) {
      setError(displayableError(e));
    }
  }
  async function previous(m: Message) {
    try {
      setPrior((await revision(id, m, m.revision - 1n)) ?? null);
    } catch (e) {
      setError(displayableError(e));
    }
  }
  const latest = messages.find((m) => m.messageId === edit?.messageId);
  const conflict = edit && latest && edit.revision !== latest.revision;
  const canSend = !thread?.closedAt && !!body.trim() && !sending && !unavailable && !conflict;
  return (
    <Stack flex={1} mih={0} pt="md" w="100%" gap="md" style={{ overflowWrap: "anywhere" }}>
      <TopbarTitle>
        <Group gap="xs" wrap="nowrap" miw={0}>
          {linked && (
            <ThreadStatusIndicator
              authoredId={id}
              {...status}
              status={currentSession ? details?.notices.bySession.get(currentSession) : undefined}
              live={!!currentSession && details?.notices.live.has(currentSession)}
            />
          )}
          {/* The status mark waits for the subscription that links this Thread to its Session. */}
          {!observed && session !== "" && <Placeholder waitingFor="Thread delivery" since={waitingSince} shape="dot" />}
          <InlineName
            className="agentplane-thread-title-name"
            label="Thread name"
            name={threadStates.rows?.get(id)?.title || null}
            placeholder={thread?.agent?.name || "Thread"}
            maxLength={200}
            // The rename is addressed by Thread ID and needs no current watch, so
            // editing stays available through a reconnect instead of going dead.
            disabled={!thread}
            mark={<PendingMark mutationKey={changeTitle.mutationKey} />}
            onCommit={(name) => rename.mutate(name)}
          />
          <ReadProgress id={id} />
          {linked ? (
            <InspectLink session={session} id={id} titleText={attached?.metadata.name ?? session} />
          ) : (
            thread?.agent?.uid && <DiscoverSessions id={id} uid={thread.agent.uid} />
          )}
        </Group>
      </TopbarTitle>
      <TopbarActions>
        {thread && (
          <ThreadActions
            placement="title"
            key={thread.lifecycleVersion.toString()}
            thread={thread}
            current={connection?.phase === "live"}
          />
        )}
      </TopbarActions>
      <LifecycleFailure id={id} />
      <ReadFailure id={id} />
      <ChangeFailure error={useMutationProgress(changeTitle.mutationKey).error} />
      {observed && delivery !== "" && deliveryStatus && (
        <LastSeen status={deliveryStatus}>
          <Text size="sm" c="dimmed">
            {delivery ?? "No subscription"}
          </Text>
        </LastSeen>
      )}
      {!ready && setupError && (
        <>
          <Text role="alert">{setupError}</Text>
          <Button
            onClick={() => {
              setSetupError("");
              setWaitingSince(streamRegistry.now());
              setRetry((n) => n + 1);
            }}
          >
            Retry Thread setup
          </Button>
        </>
      )}
      {!thread && !setupError && (
        <Placeholder
          waitingFor={ready ? "Thread messages" : "Thread setup"}
          since={waitingSince}
          shape="lines"
          count={6}
        />
      )}
      {thread && messagesStatus && (
        <>
          {!messages.length && (
            <Text c="dimmed">
              Only messages you and the agent post appear here. Inspect Session shows the agent’s work.
            </Text>
          )}
          <LastSeen status={messagesStatus} fill>
            <VirtualizedHistory
              scopeId={"authored:" + id}
              label="Thread messages"
              showJumpToLatest
              earlier={{
                available: !unavailable && (messages[0]?.position ?? 1n) > 1n,
                loading: loadingOlder,
                load: () => {
                  if (loadingOlder) return;
                  setOlderSince(streamRegistry.now());
                  setLimit(messages.length + 50);
                },
                placeholder: (
                  <Placeholder
                    waitingFor="Earlier messages"
                    since={loadingOlder ? olderSince : null}
                    shape="lines"
                    count={3}
                  />
                ),
              }}
              rows={messages.map((m) => ({ key: m.messageId, revision: m.revision.toString(), value: m }))}
              renderRow={(m) => {
                const edited = m.revision > 1n && (
                  <Button size="compact-xs" variant="subtle" onClick={() => void previous(m)}>
                    Edited · v{m.revision.toString()}
                  </Button>
                );
                return (
                  <Stack gap="xs">
                    {m.agent ? (
                      <>
                        {edited}
                        <Markdown source={m.body} openLinksInNewTab />
                      </>
                    ) : (
                      <UserMessage
                        aside={edited}
                        bubbleAttributes={{ className: "authored-bubble", tabIndex: -1 }}
                        overlay={
                          thread.closedAt ? null : (
                            <ActionIcon
                              className="authored-edit"
                              size="sm"
                              variant="subtle"
                              aria-label="Edit"
                              title="Edit"
                              disabled={!!body || sending || unavailable}
                              onClick={() => updateEdit(m.body, m)}
                            >
                              <IconPencil />
                            </ActionIcon>
                          )
                        }
                      >
                        <Markdown source={m.body} openLinksInNewTab />
                      </UserMessage>
                    )}
                    {m.messageId === messages.at(-1)?.messageId &&
                      !!lastChange &&
                      lastChange > (threadStates.rows?.get(id)?.seenChange ?? 0n) && (
                        <ThreadReadMarker id={id} change={lastChange} />
                      )}
                  </Stack>
                );
              }}
            />
          </LastSeen>
          {thread.revoked && <Text c="orange">Agent access revoked</Text>}
          {thread.closedAt ? (
            <Group justify="space-between" py="sm">
              <Text size="sm" fw={600}>
                Closed
              </Text>
              <ThreadActions thread={thread} placement="inline" current={connection?.phase === "live"} />
            </Group>
          ) : (
            <Stack gap="xs" py="sm">
              {edit && (
                <Group>
                  <Text>Editing v{edit.revision.toString()}</Text>
                  <Button disabled={sending} variant="subtle" onClick={() => updateEdit("", null)}>
                    Cancel edit
                  </Button>
                </Group>
              )}
              {conflict && (
                <>
                  <Text role="alert">Message changed. Review the latest text before replacing it: {latest.body}</Text>
                  <Button variant="light" onClick={() => updateEdit(body, latest)}>
                    Keep draft and edit v{latest.revision.toString()}
                  </Button>
                </>
              )}

              <Composer
                drafts={edit ? undefined : drafts}
                placeholder={
                  edit
                    ? "Enter saves, Shift+Enter for a new line"
                    : "Message " + (thread.agent?.name ?? "agent") + "… Enter sends, Shift+Enter for a new line"
                }
                value={body}
                readOnly={edit ? sending : !drafts.verified}
                onChange={(text) => {
                  if (edit) updateEdit(text, edit);
                  else {
                    setError("");
                    drafts.change(text);
                  }
                }}
                activeTurn={activeTurn}
                onInterrupt={(turn) =>
                  void interruptTurn(session, crypto.randomUUID(), turn).catch((e) => setError(displayableError(e)))
                }
                canSend={canSend}
                sending={sending}
                sendRef={editProgress.shownBy}
                label={edit ? "Save edit" : "Send"}
                onSend={() => void send()}
              />
              <VisuallyHidden role="status">{sending ? "Sending…" : null}</VisuallyHidden>
              {error && <Text role="alert">{error}</Text>}
            </Stack>
          )}
        </>
      )}
      <Modal opened={!!prior} onClose={() => setPrior(null)} title={"Revision " + (prior?.revision.toString() ?? "")}>
        {prior && (
          <Stack>
            <Markdown source={prior.body} openLinksInNewTab />
            {prior.revision > 1n && <Button onClick={() => void previous(prior)}>Earlier revision</Button>}
          </Stack>
        )}
      </Modal>
    </Stack>
  );
}
