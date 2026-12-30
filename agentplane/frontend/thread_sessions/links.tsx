import { Anchor } from "@mantine/core";
import { type JSX, useState, useEffect } from "react";
import { Link, useLocation } from "react-router";
import { followConnect } from "../transport/connect";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import { type MailboxSubscription } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { type StreamStatus, useOptionalStreamStatus } from "../transport/stream_status";
import type { StreamConnection } from "../transport/stream_reader";
import { useOperatorThreadStates } from "../threads/operator_thread_states";
import { Placeholder } from "../ui/placeholder";
import { sessionPath } from "../references/paths";
import { IconArrowLeft, IconArrowRight, IconMessages, SessionIcon } from "../ui/icons";
import { attachedID, attachments, currentAttachment, deliveryStopped, pendingThread, threadPath } from "./attachments";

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

export function BackToThread({ id }: { id: string }): JSX.Element {
  const { rows, status } = useOperatorThreadStates();
  const title =
    rows === null ? (
      <Placeholder
        shape="word"
        width="12ch"
        waitingFor={status?.name ?? "Operator thread state"}
        since={status?.connection.since ?? null}
      />
    ) : (
      rows.get(id)?.title || id
    );
  return (
    <Anchor
      size="sm"
      component={Link}
      to={threadPath(id)}
      aria-label="Back to Thread"
      title="Back to Thread"
      style={{ display: "inline-flex", alignItems: "center", gap: 4 }}
    >
      <IconMessages aria-hidden="true" />
      <span style={{ color: "var(--mantine-color-dimmed)" }}>{title}</span>
      <IconArrowLeft aria-hidden="true" />
    </Anchor>
  );
}

export function InspectLink({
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
      to={sessionPath(session)}
      state={{ fromThread: id }}
      size="sm"
      aria-label={label}
      title={label}
      style={{ display: "inline-flex", alignItems: "center", gap: 4, whiteSpace: "nowrap" }}
    >
      <SessionIcon aria-hidden="true" />
      <span style={{ color: "var(--mantine-color-dimmed)" }}>{titleText ?? session}</span>
      <IconArrowRight aria-hidden="true" />
    </Anchor>
  );
}

interface ThreadDelivery {
  delivery: string | undefined;
  currentSession: string | undefined;
  observed: boolean;
  status: StreamStatus | null;
  stale: boolean;
}

export function useDelivery(id: string, session: string): ThreadDelivery {
  const [connection, setConnection] = useState<StreamConnection | null>(null);
  // This Thread's subscription as the watch last caught up on it: "" while it delivers, else what holds it up;
  // undefined if there is none, or before the watch first catches up.
  const [delivery, setDelivery] = useState<string>();
  const [currentSession, setCurrentSession] = useState<string>();
  const [observed, setObserved] = useState(false);
  const [caughtUp, setCaughtUp] = useState(false);
  const status = useOptionalStreamStatus("Thread delivery", connection);
  // Discovery can replace or detach a Session without remounting the conversation.
  const [target, setTarget] = useState(session);
  if (session !== target) {
    setTarget(session);
    setConnection(null);
    setDelivery(undefined);
    setCurrentSession(undefined);
    setObserved(false);
    setCaughtUp(false);
  }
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
