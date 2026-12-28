/**
 * Content kept from a stream that is no longer current: dimmed, its animations stopped, under a "Last seen" label
 * whose tooltip says how the stream stands. It turns on when the stream's standing does, after the topbar's grace,
 * and off at the stream's next value. Current content renders as is, inside the same element, so it keeps its
 * state either way.
 */
import { Box, Text, Tooltip } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import { streamDetail } from "./stream_detail";
import { streamRegistry, type StreamStatus } from "../transport/stream_status";
import { isoTime, timeAgo } from "./format_time";
import { IconHistory } from "./icons";
import { useNow } from "./time_ago";
import "./last_seen.css";

export function LastSeen({
  status,
  fill = false,
  undated = false,
  children,
}: {
  status: StreamStatus;
  /** Fill the flex column it sits in, passing the space on to its content, as a scroller needs. */
  fill?: boolean;
  /** The content came from elsewhere (a cache) and the stream has not confirmed it, so the stream's outage does not
   * say when it was last current: the label gives no time. */
  undated?: boolean;
  children: ReactNode;
}): JSX.Element {
  const stale = status.standing !== "current";
  return (
    <Box className="agentplane-last-seen" data-stale={stale} data-fill={fill}>
      {stale && <LastSeenLabel status={status} undated={undated} />}
      <div className="agentplane-last-seen-content">{children}</div>
    </Box>
  );
}

function LastSeenLabel({ status, undated }: { status: StreamStatus; undated: boolean }): JSX.Element {
  useNow();
  // A stalled stream is still connected, so its connection says nothing of when its data stopped moving.
  const since = undated || status.connection.phase === "live" ? null : status.connection.since;
  return (
    <Tooltip label={streamDetail(status)} multiline events={{ hover: true, focus: true, touch: true }}>
      <Text size="xs" c="dimmed" tabIndex={0} className="agentplane-last-seen-label">
        <IconHistory aria-hidden="true" />
        {since === null ? (
          "Last seen"
        ) : (
          <span>
            Last seen <time dateTime={isoTime(since)}>{timeAgo(since, streamRegistry.now())}</time>
          </span>
        )}
      </Text>
    </Tooltip>
  );
}
