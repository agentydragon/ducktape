import { Anchor, Button, Group, Modal, Paper, Stack, Text, Textarea, Title } from "@mantine/core";
import { type JSX, useState, useEffect, useRef } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { Markdown } from "../../../../util/frontend/markdown";
import { VirtualizedHistory } from "../../../../util/frontend/transcript/virtualized_history";
import type { Message, Thread } from "../../../thread_service/api/threads/threads_pb";
import { useOptionalStreamStatus } from "../transport/stream_status";
import type { StreamConnection } from "../transport/stream_reader";
import { displayableError } from "../transport/client";
import { TopbarTitle } from "../shell/topbar";
import { interruptTurn } from "./client";
import { getSession } from "./session_client";
import {
  attachedID,
  attachments,
  currentAttachment,
  deliveryStopped,
  listThreads,
  pendingThread,
  publish,
  readThread,
  revision,
  setupThread,
  threadPath,
} from "./authored_client";

function usePollFailure(name: string, failure: string) {
  const [connection, setConnection] = useState<StreamConnection | null>(null);
  useEffect(() => {
    if (!failure) {
      setConnection(null);
      return;
    }
    setConnection({ phase: "reconnecting", since: Date.now(), attempt: 1, lastError: failure });
  }, [failure]);
  useOptionalStreamStatus(name, connection);
}

export function BackToThread({ session }: { session: string }): JSX.Element | null {
  const [id, setID] = useState<string | null>(sessionStorage.getItem(pendingThread(session)));
  useEffect(() => {
    let live = true;
    void attachments(session)
      .then((items) => {
        const item = currentAttachment(items) ?? items[0];
        if (live && item) setID(attachedID(item) ?? null);
      })
      .catch(() => {
        /* The inspector works even if subscriptions are unavailable. */
      });
    return () => {
      live = false;
    };
  }, [session]);
  return id ? (
    <Anchor size="sm" component={Link} to={threadPath(id, session)}>
      Back to Thread
    </Anchor>
  ) : null;
}

export function ThreadIndex(): JSX.Element {
  const [after, setAfter] = useState("");
  const [items, setItems] = useState<{ thread: Thread; preview: string }[]>([]);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  useEffect(() => {
    let live = true;
    void (async () => {
      try {
        const threads = await listThreads(after);
        const page = await Promise.all(
          threads.map(async (thread) => ({
            thread,
            preview: (await readThread(thread.threadId, undefined, 1)).messages[0]?.body ?? "No messages yet",
          }))
        );
        if (live) setItems((old) => old.concat(page));
      } catch (e) {
        if (live) setError(displayableError(e));
      } finally {
        if (live) setLoading(false);
      }
    })();
    return () => {
      live = false;
    };
  }, [after]);
  const last = items.at(-1)?.thread.threadId;
  return (
    <Stack w="100%" maw={740} mx="auto">
      <TopbarTitle>Authored Threads</TopbarTitle>
      <Title order={2}>Authored Threads</Title>
      {items.map(({ thread, preview }) => (
        <Paper key={thread.threadId} p="md" withBorder>
          <Anchor component={Link} to={"/t/" + thread.threadId}>
            {thread.agent?.name} · {thread.threadId.slice(0, 8)}
          </Anchor>
          <Text lineClamp={2}>{preview}</Text>
        </Paper>
      ))}
      {error && <Text role="alert">{error}</Text>}
      {loading ? (
        <Text>Loading…</Text>
      ) : !last && !error ? (
        <Text>No authored Threads yet.</Text>
      ) : (
        last &&
        items.length % 10 === 0 &&
        after !== last && (
          <Button
            onClick={() => {
              setAfter(last);
              setLoading(true);
            }}
          >
            More Threads
          </Button>
        )
      )}
    </Stack>
  );
}

export function AuthoredRoute(): JSX.Element {
  const { id = "" } = useParams();
  const [params] = useSearchParams();
  const session = params.get("session") ?? sessionStorage.getItem("agentplane:authored:session:" + id) ?? "";
  return <Messenger key={id + ":" + session} id={id} session={session} />;
}

function SessionStatus({ id, session }: { id: string; session: string }): JSX.Element {
  const [status, setStatus] = useState<{ delivery: string; activity: string; turn: string } | null>(null);
  const [stale, setStale] = useState(false);
  usePollFailure("Thread delivery", stale ? "Subscription unavailable" : "");
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    let timer: number;
    async function poll() {
      try {
        const subscription = (await attachments(session)).find((s) => attachedID(s) === id);
        if (!subscription) throw new Error("No subscription");
        const { status: s } = await getSession(session);
        const activity = s?.activity?.kind;
        const observed = activity?.case === "observed" ? activity.value : undefined;
        const delivery = deliveryStopped(subscription)
          ? "Delivery stopped"
          : subscription.accepted === false
            ? "Subscription declined"
            : subscription.accepted
              ? ""
              : "Waiting for notifications";
        if (live) {
          sessionStorage.setItem("agentplane:authored:session:" + id, session);
          setStatus({
            delivery,
            activity: observed ? (observed.activeTurnId ? "Working" : "Idle") : "Activity unavailable",
            turn: observed?.activeTurnId ?? "",
          });
          setStale(false);
        }
      } catch {
        if (live) setStale(true);
      }
      if (live) timer = window.setTimeout(() => void poll(), 4000);
    }
    void poll();
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [id, session]);
  return (
    <Group gap="xs">
      {status && (
        <>
          <Text size="sm" c={stale ? "dimmed" : undefined}>
            {stale ? "Last seen: " : ""}
            {status.activity} {status.delivery}
          </Text>
          {!stale && status.turn && (
            <Button
              size="xs"
              variant="light"
              onClick={() =>
                void interruptTurn(session, crypto.randomUUID(), status.turn).catch((e) =>
                  setError(displayableError(e))
                )
              }
            >
              Interrupt
            </Button>
          )}
          <Anchor component={Link} to={"/threads/" + encodeURIComponent(session)} size="sm">
            Inspect Session
          </Anchor>
        </>
      )}
      {!status && (
        <Text size="sm" c="dimmed">
          {stale ? "Subscription unavailable" : "Checking delivery…"}
        </Text>
      )}
      {error && <Text role="alert">{error}</Text>}
    </Group>
  );
}

function Messenger({ id, session }: { id: string; session: string }): JSX.Element {
  const [ready, setReady] = useState(() => sessionStorage.getItem(pendingThread(session)) !== id);
  const [retry, setRetry] = useState(0);
  const [setupError, setSetupError] = useState("");
  const [thread, setThread] = useState<Thread>();
  const [messages, setMessages] = useState<Message[]>([]);
  const [limit, setLimit] = useState(50);
  const [readError, setReadError] = useState("");
  usePollFailure("Thread messages", readError);
  const [refresh, setRefresh] = useState(0);
  const [body, setBody] = useState("");
  const [edit, setEdit] = useState<Message | null>(null);
  const [prior, setPrior] = useState<Message | null>(null);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const key = useRef("");
  useEffect(() => {
    if (ready) return;
    let live = true;
    void setupThread(id, session).then(
      () => {
        if (live) setReady(true);
      },
      (e) => {
        if (live) setSetupError(displayableError(e));
      }
    );
    return () => {
      live = false;
    };
  }, [id, session, ready, retry]);

  useEffect(() => {
    if (!ready) return;
    let live = true;
    let timer: number;
    async function poll() {
      try {
        const result = await readThread(id);
        const page = result.messages;
        // Replace the visible window together, including edits to older messages.
        while (page.length < limit && page.length > 0 && page.length % 50 === 0) {
          const older = await readThread(id, page.at(-1)?.position);
          if (!older.messages.length) break;
          page.push(...older.messages);
        }
        if (live) {
          setThread(result.thread);
          setMessages(page.reverse());
          setReadError("");
        }
      } catch (e) {
        if (live) setReadError(displayableError(e));
      }
      if (live) timer = window.setTimeout(() => void poll(), 3000);
    }
    void poll();
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [id, ready, refresh, limit]);

  function draft(text: string, target: Message | null) {
    key.current = "";
    setBody(text);
    setEdit(target);
    setError("");
  }
  async function send() {
    setSending(true);
    setError("");
    key.current ||= crypto.randomUUID();
    try {
      await publish(id, key.current, body, edit);
      draft("", null);
      setRefresh((n) => n + 1);
    } catch (e) {
      setError(displayableError(e));
    } finally {
      setSending(false);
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
  const canSend = !!body.trim() && !sending && !readError && !conflict;
  return (
    <Stack flex={1} mih={0} pt="md" w="100%" maw={740} mx="auto" gap="md" style={{ overflowWrap: "anywhere" }}>
      <TopbarTitle>
        <Anchor component={Link} to="/t">
          Authored Threads
        </Anchor>
      </TopbarTitle>
      <Group justify="space-between">
        <Title order={3}>{thread?.agent?.name ?? "Thread"}</Title>
        {ready && session && <SessionStatus id={id} session={session} />}
      </Group>
      {!ready &&
        (setupError ? (
          <>
            <Text role="alert">{setupError}</Text>
            <Button
              onClick={() => {
                setSetupError("");
                setRetry((n) => n + 1);
              }}
            >
              Retry Thread setup
            </Button>
          </>
        ) : (
          <Text>Setting up notifications…</Text>
        ))}
      {readError && (
        <Text role="alert">
          {thread ? "Last seen · " : ""}
          {readError}
        </Text>
      )}
      {thread && (
        <>
          {messages.length >= limit && (
            <Button variant="subtle" onClick={() => setLimit((n) => n + 50)}>
              Earlier messages
            </Button>
          )}
          {!messages.length && (
            <Text c="dimmed">
              Only messages you and the agent post appear here. Inspect Session shows the agent’s work.
            </Text>
          )}
          <VirtualizedHistory
            scopeId={"authored:" + id}
            label="Thread messages"
            showJumpToLatest
            rows={messages.map((m) => ({ key: m.messageId, revision: m.revision.toString(), value: m }))}
            renderRow={(m) => (
              <Paper
                opacity={readError ? 0.6 : 1}
                p="md"
                radius="md"
                withBorder={!m.agent}
                bg={m.agent ? undefined : "var(--mantine-color-default-hover)"}
              >
                <Group gap="xs" mb="xs">
                  <Text fw={600} size="sm">
                    {m.agent?.name ?? "You"}
                  </Text>
                  {m.revision > 1n && (
                    <Button size="compact-xs" variant="subtle" onClick={() => void previous(m)}>
                      Edited · v{m.revision.toString()}
                    </Button>
                  )}
                  {!m.agent && (
                    <Button
                      size="compact-xs"
                      variant="subtle"
                      disabled={!!body || sending || !!readError}
                      onClick={() => draft(m.body, m)}
                    >
                      Edit
                    </Button>
                  )}
                </Group>
                <Markdown source={m.body} openLinksInNewTab />
              </Paper>
            )}
          />
          {thread.revoked && <Text c="orange">Agent access revoked</Text>}
          <Stack gap="xs" py="sm">
            {edit && (
              <Group>
                <Text>Editing v{edit.revision.toString()}</Text>
                <Button disabled={sending} variant="subtle" onClick={() => draft("", null)}>
                  Cancel edit
                </Button>
              </Group>
            )}
            {conflict && (
              <>
                <Text role="alert">Message changed. Review the latest text before replacing it: {latest.body}</Text>
                <Button variant="light" onClick={() => draft(body, latest)}>
                  Keep draft and edit v{latest.revision.toString()}
                </Button>
              </>
            )}
            <Group align="end" wrap="nowrap">
              <Textarea
                flex={1}
                autosize
                minRows={2}
                maxRows={8}
                aria-label="Message"
                placeholder={"Message " + (thread.agent?.name ?? "agent") + "…"}
                value={body}
                readOnly={sending}
                onChange={(event) => draft(event.currentTarget.value, edit)}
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
              <Button loading={sending} disabled={!canSend} onClick={() => void send()}>
                {edit ? "Save edit" : "Send"}
              </Button>
            </Group>
            {sending && <Text role="status">Sending…</Text>}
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
