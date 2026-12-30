import { ActionIcon, Button, Group, Modal, Stack, Text, VisuallyHidden } from "@mantine/core";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useContext, type JSX, useState, useEffect, useRef } from "react";
import { useParams, useSearchParams } from "react-router";
import { Markdown } from "../../../util/frontend/markdown";
import { VirtualizedHistory } from "../../../util/frontend/transcript/virtualized_history";
import type { Message, Thread } from "../../thread_service/api/threads_pb";
import { streamRegistry, useOptionalStreamStatus } from "../transport/stream_status";
import type { StreamConnection } from "../transport/stream_reader";
import { displayableError } from "../transport/client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { PageTitleBar, TopbarActions, TopbarTitle } from "../shell/topbar";
import { interruptTurn } from "../sessions/dispatcher_client";
import { sessionListItem } from "../sessions/inventory";
import { UserMessage } from "../../../util/frontend/transcript/message";
import { appServiceClient } from "../transport/app_service_client";
import { InlineName } from "../ui/inline_name";
import { PendingMark } from "../ui/pending_mark";
import { ChangeFailure } from "../ui/change_failure";
import { IconPencil } from "../ui/icons";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { Composer } from "../composer/composer";
import { useComposerDrafts, type ComposerDraftState } from "../composer/drafts";
import { useCacheAccount } from "../composer/draft_presence";
import { useOperatorThreadStates } from "./operator_thread_states";
import { useRequiredSessionsLive } from "../sessions/live";
import { sessionDisplayStatus, sessionActivityFresh, observedSession } from "../sessions/session_status";
import { SessionStatusIndicator } from "../sessions/session_status_indicator";
import { attachedID, deliveryStopped, pendingThread, setupThread } from "../thread_sessions/attachments";
import { publish, revision } from "./client";
import { followMessages } from "./message_sync";
import { IndexDetails } from "./index_provider";
import { ReadProgress, ReadFailure, ThreadReadMarker } from "./read_state";
import { ThreadActions, LifecycleFailure } from "./lifecycle";
import { InspectLink, useDelivery } from "../thread_sessions/links";
import "./messenger.css";
import "../sessions/session_title.css";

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
          live.snapshot?.sessionItems.find((t) => t.metadata.sessionId === sessionId) ?? sessionListItem(session);
        return (
          <Group key={sessionId} gap="xs" wrap="nowrap">
            <SessionStatusIndicator
              threadId={index === 0 ? id : undefined}
              status={notices.bySession.get(sessionId)}
              live={notices.live.has(sessionId)}
              {...sessionDisplayStatus(view, sessionActivityFresh(live))}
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

export function ThreadRoute(): JSX.Element {
  const { threadId: id = "" } = useParams();
  const [params] = useSearchParams();
  const session = params.get("session") ?? sessionStorage.getItem("agentplane:authored:session:" + id) ?? "";
  const drafts = useComposerDrafts({ kind: "authoredThread", id });
  const account = useCacheAccount();
  return (
    <Messenger
      account={account}
      key={JSON.stringify([id, session, account])}
      id={id}
      session={session}
      drafts={drafts}
    />
  );
}

function Messenger({
  id,
  session,
  drafts,
  account,
}: {
  account: string | null | undefined;
  id: string;
  session: string;
  drafts: ComposerDraftState;
}): JSX.Element {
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
  const attached = linked
    ? liveThreads.snapshot?.sessionItems.find((t) => t.metadata.sessionId === session)
    : undefined;
  const fresh = !stale && sessionActivityFresh(liveThreads);
  const status = sessionDisplayStatus(attached, fresh);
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
  const [cached, setCached] = useState(false);
  const older = useRef<(() => Promise<void>) | undefined>(undefined);
  const [olderSince, setOlderSince] = useState<number | null>(null);
  const loadingOlder = olderSince !== null;
  const [connection, setConnection] = useState<StreamConnection | null>(null);
  const messagesStatus = useOptionalStreamStatus("Thread messages", connection);
  // Sending and editing wait for a current read of the messages.
  const unavailable = connection?.phase === "reconnecting" || (!!thread && connection?.phase !== "live");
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
    if (ready || account === undefined) return;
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
  }, [id, session, ready, retry, client, account]);

  useEffect(() => {
    if (!ready || account === undefined) return;
    setConnection({ phase: "connecting", since: Date.now() });
    return followMessages(id, account, {
      onReset: () => {
        setThread(undefined);
        setMessages([]);
        setEdit(null);
        setPrior(null);
      },
      onConnection: setConnection,
      onFrame: ({ thread, messages, cached = false, loadOlder }) => {
        older.current = loadOlder;
        setCached(cached);
        setThread(thread);
        setMessages(messages);
      },
    });
  }, [id, account, ready]);

  const threadStates = useOperatorThreadStates();
  const changeTitle = itemMutation("authored-thread", id, "rename", "Rename Thread");
  const rename = useMutation({
    ...changeTitle,
    mutationFn: (name: string | null) => appServiceClient.setThreadTitle({ threadId: id, title: name ?? "" }),
  });
  const lastChange = unavailable ? undefined : thread?.lastChange;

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
        <PageTitleBar
          status={
            linked ? (
              <SessionStatusIndicator
                threadId={id}
                {...status}
                status={currentSession ? details?.notices.bySession.get(currentSession) : undefined}
                live={!!currentSession && details?.notices.live.has(currentSession)}
              />
            ) : (
              !observed &&
              session !== "" && <Placeholder waitingFor="Thread delivery" since={waitingSince} shape="dot" />
            )
          }
          name={
            <InlineName
              className="agentplane-conversation-title-name"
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
          }
          details={<ReadProgress id={id} />}
          related={
            linked ? (
              <InspectLink session={session} id={id} titleText={attached?.metadata.name ?? session} />
            ) : (
              thread?.agent?.uid && <DiscoverSessions id={id} uid={thread.agent.uid} />
            )
          }
        />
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
          <LastSeen status={messagesStatus} fill undated={cached}>
            <VirtualizedHistory
              scopeId={"authored:" + id}
              label="Thread messages"
              showJumpToLatest
              earlier={{
                available: !unavailable && (messages[0]?.position ?? 1n) > 1n,
                loading: loadingOlder,
                load: () => {
                  if (loadingOlder || !older.current) return;
                  setOlderSince(streamRegistry.now());
                  void older
                    .current()
                    .catch((e) => setError(displayableError(e)))
                    .finally(() => setOlderSince(null));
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
