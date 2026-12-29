/** One accessible status indicator shared by Session rows and the topbar. */
import { Box, Tooltip } from "@mantine/core";
import type { JSX } from "react";

import { useHasDraft, authoredDraftKey } from "../composer/draft_presence";
import { IconPencil } from "../ui/icons";
import { IconWithBadges } from "../ui/icon_with_badges";
import { MarkGlyph } from "../ui/mark_glyph";
import { SESSION_STATUS_MARKS, type SessionStatusKind } from "../ui/status_mark";
import { SessionNoticeBadge } from "../notifications/session_notices";
import type { MailboxStatus } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import "./session_status_indicator.css";

function DraftBadge({ draftKey }: { draftKey?: string }): JSX.Element | null {
  const hasDraft = useHasDraft(draftKey);
  return hasDraft ? (
    <Tooltip label="Unsent draft" withArrow>
      <span role="img" aria-label="Unsent draft" style={{ display: "inline-flex" }}>
        <IconPencil aria-hidden="true" />
      </span>
    </Tooltip>
  ) : null;
}

export function AuthoredDraftBadge({ id }: { id: string }): JSX.Element {
  return <DraftBadge draftKey={authoredDraftKey(id)} />;
}

export function SessionStatusIndicator({
  sessionId,
  unreadBadge,
  threadId,
  kind,
  label,
  status,
  live = false,
  closed = false,
  stale = false,
}: {
  sessionId?: string;
  threadId?: string;
  unreadBadge?: JSX.Element | null;
  kind: SessionStatusKind;
  label: string;
  status?: MailboxStatus;
  live?: boolean;
  closed?: boolean;
  stale?: boolean;
}): JSX.Element {
  return (
    <span
      className="agentplane-session-status-indicator"
      data-status={kind}
      data-stale={stale || undefined}
      aria-label={label}
    >
      <IconWithBadges
        upperStart={unreadBadge}
        upperEnd={
          threadId ? <AuthoredDraftBadge id={threadId} /> : sessionId ? <DraftBadge draftKey={sessionId} /> : null
        }
        lowerStart={
          closed && (
            <svg aria-hidden="true" className="agentplane-session-closed-mark" viewBox="0 0 16 16">
              <path d="M2 4 8 1l6 3v8l-6 3-6-3zM2 4l6 3 6-3M8 7v8" />
            </svg>
          )
        }
        lowerEnd={<SessionNoticeBadge status={status} live={live} />}
      >
        <Tooltip label={label} events={{ hover: true, focus: true, touch: true }}>
          <Box
            component="span"
            role="img"
            aria-label={label}
            title={label}
            tabIndex={0}
            className="agentplane-session-status-mark"
          >
            <MarkGlyph mark={SESSION_STATUS_MARKS[kind]} size="small" />
          </Box>
        </Tooltip>
      </IconWithBadges>
    </span>
  );
}
