import { Anchor } from "@mantine/core";
import type { JSX } from "react";
import { Link, useLocation } from "react-router";
import type { StreamStatus } from "../transport/stream_status";
import { useOperatorThreadStates } from "../threads/operator_thread_states";
import { Placeholder } from "../ui/placeholder";
import { sessionPath } from "../references/paths";
import { IconArrowLeft, IconArrowRight, IconMessages, SessionIcon } from "../ui/icons";
import { attachedID, currentAttachment, deliveryStopped, pendingThread, threadPath } from "./attachments";
import { useSessionAttachments } from "./watch";

interface ThreadAttachment {
  id?: string;
  guarded?: boolean;
  failed?: boolean;
  status?: StreamStatus | null;
}

export function useThreadAttachment(session: string): ThreadAttachment | undefined {
  const pending = sessionStorage.getItem(pendingThread(session));
  const { state } = useLocation() as { state: { fromThread?: string } | null };
  const { items, current, failed, status } = useSessionAttachments(session);
  if (pending) return { id: pending, guarded: true, failed };
  if (items) {
    const active = currentAttachment(items);
    const item = active ?? items[0];
    return { id: item && attachedID(item), guarded: active ? true : current ? false : undefined, status };
  }
  if (failed) return { id: state?.fromThread, guarded: !!state?.fromThread, failed: true };
  return undefined;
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

export function useThreadDelivery(id: string, session: string): ThreadDelivery {
  const { items, current, status } = useSessionAttachments(session);
  const subscription = items?.filter((item) => attachedID(item) === id).at(-1);
  let delivery: string | undefined;
  let currentSession: string | undefined;
  if (subscription) {
    if (deliveryStopped(subscription)) {
      delivery = "Delivery stopped";
    } else if (subscription.accepted === false) {
      delivery = "Subscription declined";
    } else {
      currentSession = session;
      delivery = subscription.accepted ? "" : "Waiting for notifications";
    }
  }
  return { delivery, currentSession, observed: items !== null, status, stale: !current };
}
