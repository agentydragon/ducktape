import {
  ActionIcon,
  Anchor,
  Button,
  Group,
  Modal,
  Paper,
  Stack,
  Text,
  Textarea,
  TextInput,
  Title,
  VisuallyHidden,
} from "@mantine/core";
import { useInfiniteQuery, useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { type JSX, useState, useEffect, useRef } from "react";
import { Link, useLocation, useParams, useSearchParams } from "react-router";
import { Markdown } from "../../../util/frontend/markdown";
import { VirtualizedHistory } from "../../../util/frontend/transcript/virtualized_history";
import type { Message, Thread } from "../../thread_service/api/threads_pb";
import { followConnect } from "../transport/connect";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import type { MailboxSubscription } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { streamRegistry, useOptionalStreamStatus } from "../transport/stream_status";
import type { StreamConnection } from "../transport/stream_reader";
import { displayableError } from "../transport/client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { TopbarTitle } from "../shell/topbar";
import { interruptTurn } from "./client";
import { UserMessage } from "../../../util/frontend/transcript/message";
import "./authored.css";
import "./thread_title.css";
import { appServiceClient } from "../transport/app_service_client";
import { InlineName } from "../ui/inline_name";
import { PendingMark } from "../ui/pending_mark";
import { ChangeFailure } from "../ui/change_failure";
import { IconArchive, IconPencil } from "../ui/icons";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonText } from "../ui/placeholder";
import { COMPOSER_MIN_ROWS, ComposerActions, DraftPicker } from "./composer";
import { useComposerDrafts, type ComposerDraftState } from "./composer_drafts";
import { useRequiredThreadsLive } from "./live";
import { threadDisplayStatus, sessionActivityFresh, observedSession } from "./thread_status";
import { ThreadStatusIndicator } from "./thread_status_indicator";
import {
  attachedID,
  attachments,
  currentAttachment,
  deliveryStopped,
  followMessages,
  listThreads,
  THREAD_PAGE_SIZE,
  pendingThread,
  publish,
  readThread,
  revision,
  setupThread,
  threadPath,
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
  return (
    <Anchor size="sm" component={Link} to={threadPath(id, session)}>
      Back to Thread
    </Anchor>
  );
}

function threadPreferences(threadIds: string[], enabled: boolean) {
  return {
    queryKey: ["thread-preferences", threadIds],
    enabled,
    refetchInterval: 30000,
    queryFn: async ({ signal }: { signal: AbortSignal }) => {
      const { preferences } = await appServiceClient.batchGetThreadPreferences({ threadIds }, { signal });
      return threadIds.map(
        (id) => [id, { title: preferences[id]?.title ?? "", seenChange: preferences[id]?.seenChange ?? 0n }] as const
      );
    },
  };
}

export function ThreadIndex({ onNavigate, active = true }: { onNavigate?: () => void; active?: boolean }): JSX.Element {
  const [search, setSearch] = useState("");
  const location = useLocation();
  const compact = !!onNavigate;
  const client = useQueryClient();
  const [waitingSince] = useState(() => streamRegistry.now());
  const { data, error, isFetching, hasNextPage, fetchNextPage, refetch, isFetchNextPageError } = useInfiniteQuery({
    queryKey: ["authored-index"],
    enabled: active,
    staleTime: 0,
    refetchInterval: 30_000,
    refetchOnWindowFocus: true,
    gcTime: 0,
    initialPageParam: "",
    queryFn: async ({ pageParam }) => {
      const threads = await listThreads(pageParam);
      return Promise.all(
        threads.map(async (thread) => ({
          thread,
          preview: await client.fetchQuery({
            queryKey: ["thread-preview", thread.threadId, thread.lastChange.toString()],
            staleTime: Infinity,
            queryFn: async () =>
              (await readThread(thread.threadId, undefined, 1)).messages[0]?.body ?? "No messages yet",
          }),
        }))
      );
    },
    getNextPageParam: (page) => (page.length === THREAD_PAGE_SIZE ? page.at(-1)?.thread.threadId : undefined),
  });
  const items = data?.pages.flat() ?? [];
  const pages = useQueries({
    queries: (data?.pages ?? [])
      .filter((page) => page.length > 0)
      .map((page) =>
        threadPreferences(
          page.map((item) => item.thread.threadId),
          active
        )
      ),
  });
  const preferences = new Map(pages.flatMap((result) => result.data ?? []));
  function unread(thread: Thread) {
    const change = preferences.get(thread.threadId)?.seenChange;
    return change !== undefined && change < thread.lastChange ? (
      <span role="img" aria-label="Unread changes" className="authored-unread" />
    ) : null;
  }
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!active || !end.current || !hasNextPage || isFetching || error) return;
    const observer = new IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting) void fetchNextPage({ cancelRefetch: false });
    });
    observer.observe(end.current);
    return () => observer.disconnect();
  }, [active, hasNextPage, isFetching, error, fetchNextPage, items.length]);

  const live = useRequiredThreadsLive();
  const identities = new Set(items.map(({ thread }) => thread.agent?.uid).filter(Boolean));
  const candidates = (live.snapshot?.threads ?? []).filter((t) => identities.has(t.session?.identity?.uid));
  const links = useQueries({
    queries: candidates.map(({ metadata }) => ({
      queryKey: ["authored-links", metadata.threadId],
      enabled: active,
      queryFn: ({ signal }: { signal: AbortSignal }) => attachments(metadata.threadId, signal),
      staleTime: 30000,
      gcTime: 60000,
    })),
  });
  function indicators(id: string) {
    return candidates.map((candidate, index) => {
      if (!links[index]?.data?.some((sub) => attachedID(sub) === id && !deliveryStopped(sub) && sub.accepted !== false))
        return null;
      const { threadId, archived } = candidate.metadata;
      return (
        <span key={threadId} title={candidate.metadata.name || threadId}>
          <ThreadStatusIndicator threadId={threadId} {...threadDisplayStatus(candidate, sessionActivityFresh(live))} />
          {archived && <IconArchive role="img" aria-label="Archived session" size={14} />}
        </span>
      );
    });
  }
  const rows = (
    <>
      {items
        .filter(({ thread, preview }) =>
          [thread.threadId, preferences.get(thread.threadId)?.title, thread.agent?.name, preview]
            .join(" ")
            .toLowerCase()
            .includes(search.toLowerCase().trim())
        )
        .map(({ thread, preview }) =>
          compact ? (
            <Anchor
              key={thread.threadId}
              component={Link}
              className={
                "agentplane-thread-list-row" + (location.pathname === "/threads/" + thread.threadId ? " current" : "")
              }
              to={"/threads/" + encodeURIComponent(thread.threadId)}
              onClick={onNavigate}
              size="xs"
              underline="never"
            >
              {unread(thread)}
              {indicators(thread.threadId)}
              <div className="agentplane-thread-list-row-text">
                <span className="agentplane-thread-list-row-name">
                  {preferences.get(thread.threadId)?.title ||
                    `${thread.agent?.name ?? "Thread"} · ${thread.threadId.slice(0, 8)}`}
                </span>
                <Text component="div" c="dimmed" w="100%">
                  <Markdown singleLine size="xs" source={preview} />
                </Text>
              </div>
            </Anchor>
          ) : (
            <Paper key={thread.threadId} p="md" withBorder>
              <Group gap="xs">
                {unread(thread)}
                {indicators(thread.threadId)}
                <Anchor component={Link} to={"/threads/" + thread.threadId}>
                  {preferences.get(thread.threadId)?.title ||
                    `${thread.agent?.name ?? "Thread"} · ${thread.threadId.slice(0, 8)}`}
                </Anchor>
              </Group>
              <Markdown singleLine source={preview} />
            </Paper>
          )
        )}
      {error && (
        <Text role="alert">
          {displayableError(error)}{" "}
          <Button onClick={() => void (isFetchNextPageError ? fetchNextPage() : refetch())}>Retry</Button>
        </Text>
      )}
      {isFetching && items.length === 0 ? (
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
      ) : !items.length && !error ? (
        <Text>No authored Threads yet.</Text>
      ) : (
        hasNextPage && (
          <div ref={end} style={{ minHeight: 1, flexShrink: 0 }}>
            {isFetching && "Loading older threads…"}
          </div>
        )
      )}
    </>
  );
  return compact ? (
    <div className="agentplane-thread-list">
      <div className="agentplane-thread-list-filters">
        <TextInput
          size="xs"
          aria-label="Search loaded threads"
          placeholder="Search loaded threads"
          value={search}
          onChange={(e) => setSearch(e.currentTarget.value)}
        />
      </div>
      <div className="agentplane-thread-list-results">{rows}</div>
    </div>
  ) : (
    <Stack w="100%">
      <TopbarTitle>Authored Threads</TopbarTitle>
      <Title order={2}>Authored Threads</Title>
      {rows}
    </Stack>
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
        setDelivery(undefined);
        return;
      }
      sessionStorage.setItem("agentplane:authored:session:" + id, session);
      const stopped = deliveryStopped(current);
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
  return { delivery, observed, status, stale: !caughtUp || connection?.phase !== "live" };
}

// Only the end of the actual conversation acknowledges a checkpoint. Virtualization
// may mount an overscan row before it scrolls into view.
function ThreadReadMarker({ id, change }: { id: string; change: bigint }): JSX.Element {
  const target = useRef<HTMLDivElement>(null);
  const client = useQueryClient();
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
          void appServiceClient.markThreadSeen({ threadId: id, seenChange: change }).then(
            () => client.invalidateQueries({ queryKey: ["thread-preferences"] }),
            () => {
              sent = false;
            }
          );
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
  }, [client, id, change]);
  return <div ref={target} aria-hidden="true" style={{ height: 1 }} />;
}

function Messenger({ id, session, drafts }: { id: string; session: string; drafts: ComposerDraftState }): JSX.Element {
  const client = useQueryClient();
  const [ready, setReady] = useState(() => sessionStorage.getItem(pendingThread(session)) !== id);
  const { delivery, observed, status: deliveryStatus, stale } = useDelivery(id, ready ? session : "");
  const linked = delivery !== undefined;
  const liveThreads = useRequiredThreadsLive();
  const attached = linked ? liveThreads.snapshot?.threads.find((t) => t.metadata.threadId === session) : undefined;
  const fresh = !stale && sessionActivityFresh(liveThreads);
  const status = threadDisplayStatus(attached, fresh);
  const activeTurn = observedSession(attached, fresh)?.activeTurnId || null;
  const [retry, setRetry] = useState(0);
  const [setupError, setSetupError] = useState("");
  // When the reader began waiting for the Thread: its setup, then its first messages and subscription.
  const [waitingSince, setWaitingSince] = useState(() => streamRegistry.now());
  const [thread, setThread] = useState<Thread>();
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

  const preference = useQuery({ ...threadPreferences([id], ready), select: (rows) => rows[0]?.[1] });
  const changeTitle = itemMutation("authored-thread", id, "rename", "Rename Thread");
  const rename = useMutation({
    ...changeTitle,
    mutationFn: (name: string | null) => appServiceClient.setThreadTitle({ threadId: id, title: name ?? "" }),
    onSuccess: () => client.invalidateQueries({ queryKey: ["thread-preferences"] }),
  });
  const lastChange = thread?.lastChange;
  useEffect(() => {
    if (lastChange !== undefined) void client.invalidateQueries({ queryKey: ["authored-index"] });
  }, [client, lastChange]);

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
  const canSend = !!body.trim() && !sending && !unavailable && !conflict;
  return (
    <Stack flex={1} mih={0} pt="md" w="100%" gap="md" style={{ overflowWrap: "anywhere" }}>
      <TopbarTitle>
        <Group gap="xs" wrap="nowrap" miw={0}>
          {linked && <ThreadStatusIndicator threadId={session} {...status} />}
          {/* The status mark waits for the subscription that links this Thread to its Session. */}
          {!observed && session !== "" && <Placeholder waitingFor="Thread delivery" since={waitingSince} shape="dot" />}
          <Anchor size="sm" component={Link} to="/threads" aria-label="Authored Threads">
            Threads
          </Anchor>
          <InlineName
            className="agentplane-thread-title-name"
            label="Thread name"
            name={preference.data?.title || null}
            placeholder={thread?.agent?.name || "Thread"}
            maxLength={200}
            disabled={!thread || !preference.data}
            mark={<PendingMark mutationKey={changeTitle.mutationKey} />}
            onCommit={(name) => rename.mutate(name)}
          />
          {linked && (
            <Anchor
              component={Link}
              to={"/sessions/" + encodeURIComponent(session)}
              state={{ fromThread: id }}
              size="sm"
              style={{ whiteSpace: "nowrap" }}
            >
              Inspect Session
            </Anchor>
          )}
        </Group>
      </TopbarTitle>
      <ChangeFailure error={useMutationProgress(changeTitle.mutationKey).error ?? preference.error?.message ?? null} />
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
                        }
                      >
                        <Markdown source={m.body} openLinksInNewTab />
                      </UserMessage>
                    )}
                    {m.messageId === messages.at(-1)?.messageId && !!lastChange && (
                      <ThreadReadMarker id={id} change={lastChange} />
                    )}
                  </Stack>
                );
              }}
            />
          </LastSeen>
          {thread.revoked && <Text c="orange">Agent access revoked</Text>}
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

            <Textarea
              autosize
              minRows={COMPOSER_MIN_ROWS}
              maxRows={8}
              aria-label="Message"
              placeholder={
                edit
                  ? "Enter saves, Shift+Enter for a new line"
                  : "Message " + (thread.agent?.name ?? "agent") + "… Enter sends, Shift+Enter for a new line"
              }
              value={body}
              readOnly={edit ? sending : !drafts.verified}
              onChange={(event) => {
                if (edit) updateEdit(event.currentTarget.value, edit);
                else {
                  setError("");
                  drafts.change(event.currentTarget.value);
                }
              }}
              onKeyDown={(event) => {
                if (
                  event.key !== "Enter" ||
                  event.shiftKey ||
                  event.altKey ||
                  event.ctrlKey ||
                  event.metaKey ||
                  event.nativeEvent.isComposing ||
                  event.nativeEvent.keyCode === 229
                )
                  return;
                event.preventDefault();
                if (!event.repeat && canSend) void send();
              }}
            />
            <Group justify="flex-end" gap="xs" wrap="nowrap">
              {!edit && <DraftPicker drafts={drafts} />}
              <ComposerActions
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
            </Group>
            <VisuallyHidden role="status">{sending ? "Sending…" : null}</VisuallyHidden>
            {error && <Text role="alert">{error}</Text>}
          </Stack>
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
