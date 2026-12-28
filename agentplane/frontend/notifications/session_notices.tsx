/** Live per-Session inbox state; reading it never acknowledges an entry. */
import { Tooltip, UnstyledButton } from "@mantine/core";
import { toJson } from "@bufbuild/protobuf";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";
import { type Context, createContext, useContext, useEffect, useState, type JSX } from "react";

import { IconBadge } from "../ui/icon_with_badges";
import { clockTime } from "../ui/format_time";
import { followMailboxStatus } from "./mailbox_watch";
import { DeliveryState, type MailboxStatus } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";

export interface SessionNotices {
  bySession: Map<string, MailboxStatus>;
  live: Set<string>;
}

export function useSessionNotices(sessionIds: readonly string[]): SessionNotices {
  const key = [...new Set(sessionIds)].sort().join("\n");
  const [state, setState] = useState<SessionNotices>(() => ({ bySession: new Map(), live: new Set() }));
  useEffect(() => {
    const ids = key === "" ? [] : key.split("\n");
    setState((old) => ({
      bySession: new Map(ids.flatMap((id) => (old.bySession.has(id) ? [[id, old.bySession.get(id)!] as const] : []))),
      live: new Set(),
    }));
    const stops = ids.map((id) =>
      followMailboxStatus(
        id,
        (status) =>
          setState((old) => {
            const bySession = new Map(old.bySession);
            if (status) bySession.set(id, status);
            else bySession.delete(id);
            return { live: new Set(old.live).add(id), bySession };
          }),
        (connection) =>
          setState((old) => {
            const live = new Set(old.live);
            if (connection.phase !== "live") live.delete(id);
            return { ...old, live };
          })
      )
    );
    return () => {
      for (const stop of stops) stop();
    };
  }, [key]);
  return state;
}

function plural(count: number, noun: string): string {
  return `${count} ${noun}${count === 1 ? "" : "s"}`;
}

/** Why the latest notice did not reach the Session, or undefined when it did or is still on its way. */
function noticeError(status: MailboxStatus): string | undefined {
  const notice = status.latestNotice;
  if (!notice) return undefined;
  switch (notice.state) {
    case DeliveryState.FAILED:
    case DeliveryState.CANCELLED_IN_DISPATCHER:
    case DeliveryState.UNKNOWN:
      return `${DeliveryState[notice.state].toLowerCase().replaceAll("_", " ")}${notice.reason ? `: ${notice.reason}` : ""}`;
    default:
      return undefined;
  }
}

export const OpenInbox: Context<((sessionId: string) => void) | null> = createContext<
  ((sessionId: string) => void) | null
>(null);

export function SessionNoticeBadge({ status, live }: { status?: MailboxStatus; live: boolean }): JSX.Element | null {
  const open = useContext(OpenInbox);
  if (!status) return null;
  const sessionId = status.mailbox?.sessionId;
  const queued = Number(status.unannouncedCount);
  const pending = Number(status.unacknowledgedCount);
  const unacknowledged = Math.max(0, pending - queued);
  const error = noticeError(status);
  if (error === undefined && pending === 0) return null;
  // The latest notice has not yet reached the Session while the Dispatcher still holds or is delivering it.
  const sending =
    unacknowledged > 0 &&
    (status.latestNotice?.state === DeliveryState.QUEUED_IN_DISPATCHER ||
      status.latestNotice?.state === DeliveryState.DELIVERING_TO_RUNNER);
  const eligible = status.noticeDueAt ? (toJson(TimestampSchema, status.noticeDueAt) as string) : undefined;
  const lines = [
    error === undefined ? null : `Delivery failed: ${error}`,
    unacknowledged === 0
      ? null
      : sending
        ? `${plural(unacknowledged, "notification")} being delivered to the agent`
        : `${plural(unacknowledged, "notification")} delivered, not yet acknowledged by the agent`,
    queued === 0
      ? null
      : `${plural(queued, "notification")} queued for the next notice` +
        (eligible === undefined ? "" : `, due around ${clockTime(eligible)} (estimate; new events push it back)`),
    live ? null : "Notification status disconnected; this may be out of date.",
  ].filter((line): line is string => line !== null);
  const badge = (
    <IconBadge
      className="agentplane-sidebar-list-row-notices"
      data-state={error === undefined ? "pending" : "error"}
      aria-label={lines.join(". ")}
      style={{
        color: error === undefined ? "var(--mantine-color-dimmed)" : "var(--mantine-color-red-6)",
        opacity: live ? undefined : 0.5,
      }}
    >
      {pending === 0 ? "!" : pending > 999 ? "999+" : pending}
    </IconBadge>
  );
  return (
    <Tooltip label={lines.join("\n")} multiline style={{ whiteSpace: "pre-line" }} withArrow>
      {open && sessionId ? (
        <UnstyledButton
          type="button"
          aria-label={"Open inbox: " + lines.join(". ")}
          style={{ display: "inline-flex", padding: 5, margin: -5 }}
          onClick={(event) => {
            event.stopPropagation();
            open(sessionId);
          }}
        >
          {badge}
        </UnstyledButton>
      ) : (
        badge
      )}
    </Tooltip>
  );
}
