/** One accessible thread-status indicator shared by thread rows and the topbar. */
import { Box, Tooltip } from "@mantine/core";
import type { JSX } from "react";

import { useHasDraft } from "./draft_presence";
import { IconPencil } from "../ui/icons";
import { IconWithBadges } from "../ui/icon_with_badges";
import { MarkGlyph } from "../ui/mark_glyph";
import { THREAD_STATUS_MARKS, type ThreadStatusKind } from "../ui/status_mark";
import { ThreadNoticeBadge } from "../notifications/thread_notices";
import type { MailboxStatus } from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import "./thread_status_indicator.css";

export function ThreadStatusIndicator({
  threadId,
  kind,
  label,
  status,
  live = false,
  closed = false,
  stale = false,
}: {
  threadId?: string;
  kind: ThreadStatusKind;
  label: string;
  status?: MailboxStatus;
  live?: boolean;
  closed?: boolean;
  stale?: boolean;
}): JSX.Element {
  const hasDraft = useHasDraft(threadId);
  return (
    <span
      className="agentplane-thread-status-indicator"
      data-status={kind}
      data-stale={stale || undefined}
      aria-label={label}
    >
      <IconWithBadges
        upperEnd={
          hasDraft && (
            <Tooltip label="Unsent draft" withArrow>
              <span role="img" aria-label="Unsent draft" style={{ display: "inline-flex" }}>
                <IconPencil size={11} aria-hidden="true" />
              </span>
            </Tooltip>
          )
        }
        lowerStart={
          closed && (
            <svg aria-hidden="true" className="agentplane-thread-closed-mark" viewBox="0 0 16 16">
              <path d="M2 4 8 1l6 3v8l-6 3-6-3zM2 4l6 3 6-3M8 7v8" />
            </svg>
          )
        }
        lowerEnd={<ThreadNoticeBadge status={status} live={live} />}
      >
        <Tooltip label={label} events={{ hover: true, focus: true, touch: true }}>
          <Box
            component="span"
            role="img"
            aria-label={label}
            title={label}
            tabIndex={0}
            className="agentplane-thread-status-mark"
          >
            <MarkGlyph mark={THREAD_STATUS_MARKS[kind]} size="small" />
          </Box>
        </Tooltip>
      </IconWithBadges>
    </span>
  );
}
