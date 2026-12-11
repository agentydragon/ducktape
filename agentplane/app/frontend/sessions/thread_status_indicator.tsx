/** One accessible thread-status indicator shared by thread rows and the topbar. */
import { Box, Tooltip } from "@mantine/core";
import type { JSX } from "react";

import { MarkGlyph } from "../ui/mark_glyph";
import { THREAD_STATUS_MARKS, type ThreadStatusKind } from "../ui/status_mark";
import { ThreadNoticeIndicator } from "../notifications/thread_notices";
import type { MailboxStatus } from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import "./thread_status_indicator.css";

export function ThreadStatusIndicator({
  kind,
  label,
  status,
  live = false,
}: {
  kind: ThreadStatusKind;
  label: string;
  status?: MailboxStatus;
  live?: boolean;
}): JSX.Element {
  return (
    <span className="agentplane-thread-status-indicator" data-status={kind} aria-label={label}>
      <ThreadNoticeIndicator status={status} live={live}>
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
      </ThreadNoticeIndicator>
    </span>
  );
}
